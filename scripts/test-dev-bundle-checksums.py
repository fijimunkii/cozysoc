#!/usr/bin/env python3
"""Regression checks for the unsigned developer bundle inventory."""

import os
import pathlib
import subprocess
import sys
import tempfile
import unittest

CHECKER = pathlib.Path(__file__).with_name("dev-bundle-checksums.py")
CONTROLLER = "Helpers/Cozy SOC Controller.app/Contents/"
SPARKLE = "Frameworks/Sparkle.framework/"
# Relative to Cozy SOC.app/Contents.
APP_FILES = [
    "Info.plist", "MacOS/Cozy SOC",
    "Library/LaunchAgents/com.cozysoc.controller.plist", "_CodeSignature/CodeResources",
    CONTROLLER + "Info.plist", CONTROLLER + "MacOS/cozysoc", CONTROLLER + "_CodeSignature/CodeResources",
    SPARKLE + "Versions/B/Sparkle", SPARKLE + "Versions/B/Autoupdate",
    SPARKLE + "Versions/B/Resources/Info.plist", SPARKLE + "Versions/B/_CodeSignature/CodeResources",
    SPARKLE + "Versions/B/Updater.app/Contents/Info.plist",
    SPARKLE + "Versions/B/Updater.app/Contents/MacOS/Updater",
    SPARKLE + "Versions/B/Updater.app/Contents/_CodeSignature/CodeResources",
]
SPARKLE_LINKS = {
    "Versions/Current": "B",
    "Autoupdate": "Versions/Current/Autoupdate",
    "Resources": "Versions/Current/Resources",
    "Sparkle": "Versions/Current/Sparkle",
    "Updater.app": "Versions/Current/Updater.app",
}


class BundleChecksumTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = pathlib.Path(self.temp.name) / "bundle"
        (self.root / "ui" / "dist").mkdir(parents=True)
        (self.root / "cozysoc").write_bytes(b"executable")
        (self.root / "BUILD-INFO.txt").write_text("unsigned developer bundle\n")
        (self.root / "LICENSE.txt").write_text("first-party license\n")
        (self.root / "SBOM.json").write_text("{}\n")
        (self.root / "THIRD-PARTY-NOTICES.txt").write_text("notices\n")
        (self.root / "ui" / "dist" / "index.html").write_text("<html></html>\n")
        self.contents = self.root / "Cozy SOC.app" / "Contents"
        self.sparkle = self.contents / SPARKLE

    def run_checker(self, operation):
        return subprocess.run(
            [sys.executable, str(CHECKER), operation, str(self.root)],
            capture_output=True, text=True, check=False,
        )

    def add_app(self):
        for relative in APP_FILES:
            (self.contents / relative).parent.mkdir(parents=True, exist_ok=True)
            (self.contents / relative).write_bytes(relative.encode())
        for link, target in SPARKLE_LINKS.items():
            os.symlink(target, self.sparkle / link)

    def assert_create_refused(self, message):
        result = self.run_checker("create")
        self.assertNotEqual(result.returncode, 0, message)
        self.assertFalse((self.root / "CHECKSUMS.json").exists(), message)

    def test_create_and_verify(self):
        self.assertEqual(self.run_checker("create").returncode, 0)
        self.assertEqual(self.run_checker("verify").returncode, 0)
        self.assertNotEqual(self.run_checker("create").returncode, 0)

    def test_incomplete_bundle_cannot_get_a_manifest(self):
        (self.root / "ui" / "dist" / "index.html").unlink()
        self.assert_create_refused("missing UI")

    def test_macos_app_must_be_complete(self):
        self.add_app()
        (self.contents / "MacOS" / "Cozy SOC").unlink()
        self.assert_create_refused("missing menu app")
        (self.contents / "MacOS" / "Cozy SOC").write_bytes(b"menu app")
        self.assertEqual(self.run_checker("create").returncode, 0)
        self.assertEqual(self.run_checker("verify").returncode, 0)
        (self.contents / "MacOS" / "Cozy SOC").write_bytes(b"tampered")
        self.assertNotEqual(self.run_checker("verify").returncode, 0)

    def test_macos_app_needs_its_nested_controller_app(self):
        self.add_app()
        for relative in APP_FILES[4:7]:
            (self.contents / relative).unlink()
            self.assert_create_refused(relative)
            (self.contents / relative).write_bytes(relative.encode())
        # The earlier layout's controller beside the menu app is refused.
        (self.contents / "MacOS" / "cozysoc").write_bytes(b"controller")
        self.assert_create_refused("controller beside the menu app")
        (self.contents / "MacOS" / "cozysoc").unlink()
        self.assertEqual(self.run_checker("create").returncode, 0)
        self.assertEqual(self.run_checker("verify").returncode, 0)

    def test_macos_app_needs_sparkle_in_its_standard_layout(self):
        self.add_app()
        for relative in APP_FILES[7:]:
            (self.contents / relative).unlink()
            self.assert_create_refused(relative)
            (self.contents / relative).write_bytes(relative.encode())
        for link, target in SPARKLE_LINKS.items():
            (self.sparkle / link).unlink()
            self.assert_create_refused("missing link " + link)
            os.symlink("Versions/B/" + link if link != "Versions/Current" else "A", self.sparkle / link)
            self.assert_create_refused("retargeted link " + link)
            (self.sparkle / link).unlink()
            os.symlink(target, self.sparkle / link)
        self.assertEqual(self.run_checker("create").returncode, 0)
        self.assertEqual(self.run_checker("verify").returncode, 0)
        manifest = (self.root / "CHECKSUMS.json").read_text()
        self.assertIn('"symlink": "Versions/Current/Updater.app"', manifest)
        # A link swapped for another target after the manifest was written.
        (self.sparkle / "Resources").unlink()
        os.symlink("Versions/B/Resources", self.sparkle / "Resources")
        self.assertNotEqual(self.run_checker("verify").returncode, 0)

    def test_other_symlinks_and_xpc_services_are_refused(self):
        self.add_app()
        for place in (self.root / "link", self.contents / "Resources-link", self.sparkle / "Versions" / "B" / "Extra"):
            place.parent.mkdir(parents=True, exist_ok=True)
            os.symlink("Versions/Current/Sparkle", place)
            self.assert_create_refused(str(place))
            place.unlink()
        downloader = self.sparkle / "Versions" / "B" / "XPCServices" / "Downloader.xpc" / "Contents" / "Info.plist"
        downloader.parent.mkdir(parents=True)
        downloader.write_bytes(b"xpc")
        self.assert_create_refused("XPC service")
        os.symlink("Versions/Current/XPCServices", self.sparkle / "XPCServices")
        self.assert_create_refused("XPC service link")

    def test_changed_missing_and_extra_files_fail(self):
        self.assertEqual(self.run_checker("create").returncode, 0)
        executable = self.root / "cozysoc"
        executable.write_bytes(b"tampered")
        self.assertNotEqual(self.run_checker("verify").returncode, 0)
        executable.write_bytes(b"executable")
        executable.unlink()
        self.assertNotEqual(self.run_checker("verify").returncode, 0)
        executable.write_bytes(b"executable")
        (self.root / "extra").write_bytes(b"unexpected")
        self.assertNotEqual(self.run_checker("verify").returncode, 0)

    def test_corrupt_manifest_and_symlink_fail(self):
        self.assertEqual(self.run_checker("create").returncode, 0)
        manifest = self.root / "CHECKSUMS.json"
        manifest.write_text("{")
        self.assertNotEqual(self.run_checker("verify").returncode, 0)
        manifest.unlink()
        self.assertEqual(self.run_checker("create").returncode, 0)
        original = manifest.read_text()
        self.assertIn('"schema_version": 2', original)
        manifest.write_text(original.replace('"schema_version": 2', '"schema_version": 3'))
        self.assertNotEqual(self.run_checker("verify").returncode, 0)
        manifest.write_text(original)
        (self.root / "link").symlink_to(self.root / "cozysoc")
        self.assertNotEqual(self.run_checker("verify").returncode, 0)


if __name__ == "__main__":
    unittest.main()
