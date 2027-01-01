#!/usr/bin/env python3
"""Generate D17 source inventories and bind them to a verified Android build.

Run from the checkout root. See scripts/OSS.md for the offline workflow.
"""
import argparse
from collections import Counter
import json
import os
from pathlib import Path
import re
import subprocess
import sys
from zipfile import BadZipFile

from build_inputs import FORK, SUMS, VERSION, require
from oss_inventory import (APP, GRADLE, GRADLE_INPUTS, Inventory, android_inventory,
                           approved, capture_gradle, fingerprints, go_inventory, gradle_inventory,
                           import_web, sha, web_inputs, web_inventory)

SBOM = "SBOM.json"
NOTICE = "THIRD_PARTY_NOTICES.md"
BUILD = "oss-build.json"
CONFIG = "cmd/amadeus-nsgo/nsgo.yaml"
INPUTS = ["go.mod", "go.sum", "core/LICENSE", CONFIG, "scripts/build-android-embed.sh",
          GRADLE, *GRADLE_INPUTS]
RULES = "amadeus-oss-1"
PENDING = "Generated AAR and libnsgo.so hashes are required at release."
HEADER = "## Upstream license and notice texts\n"
BINARY_KEYS = {"aar", "classes.jar", "AndroidManifest.xml", "libnsgo.so"}


def encode(value):
    return (json.dumps(value, sort_keys=True, ensure_ascii=False, indent=2) + "\n").encode()


def properties(values):
    return [{"name": "amadeus:" + key, "value": str(value)} for key, value in sorted(values.items())]


def version():
    match = re.search(r"(?m)^version: (\S+)$", Path(CONFIG).read_text())
    require(match, f"Missing version in {CONFIG}")
    return match[1]


def render(inv, app_version):
    components = []
    groups = Counter()
    lines = [f"# Amadeus {app_version} third-party notices", "",
             "The project’s core license is reproduced from `core/LICENSE` below.",
             "Component licenses apply to the identified software portions.", "",
             "The inventory covers the five Go targets, the production pnpm dependency closure",
             "and Android releaseRuntimeClasspath. Metadata-only variants have no runtime archive.", "",
             PENDING, ""]
    for ref, item in sorted(inv.items.items()):
        name, ver, url, lic = (item[k] for k in ("name", "version", "url", "license"))
        approved(ref, lic)
        groups[item["kind"]] += 1
        component = {"type": "library", "bom-ref": ref, "name": name, "version": ver,
                     "scope": "optional" if "variant" in item["metadata"] else "required",
                     "licenses": [{"license": {"id": key}} for key in lic.split(" AND ")],
                     "externalReferences": [{"type": "distribution", "url": url}],
                     "properties": properties(item["metadata"])}
        components.append(component)
        lines.extend([f"## {name} {ver}", "", f"{lic} · <{url}>", ""])
        if "variant" in item["metadata"]:
            lines.extend(["Gradle metadata only.", ""])
        if item["kind"] == "web":
            lines.extend(["Xiph.Org and contributors. See the Opus copyright and BSD terms under go-opus.",
                          f"SHA-256 `{item['metadata']['sha256']}`", ""])
        if item["kind"] in ("aar", "native"):
            lines.extend([f"NSGo runtime portion from {FORK} {VERSION}.", ""])
        for key, text in sorted(inv.texts.items()):
            if key.startswith(ref + " / "):
                credits = [s.strip() for s in text.splitlines()[:12]
                           if re.match(r'^\s*copyright (?:\(c\)|\d|©)', s, re.I)]
                lines.extend([*credits, f"`{key.split(' / ')[1]}` SHA-256 `{sha(text.encode())}`", ""])
    require({"go", "npm", "maven", "aar", "native"} <= groups.keys(), "Incomplete OSS inventory")
    require(inv.items[f"go:{FORK}@{VERSION}"]["metadata"]["go.sum"] == SUMS[""], "Missing controlled fork")
    require(inv.edges.keys() <= inv.items.keys() | {APP}, "Unknown dependency parent")
    reached, queue = set(), [APP]
    while queue:
        current = queue.pop()
        reached.add(current)
        queue.extend(inv.edges[current] - reached)
    require(reached == inv.items.keys() | {APP}, "Missing or unreachable components in dependency graph")
    lines.extend(["## core/LICENSE", "", "```text", Path("core/LICENSE").read_text().rstrip(), "```", ""])
    # Keep the large upstream texts out of git. Bind their exact UTF-8 bytes
    # (including MediaPipe and NSGo NOTICE) to the reviewed source inventory.
    appendix = HEADER + "".join(f"\n### {key}\n\n````text\n{text}\n````\n" for key, text in sorted(inv.texts.items()))
    inputs = fingerprints(INPUTS) | web_inputs()
    meta = {"rules": RULES, "inputs.sha256": sha(encode(inputs)), "appendix.sha256": sha(appendix.encode()),
            "build": PENDING}
    bom = {"bomFormat": "CycloneDX", "specVersion": "1.5", "version": 1,
           "metadata": {"component": {"type": "application", "bom-ref": APP, "name": "Amadeus",
                                     "version": app_version}, "properties": properties(meta)},
           "components": components,
           "dependencies": [{"ref": ref, "dependsOn": sorted(inv.edges[ref])} for ref in sorted(reached)]}
    print("Inventory", dict(sorted(groups.items())))
    return {SBOM: encode(bom), NOTICE: ("\n".join(lines) + "\n").encode()}, appendix


def compare(output, files, check):
    for name, data in files.items():
        path = output / name
        require(not path.is_symlink(), f"Symlink forbidden: {path}")
        if not check:
            output.mkdir(parents=True, exist_ok=True)
            path.write_bytes(data)
            continue
        require(path.is_file(), f"Missing {path}")
        actual = path.read_bytes()
        if actual != data:
            if name == SBOM:
                expected = {c["bom-ref"]: c for c in json.loads(data)["components"]}
                have = {c["bom-ref"]: c for c in json.loads(actual)["components"]}
                for ref, c in have.items():
                    for lic in c["licenses"]:
                        approved(ref, lic["license"]["id"])
                changed = sorted(k for k in expected.keys() | have.keys() if expected.get(k) != have.get(k))
                require(not changed, f"{path}: missing or changed components {changed}")
            raise SystemExit(f"{path}: stale or modified, regenerate and review")
    print("Checked" if check else "Wrote", *files)


def release_files(build, expected_version):
    """Publish does not need dependency caches. The Android job's immutable
    artifact digest binds the verified source inventory, appendix and AAR."""
    source = {name: Path(name).read_bytes() for name in (SBOM, NOTICE)}
    require(build["source"] == {name: sha(data) for name, data in source.items()}, "Stale OSS build evidence")
    bom = json.loads(source[SBOM])
    root = bom["metadata"]
    require(root["component"]["version"] == expected_version == version(), "Wrong SBOM version")
    meta = {p["name"]: p["value"] for p in root["properties"]}
    require(meta["amadeus:rules"] == RULES and meta["amadeus:inputs.sha256"] == sha(encode(fingerprints(INPUTS) | web_inputs())),
            "Stale SBOM inputs")
    appendix = build["appendix"]
    require(appendix.startswith(HEADER) and sha(appendix.encode()) == meta["amadeus:appendix.sha256"],
            "Missing or altered upstream notices")
    binaries = build["binaries"]
    require(binaries.keys() == BINARY_KEYS and all(re.fullmatch("[a-f0-9]{64}", v) for v in binaries.values()),
            "Incomplete AAR evidence")
    refs = {item["bom-ref"] for item in bom["components"]}
    require(f"go:{FORK}@{VERSION}" in refs and {d["ref"] for d in bom["dependencies"]} == refs | {APP},
            "Incomplete source SBOM graph")
    for item in bom["components"]:
        require(item["licenses"] and item["externalReferences"], f"Missing license or source for {item['name']}")
        for lic in item["licenses"]:
            approved(item["bom-ref"], lic["license"]["id"])
        if item["name"] in ("Amadeus.aar", "libnsgo.so"):
            key = "aar" if item["name"] == "Amadeus.aar" else "libnsgo.so"
            item["hashes"] = [{"alg": "SHA-256", "content": binaries[key]}]
    root["properties"] = [p for p in root["properties"] if p["name"] != "amadeus:build"] + properties(binaries)
    notice = source[NOTICE].decode().replace(PENDING, "Android build hashes are recorded in SBOM.json.")
    return {SBOM: encode(bom), NOTICE: (notice + appendix).encode()}


def verify_release(root, expected_version, native_hashes, evidence=None):
    if evidence:
        build = json.loads(evidence.read_bytes())
    else:
        # A downloaded release has no internal build file. Reconstruct only
        # the variable fields. Official verification also checks signed sums.
        props = json.loads((root / SBOM).read_bytes())["metadata"]["properties"]
        appendix = (root / NOTICE).read_bytes().decode().partition(HEADER)
        build = {"source": fingerprints([SBOM, NOTICE]), "appendix": appendix[1] + appendix[2],
                 "binaries": {p["name"].removeprefix("amadeus:"): p["value"] for p in props
                              if p["name"].removeprefix("amadeus:") in BINARY_KEYS}}
    compare(root, release_files(build, expected_version), True)
    require(native_hashes == {build["binaries"]["libnsgo.so"]}, "APK/AAB libnsgo.so differs from verified AAR")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--check", action="store_true")
    mode.add_argument("--write", action="store_true")
    mode.add_argument("--export-web", type=Path)
    mode.add_argument("--lock-gradle", type=Path, metavar="REPORT")
    parser.add_argument("--output", type=Path, default=Path("."))
    parser.add_argument("--web-input", type=Path)
    parser.add_argument("--gradle-report", type=Path)
    parser.add_argument("--build-output", type=Path)
    parser.add_argument("--release-input", type=Path)
    args = parser.parse_args()
    cache = Path(os.getenv("GRADLE_USER_HOME", Path.home() / ".gradle")) / "caches/modules-2/files-2.1"
    if args.export_web:
        args.export_web.write_bytes(encode(web_inventory()))
        return
    if args.lock_gradle:
        lock = capture_gradle(args.lock_gradle, cache)
        gradle_inventory(Inventory(), lock)
        GRADLE.write_bytes(encode(lock))
        return
    if args.release_input:
        require(args.output.resolve() != Path.cwd(), "Choose separate --output for release assets")
        compare(args.output, release_files(json.loads(args.release_input.read_bytes()), version()), args.check)
        return
    inv = Inventory()
    android, fork = go_inventory(inv)
    import_web(inv, json.loads(args.web_input.read_bytes()) if args.web_input else web_inventory())
    lock = json.loads(GRADLE.read_bytes())
    if args.gradle_report:
        require(capture_gradle(args.gradle_report, cache) == lock, "Gradle runtime differs from oss-gradle.lock.json")
    else:
        print(f"Using {GRADLE} for Android dependencies. Release requires live --gradle-report verification.")
    gradle_inventory(inv, lock)
    binaries = android_inventory(inv, android, fork, version())
    files, appendix = render(inv, version())
    compare(args.output, files, args.check)
    if args.build_output:
        require(args.check and binaries and args.gradle_report, "Build evidence requires --check, current AAR and --gradle-report")
        args.build_output.write_bytes(encode(dict(source={k: sha(v) for k, v in files.items()},
                                                  appendix=appendix, binaries=binaries)))


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, KeyError, TypeError, BadZipFile, subprocess.CalledProcessError) as err:
        sys.exit(f"OSS inventory failed: {err}")
