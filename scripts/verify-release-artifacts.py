#!/usr/bin/env python3
"""Offline release gate. Run on Ubuntu with dpkg-deb, apksigner and a JDK.

--record prints a build job output. --stage-from checks those outputs before
flattening artifacts. --finalize creates (never replaces) SHA256SUMS.txt.
Without those options verify an already assembled flat release directory.
Official/draft verification also expects the build jobs' *_SIGNED values,
ANDROID_CERT_SHA256 and AMADEUS_REQUIRE_RELEASE_SIGNING=1. The official
workflow signs and verifies the detached signature after --finalize.
"""
import argparse
import gzip
import hashlib
import os
from pathlib import Path
import re
import subprocess
import sys
import tarfile
from zipfile import BadZipFile, ZipFile

from build_inputs import digest, require, tree_digest
from generate_oss_notices import BUILD, NOTICE, SBOM, verify_release

PACKAGES = {
    "macos-arm64": ["macos-arm64.dmg"],
    "windows-x64": ["windows-x64-setup.exe"],
    "linux-x64": ["linux-x64.AppImage", "linux-x64.deb", "linux-x64.pkg.tar.gz"],
    "android-arm64": ["android-arm64.apk", "android-arm64.aab"],
}
TARGETS = ("macos_arm64", "windows_x64", "linux_x64")
FEED = "nsgo-update.yaml"
SUMS = "SHA256SUMS.txt"
SMOKE = "63276b97b883383d788fa22e64099e00b459a4d65f621ff50beb4bcdcef1a7cb"


def output(*command):
    return subprocess.check_output(command, text=True, env={**os.environ, "LC_ALL": "C"})


def elf(header, machine, name):
    require(header.startswith(b"\x7fELF\x02\x01") and header[18:20] == machine.to_bytes(2, "little"),
            f"{name}: invalid ELF or wrong architecture")


def linux_tar(stream, arch):
    found = set()
    with tarfile.open(fileobj=stream, mode="r|") as archive:
        for member in archive:
            name = member.name.removeprefix("./")
            if name == "opt/amadeus/Amadeus" or (arch and name == ".PKGINFO"):
                require(member.isfile() and name not in found, f"Invalid or duplicate {name}")
                found.add(name)
                data = archive.extractfile(member)
                if name == ".PKGINFO":
                    require(b"arch = x86_64" in data.read(65536).splitlines(), "Wrong Arch package architecture")
                else:
                    elf(data.read(64), 62, name)
    # Drain the decompressor to validate its trailer even after TAR's end marker.
    while stream.read(65536):
        pass
    require(len(found) == (2 if arch else 1), "Missing Linux package payload or metadata")


def verify_format(path):
    print(f"Checking {path.name}", flush=True)
    with path.open("rb") as f:
        if path.suffix == ".dmg":
            # hdiutil, lipo and codesign run on the Mac before recording the digest.
            f.seek(-512, os.SEEK_END)
            require(f.read(4) == b"koly", "Invalid UDIF trailer")
        elif path.suffix == ".exe":
            require(f.read(2) == b"MZ", "Invalid DOS header")
            f.seek(60)
            f.seek(int.from_bytes(f.read(4), "little"))
            require(f.read(6) == b"PE\0\0\x64\x86", "Expected AMD64 PE setup")
        elif path.suffix == ".AppImage":
            header = f.read(64)
            elf(header, 62, path.name)
            require(header[8:11] == b"AI\x02", "Invalid type 2 AppImage")
        elif path.suffix == ".deb":
            require(output("dpkg-deb", "-f", path, "Architecture").strip() == "amd64", "Wrong deb architecture")
            with subprocess.Popen(["dpkg-deb", "--fsys-tarfile", path], stdout=subprocess.PIPE) as proc:
                with proc.stdout as stream:
                    linux_tar(stream, False)
                require(proc.wait() == 0, "Corrupt deb archive")
        elif path.name.endswith(".pkg.tar.gz"):
            with gzip.GzipFile(fileobj=f) as stream:
                linux_tar(stream, True)
        elif path.suffix in (".apk", ".aab", ".ipa"):
            with ZipFile(f) as archive:
                names = archive.namelist()
                require(len(names) == len(set(names)) and archive.testzip() is None,
                        f"{path.name}: corrupt or duplicate ZIP entries")
                if path.suffix == ".ipa":
                    require(any(re.fullmatch(r"Payload/[^/]+\.app/Info.plist", n) for n in names), "Invalid IPA")
                    return
                prefix = "" if path.suffix == ".apk" else "base/"
                manifest, dex = (("AndroidManifest.xml", "classes.dex") if not prefix else
                                 ("base/manifest/AndroidManifest.xml", "base/dex/classes.dex"))
                for name in (manifest, dex):
                    require(name in names and archive.getinfo(name).file_size, f"{path.name}: missing {name}")
                lib = prefix + "lib/arm64-v8a/libnsgo.so"
                require([n for n in names if n.endswith("/libnsgo.so")] == [lib], f"Expected only {lib}")
                with archive.open(lib) as native:
                    header = native.read(64)
                    elf(header, 183, lib)
                    require([n for n in names if n.endswith(".so")] == [lib], "Unlisted native dependency")
                    h = hashlib.sha256(header)
                    for block in iter(lambda: native.read(1024 * 1024), b""):
                        h.update(block)
                    return h.hexdigest()


def verify_android(apk, aab, official):
    # Jarsigner can exit zero for unsigned or only partially signed jars.
    signed = output("apksigner", "verify", "--verbose", "--print-certs", apk)
    jar = output("jarsigner", "-J-Duser.language=en", "-verify", "-verbose:summary", "-certs", aab)
    require("jar verified." in jar and "unsigned entries" not in jar, "Unsigned or partially signed AAB")
    cert = output("keytool", "-J-Duser.language=en", "-printcert", "-jarfile", aab)
    fingerprints = re.findall(r"(?im)^Signer #\d+ certificate SHA-256 digest: ([0-9a-f]{64})$", signed)
    bundle = re.findall(r"(?im)^\s*SHA256:\s*([0-9a-f:]+)$", cert)
    require(len(fingerprints) == 1 and bundle and cert.count("Signer #") == 1, "Missing or ambiguous Android signer")
    sha = fingerprints[0].lower()
    require(sha == bundle[0].replace(":", "").lower(), "APK and AAB signers differ")
    if official:
        require(sha != SMOKE and not re.search(r"CN\s*=\s*(Amadeus CI Smoke|Android Debug)", signed + jar + cert, re.I),
                "Smoke/debug Android certificate forbidden")
        require(sha == os.environ.get("ANDROID_CERT_SHA256"), "Unexpected Android signing certificate")
    elif os.getenv("ANDROID_SIGNED") == "false":
        require(sha == SMOKE, "Expected the public smoke keystore")


def stage(source, dest, prefix):
    # download-artifact must keep its per-job directories. A merged download
    # loses the evidence of a duplicate before any verifier gets to see it.
    groups = {*PACKAGES, "ios"}
    require({p.name for p in source.iterdir()} == {"release-" + group for group in groups},
            "Missing or unexpected release artifact group")
    files = {}
    for group in sorted(groups):
        root = source / ("release-" + group)
        require(root.is_dir() and not root.is_symlink(), f"Invalid group {root}")
        for path in root.iterdir():
            require(path.is_file() and not path.is_symlink() and path.stat().st_size, f"Invalid file {path}")
            require(path.name not in files, f"Duplicate artifact {path.name}")
            files[path.name] = path
        for suffix in PACKAGES.get(group, []):
            require((root / (prefix + suffix)).is_file(), f"Missing {prefix}{suffix} in {group}")
        expected = os.environ.get(group.split("-")[0].upper() + "_DIGEST")
        require(tree_digest(root) == expected, f"{group}: file list, size or SHA-256 differs from build job")
    # The Android job's digest covers the build evidence. Only the rendered
    # documents enter the draft and the signed checksum manifest.
    require(files.get(BUILD) == source / "release-android-arm64" / BUILD, f"Missing Android {BUILD}")
    files.pop(BUILD).rename(Path("release-meta") / BUILD)
    for name in (SBOM, NOTICE):
        require(name not in files, f"Duplicate artifact {name}")
        files[name] = Path("release-meta/oss") / name
    status = files.pop("ios-status.txt")
    state = status.read_text().strip()
    require(state in ("skipped", "built") and (state == "built") == (prefix + "ios.ipa" in files),
            "iOS build status mismatch")
    status.rename("release-meta/ios-status.txt")
    dest.mkdir(parents=True, exist_ok=False)
    for name, path in files.items():
        path.rename(dest / name)


def verify(args):
    root = args.dir
    if args.record:
        print("digest=" + tree_digest(root, flat=True))
        return
    require(args.version and re.fullmatch(r"\d+\.\d+\.\d+(-[a-zA-Z0-9.-]+)?", args.version), "Invalid version")
    prefix = f"amadeus-{args.version}-"
    official = args.mode != "smoke"
    if official:
        require(os.getenv("AMADEUS_REQUIRE_RELEASE_SIGNING") == "1", "Release signing must be enforced")
        for platform in ("MACOS", "WINDOWS", "ANDROID"):
            require(os.getenv(platform + "_SIGNED") == "true", f"Unsigned {platform} build")
        if args.channel == "direct":
            require(args.require_feed and os.getenv("LINUX_SIGNED") == "true", "Unsigned Linux direct build")
    require(not args.require_feed or args.channel == "direct", "Feed allowed only for direct updates")
    if args.stage_from:
        stage(args.stage_from, root, prefix)

    names = set()
    for path in root.iterdir():
        require(path.is_file() and not path.is_symlink() and path.stat().st_size, f"Empty or invalid file {path}")
        names.add(path.name)
    packages = {prefix + suffix for group in PACKAGES.values() for suffix in group}
    if prefix + "ios.ipa" in names:
        packages.add(prefix + "ios.ipa")
    required = packages | {SBOM, NOTICE}
    if args.require_feed:
        if args.stage_from:
            required.update(f"nsgo-update-{target}.yaml" for target in TARGETS)
        else:
            required.add(FEED)
    require(not required - names, f"Missing {sorted(required - names)}")
    payloads = packages | ({prefix + "linux-x64.AppImage.zsync"} & names)
    if args.require_feed:
        payloads |= {f"nsgo-update-notes-{args.version}.md"} & names
        if not args.stage_from:
            payloads.add(FEED)
    allowed = required | payloads | {"install.sh", "install.ps1"} | {name + ".sha256" for name in payloads}
    if not args.stage_from:
        allowed.add(SUMS)
        if official and not args.finalize:
            allowed.add(SUMS + ".sig")
    require(not names - allowed, f"Unexpected release files: {sorted(names - allowed)}")

    native_hashes = {verify_format(root / name) for name in sorted(packages)} - {None}
    verify_android(root / (prefix + "android-arm64.apk"), root / (prefix + "android-arm64.aab"),
                   official or os.getenv("ANDROID_SIGNED") == "true")

    evidence = Path("release-meta") / BUILD if args.stage_from else args.oss_build
    verify_release(root, args.version, native_hashes, evidence)

    # Exact set equality includes the per-file .sha256 assets themselves.
    hashes = {name: digest(root / name) for name in names - {SUMS, SUMS + ".sig"}}
    for name in payloads:
        check = root / (name + ".sha256")
        require(check.read_text().strip() == f"{hashes[name]}  {name}", f"Bad checksum for {name}")
    lines = [f"{hashes[name]}  {name}" for name in sorted(hashes)]
    if args.finalize and SUMS not in names:
        with (root / SUMS).open("x") as manifest:
            manifest.write("\n".join(lines) + "\n")
    if SUMS in names or args.finalize:
        require(sorted((root / SUMS).read_text().splitlines()) == sorted(lines), f"Invalid or incomplete {SUMS}")
    if official and not args.stage_from and not args.finalize:
        require(SUMS in names and SUMS + ".sig" in names, "Missing signed release checksums")
        subprocess.run(["go", "run", "./cmd/amadeus-release-sums", "-dir", root.resolve()],
                       cwd=Path(__file__).resolve().parents[1], check=True)
    print(f"Verified {len(packages)} packages ({args.mode})")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dir", type=Path, required=True)
    parser.add_argument("--version")
    parser.add_argument("--oss-build", type=Path, help="Digest-verified Android build evidence at finalize")
    parser.add_argument("--channel", choices=["direct", "none"], default="none")
    parser.add_argument("--mode", choices=["official", "draft", "smoke"], default="official")
    parser.add_argument("--require-feed", action="store_true")
    operation = parser.add_mutually_exclusive_group()
    operation.add_argument("--record", action="store_true")
    operation.add_argument("--stage-from", type=Path)
    operation.add_argument("--finalize", action="store_true")
    try:
        verify(parser.parse_args())
    except (OSError, EOFError, ValueError, KeyError, TypeError, BadZipFile, tarfile.TarError, subprocess.CalledProcessError) as error:
        sys.exit(f"Release verification failed: {error}")
