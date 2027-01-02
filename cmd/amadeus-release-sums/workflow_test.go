package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type step struct {
	Name, Uses, Run, If string
	With, Env           map[string]string
}

type job struct {
	Steps        []step
	Outputs, Env map[string]string
	Needs        any
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("../..", path))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func workflow(t *testing.T, name string) map[string]job {
	t.Helper()
	var file struct{ Jobs map[string]job }
	if err := yaml.Unmarshal([]byte(read(t, ".github/workflows/"+name+".yml")), &file); err != nil {
		t.Fatal(err)
	}
	return file.Jobs
}

func (j job) index(t *testing.T, name string) int {
	t.Helper()
	for i, s := range j.Steps {
		if s.Name == name {
			return i
		}
	}
	t.Fatalf("missing step %q", name)
	return -1
}

func contains(t *testing.T, text string, want ...string) {
	t.Helper()
	for _, s := range want {
		if !strings.Contains(text, s) {
			t.Errorf("missing %q", s)
		}
	}
}

func TestReleaseYAML(t *testing.T) {
	jobs := workflow(t, "release")
	p := jobs["publish"]
	download := p.index(t, "Download platform release packages")
	stage := p.index(t, "Verify required platform packages landed")
	merge := p.index(t, "Merge & sign nsgo-update.yaml and run preflight verification")
	final := p.index(t, "Verify final assets and write SHA256SUMS.txt")
	sign := p.index(t, "Sign and verify all official checksums including Linux and AAB")
	upload := p.index(t, "Create or update draft GitHub Release")
	if !(download < stage && stage < merge && merge < final && final < sign && sign < upload) {
		t.Fatal("artifact gate must precede signing and draft upload")
	}
	if p.Steps[download].With["merge-multiple"] != "false" || p.Env["AMADEUS_REQUIRE_RELEASE_SIGNING"] != "1" {
		t.Fatal("must preserve collisions and require signing")
	}
	const gate = "scripts/verify-release-artifacts.py"
	contains(t, p.Steps[stage].Run, gate, "--stage-from", "mode=official", "workflow_dispatch", "ALLOW_UNSIGNED", "--require-feed")
	contains(t, p.Steps[merge].Run, "go tool nsgo sign updates", "go tool nsgo publish preflight updates")
	contains(t, p.Steps[final].Run, gate, "--finalize", "FEED_FLAG")
	contains(t, p.Steps[sign].Run, "go run ./cmd/amadeus-release-sums -sign")
	if p.Steps[sign].If != "needs.version.outputs.allow_unsigned != 'true'" {
		t.Fatal("wrong signature condition")
	}
	for _, platform := range []string{"macos", "windows", "linux", "android"} {
		contains(t, p.Env[strings.ToUpper(platform)+"_SIGNED"], "needs.build-"+platform+".outputs.signed")
	}
	assets := p.Steps[upload].With
	if assets["draft"] != "true" || strings.TrimSpace(assets["files"]) != "cmd/amadeus-nsgo/dist/releases/*.*" ||
		assets["fail_on_unmatched_files"] != "true" {
		t.Fatal("expected draft-only upload of gated assets")
	}
	// publish uses the verifier's single required-package table for both passes.
	table, _, ok := strings.Cut(read(t, gate), "\nTARGETS =")
	if !ok {
		t.Fatal("missing package table")
	}
	contains(t, table, "macos-arm64.dmg", "windows-x64-setup.exe", "linux-x64.AppImage", "linux-x64.deb",
		"linux-x64.pkg.tar.gz", "android-arm64.apk", "android-arm64.aab")
	android := jobs["build-android"]
	contains(t, android.Steps[android.index(t, "Stage & verify Android APK and AAB")].Run,
		"amadeus-${VERSION}-android-arm64.aab", "jarsigner", "apksigner", "zipalign")
	contains(t, android.Steps[android.index(t, "Upload Android release artifacts")].With["path"], "dist-android/*")
	contains(t, read(t, "cmd/amadeus-nsgo/nsgo.yaml"), "\nversion: 2.0.0-alpha-6\n", "\nbuild_number: 205\n")
}

func TestCIYAML(t *testing.T) {
	for file, producer := range map[string]string{"ci": "web", "release": "build-web"} {
		jobs := workflow(t, file)
		web := jobs[producer]
		const artifact = "web-dist-${{ github.sha }}"
		if web.Steps[web.index(t, "Upload web/dist artifact")].With["name"] != artifact {
			t.Fatal("unbound web build")
		}
		for name, j := range jobs {
			if name != "go" && name != "nsgo-linux-smoke" && (!strings.HasPrefix(name, "build-") || name == producer) {
				continue
			}
			clear := j.index(t, "Remove checked-in web/dist")
			download := j.index(t, "Download built web/dist")
			verify := j.index(t, "Verify same-SHA web/dist contents")
			if clear >= download || download >= verify || j.Steps[download].With["name"] != artifact ||
				j.Steps[download].With["path"] != "web/dist" {
				t.Fatalf("%s: stale dist risk", name)
			}
			contains(t, j.Steps[verify].Env["WEB_DIGEST"], "needs."+producer+".outputs.digest")
			if name == "go" || name == "build-android" {
				var runs string
				for _, s := range j.Steps[verify+1:] {
					runs += s.Run
				}
				contains(t, runs, "scripts/build-android-embed.sh")
			}
		}
		if file == "ci" {
			g := jobs["go"]
			if g.Needs != "web" || g.index(t, "Verify NSGo fork in go.mod and go.sum") >= g.index(t, "Go build") {
				t.Fatal("unchecked Go build inputs")
			}
			contains(t, g.Steps[g.index(t, "Verify NSGo fork in go.mod and go.sum")].Run, "build_inputs.py fork")
			contains(t, g.Steps[g.index(t, "Verify desktop and mobile Go embed selections")].Run, "build_inputs.py embed")
		}
	}
	contains(t, read(t, "scripts/build_inputs.py"), "go.sum", "github.com/ai-poet/nsgo", "v0.7.0-enhanced.2", "classes.jar", "classes.dex", "source.sha256")
	contains(t, read(t, "scripts/build-android-embed.sh"), "-embed -target android_arm64", "android-host/app/libs/Amadeus.aar", "build_inputs.py aar")
	contains(t, read(t, "android-host/app/build.gradle.kts"), `implementation(files("libs/Amadeus.aar"))`)
}

func TestReleaseMetadataWorkflow(t *testing.T) {
	jobs := workflow(t, "release")
	p := jobs["publish"]
	stage := p.index(t, "Verify required platform packages landed")
	merge := p.index(t, "Merge & sign nsgo-update.yaml and run preflight verification")
	final := p.index(t, "Verify final assets and write SHA256SUMS.txt")
	upload := p.index(t, "Create or update draft GitHub Release")
	if !(stage < merge && merge < final && final < upload) ||
		p.Env["AMADEUS_REQUIRE_RELEASE_SIGNING"] != "1" ||
		p.Env["ALLOW_UNSIGNED"] != "${{ needs.version.outputs.allow_unsigned }}" {
		t.Fatal("metadata must stay inside the official release gates")
	}
	s := p.Steps[merge]
	if s.Env["BUILD_NUMBER"] != "${{ needs.version.outputs.build_number }}" ||
		s.Env["NSGO_UPDATES_KEY"] != "${{ secrets.NSGO_UPDATES_KEY }}" {
		t.Fatal("missing build or signing key binding")
	}
	run := s.Run
	for _, part := range []string{
		"set -euo pipefail", `rel="cmd/amadeus-nsgo/dist/releases"`,
		`if [ "$UPDATE_CHANNEL" != "direct" ] || [ -z "$NSGO_UPDATES_KEY" ]; then`,
		`if [ "$UPDATE_CHANNEL" = "direct" ] && [ "$ALLOW_UNSIGNED" != "true" ]; then`,
		"exit 1", "exit 0", "cd cmd/amadeus-nsgo",
		`if [ "$ALLOW_UNSIGNED" = "true" ]; then`, `-manifest "dist/releases/nsgo-update-${target}.yaml"`,
		`echo "FEED_FLAG=" >> "$GITHUB_ENV"`, "exit 0",
		`go tool nsgo sign updates "${sign_args[@]}"`,
		`go tool nsgo publish preflight updates "${preflight_args[@]}"`,
		"go tool nsgo sign feed -keep 5 -o dist/releases/nsgo-update.yaml",
		"fi\nfi\n", "expires=$(date -u -d '+180 days' +%Y-%m-%dT%H:%M:%SZ)",
		`meta_args=(-file "$rel/nsgo-update.yaml" -revision "$BUILD_NUMBER" -expires "$expires" -stopped false)`,
		`(cd "$GITHUB_WORKSPACE" && go run ./cmd/amadeus-release-meta "${meta_args[@]}")`,
		`go tool nsgo publish preflight updates "${preflight_args[@]}" -manifest dist/releases/nsgo-update.yaml`,
		`(cd "$GITHUB_WORKSPACE" && go run ./cmd/amadeus-release-meta -verify "${meta_args[@]}")`,
		"sha256sum nsgo-update.yaml > nsgo-update.yaml.sha256",
	} {
		_, rest, ok := strings.Cut(run, part)
		if !ok {
			t.Fatalf("missing or out of order: %q", part)
		}
		run = rest
	}
	if strings.Count(s.Run, "go tool nsgo sign ") != 2 || strings.Count(s.Run, "go run ./cmd/amadeus-release-meta ") != 2 {
		t.Fatal("unexpected manifest writer or metadata invocation")
	}
	contains(t, p.Steps[stage].Run, `"$UPDATE_CHANNEL" == direct && "$HAS_UPDATES_KEY" == true`, "feed=(--require-feed)", "--stage-from")
	contains(t, p.Steps[final].Run, "scripts/verify-release-artifacts.py --finalize", "FEED_FLAG")
	var versionGate string
	for _, step := range jobs["version"].Steps {
		versionGate += step.Run
	}
	contains(t, versionGate, `[ -n "$v_pre" ] && [ -z "$release_channel" ] && [ "$update_channel" = "direct" ]`,
		"cannot be published to the default stable stream")
}
