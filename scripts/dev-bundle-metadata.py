#!/usr/bin/env python3
"""Inventory shipped developer-bundle dependencies and copy their notices."""

import json
import os
import pathlib
import plistlib
import posixpath
import re
import subprocess
import sys
from urllib.parse import quote

MENU_APP = pathlib.PurePosixPath("Cozy SOC.app")
MENU_APP_EXECUTABLE = MENU_APP / "Contents" / "MacOS" / "Cozy SOC"
# The nested controller app's main executable, a copy of the top-level cozysoc
# that the Go entries describe.
CONTROLLER_EXECUTABLE = MENU_APP / "Contents" / "Helpers" / "Cozy SOC Controller.app" / "Contents" / "MacOS" / "cozysoc"
# The menu-bar app may link only libraries the operating system provides,
# including the Swift runtime in /usr/lib/swift, and the Sparkle.framework the
# app embeds.
SYSTEM_LIBRARY_PREFIXES = ("/System/Library/Frameworks/", "/usr/lib/")
SPARKLE_LIBRARY = "@rpath/Sparkle.framework/Versions/B/Sparkle"
SPARKLE_FRAMEWORK = MENU_APP / "Contents" / "Frameworks" / "Sparkle.framework"
SPARKLE_INFO_PLIST = SPARKLE_FRAMEWORK / "Versions" / "B" / "Resources" / "Info.plist"
SPARKLE_LOCATION = "https://github.com/sparkle-project/Sparkle"
# The Swift package that pins Sparkle, and where SwiftPM keeps the pinned
# source checkout and the release archive it unpacked.
PACKAGE = pathlib.Path(__file__).resolve().parent.parent / "macos" / "CozySOCApp"


def is_system_library(name: str) -> bool:
    # A path is accepted only in canonical form, so "/usr/lib/../../opt/x",
    # "/usr/lib//x" or "/usr/lib/./x" cannot pass the prefix check.
    return (name.startswith(SYSTEM_LIBRARY_PREFIXES) and posixpath.normpath(name) == name
            and ".." not in pathlib.PurePosixPath(name).parts)


def go_binary_modules(binary: pathlib.Path) -> list[tuple[str, str]]:
    output = subprocess.run(
        ["go", "version", "-m", str(binary)],
        check=True, capture_output=True, text=True,
    ).stdout
    modules = []
    for line in output.splitlines():
        fields = line.split("\t")
        if len(fields) >= 4 and fields[1] == "dep":
            if fields[2] == "" or fields[3] == "":
                raise ValueError("binary contains an incomplete Go module identity")
            modules.append((fields[2], fields[3]))
    if not modules:
        raise ValueError("binary contains no Go dependency metadata")
    return sorted(set(modules))


def go_toolchain(binary: pathlib.Path) -> tuple[str, pathlib.Path]:
    environment = subprocess.run(
        ["go", "env", "GOVERSION", "GOROOT"],
        check=True, capture_output=True, text=True,
    ).stdout.splitlines()
    if len(environment) != 2 or not environment[0] or not environment[1]:
        raise ValueError("Go toolchain identity is unavailable")
    header = subprocess.run(
        ["go", "version", "-m", str(binary)],
        check=True, capture_output=True, text=True,
    ).stdout.splitlines()[0]
    if not header.endswith(": " + environment[0]):
        raise ValueError("Go toolchain does not match the built executable")
    return environment[0], pathlib.Path(environment[1])


def go_module_directories() -> dict[tuple[str, str], pathlib.Path]:
    output = subprocess.run(
        ["go", "list", "-m", "-json", "all"],
        check=True, capture_output=True, text=True,
    ).stdout
    decoder = json.JSONDecoder()
    directories = {}
    index = 0
    while index < len(output):
        while index < len(output) and output[index].isspace():
            index += 1
        if index == len(output):
            break
        module, length = decoder.raw_decode(output[index:])
        index += length
        if module.get("Dir") and module.get("Version"):
            directories[(module["Path"], module["Version"])] = pathlib.Path(module["Dir"])
    return directories


def npm_runtime_packages(lockfile: pathlib.Path, node_modules: pathlib.Path) -> list[tuple[str, str, pathlib.Path]]:
    lock = json.loads(lockfile.read_text(encoding="utf-8"))
    packages = lock["packages"]
    if lock.get("lockfileVersion") != 3 or "" not in packages:
        raise ValueError("expected a version 3 npm lockfile")
    found = {}
    pending = [("", name) for name in packages[""].get("dependencies", {})]
    while pending:
        parent, name = pending.pop()
        parent_path = pathlib.PurePosixPath(parent)
        candidates = [f"{parent_path}/node_modules/{name}" if parent else f"node_modules/{name}"]
        while parent_path.parts:
            parent_path = parent_path.parent
            candidates.append(f"{parent_path}/node_modules/{name}" if str(parent_path) != "." else f"node_modules/{name}")
        package_path = next((candidate for candidate in candidates if candidate in packages), None)
        if package_path is None:
            raise ValueError(f"npm runtime dependency is missing from lockfile: {name}")
        if package_path in found:
            continue
        package = packages[package_path]
        version = package.get("version")
        if not isinstance(version, str) or not version:
            raise ValueError(f"npm runtime dependency has no version: {name}")
        directory = lockfile.parent / package_path
        if not directory.is_dir() or directory.is_symlink() or not directory.is_relative_to(node_modules.parent):
            raise ValueError(f"npm runtime dependency is not installed: {name}")
        found[package_path] = (name, version, directory)
        pending.extend((package_path, child) for child in package.get("dependencies", {}))
    return sorted(found.values(), key=lambda item: (item[0], item[1]))


def linked_libraries(executable: pathlib.Path) -> list[str]:
    output = subprocess.run(
        ["/usr/bin/otool", "-L", str(executable)],
        check=True, capture_output=True, text=True,
    ).stdout
    lines = output.splitlines()
    if not lines or lines[0] != f"{executable}:":
        raise ValueError("unexpected otool output for the menu-bar app")
    libraries = []
    for line in lines[1:]:
        name, separator, _ = line.strip().partition(" (compatibility version ")
        if not separator or not name:
            raise ValueError("unexpected otool output for the menu-bar app")
        libraries.append(name)
    if not libraries:
        raise ValueError("the menu-bar app links no libraries")
    return sorted(set(libraries))


def menu_app_component(bundle: pathlib.Path) -> tuple[dict[str, object], str] | None:
    """Describe the first-party Swift menu-bar app in a macOS bundle."""
    app = bundle / MENU_APP
    if not app.exists() and not app.is_symlink():
        return None
    executable = bundle / MENU_APP_EXECUTABLE
    info_path = app / "Contents" / "Info.plist"
    if app.is_symlink() or not app.is_dir() or executable.is_symlink() or not executable.is_file() \
            or info_path.is_symlink() or not info_path.is_file():
        raise ValueError("the macOS app has no regular menu-bar executable and Info.plist")
    controller = bundle / CONTROLLER_EXECUTABLE
    if controller.is_symlink() or not controller.is_file():
        raise ValueError("the macOS app has no regular controller in Cozy SOC Controller.app")
    info = plistlib.loads(info_path.read_bytes())
    version, build = info.get("CFBundleShortVersionString"), info.get("CFBundleVersion")
    if not isinstance(version, str) or not isinstance(build, str):
        raise ValueError("the macOS app's Info.plist has no version")
    libraries = linked_libraries(executable)
    embeds_sparkle = (bundle / SPARKLE_FRAMEWORK).is_dir() and not (bundle / SPARKLE_FRAMEWORK).is_symlink()
    foreign = [name for name in libraries
               if not is_system_library(name) and not (embeds_sparkle and name == SPARKLE_LIBRARY)]
    if foreign:
        raise ValueError(f"the menu-bar app links libraries outside the operating system: {', '.join(foreign)}")
    system = [name for name in libraries if is_system_library(name)]
    component = {
        "type": "application", "name": "Cozy SOC menu-bar app",
        "version": "unstamped" if (version, build) == ("0.0.0", "0") else f"{version} ({build})",
        "description": "First-party Swift app from macos/CozySOCApp; links macOS system libraries"
                       + (" and the embedded Sparkle.framework" if SPARKLE_LIBRARY in libraries else ""),
        "properties": [{"name": "cozysoc:path", "value": MENU_APP_EXECUTABLE.as_posix()},
                       {"name": "cozysoc:controller-copy", "value": CONTROLLER_EXECUTABLE.as_posix()}]
                      + [{"name": "cozysoc:linked-library", "value": name} for name in libraries],
    }
    notice = (f"\n{'=' * 72}\nFirst-party: Cozy SOC menu-bar app ({MENU_APP_EXECUTABLE.as_posix()})\n{'=' * 72}\n"
              "Built from macos/CozySOCApp under the project license in LICENSE.txt. The executable\n"
              "contains no third-party code. It links these libraries provided by macOS:\n"
              + "".join(f"  {name}\n" for name in system)
              + ("and the embedded Sparkle.framework, whose notice follows.\n" if SPARKLE_LIBRARY in libraries else "")
              + f"The app also holds {CONTROLLER_EXECUTABLE.as_posix()}, a copy of the top-level\n"
              "cozysoc executable whose components are listed above.\n")
    return component, notice


def sparkle_component(bundle: pathlib.Path, package: pathlib.Path = PACKAGE) -> tuple[dict[str, object], str] | None:
    """Describe the Sparkle.framework the app embeds, as Package.resolved pins it."""
    framework = bundle / SPARKLE_FRAMEWORK
    if not framework.exists() and not framework.is_symlink():
        return None
    info_path = bundle / SPARKLE_INFO_PLIST
    real = framework / "Versions" / "B"
    if framework.is_symlink() or real.is_symlink() or not real.is_dir() or info_path.is_symlink() \
            or not info_path.is_file():
        raise ValueError("the macOS app's Sparkle.framework has no regular Versions/B/Resources/Info.plist")
    resolved = json.loads((package / "Package.resolved").read_text(encoding="utf-8"))
    pins = resolved.get("pins") if isinstance(resolved, dict) else None
    if not isinstance(pins, list) or len(pins) != 1 or not isinstance(pins[0], dict) \
            or pins[0].get("identity") != "sparkle" or pins[0].get("location") != SPARKLE_LOCATION:
        raise ValueError("Package.resolved must pin exactly one package, Sparkle")
    state = pins[0].get("state")
    version = state.get("version") if isinstance(state, dict) else None
    revision = state.get("revision") if isinstance(state, dict) else None
    if not isinstance(version, str) or not re.fullmatch(r"2\.[0-9]+\.[0-9]+", version) \
            or not isinstance(revision, str) or not re.fullmatch(r"[0-9a-f]{40}", revision):
        raise ValueError("Package.resolved does not pin a stable Sparkle 2 release by version and revision")
    info = plistlib.loads(info_path.read_bytes())
    build = info.get("CFBundleVersion")
    if info.get("CFBundleIdentifier") != "org.sparkle-project.Sparkle" \
            or info.get("CFBundleShortVersionString") != version or not isinstance(build, str):
        raise ValueError(f"the embedded Sparkle.framework is not Sparkle {version}, the release Package.resolved pins")
    # The checksum SwiftPM verified for the release archive, from Sparkle's own
    # Package.swift at the pinned revision.
    manifest = (package / ".build" / "checkouts" / "Sparkle" / "Package.swift").read_text(encoding="utf-8")
    checksums = re.findall(r'^let checksum = "([0-9a-f]{64})"$', manifest, re.MULTILINE)
    if len(checksums) != 1:
        raise ValueError("Sparkle's Package.swift does not name exactly one release archive checksum")
    license_path = package / ".build" / "artifacts" / "sparkle" / "Sparkle" / "LICENSE"
    if license_path.is_symlink() or not license_path.is_file():
        raise ValueError("the Sparkle release archive has no LICENSE")
    license_text = license_path.read_text(encoding="utf-8")
    if "Permission is hereby granted, free of charge" not in license_text:
        raise ValueError("the Sparkle LICENSE is not the MIT license it is published under")
    component = {
        "type": "framework", "name": "Sparkle", "version": version,
        "purl": f"pkg:swift/github.com/sparkle-project/Sparkle@{quote(version)}",
        "licenses": [{"expression": "MIT AND BSD-2-Clause AND Zlib"}],
        "hashes": [{"alg": "SHA-256", "content": checksums[0]}],
        "externalReferences": [{"type": "vcs", "url": SPARKLE_LOCATION}],
        "description": "Software update framework embedded in Cozy SOC.app (ADR 0012 section 4); "
                       "arm64 slice only, without its XPC services, headers or module maps, re-signed by the build",
        "properties": [{"name": "cozysoc:path", "value": SPARKLE_FRAMEWORK.as_posix()},
                       {"name": "cozysoc:source-revision", "value": revision},
                       {"name": "cozysoc:framework-build", "value": build},
                       {"name": "cozysoc:hash-subject",
                        "value": "Sparkle-for-Swift-Package-Manager.zip, the release archive SwiftPM verified"}],
    }
    notice = (f"\n{'=' * 72}\nSwift package: Sparkle {version} ({SPARKLE_FRAMEWORK.as_posix()})\n"
              f"Source: {SPARKLE_LOCATION} at {revision}\nSource file: LICENSE\n{'=' * 72}\n"
              f"{license_text.rstrip()}\n")
    return component, notice


def license_texts(directory: pathlib.Path) -> list[tuple[str, str]]:
    files = sorted(
        path for path in directory.iterdir()
        if path.is_file() and not path.is_symlink()
        and path.name.upper().startswith(("LICENSE", "COPYING", "NOTICE", "PATENTS"))
    )
    if not files:
        raise ValueError(f"dependency has no top-level license or notice: {directory.name}")
    return [(path.name, path.read_text(encoding="utf-8")) for path in files]


def bundle_identity(channel: str, version: str) -> tuple[str, str]:
    """Return the SBOM component name and the notices' subject for a build.

    COZYSOC_BUILD_CHANNEL=release, which scripts/release-macos.sh sets, names
    the release; every other build is the unsigned developer bundle.
    """
    if channel == "release":
        if not version:
            raise ValueError("a release build needs COZYSOC_VERSION")
        return "Cozy SOC", f"Cozy SOC {version}"
    if channel not in ("", "developer"):
        raise ValueError(f"COZYSOC_BUILD_CHANNEL must be developer or release, not {channel!r}")
    return "Cozy SOC unsigned developer bundle", "the unsigned Cozy SOC developer bundle"


def create(binary: pathlib.Path, lockfile: pathlib.Path, node_modules: pathlib.Path, bundle: pathlib.Path,
           channel: str = "developer", release_version: str = "") -> None:
    if not binary.is_file() or not bundle.is_dir() or binary.parent != bundle:
        raise ValueError("expected the built executable inside the bundle")
    # release_version, not version: the dependency loops below bind version.
    component_name, notices_subject = bundle_identity(channel, release_version)
    directories = go_module_directories()
    go_version, go_root = go_toolchain(binary)
    dependencies = [{"type": "library", "name": "Go standard library", "version": go_version}]
    notices = [f"Third-party notices for {notices_subject}.\n",
               "This lists the Go standard library and modules embedded in the executable, plus production npm packages for the browser UI. "
               "On macOS it also describes the first-party menu-bar app in Cozy SOC.app, which nests a copy of the same executable as its controller, "
               "and the Sparkle updater framework the app embeds.\n"]
    for filename, content in license_texts(go_root):
        notices.append(f"\n{'=' * 72}\nGo standard library: {go_version}\nSource file: {filename}\n{'=' * 72}\n{content.rstrip()}\n")
    for name, version in go_binary_modules(binary):
        directory = directories.get((name, version))
        if directory is None:
            raise ValueError(f"Go module source is unavailable: {name}@{version}")
        dependencies.append({"type": "library", "name": name, "version": version,
                             "purl": f"pkg:golang/{quote(name, safe='/')}@{quote(version)}"})
        for filename, content in license_texts(directory):
            notices.append(f"\n{'=' * 72}\nGo module: {name}@{version}\nSource file: {filename}\n{'=' * 72}\n{content.rstrip()}\n")
    for name, version, directory in npm_runtime_packages(lockfile, node_modules):
        dependencies.append({"type": "library", "name": name, "version": version,
                             "purl": f"pkg:npm/{quote(name, safe='/')}@{quote(version)}"})
        for filename, content in license_texts(directory):
            notices.append(f"\n{'=' * 72}\nnpm package: {name}@{version}\nSource file: {filename}\n{'=' * 72}\n{content.rstrip()}\n")
    menu_app = menu_app_component(bundle)
    if menu_app is not None:
        dependencies.append(menu_app[0])
        notices.append(menu_app[1])
        sparkle = sparkle_component(bundle)
        if sparkle is None:
            raise ValueError("the macOS app does not embed Sparkle.framework")
        dependencies.append(sparkle[0])
        notices.append(sparkle[1])
    sbom ={"bomFormat": "CycloneDX", "specVersion": "1.6", "version": 1,
            "metadata": {"component": {"type": "application", "name": component_name,
                                       **({"version": release_version} if channel == "release" else {})}},
            "components": dependencies}
    (bundle / "SBOM.json").write_text(json.dumps(sbom, indent=2) + "\n", encoding="utf-8")
    (bundle / "THIRD-PARTY-NOTICES.txt").write_text("".join(notices), encoding="utf-8")


def main() -> int:
    if len(sys.argv) != 5:
        print(f"usage: {sys.argv[0]} BINARY PACKAGE_LOCK NODE_MODULES BUNDLE", file=sys.stderr)
        return 2
    try:
        create(*(pathlib.Path(value) for value in sys.argv[1:]),
               channel=os.environ.get("COZYSOC_BUILD_CHANNEL", ""), release_version=os.environ.get("COZYSOC_VERSION", ""))
    except (OSError, ValueError, KeyError, subprocess.CalledProcessError) as error:
        print(f"developer bundle metadata failed: {error}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
