#!/usr/bin/env python3
"""Create or verify the unsigned developer bundle's file inventory."""

import hashlib
import json
import os
import pathlib
import sys

MANIFEST = "CHECKSUMS.json"
MAX_MANIFEST_BYTES = 1024 * 1024
# Version 2 also records the symlinks of Sparkle.framework's standard layout.
SCHEMA_VERSION = 2
REQUIRED_FILES = {
    "cozysoc", "BUILD-INFO.txt", "LICENSE.txt", "SBOM.json",
    "THIRD-PARTY-NOTICES.txt", "ui/dist/index.html",
}
# A macOS bundle's Cozy SOC.app must be complete if it is present at all.
APP_PREFIX = "Cozy SOC.app/"
CONTROLLER_APP = "Contents/Helpers/Cozy SOC Controller.app/"
SPARKLE = "Contents/Frameworks/Sparkle.framework/"
REQUIRED_APP_FILES = {APP_PREFIX + path for path in (
    "Contents/Info.plist", "Contents/MacOS/Cozy SOC",
    "Contents/Library/LaunchAgents/com.cozysoc.controller.plist",
    "Contents/_CodeSignature/CodeResources",
    CONTROLLER_APP + "Contents/Info.plist", CONTROLLER_APP + "Contents/MacOS/cozysoc",
    CONTROLLER_APP + "Contents/_CodeSignature/CodeResources",
    SPARKLE + "Versions/B/Sparkle", SPARKLE + "Versions/B/Autoupdate",
    SPARKLE + "Versions/B/Resources/Info.plist", SPARKLE + "Versions/B/_CodeSignature/CodeResources",
    SPARKLE + "Versions/B/Updater.app/Contents/Info.plist",
    SPARKLE + "Versions/B/Updater.app/Contents/MacOS/Updater",
    SPARKLE + "Versions/B/Updater.app/Contents/_CodeSignature/CodeResources",
)}
# The only symlinks a bundle may hold, each with exactly this target: the
# standard layout of Sparkle.framework that scripts/make-macos-app.sh embeds.
APP_SYMLINKS = {APP_PREFIX + SPARKLE + path: target for path, target in (
    ("Versions/Current", "B"),
    ("Autoupdate", "Versions/Current/Autoupdate"),
    ("Resources", "Versions/Current/Resources"),
    ("Sparkle", "Versions/Current/Sparkle"),
    ("Updater.app", "Versions/Current/Updater.app"),
)}
# The controller runs only as the main executable of its own app; a copy in the
# outer app's Contents/MacOS, as an earlier layout had, is refused. Sparkle's
# XPC services, which only a sandboxed app uses, are not shipped.
FORBIDDEN_APP_FILES = {APP_PREFIX + "Contents/MacOS/cozysoc"}
FORBIDDEN_APP_PREFIXES = (APP_PREFIX + SPARKLE + "Versions/B/XPCServices/",)


def inventory(root: pathlib.Path) -> list[dict[str, object]]:
    if root.is_symlink() or not root.is_dir():
        raise ValueError("bundle root must be a regular directory")
    files = []
    links = {}
    pending = [root]
    while pending:
        directory = pending.pop()
        for path in directory.iterdir():
            relative = path.relative_to(root).as_posix()
            if path.is_symlink():
                # Recorded by target and never followed.
                target = os.readlink(path)
                if APP_SYMLINKS.get(relative) != target:
                    raise ValueError("bundle contains a symlink outside Sparkle.framework's standard layout")
                links[relative] = target
            elif path.is_dir():
                pending.append(path)
            elif path.is_file():
                if relative == MANIFEST:
                    continue
                digest = hashlib.sha256()
                size = 0
                with path.open("rb") as source:
                    while block := source.read(65536):
                        digest.update(block)
                        size += len(block)
                files.append({"path": relative, "size": size, "sha256": digest.hexdigest()})
            else:
                raise ValueError("bundle contains a non-file entry")
    files.extend({"path": path, "symlink": target} for path, target in links.items())
    files.sort(key=lambda item: item["path"])
    if not files or len(files) > 10000:
        raise ValueError("bundle file count is invalid")
    paths = {item["path"] for item in files}
    if not REQUIRED_FILES.issubset(paths):
        raise ValueError("bundle is missing required files")
    if any(path.startswith(APP_PREFIX) for path in paths) and (
            not REQUIRED_APP_FILES.issubset(paths) or links != APP_SYMLINKS):
        raise ValueError("bundle has an incomplete Cozy SOC.app")
    if paths & FORBIDDEN_APP_FILES:
        raise ValueError("bundle has a controller outside Cozy SOC Controller.app")
    if any(path.startswith(FORBIDDEN_APP_PREFIXES) for path in paths):
        raise ValueError("bundle has Sparkle's XPC services, which the app does not ship")
    return files


def expected_manifest(root: pathlib.Path) -> dict[str, object]:
    return {"schema_version": SCHEMA_VERSION, "algorithm": "sha256", "files": inventory(root)}


def create(root: pathlib.Path) -> None:
    manifest = root / MANIFEST
    if manifest.exists() or manifest.is_symlink():
        raise ValueError("checksum manifest already exists")
    encoded = (json.dumps(expected_manifest(root), indent=2) + "\n").encode("utf-8")
    if len(encoded) > MAX_MANIFEST_BYTES:
        raise ValueError("checksum manifest exceeds size limit")
    with manifest.open("xb") as destination:
        destination.write(encoded)


def verify(root: pathlib.Path) -> None:
    manifest = root / MANIFEST
    if manifest.is_symlink() or not manifest.is_file():
        raise ValueError("checksum manifest is missing or invalid")
    with manifest.open("rb") as source:
        encoded = source.read(MAX_MANIFEST_BYTES + 1)
    if len(encoded) > MAX_MANIFEST_BYTES:
        raise ValueError("checksum manifest exceeds size limit")
    try:
        recorded = json.loads(encoded)
    except (UnicodeDecodeError, json.JSONDecodeError) as error:
        raise ValueError("checksum manifest is corrupt") from error
    if recorded != expected_manifest(root):
        raise ValueError("bundle files do not match checksum manifest")


def main() -> int:
    if len(sys.argv) != 3 or sys.argv[1] not in ("create", "verify"):
        print(f"usage: {sys.argv[0]} create|verify BUNDLE_DIRECTORY", file=sys.stderr)
        return 2
    try:
        if sys.argv[1] == "create":
            create(pathlib.Path(sys.argv[2]))
        else:
            verify(pathlib.Path(sys.argv[2]))
    except (OSError, ValueError) as error:
        print(f"developer bundle checksum check failed: {error}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
