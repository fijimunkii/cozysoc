#!/usr/bin/env python3
"""Regression checks for shipped dependency and notice selection."""

import importlib.util
import json
import pathlib
import tempfile
import unittest
from types import SimpleNamespace
from unittest import mock

SCRIPT = pathlib.Path(__file__).with_name("dev-bundle-metadata.py")
SPEC = importlib.util.spec_from_file_location("bundle_metadata", SCRIPT)
metadata = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(metadata)


class BundleMetadataTests(unittest.TestCase):
    def test_rejects_toolchain_that_did_not_build_the_binary(self):
        with mock.patch.object(metadata.subprocess, "run", side_effect=[
            SimpleNamespace(stdout="go1.27.1\n/tmp/go\n"),
            SimpleNamespace(stdout="/tmp/cozysoc: go1.26.9\n"),
        ]):
            with self.assertRaisesRegex(ValueError, "does not match"):
                metadata.go_toolchain(pathlib.Path("/tmp/cozysoc"))

    def test_npm_runtime_graph_excludes_build_tools(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = pathlib.Path(temporary)
            lock = root / "package-lock.json"
            lock.write_text(json.dumps({"lockfileVersion": 3, "packages": {
                "": {"dependencies": {"react": "1", "react-dom": "1"}, "devDependencies": {"vite": "1"}},
                "node_modules/react": {"version": "1"},
                "node_modules/react-dom": {"version": "1", "dependencies": {"scheduler": "1"}},
                "node_modules/scheduler": {"version": "1"},
                "node_modules/vite": {"version": "1"},
            }}))
            for name in ("react", "react-dom", "scheduler", "vite"):
                (root / "node_modules" / name).mkdir(parents=True)
            packages = metadata.npm_runtime_packages(lock, root / "node_modules")
            self.assertEqual([name for name, _, _ in packages], ["react", "react-dom", "scheduler"])

    def test_missing_runtime_package_and_license_fail_closed(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = pathlib.Path(temporary)
            lock = root / "package-lock.json"
            lock.write_text(json.dumps({"lockfileVersion": 3, "packages": {
                "": {"dependencies": {"react": "1"}},
                "node_modules/react": {"version": "1"},
            }}))
            with self.assertRaisesRegex(ValueError, "not installed"):
                metadata.npm_runtime_packages(lock, root / "node_modules")
            package = root / "node_modules" / "react"
            package.mkdir(parents=True)
            with self.assertRaisesRegex(ValueError, "no top-level license"):
                metadata.license_texts(package)
            (package / "LICENSE").write_text("MIT\n")
            (package / "PATENTS").write_text("Patent grant\n")
            self.assertEqual(metadata.license_texts(package), [("LICENSE", "MIT\n"), ("PATENTS", "Patent grant\n")])

    def test_menu_app_is_first_party_and_links_only_system_libraries(self):
        with tempfile.TemporaryDirectory() as temporary:
            bundle = pathlib.Path(temporary)
            self.assertIsNone(metadata.menu_app_component(bundle))
            contents = bundle / "Cozy SOC.app" / "Contents"
            (contents / "MacOS").mkdir(parents=True)
            executable = contents / "MacOS" / "Cozy SOC"
            with self.assertRaisesRegex(ValueError, "no regular menu-bar executable"):
                metadata.menu_app_component(bundle)
            executable.write_bytes(b"menu app")
            (contents / "Info.plist").write_bytes(metadata.plistlib.dumps(
                {"CFBundleShortVersionString": "0.1.0", "CFBundleVersion": "1"}))
            with self.assertRaisesRegex(ValueError, "no regular controller"):
                metadata.menu_app_component(bundle)
            controller = contents / "Helpers" / "Cozy SOC Controller.app" / "Contents" / "MacOS" / "cozysoc"
            controller.parent.mkdir(parents=True)
            controller.symlink_to(executable)
            with self.assertRaisesRegex(ValueError, "no regular controller"):
                metadata.menu_app_component(bundle)
            controller.unlink()
            controller.write_bytes(b"controller")

            def otool(*libraries):
                lines = [f"{executable}:"] + [f"\t{name} (compatibility version 1.0.0, current version 1.0.0)" for name in libraries]
                return SimpleNamespace(stdout="\n".join(lines) + "\n")

            system = ["/System/Library/Frameworks/AppKit.framework/Versions/C/AppKit", "/usr/lib/libSystem.B.dylib",
                      "/usr/lib/swift/libswiftCore.dylib"]
            with mock.patch.object(metadata.subprocess, "run", return_value=otool(*system)):
                component, notice = metadata.menu_app_component(bundle)
            self.assertEqual(component["type"], "application")
            self.assertEqual(component["version"], "0.1.0 (1)")
            self.assertIn("First-party", component["description"])
            self.assertIn({"name": "cozysoc:path", "value": "Cozy SOC.app/Contents/MacOS/Cozy SOC"}, component["properties"])
            self.assertIn({"name": "cozysoc:controller-copy",
                           "value": "Cozy SOC.app/Contents/Helpers/Cozy SOC Controller.app/Contents/MacOS/cozysoc"},
                          component["properties"])
            self.assertIn("/usr/lib/swift/libswiftCore.dylib", notice)
            for foreign in ("@rpath/Sparkle.framework/Versions/B/Sparkle", "/opt/homebrew/lib/libfoo.dylib",
                            "/System/Library/PrivateFrameworks/Foo.framework/Foo",
                            "/usr/lib/../../opt/homebrew/lib/libfoo.dylib",
                            "/System/Library/Frameworks/../../../Users/me/Foo.framework/Foo",
                            "/usr/lib/./swift/libswiftCore.dylib", "/usr/lib//libfoo.dylib"):
                with mock.patch.object(metadata.subprocess, "run", return_value=otool(*system, foreign)):
                    with self.assertRaisesRegex(ValueError, "outside the operating system"):
                        metadata.menu_app_component(bundle)
            with mock.patch.object(metadata.subprocess, "run", return_value=SimpleNamespace(stdout="garbage\n")):
                with self.assertRaisesRegex(ValueError, "unexpected otool output"):
                    metadata.menu_app_component(bundle)


if __name__ == "__main__":
    unittest.main()
