package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/updater"
	"github.com/nsgo-dev/nsgo/updater/updatehttp"
	"github.com/nsgo-dev/nsgo/updater/updatekey"
	"go.yaml.in/yaml/v3"
)

const (
	releaseRoot     = "https://github.com/ai-poet/Amadeus-New/releases/"
	updateFeed      = releaseRoot + "latest/download/nsgo-update.yaml"
	updateAppID     = "io.cyberspirit.amadeus"
	updatePublicKey = "6hdIiVZrIXdN3zecpXqECG3wRLbRrL/JA+jk2Ub7QuI="
	dataSchema      = 2
)

var errUpdatePolicy = errors.New("更新无法安全核验，请前往 GitHub Release 手动核验签名与 SHA-256")
var updateFilename = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.+-]*$`)
var updateSHA256 = regexp.MustCompile(`^[a-f0-9]{64}$`)
var releaseVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[A-Za-z0-9.-]+)?$`)

type updateArtifact struct {
	URL, Kind, SHA256 string
	Size              int64
}
type updateRelease struct {
	Version, Build, Channel, Page string
	Published                     time.Time
	Targets                       map[string][]updateArtifact
	D21                           struct {
		AppID        string `yaml:"appId"`
		AndroidAppID string `yaml:"androidAppId"`
		Min          int    `yaml:"minReadableSchema"`
		Max          int    `yaml:"maxReadableSchema"`
		Revision     uint64
		Expires      time.Time
		Stopped      string
	}
}
type updateCandidate struct {
	Stream, Build, ArtifactHash, SignerID, Target, Kind, Version, URL string
	Size                                                              int64
	Revision                                                          uint64
	MinReadableSchema, MaxReadableSchema                              int
	Expires                                                           time.Time
}

func (c updateCandidate) id() string {
	b, _ := json.Marshal(c)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func updateTarget() string {
	osName, arch := runtime.GOOS, runtime.GOARCH
	if osName == "darwin" {
		osName = "macos"
	}
	if arch == "amd64" {
		arch = "x64"
	}
	return osName + "_" + arch
}
func artifactAllowed(target string, a updateArtifact) bool {
	suffix := map[string]map[string]string{
		"android_arm64": {"apk": ".apk"}, "macos_arm64": {"dmg": ".dmg"},
		"windows_x64": {"setup": ".exe", "exe": ".exe"},
		"linux_x64":   {"appimage": ".AppImage", "deb": ".deb", "pacman": ".pkg.tar.gz"},
	}[target][a.Kind]
	return suffix != "" && strings.HasSuffix(a.URL, suffix) && a.Size > 0 && updateSHA256.MatchString(a.SHA256)
}

// NSGo signs the exact bytes before the final top-level signatures key.
// Never decode policy fields from the unsigned tail. NSGo independently
// parses and verifies the same bytes before it chooses an installer.
func signedUpdates(raw []byte, key updatekey.PublicKey, target, channel, current string, now time.Time) ([]updateCandidate, error) {
	if len(raw) > 1<<20 || !bytes.HasSuffix(raw, []byte("\n")) {
		return nil, errUpdatePolicy
	}
	idx := bytes.Index(raw, []byte("\nsignatures:\n"))
	if idx < 0 {
		return nil, errUpdatePolicy
	}
	var tail struct {
		Signatures []struct{ Algorithm, Key, Signature string }
	}
	d := yaml.NewDecoder(bytes.NewReader(raw[idx+1:]))
	d.KnownFields(true)
	if d.Decode(&tail) != nil || d.Decode(new(any)) != io.EOF || len(tail.Signatures) != 1 {
		return nil, errUpdatePolicy
	}
	sig := tail.Signatures[0]
	proof, e := base64.StdEncoding.DecodeString(sig.Signature)
	if e != nil || sig.Key != key.ID() || sig.Algorithm != string(key.Algorithm()) || !key.Verify(raw[:idx+1], proof) {
		return nil, errUpdatePolicy
	}
	var m struct {
		Format        int
		Name          string
		updateRelease `yaml:",inline"`
		Releases      []updateRelease
	}
	if yaml.Unmarshal(raw[:idx+1], &m) != nil || m.Format != 1 || m.Name != "Amadeus" {
		return nil, errUpdatePolicy
	}
	if len(m.Releases) == 0 {
		m.Releases = []updateRelease{m.updateRelease}
	} else if m.Version != "" {
		return nil, errUpdatePolicy
	}
	installed, err := strconv.ParseUint(current, 10, 63)
	if err != nil || installed == 0 || (channel != "" && channel != "beta") {
		return nil, errUpdatePolicy
	}
	expectedID := updateAppID
	if target == "android_arm64" {
		expectedID = "com.amadeus.system"
	}
	var latest uint64
	var candidates []updateCandidate
	for _, r := range m.Releases {
		if r.Channel != channel {
			continue
		}
		n, err := strconv.ParseUint(r.Build, 10, 63)
		if err != nil || strconv.FormatUint(n, 10) != r.Build {
			return nil, errUpdatePolicy
		}
		if n <= installed || n < latest {
			continue
		}
		if n == latest {
			return nil, errUpdatePolicy
		}
		latest = n
		meta := r.D21
		if target == "android_arm64" && meta.AndroidAppID != "" {
			meta.AppID = meta.AndroidAppID
		}
		if !releaseVersion.MatchString(r.Version) || channel == "" && strings.Contains(r.Version, "-") ||
			r.Page != releaseRoot+"tag/v"+r.Version || r.Published.IsZero() || r.Published.After(now) ||
			meta.AppID != expectedID || meta.Min <= 0 || meta.Min > dataSchema || meta.Max < dataSchema ||
			(meta.Stopped != "" && meta.Stopped != "false" && meta.Stopped != "true") || !meta.Expires.After(now) || meta.Revision == 0 {
			return nil, errUpdatePolicy
		}
		if meta.Stopped == "true" {
			return nil, stoppedUpdate{updateCandidate{Stream: channel, Build: r.Build, Revision: meta.Revision}}
		}
		candidates = nil
		for _, a := range r.Targets[target] {
			root := releaseRoot + "download/v" + r.Version + "/"
			file := strings.TrimPrefix(a.URL, root)
			if !updateFilename.MatchString(file) || !artifactAllowed(target, a) {
				return nil, errUpdatePolicy
			}
			if file == a.URL {
				a.URL = releaseRoot + "latest/download/" + file
			}
			candidates = append(candidates, updateCandidate{Stream: channel, Build: r.Build, ArtifactHash: a.SHA256,
				SignerID: key.ID(), Target: target, Kind: a.Kind, Version: r.Version, URL: a.URL, Size: a.Size,
				Revision: meta.Revision, MinReadableSchema: meta.Min, MaxReadableSchema: meta.Max, Expires: meta.Expires})
		}
	}
	if latest > 0 && len(candidates) == 0 {
		return nil, errUpdatePolicy
	}
	return candidates, nil
}

// A signed stop leaves a persistent barrier even if the old, still signed
// feed is replayed after a restart. A repair must advance both numbers.
type stoppedUpdate struct{ candidate updateCandidate }

func (stoppedUpdate) Error() string { return errUpdatePolicy.Error() }

type updateWatermark struct {
	Stopped         bool
	Revision, Build uint64
	Digest          string
}
type updateJournal struct {
	Accepted                            map[string]updateWatermark
	Phase, Build, Previous, ID, Profile string
	Min, Max                            int
}
type updateGate struct {
	mu         sync.Mutex
	path       string
	journal    updateJournal
	channel    string
	candidates []updateCandidate
}

func (g *updateGate) save(j updateJournal) error {
	if g.path == "" || atomicWriteJSONFile(g.path, ".update-*", &j) != nil {
		return errUpdatePolicy
	}
	g.journal = j
	return nil
}

func (g *updateGate) applyFeed(list []updateCandidate, err error) error {
	g.candidates = nil
	stop, stopped := err.(stoppedUpdate)
	if stopped {
		list = []updateCandidate{stop.candidate}
	} else if err != nil {
		return err
	}
	if len(list) == 0 {
		return nil
	}
	c := list[0]
	n, _ := strconv.ParseUint(c.Build, 10, 63)
	b, _ := json.Marshal(list)
	next := updateWatermark{Revision: c.Revision, Build: n, Digest: fmt.Sprintf("%x", sha256.Sum256(b)), Stopped: stopped}
	old := g.journal.Accepted[c.Stream]
	if old.Revision > next.Revision || old.Build > n || old.Stopped && !stopped && old.Build == n || old.Revision == next.Revision && old.Digest != next.Digest {
		return errUpdatePolicy
	}
	if old != next {
		j := g.journal
		j.Accepted = map[string]updateWatermark{}
		for k, v := range g.journal.Accepted {
			j.Accepted[k] = v
		}
		j.Accepted[c.Stream] = next
		if err := g.save(j); err != nil {
			return err
		}
	}
	if stopped {
		return errUpdatePolicy
	}
	g.candidates = list
	return nil
}
func (g *updateGate) match(u updater.Update, channel string) (updateCandidate, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	var found updateCandidate
	for _, c := range g.candidates {
		if u.App == "Amadeus" && channel == c.Stream && u.Channel == channel && u.Build == c.Build && u.Version == c.Version &&
			u.Page == releaseRoot+"tag/v"+c.Version && c.Expires.After(time.Now()) && (u.Size == c.Size || u.Managed == updater.ManagedPage && u.Size == 0) {
			if found.Build != "" && u.Managed == updater.ManagedPage {
				continue
			}
			if found.Build != "" {
				return updateCandidate{}, errUpdatePolicy
			}
			found = c
		}
	}
	if found.Build == "" {
		return found, errUpdatePolicy
	}
	return found, nil
}

// Use the same transport for scheduled, menu and bridge checks. Only GitHub
// may redirect a release asset to its HTTPS delivery host.
func githubAsset(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil || u.Fragment != "" {
		return false
	}
	if u.Host == "github.com" {
		return strings.HasPrefix(u.String(), releaseRoot+"download/") || strings.HasPrefix(u.String(), releaseRoot+"latest/download/")
	}
	return u.Host == "release-assets.githubusercontent.com" || u.Host == "objects.githubusercontent.com"
}
func (g *updateGate) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != "GET" || req.URL.Host != "github.com" || !githubAsset(req.URL) {
		return nil, errUpdatePolicy
	}
	manifest := req.URL.String() == updateFeed
	g.mu.Lock()
	channel := g.channel
	if manifest {
		g.candidates = nil
	} else {
		// Only release files pinned by the active policy may reach the downloader.
		allowed := false
		for _, c := range g.candidates {
			if c.URL == req.URL.String() && c.Stream == channel && time.Now().Before(c.Expires) {
				allowed = true
				break
			}
		}
		if !allowed {
			g.mu.Unlock()
			return nil, errUpdatePolicy
		}
	}
	g.mu.Unlock()
	client := http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 || !githubAsset(r.URL) {
			return errUpdatePolicy
		}
		return nil
	}}
	resp, err := client.Do(req.Clone(req.Context()))
	if err != nil {
		return nil, errUpdatePolicy
	}
	if !manifest {
		return resp, nil
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || resp.StatusCode != 200 {
		return nil, errUpdatePolicy
	}
	key, err := updatekey.ParsePublic(updatePublicKey)
	if err != nil {
		return nil, errUpdatePolicy
	}
	list, err := signedUpdates(raw, key, updateTarget(), channel, appBuild, time.Now())
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.channel != channel || g.path == "" || g.applyFeed(list, err) != nil {
		return nil, errUpdatePolicy
	}
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	return resp, nil
}
func (g *updateGate) setChannel(channel string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.channel != channel {
		g.channel = channel
		g.candidates = nil
	}
}

func (g *updateGate) start(root string, checkData func(string) bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.path = ""
	g.journal = updateJournal{}
	g.candidates = nil
	if root == "" {
		return
	}
	path := filepath.Join(root, "update.v1.json")
	raw, err := os.ReadFile(path)
	var j updateJournal
	if !(os.IsNotExist(err) || err == nil && json.Unmarshal(raw, &j) == nil) {
		return
	}
	g.path = path
	g.journal = j
	if j.Phase == "handedOff" || j.Phase == "executing" || j.Phase == "downloaded" {
		j.Phase = "unknown"
		if j.Previous == appBuild && j.Build != appBuild {
			j.Phase = "cancelled"
		} else if j.Build == appBuild {
			if j.Min > 0 && j.Min <= dataSchema && dataSchema <= j.Max && checkData != nil && checkData(j.Profile) {
				j.Phase = "verified"
			}
		}
		j.Profile = ""
		if g.save(j) != nil {
			g.path = ""
		}
	}
}
func (h *ScopeHost) updateDataOK(profile string) bool {
	s := h.profiles.current.Load()
	if s == nil || s.alias != profile || s.ctx.Err() != nil {
		return false
	}
	_, err := s.progress.Read(s.ctx)
	return err == nil && s.store.Status(s.ctx, s.principal)["ok"] == true && s == h.profiles.current.Load()
}
func (g *updateGate) record(c updateCandidate, phase, profile string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	j := g.journal
	j.Previous = appBuild
	j.Phase, j.Build, j.ID, j.Profile, j.Min, j.Max = phase, c.Build, c.id(), profile, c.MinReadableSchema, c.MaxReadableSchema
	return g.save(j)
}
func (g *updateGate) cancelDownload(id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	j := g.journal
	if j.Phase == "downloaded" && j.ID == id {
		j.Phase, j.Profile = "cancelled", ""
		if g.save(j) != nil {
			g.path = ""
		}
	}
}

func (g *updateGate) status() updateJournal {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.journal
}

func verifyStaged(c updateCandidate, st core.UpdateCheck, path string) bool {
	if !c.Expires.After(time.Now()) || st.Version != c.Version || st.Download != c.URL || st.SHA256 != c.ArtifactHash || st.Size != c.Size {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != c.Size {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, c.Size+1))
	return err == nil && n == c.Size && fmt.Sprintf("%x", h.Sum(nil)) == c.ArtifactHash
}

var nativeUpdates updateGate

func setupUpdateTransport() {
	updatehttp.Use(&http.Client{Transport: &nativeUpdates})
	_ = updater.Configure(updater.Config{Channels: map[string][]string{"beta": {}}, Mirrors: []string{}})
}
