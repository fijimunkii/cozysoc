#!/usr/bin/env python3
"""Inventory shipped developer-bundle dependencies and copy their notices."""

import json
import pathlib
import plistlib
import posixpath
import subprocess
import sys
from urllib.parse import quote

MENU_APP = pathlib.PurePosixPath("Cozy SOC.app")
MENU_APP_EXECUTABLE = MENU_APP / "Contents" / "MacOS" / "Cozy SOC"
# The nested controller app's main executable, a copy of the top-level cozysoc
# that the Go entries describe.
CONTROLLER_EXECUTABLE = MENU_APP / "Contents" / "Helpers" / "Cozy SOC Controller.app" / "Contents" / "MacOS" / "cozysoc"
# The menu-bar app may link only libraries the operating system provides,
# including the Swift runtime in /usr/lib/swift.
SYSTEM_LIBRARY_PREFIXES = ("/System/Library/Frameworks/", "/usr/lib/")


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
    foreign = [name for name in libraries if not is_system_library(name)]
    if foreign:
        raise ValueError(f"the menu-bar app links libraries outside the operating system: {', '.join(foreign)}")
    component = {
        "type": "application", "name": "Cozy SOC menu-bar app",
        "version": "unstamped" if (version, build) == ("0.0.0", "0") else f"{version} ({build})",
        "description": "First-party Swift app from macos/CozySOCApp; links only macOS system libraries",
        "properties": [{"name": "cozysoc:path", "value": MENU_APP_EXECUTABLE.as_posix()},
                       {"name": "cozysoc:controller-copy", "value": CONTROLLER_EXECUTABLE.as_posix()}]
                      + [{"name": "cozysoc:linked-library", "value": name} for name in libraries],
    }
    notice = (f"\n{'=' * 72}\nFirst-party: Cozy SOC menu-bar app ({MENU_APP_EXECUTABLE.as_posix()})\n{'=' * 72}\n"
              "Built from macos/CozySOCApp under the project license in LICENSE.txt. The executable\n"
              "contains no third-party code and links only these libraries provided by macOS:\n"
              + "".join(f"  {name}\n" for name in libraries)
              + f"The app also holds {CONTROLLER_EXECUTABLE.as_posix()}, a copy of the top-level\n"
              "cozysoc executable whose components are listed above.\n")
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


def create(binary: pathlib.Path, lockfile: pathlib.Path, node_modules: pathlib.Path, bundle: pathlib.Path) -> None:
    if not binary.is_file() or not bundle.is_dir() or binary.parent != bundle:
        raise ValueError("expected the built executable inside the bundle")
    directories = go_module_directories()
    go_version, go_root = go_toolchain(binary)
    dependencies = [{"type": "library", "name": "Go standard library", "version": go_version}]
    notices = ["Third-party notices for the unsigned Cozy SOC developer bundle.\n",
               "This lists the Go standard library and modules embedded in the executable, plus production npm packages for the browser UI. "
               "On macOS it also describes the first-party menu-bar app in Cozy SOC.app, which nests a copy of the same executable as its controller.\n"]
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
    sbom = {"bomFormat": "CycloneDX", "specVersion": "1.6", "version": 1,
            "metadata": {"component": {"type": "application", "name": "Cozy SOC unsigned developer bundle"}},
            "components": dependencies}
    (bundle / "SBOM.json").write_text(json.dumps(sbom, indent=2) + "\n", encoding="utf-8")
    (bundle / "THIRD-PARTY-NOTICES.txt").write_text("".join(notices), encoding="utf-8")


def main() -> int:
    if len(sys.argv) != 5:
        print(f"usage: {sys.argv[0]} BINARY PACKAGE_LOCK NODE_MODULES BUNDLE", file=sys.stderr)
        return 2
    try:
        create(*(pathlib.Path(value) for value in sys.argv[1:]))
    except (OSError, ValueError, KeyError, subprocess.CalledProcessError) as error:
        print(f"developer bundle metadata failed: {error}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
