"""Tiny offline D17 projects. No SDK, external modules or network needed."""
from contextlib import chdir, redirect_stdout
import io
import json
import os
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch
from zipfile import ZipFile

import generate_oss_notices as oss
import oss_inventory as inventory
from build_inputs import FORK, SUMS, VERSION, digest

MIT = "Copyright 2026 Fixture\nPermission is hereby granted, free of charge, to use this Software."
APACHE = "Apache License Version 2.0"
FORK_PATH = Path("cache") / f"{FORK}@{VERSION}"
CHILD = Path("cache/example.org/child@v1.0.0")
RUNTIME = FORK_PATH / "internal/platform/android/runtime"
MAVEN = "androidx.test:demo:1.0"
TRANSITIVE = "org.jetbrains.kotlin:kotlin-stdlib:2.0.21"
LICENSE = "The Apache Software License, Version 2.0"
APP_VERSION = "2.0.0-alpha-6"
WEB = Path("web/node_modules/alias/package.json")
CACHE = Path("gradle/caches/modules-2/files-2.1")


def put(name, data):
    path = Path(name)
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(data if isinstance(data, str) else json.dumps(data, sort_keys=True))


def project():
    put("go.mod", "module example.org/demo\ngo 1.27.5\n")
    put("go.sum", "".join(f"{FORK} {VERSION}{s} {h}\n" for s, h in SUMS.items()) +
        "example.org/child v1.0.0 h1:" + "x" * 43 + "=\n")
    put("core/LICENSE", MIT)
    put("cache/LICENSE", MIT)
    put(FORK_PATH / "LICENSE", APACHE)
    put(FORK_PATH / "NOTICE", "Upstream NSGo notice")
    put(CHILD / "COPYING", MIT)
    put(RUNTIME / "source.sha256", inventory.sha(b""))
    put(RUNTIME / "classes.dex", "dex")
    with ZipFile(RUNTIME / "classes.jar", "w") as jar:
        jar.writestr("META-INF/nsgo-runtime.sha256", inventory.sha(b""))
    put(oss.CONFIG, f"version: {APP_VERSION}\n")
    put("scripts/build-android-embed.sh", 'go tool nsgo build -embed -target android_arm64\n'
        'dest=android-host/app/libs/Amadeus.aar\npython3 scripts/build_inputs.py aar "$dest"')
    put("web/package.json", {"dependencies": {"alias": "npm:frontend@^1"}, "devDependencies": {"tool": "^2"}})
    put("web/pnpm-lock.yaml", {
        "lockfileVersion": "6.0", "dependencies": {"alias": {"specifier": "npm:frontend@^1", "version": "/frontend@1"}},
        "packages": {"/frontend@1": {"resolution": {"integrity": "sha512-test"}, "dependencies": {"nested": "2"}},
                     "/nested@2": {"resolution": {"integrity": "sha512-abc"}},
                     "/tool@2": {"dev": True}}})
    put(WEB, {"name": "frontend", "version": "1", "license": "MIT",
              "author": "personal-email@example.org", "repository": "file:///Users/private"})
    put("web/node_modules/nested/package.json", {"name": "nested", "version": "2"})
    put("web/node_modules/nested/LICENSE", MIT)
    for path in inventory.GRADLE_INPUTS:
        put(path, "")
    put(inventory.GRADLE_INPUTS[1], 'implementation(files("libs/Amadeus.aar"))\n'
        f'implementation("{MAVEN}")\ntestImplementation("test:excluded:1")')
    graph = {"edges": {"app": [MAVEN], MAVEN: [TRANSITIVE], TRANSITIVE: []}, "hashes": {}}
    for coord in (MAVEN, TRANSITIVE):
        path = CACHE / coord.replace(":", "/") / "hash"
        put(path / "test.pom", f"<project><licenses><license><name>{LICENSE}</name></license></licenses></project>")
        with ZipFile(path / "test.jar", "w") as jar:
            jar.writestr("demo.class", b"class")
        graph["hashes"][coord] = digest(path / "test.jar")
    put("report.json", graph)
    put(inventory.GRADLE, inventory.capture_gradle(Path("report.json"), CACHE))


def fake_go(*args, **env):
    if args[0] == "env":
        return "go1.27.5" if args[1] == "GOVERSION" else "cache"
    assert args[0] == "list" and "-mod=readonly" in args and env["GOOS"]
    nsgo = inventory.UPSTREAM
    return (f"main|example.org/demo||||{nsgo}\n"
            f"{nsgo}|{nsgo}|v0.7.0|{FORK}|{VERSION}|example.org/child\n"
            "example.org/child|example.org/child|v1.0.0|||")


def generate(*args):
    with patch("oss_inventory.go", fake_go), patch.object(sys, "argv", ["oss", *args]), \
            patch.dict(os.environ, GRADLE_USER_HOME="gradle"), redirect_stdout(io.StringIO()):
        oss.main()


def make_aar(native):
    inventory.AAR.parent.mkdir(exist_ok=True)
    with ZipFile(inventory.AAR, "w") as aar:
        aar.write(RUNTIME / "classes.jar", "classes.jar")
        aar.writestr("AndroidManifest.xml", b"manifest")
        if native:
            aar.writestr("jni/arm64-v8a/libnsgo.so", native)


def fixture_release(work, native):
    with chdir(work):
        project()
        generate("--write")
        make_aar(native)
        # The production dex hash is hard-coded in A1. Substitute only that
        # file's digest, keeping the actual jar, stamp, ELF and ZIP checks.
        with patch("build_inputs.digest", return_value="a90af10b96d2addd13b00c517fd5487b17f1ac397c424a6840927277cd233775"):
            generate("--check", "--gradle-report", "report.json", "--build-output", oss.BUILD)
        generate("--write", "--release-input", oss.BUILD, "--output", "releases")


class InventoryTest(unittest.TestCase):
    def setUp(self):
        self.enterContext(chdir(self.enterContext(tempfile.TemporaryDirectory())))
        project()

    def test_production_graph_and_determinism(self):
        generate("--write")
        expected = inventory.fingerprints([oss.SBOM, oss.NOTICE])
        generate("--export-web", "web.json")
        generate("--write", "--web-input", "web.json")
        generate("--check", "--gradle-report", "report.json")
        self.assertEqual(expected, inventory.fingerprints([oss.SBOM, oss.NOTICE]))
        text = Path(oss.SBOM).read_text()
        bom = json.loads(text)
        refs = {d["ref"]: d["dependsOn"] for d in bom["dependencies"]}
        fork = f"go:{FORK}@{VERSION}"
        self.assertIn(fork, refs["app"])
        self.assertIn("go:example.org/child@v1.0.0", refs[fork])
        self.assertIn("npm:nested@2", refs["npm:frontend@1"])
        self.assertIn("maven:org.jetbrains.kotlin:kotlin-stdlib@2.0.21", refs["maven:androidx.test:demo@1.0"])
        self.assertIn(f"native:libnsgo.so@{VERSION}", refs[f"aar:Amadeus.aar@{APP_VERSION}"])
        self.assertIn(SUMS[""], text)
        self.assertIn(oss.PENDING, text)
        for value in ("tool@", "excluded", str(Path.cwd()), "/Users/", "personal-email", "timestamp"):
            self.assertNotIn(value, text + Path(oss.NOTICE).read_text())

    def test_source_missing_or_changed(self):
        for path in map(Path, (oss.NOTICE, oss.SBOM)):
            generate()
            path.unlink()
            with self.assertRaisesRegex(SystemExit, path.name):
                generate("--check")
            generate()
            path.write_bytes(path.read_bytes() + b" ")
            with self.assertRaisesRegex(SystemExit, path.name):
                generate("--check")
        generate()
        bom = json.loads(Path(oss.SBOM).read_bytes())
        bom["components"].pop()
        put(oss.SBOM, bom)
        with self.assertRaisesRegex(SystemExit, "components"):
            generate("--check")

    def test_no_license_or_review(self):
        for lic in ("UNLICENSED", None, "GPL-3.0-only", "AGPL-3.0", "SSPL-1.0", "MIT OR GPL-2.0"):
            put(WEB, {"name": "frontend", "version": "1", "license": lic})
            with self.subTest(lic=lic), self.assertRaisesRegex(SystemExit, "frontend.*review"):
                generate("--check")
        for value in ("unknown terms", "GNU General Public License", "SSPL"):
            put(CHILD / "COPYING", value)
            with self.assertRaisesRegex(SystemExit, "example.org/child"):
                generate()
        (CHILD / "COPYING").unlink()
        with self.assertRaisesRegex(SystemExit, "example.org/child"):
            generate()

    def test_fork_pins_and_upstream_notice(self):
        (FORK_PATH / "NOTICE").unlink()
        with self.assertRaisesRegex(SystemExit, "missing NOTICE"):
            generate()
        put("go.sum", "")
        with self.assertRaisesRegex(SystemExit, "go.sum must pin"):
            generate()

    def test_release_preserves_upstream_notice_bytes(self):
        raw = b"Copyright 2026 Example\r\nTerms\n"
        Path("web/node_modules/nested/NOTICE").write_bytes(raw)
        fixture_release(Path.cwd(), b"\x7fELF\x02\x01" + bytes(12) + b"\xb7\0")
        self.assertIn(raw, (Path("releases") / oss.NOTICE).read_bytes())
        self.assertIn(inventory.sha(raw), Path(oss.NOTICE).read_text())

    def test_notice_private_data_or_review(self):
        for text in ("Copyright /home/test/private", "-----BEGIN PRIVATE KEY-----", "SPDX-License-Identifier: GPL-3.0"):
            put("web/node_modules/nested/NOTICE", text)
            with self.subTest(text=text), self.assertRaisesRegex(SystemExit, "nested.*review"):
                generate()

    def test_vendored_binaries(self):
        put(inventory.VENDOR, "swapped libopus")
        with self.assertRaisesRegex(SystemExit, "libopus.js version"):
            generate()
        inventory.VENDOR.unlink()
        inventory.VENDOR.parent.rmdir()
        modules = Path("web/node_modules")
        for file in ("vision_wasm_internal.js", "vision_wasm_internal.wasm"):
            put(inventory.VISION / file, "payload")
            put(modules / "@mediapipe/tasks-vision/wasm" / file, "payload")
        inv = inventory.Inventory()
        ref = inv.add("npm", "@mediapipe/tasks-vision", "1", "https://example.org", "Apache-2.0")
        inventory.web_binaries(inv, modules)
        self.assertIn("vision_wasm_internal.js", inv.items[ref]["metadata"])
        put(inventory.VISION / "vision_wasm_internal.wasm", "changed")
        with self.assertRaisesRegex(SystemExit, "differs"):
            inventory.web_binaries(inv, modules)

    def test_missing_web_version(self):
        put(WEB, {"name": "frontend", "version": "3", "license": "MIT"})
        with self.assertRaisesRegex(SystemExit, "frontend@1: missing"):
            generate()

    def test_stale_web_input(self):
        generate("--export-web", "web.json")
        put("web/package.json", {})
        with self.assertRaisesRegex(SystemExit, "Stale Web"):
            generate("--web-input", "web.json")

    def test_gradle_drift_and_unknown_license(self):
        put(inventory.GRADLE_INPUTS[0], "changed")
        with self.assertRaisesRegex(SystemExit, "Gradle declarations"):
            generate()
        put(inventory.GRADLE_INPUTS[0], "")
        pom = next(CACHE.rglob("*.pom"))
        put(pom, "<project/>")
        with self.assertRaisesRegex(SystemExit, "POM licenses"):
            generate("--gradle-report", "report.json")
        with self.assertRaisesRegex(SystemExit, "POM licenses"):
            generate("--lock-gradle", "report.json")

    def test_gradle_runtime_report_and_native_drift(self):
        generate("--lock-gradle", "report.json")
        generate("--write")
        graph = json.loads(Path("report.json").read_bytes())
        graph["edges"][MAVEN] = []
        put("report.json", graph)
        with self.assertRaisesRegex(SystemExit, "Gradle runtime differs"):
            generate("--check", "--gradle-report", "report.json")
        jar = next((CACHE / MAVEN.replace(":", "/")).rglob("*.jar"))
        with ZipFile(jar, "a") as archive:
            archive.writestr("jni/arm64-v8a/extra.so", "native")
        graph["hashes"][MAVEN] = digest(jar)
        put("report.json", graph)
        with self.assertRaisesRegex(SystemExit, "extra.so"):
            generate("--lock-gradle", "report.json")

    def test_missing_aar_never_creates_evidence(self):
        generate()
        with self.assertRaisesRegex(SystemExit, "current AAR"):
            generate("--check", "--gradle-report", "report.json", "--build-output", oss.BUILD)
        self.assertFalse(Path(oss.BUILD).exists())
        put("scripts/build-android-embed.sh", "")
        with self.assertRaisesRegex(SystemExit, "build-android-embed"):
            generate()

    def test_incomplete_aar(self):
        make_aar(None)
        with patch("build_inputs.digest", return_value="a90af10b96d2addd13b00c517fd5487b17f1ac397c424a6840927277cd233775"):
            with self.assertRaisesRegex(SystemExit, "libnsgo.so"):
                generate("--check")


class WorkflowTest(unittest.TestCase):
    def test_oss_wiring(self):
        import yaml
        repo = Path(__file__).resolve().parents[1]
        for name, web, consumer in (("ci", "web", "go"), ("release", "build-web", "build-android")):
            path = repo / ".github/workflows" / (name + ".yml")
            jobs = yaml.safe_load(path.read_bytes())["jobs"]
            producer = jobs[web]["steps"]
            steps = jobs[consumer]["steps"]
            for group in (producer, steps):
                self.assertIn("web-oss-${{ github.sha }}", [s.get("with", {}).get("name") for s in group])
            self.assertTrue(any("--export-web web-oss.json" in s.get("run", "") for s in producer))
            runs = "\n".join(s.get("run", "") for s in steps)
            self.assertLess(runs.index("build-android-embed.sh"), runs.index("--check --web-input"))
        self.assertLess(runs.index(":app:ossRuntime"), runs.index("--gradle-report"))
        self.assertLess(runs.index("--build-output dist-android/oss-build.json"), runs.index("--record"))
        publish = "\n".join(s.get("run", "") for s in jobs["publish"]["steps"])
        self.assertLess(publish.index("generate_oss_notices.py --write"), publish.index("--stage-from"))
        self.assertLess(publish.index("--stage-from"), publish.index("--finalize --oss-build"))


if __name__ == "__main__":
    unittest.main(verbosity=2)
