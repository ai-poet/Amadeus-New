"""Checks shared by CI and Release. Run from the checkout root."""
import hashlib
import io
import json
import os
from pathlib import Path
import subprocess
import sys
from zipfile import ZipFile

FORK = "github.com/ai-poet/nsgo"
VERSION = "v0.7.0-enhanced.2"
SUMS = {
    "": "h1:zePf47ckxL0UP0RCc1Ug2Nr8S/t6cIg1JM/isFeioLA=",
    "/go.mod": "h1:GQeiXjTPsaFQgaF7vIx87dJ0ZiMo9BqyQzcTAcYko0A=",
}


def require(condition, message):
    if not condition:
        raise SystemExit(message)


def digest(path):
    h = hashlib.sha256()
    with path.open("rb") as stream:
        for block in iter(lambda: stream.read(1024 * 1024), b""):
            h.update(block)
    return h.hexdigest()


def tree_digest(root, *, flat=False):
    # POSIX paths and bytewise order also work on Windows and macOS runners.
    tree = hashlib.sha256()
    paths = root.glob("*.*") if flat else root.rglob("*")
    files = sorted(p.relative_to(root).as_posix() for p in paths
                   if p.is_file() and not (flat and p.name.startswith(".")))
    require(files, f"Empty artifact directory: {root}")
    for name in files:
        path = root / name
        require(not path.is_symlink(), f"Unexpected symlink: {path}")
        tree.update(f"{name}\0{path.stat().st_size}\0{digest(path)}\n".encode())
    return tree.hexdigest()


def verify_embed():
    files = {p.relative_to("web").as_posix() for p in Path("web/dist").rglob("*") if p.is_file()}
    # web/receipt.go embeds the receipt icons from public/ for both desktop and mobile.
    files |= {p.relative_to("web").as_posix() for p in Path("web/public/stickers/receipt").glob("*.webp")}
    mobile = {name for name in files if not name.startswith(("dist/models/", "dist/sprites-hd/"))}
    for platform, arch, expected in [("linux", "amd64", files), ("android", "arm64", mobile)]:
        env = dict(os.environ, GOOS=platform, GOARCH=arch, CGO_ENABLED="0")
        actual = set(json.loads(subprocess.check_output(
            ["go", "list", "-json=EmbedFiles", "./web"], env=env))["EmbedFiles"])
        require(actual == expected, f"{platform} embedded files differ: {sorted(actual ^ expected)[:10]}")
        print(f"Verified {len(actual)} embedded files for {platform}/{arch}")


def verify_fork():
    lines = Path("go.sum").read_text().splitlines()
    for suffix, checksum in SUMS.items():
        prefix = f"{FORK} {VERSION}{suffix} "
        require([line for line in lines if line.startswith(prefix)] == [prefix + checksum],
                f"go.sum must pin {prefix}")
    module = "github.com/nsgo-dev/nsgo"
    selected = json.loads(subprocess.check_output(["go", "list", "-mod=readonly", "-m", "-json", module]))
    replace = selected.get("Replace", {})
    require((replace.get("Path"), replace.get("Version")) == (FORK, VERSION),
            f"{module} must resolve to {FORK} {VERSION}")
    # Download only the pinned module on a cold runner, after checking go.sum.
    resolved = json.loads(subprocess.check_output(["go", "mod", "download", "-json", module]))
    require(resolved["Sum"] == SUMS[""] and resolved["GoModSum"] == SUMS["/go.mod"],
            "Unexpected NSGo module digest")
    return Path(resolved["Dir"]) / "internal/platform/android"


def verify_aar(android, aar):
    # NSGo writeAndroidAAR ships classes.jar (plus generated widget classes).
    # Gradle dexes that jar. classes.dex and source.sha256 belong to the fork's
    # runtime, not the AAR. Check both there and bind the jar to the same sources.
    runtime = android / "runtime"
    require(digest(runtime / "classes.dex") ==
            "a90af10b96d2addd13b00c517fd5487b17f1ac397c424a6840927277cd233775",
            "Wrong NSGo runtime classes.dex")
    source = hashlib.sha256()
    java = android / "java"
    for name in sorted(p.relative_to(java).as_posix() for p in java.rglob("*.java")):
        source.update(name.encode() + b"\0" + (java / name).read_bytes() + b"\0")
    stamp = (runtime / "source.sha256").read_text().strip()
    require(stamp == source.hexdigest(), "NSGo Java sources differ from source.sha256")
    with ZipFile(aar) as archive:
        require(archive.testzip() is None and len(set(archive.namelist())) == len(archive.infolist()),
                "Corrupt or duplicate AAR entries")
        for name in ("AndroidManifest.xml", "classes.jar", "jni/arm64-v8a/libnsgo.so"):
            require(name in archive.namelist() and archive.getinfo(name).file_size, f"{aar}: missing or empty {name}")
        with archive.open("jni/arm64-v8a/libnsgo.so") as lib:
            header = lib.read(20)
            require(header.startswith(b"\x7fELF\x02\x01") and header[18:] == b"\xb7\0",
                    "Expected AArch64 libnsgo.so")
        with ZipFile(io.BytesIO(archive.read("classes.jar"))) as jar, ZipFile(runtime / "classes.jar") as base:
            require(jar.read("META-INF/nsgo-runtime.sha256").decode().strip() == stamp,
                    "Stale AAR runtime stamp")
            require(len(set(jar.namelist())) == len(jar.infolist()), "Duplicate classes.jar entry")
            for name in base.namelist():
                require(jar.read(name) == base.read(name), f"Stale AAR runtime entry: {name}")
    print(f"Verified {aar} and NSGo {VERSION} runtime {stamp}")


if __name__ == "__main__":
    args = sys.argv[1:]
    if args == ["web"]:
        require(Path("web/dist/index.html").stat().st_size, "Empty index.html")
        print("digest=" + tree_digest(Path("web/dist")))
    elif len(args) == 2 and args[0] == "web":
        require(tree_digest(Path("web/dist")) == args[1], "Wrong or incomplete web/dist")
    elif args == ["embed"]:
        verify_embed()
    elif args == ["fork"]:
        print(verify_fork())
    elif len(args) == 2 and args[0] == "aar":
        verify_aar(verify_fork(), Path(args[1]))
    else:
        raise SystemExit("Usage: build_inputs.py web [digest] | embed | fork | aar PATH")
