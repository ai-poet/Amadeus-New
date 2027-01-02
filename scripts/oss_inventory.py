"""Offline inventory collectors. Only the Web producer needs PyYAML."""
from collections import defaultdict
import hashlib
import io
import json
import os
from pathlib import Path
import re
import subprocess
from urllib.request import urlopen
import xml.etree.ElementTree as ET
from zipfile import ZipFile

from build_inputs import FORK, VERSION, SUMS, digest, require, verify_aar

UPSTREAM = "github.com/nsgo-dev/nsgo"
AAR = Path("android-host/app/libs/Amadeus.aar")
GRADLE = Path("scripts/oss-gradle.lock.json")
GRADLE_INPUTS = ["android-host/" + name for name in (
    "build.gradle.kts", "app/build.gradle.kts", "gradle.properties", "settings.gradle.kts")]
POLICY = {"MIT", "ISC", "BSD-2-Clause", "BSD-3-Clause", "Apache-2.0", "OFL-1.1", "Python-2.0"}
APP = "app"


def sha(data):
    return hashlib.sha256(data).hexdigest()


def fingerprints(names):
    return {str(p): digest(Path(p)) for p in names}


def approved(name, license_id):
    require(isinstance(license_id, str) and all(part in POLICY for part in license_id.split(" AND ")),
            f"{name}: unknown or review required for license {license_id!r}")


def identify(name, text):
    # argparse's Python-2.0 text discusses historical GPL compatibility.
    if sha(text.encode()) == "de4d1f2d2ad5ad0cfd1657a106476b31cb5db5ef9d1ff842b237c0c81f0c8a23":
        return "Python-2.0"
    flat = " ".join(text.lower().split())
    if re.search(r'\b(?:a?gpl|lgpl|sspl)(?:v?\d+)?\b|gnu (?:affero |lesser )?general public license'
                 r'|server side public license|all advertising materials|non-commercial use only', flat):
        raise SystemExit(f"{name}: restrictive or copyleft license requires review")
    if text.strip() in POLICY:
        return text.strip()
    if "apache license" in flat and "version 2.0" in flat:
        return "MIT AND Apache-2.0" if "permission is hereby granted, free of charge" in flat else "Apache-2.0"
    if "permission to use, copy, modify, and/or distribute" in flat:
        return "ISC AND MIT" if "permission is hereby granted, free of charge" in flat else "ISC"
    if "sil open font license version 1.1" in flat:
        return "OFL-1.1"
    if "permission is hereby granted, free of charge" in flat and "software" in flat:
        return "MIT"
    if "redistribution and use in source and binary forms" in flat and "redistributions in binary form" in flat:
        return "BSD-3-Clause" if "neither the name" in flat else "BSD-2-Clause"
    return None


def documents(path):
    return {p.name: p.read_bytes().decode("utf-8") for p in sorted(path.iterdir())
            if p.is_file() and re.fullmatch(r'(licen[cs]e|copying|notice)([._-].*)?', p.name, re.I)}


class Inventory:
    def __init__(self):
        self.items = {}
        self.edges = defaultdict(set)
        self.texts = {}

    def add(self, kind, name, version, url, license_id=None, docs=None, **metadata):
        ref = f"{kind}:{name}@{version}"
        require(ref not in self.items and version and url.startswith("https://"), f"Invalid component {ref}")
        docs = docs or {}
        found = set()
        for file, text in docs.items():
            require(text.strip(), f"{ref}: empty {file}")
            require(not re.search(r'(?:^|[\s"\x27])(?:/(?:home|Users|root|workspace|tmp)/|[A-Za-z]:[\\/]Users[\\/])'
                                  r'|-----BEGIN [A-Z ]*PRIVATE KEY-----', text, re.M),
                    f"{ref}: review local paths or private material in {file}")
            if file.lower().startswith("notice"):
                require(not re.search(r'(?im)^\s*(?:SPDX-License-Identifier:\s*)?(?:A?GPL|LGPL|SSPL|'
                                      r'GNU (?:Affero |Lesser )?General Public License|Server Side Public License)', text),
                        f"{ref}: review copyleft notice in {file}")
            else:
                detected = identify(ref, text)
                approved(f"{ref} / {file}", detected)
                found.add(detected)
            self.texts[f"{ref} / {file}"] = text
        if len(found) == 1:
            detected = next(iter(found))
            if license_id is None or license_id in detected.split(" AND "):
                license_id = detected
        approved(ref, license_id)
        require(not found or found == {license_id}, f"{ref}: conflicting license metadata {sorted(found)}")
        self.items[ref] = dict(kind=kind, name=name, version=version, url=url, license=license_id,
                               metadata=metadata)
        return ref

    def link(self, parent, child):
        if parent != child:
            self.edges[parent].add(child)


def go(*args, **env):
    # No toolchain, module, VCS or sumdb network fallback on missing cache entries.
    return subprocess.check_output(["go", *args], text=True, env=dict(
        os.environ, GOPROXY="off", GONOPROXY="none", GOVCS="*:off", GOWORK="off", GOFLAGS="", **env)).strip()


def go_inventory(inv):
    sums = Path("go.sum").read_text().splitlines()
    for suffix, checksum in SUMS.items():
        require(f"{FORK} {VERSION}{suffix} {checksum}" in sums, f"go.sum must pin {FORK} {VERSION}{suffix}")
    # Traverse imports, not 'go list -m all' (includes the CLI's tools and tests).
    fmt = ('{{if .Module}}{{.ImportPath}}|{{.Module.Path}}|{{.Module.Version}}|'
           '{{if .Module.Replace}}{{.Module.Replace.Path}}|{{.Module.Replace.Version}}'
           '{{else}}|{{end}}|{{join .Imports " "}}{{end}}')
    modules = {}
    packages = {}
    imports = defaultdict(set)
    for target in ("linux/amd64", "windows/amd64", "darwin/arm64", "android/arm64", "ios/arm64"):
        system, arch = target.split("/")
        listing = go("list", "-deps", "-mod=readonly", "-tags=nsgo_release", "-f", fmt,
                     "./cmd/amadeus-nsgo", GOOS=system, GOARCH=arch, CGO_ENABLED="1" if system == "ios" else "0")
        for line in listing.splitlines():
            package, module, version, fork, revision, children = line.split("|")
            packages[package] = module if version else APP
            imports[package].update(children.split())
            if version:
                require(not fork or revision, f"{module}: local replacement has no version")
                modules[module] = (fork or module, revision or version)
    require(modules.get(UPSTREAM) == (FORK, VERSION), f"{UPSTREAM} must resolve to {FORK} {VERSION}")
    cache = Path(go("env", "GOMODCACHE"))
    refs = {APP: APP}
    for module, (name, version) in sorted(modules.items()):
        prefix = f"{name} {version} "
        checks = [s[len(prefix):] for s in sums if s.startswith(prefix)]
        require(len(checks) == 1 and re.fullmatch(r'h1:[A-Za-z0-9+/]{43}=', checks[0]),
                f"go.sum: missing or invalid checksum for {name} {version}")
        key = re.sub('[A-Z]', lambda m: '!' + m[0].lower(), f"{name}@{version}")
        path = cache / key
        require(path.is_dir(), f"{key}: restore pinned Go module cache to verify license")
        docs = documents(path)
        props = {"go.sum": checks[0]}
        if name == FORK:
            require("NOTICE" in docs, f"{name}: missing NOTICE")
            props["replaces"] = module
            android = path / "internal/platform/android"
        refs[module] = inv.add("go", name, version, f"https://pkg.go.dev/{name}@{version}", docs=docs, **props)
        if name == FORK:
            for sub in ("base/internal/emoji", "icons/lucide", "internal/brotli", "internal/purego", "internal/shader"):
                if any(p == module + "/" + sub or p.startswith(module + "/" + sub + "/") for p in packages):
                    text = (path / sub / "LICENSE").read_bytes().decode()
                    license_id = identify(sub, text)
                    approved(f"{name}/{sub}", license_id)
                    inv.items[refs[module]]["metadata"][sub] = license_id
                    inv.texts[f"{refs[module]} / {sub}/LICENSE"] = text
    for package, children in imports.items():
        for child in children:
            if child in packages:
                inv.link(refs[packages[package]], refs[packages[child]])
    version = go("env", "GOVERSION")
    require(f"go {version.removeprefix('go')}" in Path("go.mod").read_text().splitlines(),
            "Use the exact Go version pinned in go.mod")
    inv.link(APP, inv.add("go", "Go runtime", version, f"https://go.dev/dl/#{version}",
                          docs={"LICENSE": (Path(go("env", "GOROOT")) / "LICENSE").read_bytes().decode()}))
    return android, refs[UPSTREAM]


WEB_INPUTS = ["web/package.json", "web/pnpm-lock.yaml"]
VENDOR = Path("web/public/static/vendor/libopus.js")
VISION = Path("web/public/models/hand")


def web_binaries(inv, modules):
    # Vite copies these directly from public/. Neither file names nor lockfile
    # versions alone establish the identity of vendored software.
    if VENDOR.parent.exists():
        files = {p for p in VENDOR.parent.rglob("*") if p.is_file()}
        require(files == {VENDOR}, "Review web/public/static/vendor additions or removals")
        # The module's encoded opus_get_version_string is 'libopus 1.1.2'.
        # Pin the exact Emscripten build. Re-review any replacement.
        checksum = digest(VENDOR)
        require(checksum == "bfa4417c8e813d9543f00560febec7a8a7dd399ece185a681b4e7d9561cd4090",
                "Review libopus.js version, source and license")
        inv.link(APP, inv.add("web", "libopus.js", "1.1.2", "https://github.com/xiph/opus/tree/v1.1.2",
                              "BSD-3-Clause", sha256=checksum, path=str(VENDOR)))
    for ref, item in list(inv.items.items()):
        if item["name"] == "@mediapipe/tasks-vision":
            for file in ("vision_wasm_internal.js", "vision_wasm_internal.wasm"):
                checksum = digest(VISION / file)
                require(checksum == digest(modules / item["name"] / "wasm" / file),
                        f"{file} differs from {ref}")
                item["metadata"][file] = checksum
        if item["name"] == "opus-decoder":
            # The bundled decoder does not expose a separate libopus tag.
            # Identify its exact build by the wrapper version and payload hash.
            checksum = digest(modules / item["name"] / "src/EmscriptenWasm.js")
            require(checksum == "706b3e3c29139afc3fc48381af1516249a0f34e9f73fde46d739cceb09e4ec34",
                    f"{ref}: review embedded libopus WASM")
            inv.link(ref, inv.add("web", "libopus (WASM)", "opus-decoder-" + item["version"],
                                  item["url"], "BSD-3-Clause", sha256=checksum, upstream="https://github.com/xiph/opus"))


def web_inputs():
    return fingerprints([*WEB_INPUTS, *sorted(VENDOR.parent.glob("*")),
                         *sorted(VISION.glob("vision_wasm_internal.*"))])


def web_inventory():
    import yaml
    manifest = json.loads(Path(WEB_INPUTS[0]).read_bytes())
    lock = yaml.safe_load(Path(WEB_INPUTS[1]).read_bytes())
    require(str(lock["lockfileVersion"]) == "6.0", "Unsupported pnpm-lock.yaml format")
    require(manifest["dependencies"].keys() == lock["dependencies"].keys(), "Web production dependencies differ")
    inv = Inventory()
    seen = set()
    modules = Path("web/node_modules")

    def visit(parent, alias, resolved):
        key = resolved if resolved.startswith("/") else f"/{alias}@{resolved}"
        require(key in lock["packages"], f"pnpm-lock.yaml: missing {key}")
        entry = lock["packages"][key]
        name, version = key[1:].split("(")[0].rsplit("@", 1)
        require(re.fullmatch(r'(@[\w.-]+/)?[\w.-]+', name) and re.fullmatch(r'\d[\w.+-]*', version),
                f"Unsupported Web resolution {key}")
        ref = f"npm:{name}@{version}"
        inv.link(parent, ref)
        if key in seen:
            return
        seen.add(key)
        if ref not in inv.items:
            folder = name.replace("/", "+") + "@" + version
            candidates = [modules / alias] + sorted((modules / ".pnpm").glob(folder + "*/node_modules/" + name))
            for path in candidates:
                if (path / "package.json").is_file():
                    data = json.loads((path / "package.json").read_bytes())
                    if (data.get("name"), data.get("version")) == (name, version):
                        break
            else:
                raise SystemExit(f"{ref}: missing exact node_modules package, restore frozen pnpm installation")
            inv.add("npm", name, version, f"https://www.npmjs.com/package/{name}/v/{version}",
                    data.get("license"), documents(path), integrity=entry["resolution"]["integrity"])
        for child, spec in {**entry.get("dependencies", {}), **entry.get("optionalDependencies", {})}.items():
            if (entry.get("peerDependenciesMeta", {}).get(child, {}).get("optional")
                    and child in manifest.get("devDependencies", {}) and child not in manifest["dependencies"]):
                continue
            visit(ref, child, spec)

    for alias, spec in sorted(manifest["dependencies"].items()):
        item = lock["dependencies"][alias]
        require(item["specifier"] == spec, f"Stale pnpm-lock.yaml for {alias}")
        visit(APP, alias, item["version"])
    web_binaries(inv, modules)
    return dict(inputs=web_inputs(), items=inv.items, texts=inv.texts,
                edges={ref: sorted(children) for ref, children in inv.edges.items()})


def import_web(inv, web):
    require(web["inputs"] == web_inputs(), "Stale Web inventory")
    for ref, item in web["items"].items():
        require(item["kind"] in ("npm", "web") and ref == inv.add(item["kind"], item["name"], item["version"],
                item["url"], item["license"], **item["metadata"]), f"Bad Web component {ref}")
    for parent, children in web["edges"].items():
        for child in children:
            inv.link(parent, child)
    inv.texts.update(web["texts"])


def pom_license(cache, coord, depth=0):
    require(depth < 5 and re.fullmatch(r'[\w.-]+:[\w.-]+:[\w.-]+', coord), f"Invalid Maven coordinate {coord}")
    files = sorted((cache / coord.replace(":", "/")).glob("*/*.pom"))
    unique = {}
    for path in files:
        unique.setdefault(digest(path), path)
    if len(unique) == 1:
        path = next(iter(unique.values()))
        data = path.read_bytes()
        digest_sha = next(iter(unique))
    elif len(unique) == 0:
        # Gradle may use .module metadata and never download the POM on a clean
        # cache. Fetch the exact POM from the canonical repository and hash it.
        group, artifact, version = coord.split(":")
        base = ("https://dl.google.com/dl/android/maven2" if group.startswith("androidx.")
                else "https://repo.maven.apache.org/maven2")
        url = f"{base}/{group.replace('.', '/')}/{artifact}/{version}/{artifact}-{version}.pom"
        try:
            with urlopen(url, timeout=30) as response:
                data = response.read()
        except Exception as exc:
            raise SystemExit(f"{coord}: Gradle POM missing and download failed: {exc}")
        digest_sha = sha(data)
    else:
        require(False, f"{coord}: multiple differing Gradle POMs: {[str(f) for f in unique.values()]}")
    pom = ET.fromstring(data)
    names = [x.text for x in pom.findall("./{*}licenses/{*}license/{*}name")]
    if not names and pom.find("./{*}parent") is not None:
        parent = ":".join(pom.findtext("./{*}parent/{*}" + field, "") for field in ("groupId", "artifactId", "version"))
        return pom_license(cache, parent, depth + 1)
    require(names in (["The Apache Software License, Version 2.0"], ["The Apache License, Version 2.0"],
                      ["Apache License, Version 2.0"], ["Apache-2.0"]),
            f"{coord}: unknown or review required for POM licenses {names}")
    return {"license": "Apache-2.0", "pom": coord, "pomSha256": digest_sha}


def inspect_archive(coord, stream):
    with ZipFile(stream) as archive:
        for name in archive.namelist():
            if name.endswith(".so") or re.search(r'(^|/)NOTICE([._-].*)?$', name, re.I):
                raise SystemExit(f"{coord}: review and inventory embedded {name} before distribution")
            if name == "classes.jar" or (name.startswith("libs/") and name.endswith(".jar")):
                inspect_archive(coord, io.BytesIO(archive.read(name)))


def capture_gradle(report, cache):
    graph = json.loads(report.read_bytes())
    licenses = {}
    for coord in sorted(graph["edges"].keys() - {APP}):
        licenses[coord] = pom_license(cache, coord)
        if coord in graph["hashes"]:
            path = cache / coord.replace(":", "/")
            files = [p for p in path.glob("*/*") if p.suffix in (".jar", ".aar") and digest(p) == graph["hashes"][coord]]
            require(len(files) == 1, f"{coord}: missing Gradle runtime artifact or wrong hash")
            inspect_archive(coord, files[0])
    return dict(inputs=fingerprints(GRADLE_INPUTS), licenses=licenses, **graph)


def gradle_inventory(inv, lock):
    require(lock["inputs"] == fingerprints(GRADLE_INPUTS), "Gradle declarations changed, regenerate oss-gradle.lock.json")
    build = Path(GRADLE_INPUTS[1]).read_text()
    require('implementation(files("libs/Amadeus.aar"))' in build, "Missing Gradle Amadeus.aar input")
    declarations = re.findall(r'(?m)^\s*(?:implementation|api|runtimeOnly)\("([^"]+)"\)', build)
    for coord in declarations:
        require(coord in lock["edges"][APP], f"{coord}: missing Gradle releaseRuntimeClasspath dependency")
    refs = {APP: APP}
    for coord, info in sorted(lock["licenses"].items()):
        group, artifact, version = coord.split(":")
        source = "https://dl.google.com/dl/android/maven2" if group.startswith("androidx.") else "https://repo.maven.apache.org/maven2"
        url = f"{source}/{group.replace('.', '/')}/{artifact}/{version}/{artifact}-{version}.pom"
        props = {"pom": info["pom"], "pomSha256": info["pomSha256"]}
        require(re.fullmatch("[a-f0-9]{64}", info["pomSha256"]), f"{coord}: invalid POM hash")
        if coord in lock["hashes"]:
            props["sha256"] = lock["hashes"][coord]
            require(re.fullmatch("[a-f0-9]{64}", props["sha256"]), f"{coord}: invalid archive hash")
        else:
            props["variant"] = "metadata only"
        refs[coord] = inv.add("maven", f"{group}:{artifact}", version, url, info["license"], **props)
    require(refs.keys() == lock["edges"].keys() and lock["hashes"].keys() <= refs.keys(), "Incomplete Gradle graph")
    for parent, children in lock["edges"].items():
        for child in children:
            inv.link(refs[parent], refs[child])


def android_inventory(inv, android, fork, version):
    script = Path("scripts/build-android-embed.sh").read_text()
    for line in ("-embed -target android_arm64", "go tool nsgo build", f"dest={AAR}", 'build_inputs.py aar "$dest"'):
        require(line in script, f"build-android-embed.sh: missing {line}")
    runtime = android / "runtime"
    url = f"https://{FORK}/tree/{VERSION}/internal/platform/android"
    native = inv.add("native", "libnsgo.so", VERSION, url, inv.items[fork]["license"],
                     **{"go.sum": SUMS[""], "source.sha256": (runtime / "source.sha256").read_text().strip(),
                        "classes.dex": digest(runtime / "classes.dex"), "runtime.jar": digest(runtime / "classes.jar")})
    aar = inv.add("aar", "Amadeus.aar", version, url, inv.items[fork]["license"],
                  origin="NSGo runtime portion only", build="scripts/build-android-embed.sh")
    inv.link(APP, aar)
    inv.link(aar, native)
    inv.link(native, fork)
    if not AAR.exists():
        print(f"{AAR}: pending generated artifact, run scripts/build-android-embed.sh before release")
        return None
    verify_aar(android, AAR)
    with ZipFile(AAR) as archive:
        inspect_archive("Amadeus.aar classes.jar", io.BytesIO(archive.read("classes.jar")))
        require(not any(re.search(r"(^|/)(NOTICE|LICENSE|COPYING)([._-].*)?$", name, re.I)
                        for name in archive.namelist()), "Review embedded Amadeus.aar notices")
        lib = "jni/arm64-v8a/libnsgo.so"
        require({n for n in archive.namelist() if n.endswith((".jar", ".so"))} == {lib, "classes.jar"},
                "Review additional native libraries or JARs in Amadeus.aar")
        with archive.open(lib) as stream:
            native_hash = hashlib.file_digest(stream, "sha256").hexdigest()
        return {"aar": digest(AAR), "classes.jar": sha(archive.read("classes.jar")),
                "AndroidManifest.xml": sha(archive.read("AndroidManifest.xml")), "libnsgo.so": native_hash}
