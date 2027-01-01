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
	contains(t, read(t, "scripts/build_inputs.py"), "go.sum", "github.com/ai-poet/nsgo", "v0.7.0-amadeus.2", "classes.jar", "classes.dex", "source.sha256")
	contains(t, read(t, "scripts/build-android-embed.sh"), "-embed -target android_arm64", "android-host/app/libs/Amadeus.aar", "build_inputs.py aar")
	contains(t, read(t, "android-host/app/build.gradle.kts"), `implementation(files("libs/Amadeus.aar"))`)
}
