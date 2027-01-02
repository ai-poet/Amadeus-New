"""Small, offline release fixtures. Only the Android signer programs are stubbed."""
import hashlib
import io
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import tempfile
from textwrap import indent
import unittest
from zipfile import ZipFile

if __package__:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from build_inputs import verify_aar, verify_fork
from generate_oss_notices import BUILD, NOTICE, SBOM
from test_oss_notices import fixture_release

GATE = Path(__file__).resolve().with_name("verify-release-artifacts.py")
VERSION = "2.0.0-alpha-6"
PREFIX = "amadeus-" + VERSION + "-"
DMG, EXE, IMAGE, DEB, PKG, APK, AAB = [
    PREFIX + suffix for suffix in (
        "macos-arm64.dmg", "windows-x64-setup.exe", "linux-x64.AppImage",
        "linux-x64.deb", "linux-x64.pkg.tar.gz", "android-arm64.apk", "android-arm64.aab",
    )
]
SMOKE = "63276b97b883383d788fa22e64099e00b459a4d65f621ff50beb4bcdcef1a7cb"

HEADER = "format: 1\nname: Amadeus\n"
RELEASE = '''version: "2.1.0"
build: "210"
published: "2026-12-31T00:00:00Z"
notes: |-
  d21:
    revision: 77
'''
D21 = '''d21:
  appId: io.cyberspirit.amadeus
  androidAppId: com.amadeus.system
  minReadableSchema: 1
  maxReadableSchema: 2
  revision: 210
  expires: "2099-02-01T00:00:00Z"
  stopped: "false"
'''
# Only structural checks run here. Go tests exercise real signatures.
TAIL = '''signatures:
  - algorithm: ed25519
    key: "0123456789abcdef"
    signature: "fixture"
'''
FEED = HEADER + RELEASE + D21 + TAIL


def elf(cpu):
    return b"\x7fELF\x02\x01\x01\0AI\x02" + bytes(7) + cpu.to_bytes(2, "little") + bytes(44)


def sidecar(path):
    sha = hashlib.sha256(path.read_bytes()).hexdigest()
    path.with_name(path.name + ".sha256").write_text(f"{sha}  {path.name}\n")


def android(path, abi="arm64-v8a", cpu=183):
    bundle = path.suffix == ".aab"
    with ZipFile(path, "w") as archive:
        archive.writestr("base/manifest/AndroidManifest.xml" if bundle else "AndroidManifest.xml", b"xml")
        archive.writestr("base/dex/classes.dex" if bundle else "classes.dex", b"dex")
        archive.writestr(("base/" if bundle else "") + f"lib/{abi}/libnsgo.so", elf(cpu))
    sidecar(path)


def fixtures(root):
    root.mkdir()
    (root / DMG).write_bytes(b"koly" + bytes(508))
    (root / EXE).write_bytes(b"MZ" + bytes(58) + b"@\0\0\0PE\0\0\x64\x86")
    (root / IMAGE).write_bytes(elf(62))
    with tarfile.open(root / PKG, "w:gz") as tar:
        for name, data in ((".PKGINFO", b"arch = x86_64\n"), ("opt/amadeus/Amadeus", elf(62))):
            member = tarfile.TarInfo(name)
            member.size = len(data)
            tar.addfile(member, io.BytesIO(data))
    deb = root.parent / "debian"
    (deb / "DEBIAN").mkdir(parents=True)
    (deb / "DEBIAN/control").write_text(
        "Package: amadeus\nVersion: 1\nArchitecture: amd64\nMaintainer: CI <ci@example.org>\nDescription: fixture\n")
    (deb / "opt/amadeus").mkdir(parents=True)
    (deb / "opt/amadeus/Amadeus").write_bytes(elf(62))
    subprocess.run(["dpkg-deb", "--build", deb, root / DEB], check=True, stdout=subprocess.DEVNULL)
    for name in (DMG, EXE, IMAGE, PKG, DEB):
        sidecar(root / name)
    android(root / APK)
    android(root / AAB)
    fixture_release(root.parent, elf(183))


class ReleaseGate(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.work = Path(temp.name)
        self.root = self.work / "releases"
        fixtures(self.root)
        self.env = dict(os.environ, PATH=f"{self.work}:{os.environ['PATH']}",
                        AMADEUS_REQUIRE_RELEASE_SIGNING="1", MACOS_SIGNED="true", WINDOWS_SIGNED="true",
                        ANDROID_SIGNED="true", LINUX_SIGNED="true", ANDROID_CERT_SHA256="a" * 64)
        self.signers()

    def signers(self, sha="a" * 64, cn="Official", bundle_sha=None, jar="jar verified."):
        for tool, text in {
            "apksigner": f"Signer #1 certificate DN: CN={cn}\nSigner #1 certificate SHA-256 digest: {sha}",
            "jarsigner": jar,
            "keytool": f"Signer #1:\nOwner: CN={cn}\n SHA256: {bundle_sha or sha}",
        }.items():
            path = self.work / tool
            path.write_text("#!/bin/sh\necho '" + text + "'\n")
            path.chmod(0o755)

    def gate(self, *args, mode="official", error=None):
        result = subprocess.run([sys.executable, "-B", GATE, "--dir", self.root,
                                 "--version", VERSION, "--mode", mode, *args],
                                cwd=self.work, env=self.env, text=True, capture_output=True)
        if error is None:
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        else:
            self.assertNotEqual(result.returncode, 0, result.stdout)
            self.assertIn(error, result.stderr)

    def test_complete_and_tampered_manifest(self):
        self.gate("--finalize")
        manifest = self.root / "SHA256SUMS.txt"
        lines = manifest.read_text().splitlines()
        self.assertEqual({line[66:] for line in lines}, {p.name for p in self.root.iterdir()} - {manifest.name})
        self.gate(mode="smoke")
        self.gate(error="Missing signed release checksums")
        original = manifest.read_bytes()
        manifest.write_bytes(bytes([original[0] ^ 1]) + original[1:])
        self.gate("--finalize", error="Invalid or incomplete")
        manifest.write_text("\n".join(lines[:-1]))
        self.gate(error="Invalid or incomplete")
        manifest.write_text("\n".join(lines + lines[:1]))
        self.gate(error="Invalid or incomplete")

    def test_tamper_payload(self):
        self.gate("--finalize")
        path = self.root / DMG
        path.write_bytes(path.read_bytes()[:-1] + b"x")
        self.gate(error="Bad checksum")
        sidecar(path)
        self.gate(error="Invalid or incomplete")

    def test_wrong_architecture(self):
        android(self.root / APK, abi="x86_64")
        self.gate(error="Expected only lib/arm64-v8a")
        android(self.root / APK)
        android(self.root / AAB, cpu=62)
        self.gate(error="wrong architecture")

    def test_wrong_desktop_format(self):
        for name, message in [(DMG, "UDIF"), (EXE, "DOS header"), (IMAGE, "invalid ELF"),
                              (DEB, "dpkg-deb"), (PKG, "gzip")]:
            with self.subTest(name=name):
                path = self.root / name
                data = path.read_bytes()
                path.write_bytes(bytes(512))
                self.gate(error=message)
                path.write_bytes(data)

    def test_unsigned_builds(self):
        for key in ["AMADEUS_REQUIRE_RELEASE_SIGNING", "MACOS_SIGNED", "WINDOWS_SIGNED", "ANDROID_SIGNED"]:
            with self.subTest(key=key):
                value = self.env.pop(key)
                self.gate(mode="draft", error="signing" if key.startswith("AMADEUS") else "Unsigned")
                self.env[key] = value
        self.env["LINUX_SIGNED"] = "false"
        self.gate("--channel", "direct", "--require-feed", error="Unsigned Linux")

    def test_smoke_isolation(self):
        self.signers(cn="Amadeus CI Smoke")
        self.gate(error="Smoke/debug")
        self.signers(sha=SMOKE)
        self.gate(error="Smoke/debug")
        self.env.update(ANDROID_SIGNED="false", MACOS_SIGNED="false", WINDOWS_SIGNED="false")
        self.gate(mode="smoke")
        self.signers(jar="jar is unsigned.")
        self.gate(mode="smoke", error="Unsigned")

    def test_wrong_or_missing_certificate(self):
        self.signers(bundle_sha="b" * 64)
        self.gate(error="signers differ")
        self.signers(sha="c" * 64)
        self.gate(error="Unexpected Android")
        self.signers(jar="jar is unsigned.")
        self.gate(error="Unsigned")
        self.signers(jar="jar verified.\ncontains unsigned entries")
        self.gate(error="partially signed")
        self.signers(sha="")
        self.gate(error="Missing or ambiguous")

    def test_feed_and_internal_files(self):
        args = ("--channel", "direct", "--require-feed")
        self.gate(*args, error="nsgo-update.yaml")
        feed = self.root / "nsgo-update.yaml"
        feed.write_text(FEED)
        sidecar(feed)
        self.gate(*args, "--finalize")
        (self.root / "nsgo-update-linux_x64.yaml").write_text("internal")
        self.gate(*args, error="Unexpected release files")

    def test_invalid_feed_metadata(self):
        feed = self.root / "nsgo-update.yaml"
        for before, after in [
            (D21, ""), ("  stopped: \"false\"\n", ""), ("  androidAppId: com.amadeus.system\n", ""),
            ("io.cyberspirit.amadeus", "wrong.id"), ("com.amadeus.system", ""),
            ("minReadableSchema: 1", "minReadableSchema: 0"), ("minReadableSchema: 1", "minReadableSchema: 3"),
            ("maxReadableSchema: 2", "maxReadableSchema: 1"), ("maxReadableSchema: 2", 'maxReadableSchema: "2"'),
            ("revision: 210", "revision: 0"), ("revision: 210", "revision: true"),
            ("revision: 210", "revision: 210\n  revision: 211"), ("revision: 210", "revision: 210\n  extra: 0"),
            ("2099-02-01", "2000-02-01"), ("2099-02-01", "2099-02-30"), ("00:00:00Z", "00:00:00"),
            ('"false"', '"unknown"'), ('"false"', "false"), (TAIL, TAIL + D21), (TAIL, TAIL + "---\n{}\n"),
            (D21, 'd21: [\n'), (D21, "d21: &copy\n" + D21[5:]),
            (D21 + TAIL, TAIL + indent(D21, "    ")), (TAIL, ""), (TAIL, "signatures: []\n"),
        ]:
            with self.subTest(before=before, after=after):
                feed.write_text(FEED.replace(before, after))
                sidecar(feed)
                self.gate("--channel", "direct", "--require-feed", "--finalize", error="d21")
                self.assertFalse((self.root / "SHA256SUMS.txt").exists())

    def test_feed_checks_every_release(self):
        feed = self.root / "nsgo-update.yaml"
        args = ("--channel", "direct", "--require-feed", "--finalize")
        previous = RELEASE.replace("210", "209").replace("2.1.0", "2.0.9")
        for policy in ("", D21.replace("210", "211"), D21):
            body = HEADER + "releases:\n"
            for release in (RELEASE + D21, previous + policy):
                body += "  - " + indent(release, "    ")[4:]
            feed.write_text(body + TAIL)
            sidecar(feed)
            self.gate(*args, error=None if policy == D21 else "d21")

    def stage(self):
        (self.work / "release-meta").mkdir()
        docs = self.work / "release-meta/oss"
        docs.mkdir()
        for name in (SBOM, NOTICE):
            (self.root / name).rename(docs / name)
        for group in ["macos-arm64", "windows-x64", "linux-x64", "android-arm64", "ios"]:
            dest = self.work / "input" / ("release-" + group)
            dest.mkdir(parents=True)
            if group == "android-arm64":
                (self.work / BUILD).rename(dest / BUILD)
            if group == "ios":
                (dest / "ios-status.txt").write_text("skipped")
            for path in self.root.glob(PREFIX + group + "*"):
                path.rename(dest / path.name)
            record = subprocess.check_output([sys.executable, "-B", GATE, "--record", "--dir", dest], text=True)
            self.env[group.split("-")[0].upper() + "_DIGEST"] = record.strip().removeprefix("digest=")
        self.root.rmdir()

    def test_invalid_inventory(self):
        path = self.root / SBOM
        original = path.read_bytes()
        for reason in ("missing", "unknown", "copyleft", "source"):
            bom = json.loads(original)
            if reason == "missing":
                bom["components"].pop()
            elif reason == "source":
                bom["components"][0]["externalReferences"][0]["url"] = "https://example.org/"
            else:
                bom["components"][0]["licenses"][0]["license"]["id"] = (
                    "UNKNOWN" if reason == "unknown" else "GPL-3.0-only")
            path.write_text(json.dumps(bom))
            with self.subTest(reason=reason):
                self.gate("--finalize", error="review" if reason in ("unknown", "copyleft") else "components")

    def test_missing_or_modified_notice_text(self):
        path = self.root / NOTICE
        self.assertIn("Upstream NSGo notice", path.read_text())
        path.write_text(path.read_text().replace("Upstream NSGo notice", ""))
        self.gate(mode="smoke", error="upstream notices")

    def test_empty_oss_assets(self):
        for name in (SBOM, NOTICE):
            path = self.root / name
            data = path.read_bytes()
            path.write_bytes(b"")
            self.gate(error="Empty")
            path.write_bytes(data)

    def test_incomplete_sbom_rejected_even_before_signing(self):
        (self.root / SBOM).write_text("{}")
        self.gate("--finalize", error="metadata")

    def test_aar_native_mismatch(self):
        path = self.root / APK
        with ZipFile(path) as z:
            entries = {n: z.read(n) for n in z.namelist()}
        entries["lib/arm64-v8a/libnsgo.so"] += b"x"
        with ZipFile(path, "w") as z:
            for name, data in entries.items():
                z.writestr(name, data)
        sidecar(path)
        self.gate("--finalize", error="differs from verified AAR")

    def test_tamper_build_evidence(self):
        self.stage()
        (self.work / "input/release-android-arm64" / BUILD).write_text("{}")
        self.gate("--stage-from", "input", error="size or SHA-256")

    def test_tamper_aar_metadata_before_finalization(self):
        self.stage()
        self.gate("--stage-from", "input")
        path = self.root / SBOM
        bom = json.loads(path.read_bytes())
        for prop in bom["metadata"]["properties"]:
            if prop["name"] == "amadeus:classes.jar":
                prop["value"] = "a" * 64
        path.write_text(json.dumps(bom, indent=2, sort_keys=True) + "\n")
        self.gate("--finalize", "--oss-build", "release-meta/" + BUILD, error="stale or modified")

    def test_stage_and_finalize(self):
        self.stage()
        self.gate("--stage-from", "input")
        self.gate("--finalize")

    def test_duplicate_before_merge(self):
        self.stage()
        (self.work / "input/release-ios" / AAB).write_text("collision")
        self.gate("--stage-from", "input", error="Duplicate artifact")

    def test_direct_stage_then_finalize(self):
        self.stage()
        args = ("--channel", "direct", "--require-feed")
        for target in ("macos_arm64", "windows_x64", "linux_x64"):
            root = self.work / "input" / ("release-" + target.replace("_", "-"))
            (root / f"nsgo-update-{target}.yaml").write_text("fixture")
            if target == "linux_x64":
                for name in ("install.sh", "install.ps1", PREFIX + "linux-x64.AppImage.zsync",
                             "nsgo-update-notes-" + VERSION + ".md"):
                    (root / name).write_text("fixture")
                    if not name.startswith("install."):
                        sidecar(root / name)
            record = subprocess.check_output([sys.executable, "-B", GATE, "--record", "--dir", root], text=True)
            self.env[target.split("_")[0].upper() + "_DIGEST"] = record.strip().removeprefix("digest=")
        self.gate(*args, "--stage-from", "input")
        for path in self.root.glob("nsgo-update-*.yaml"):
            path.unlink()
        feed = self.root / "nsgo-update.yaml"
        feed.write_text(FEED)
        sidecar(feed)
        self.gate(*args, "--finalize")

    def test_transfer_mismatch(self):
        self.stage()
        (self.work / "input/release-linux-x64" / IMAGE).write_bytes(elf(62) + b"x")
        self.gate("--stage-from", "input", error="size or SHA-256")

    def test_nested_and_empty(self):
        (self.root / AAB).write_bytes(b"")
        self.gate(error="Empty")
        android(self.root / AAB)
        (self.root / "duplicate").mkdir()
        shutil.copy(self.root / AAB, self.root / "duplicate" / AAB)
        self.gate(error="invalid file")

    def test_wrong_web_digest_and_fork(self):
        inputs = GATE.with_name("build_inputs.py")
        dist = self.work / "web/dist"
        dist.mkdir(parents=True)
        (dist / "index.html").write_text("current")
        command = [sys.executable, "-B", inputs, "web"]
        expected = subprocess.check_output(command, cwd=self.work, text=True).strip().removeprefix("digest=")
        (dist / "index.html").write_text("changed")
        self.assertNotEqual(subprocess.run(command + [expected], cwd=self.work, capture_output=True).returncode, 0)
        (self.work / "go.sum").write_text("github.com/ai-poet/nsgo v0.7.0-enhanced.2 h1:wrong")
        result = subprocess.run([sys.executable, "-B", inputs, "fork"], cwd=self.work, text=True, capture_output=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("go.sum must pin", result.stderr)

    def test_aar_inputs(self):
        fork = verify_fork()
        aar = self.work / "Amadeus.aar"
        with ZipFile(aar, "w") as z:
            z.write(fork / "runtime/classes.jar", "classes.jar")
            z.writestr("AndroidManifest.xml", b"xml")
            z.writestr("jni/arm64-v8a/libnsgo.so", elf(183))
        verify_aar(fork, aar)
        with ZipFile(aar, "w") as z:
            z.writestr("AndroidManifest.xml", b"xml")
        with self.assertRaisesRegex(SystemExit, "missing or empty classes.jar"):
            verify_aar(fork, aar)


def missing(name):
    def test(self):
        (self.root / name).unlink()
        self.gate(error="Missing ['" + name + "']")
    return test


for package in (DMG, EXE, IMAGE, DEB, PKG, APK, AAB, SBOM, NOTICE):
    setattr(ReleaseGate, "test_missing_" + package.split(".")[-1], missing(package))

if __name__ == "__main__":
    unittest.main(verbosity=2)
