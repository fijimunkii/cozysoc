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
    def test_release_channel_names_the_release_and_others_stay_developer(self):
        self.assertEqual(metadata.bundle_identity("release", "0.1.1"), ("Cozy SOC", "Cozy SOC 0.1.1"))
        for channel in ("", "developer"):
            self.assertEqual(metadata.bundle_identity(channel, "0.1.1"),
                             ("Cozy SOC unsigned developer bundle", "the unsigned Cozy SOC developer bundle"))
        with self.assertRaisesRegex(ValueError, "needs COZYSOC_VERSION"):
            metadata.bundle_identity("release", "")
        with self.assertRaisesRegex(ValueError, "developer or release"):
            metadata.bundle_identity("Release", "0.1.1")

    def test_release_sbom_carries_the_release_version_not_a_dependency_version(self):
        with tempfile.TemporaryDirectory() as directory:
            bundle = pathlib.Path(directory)
            binary = bundle / "cozysoc"
            binary.write_bytes(b"binary")
            with mock.patch.object(metadata, "go_module_directories", return_value={("example.com/mod", "v9.9.9"): bundle}), \
                    mock.patch.object(metadata, "go_toolchain", return_value=("go1.27.4", bundle)), \
                    mock.patch.object(metadata, "go_binary_modules", return_value=[("example.com/mod", "v9.9.9")]), \
                    mock.patch.object(metadata, "npm_runtime_packages", return_value=[("scheduler", "0.27.0", bundle)]), \
                    mock.patch.object(metadata, "license_texts", return_value=[("LICENSE", "text")]), \
                    mock.patch.object(metadata, "menu_app_component", return_value=None):
                metadata.create(binary, bundle / "package-lock.json", bundle, bundle, channel="release", release_version="0.1.1")
            sbom = json.loads((bundle / "SBOM.json").read_text())
            self.assertEqual(sbom["metadata"]["component"], {"type": "application", "name": "Cozy SOC", "version": "0.1.1"})
            self.assertTrue((bundle / "THIRD-PARTY-NOTICES.txt").read_text().startswith("Third-party notices for Cozy SOC 0.1.1.\n"))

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

            # With Sparkle.framework embedded, exactly its library is allowed.
            (bundle / metadata.SPARKLE_FRAMEWORK).mkdir(parents=True)
            with mock.patch.object(metadata.subprocess, "run",
                                   return_value=otool(*system, metadata.SPARKLE_LIBRARY)):
                component, notice = metadata.menu_app_component(bundle)
            self.assertIn("Sparkle.framework", component["description"])
            self.assertIn("Sparkle.framework, whose notice follows", notice)
            for foreign in ("@rpath/Other.framework/Versions/A/Other", "@rpath/Sparkle.framework/Versions/A/Sparkle",
                            "@executable_path/../Frameworks/Sparkle.framework/Versions/B/Sparkle"):
                with mock.patch.object(metadata.subprocess, "run", return_value=otool(*system, foreign)):
                    with self.assertRaisesRegex(ValueError, "outside the operating system"):
                        metadata.menu_app_component(bundle)

    def sparkle_fixture(self, root: pathlib.Path, version="2.10.1"):
        bundle, package = root / "bundle", root / "package"
        info = bundle / metadata.SPARKLE_INFO_PLIST
        info.parent.mkdir(parents=True)
        info.write_bytes(metadata.plistlib.dumps({"CFBundleIdentifier": "org.sparkle-project.Sparkle",
                                                  "CFBundleShortVersionString": version, "CFBundleVersion": "2065"}))
        package.mkdir()
        (package / "Package.resolved").write_text(json.dumps({"pins": [{
            "identity": "sparkle", "kind": "remoteSourceControl", "location": metadata.SPARKLE_LOCATION,
            "state": {"revision": "ab" * 20, "version": "2.10.1"}}], "version": 3}))
        checkout = package / ".build" / "checkouts" / "Sparkle"
        checkout.mkdir(parents=True)
        (checkout / "Package.swift").write_text('let version = "2.10.1"\nlet checksum = "' + "4c" * 32 + '"\n')
        artifact = package / ".build" / "artifacts" / "sparkle" / "Sparkle"
        artifact.mkdir(parents=True)
        (artifact / "LICENSE").write_text("Copyright (c) Sparkle authors.\n\nPermission is hereby granted, free of charge, ...\n")
        return bundle, package

    def test_sparkle_is_listed_with_its_pinned_version_checksum_and_license(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = pathlib.Path(temporary)
            self.assertIsNone(metadata.sparkle_component(root, root))
            bundle, package = self.sparkle_fixture(root)
            component, notice = metadata.sparkle_component(bundle, package)
            self.assertEqual(component["name"], "Sparkle")
            self.assertEqual(component["version"], "2.10.1")
            self.assertEqual(component["purl"], "pkg:swift/github.com/sparkle-project/Sparkle@2.10.1")
            self.assertEqual(component["licenses"], [{"expression": "MIT AND BSD-2-Clause AND Zlib"}])
            self.assertEqual(component["hashes"], [{"alg": "SHA-256", "content": "4c" * 32}])
            self.assertIn({"name": "cozysoc:source-revision", "value": "ab" * 20}, component["properties"])
            self.assertIn({"name": "cozysoc:framework-build", "value": "2065"}, component["properties"])
            self.assertIn("Swift package: Sparkle 2.10.1", notice)
            self.assertIn("Permission is hereby granted", notice)

    def test_sparkle_mismatches_fail_closed(self):
        with tempfile.TemporaryDirectory() as temporary:
            bundle, package = self.sparkle_fixture(pathlib.Path(temporary), version="2.9.6")
            with self.assertRaisesRegex(ValueError, "not Sparkle 2.10.1"):
                metadata.sparkle_component(bundle, package)
        for name, change, message in (
            ("beta pin", lambda p: (p / "Package.resolved").write_text(
                (p / "Package.resolved").read_text().replace('"2.10.1"', '"2.11.0-beta.1"')), "stable Sparkle 2"),
            ("second pin", lambda p: (p / "Package.resolved").write_text(json.dumps({"pins": [{}, {}]})), "exactly one"),
            ("no checksum", lambda p: (p / ".build/checkouts/Sparkle/Package.swift").write_text("let x = 1\n"), "checksum"),
            ("no license", lambda p: (p / ".build/artifacts/sparkle/Sparkle/LICENSE").unlink(), "no LICENSE"),
            ("other license", lambda p: (p / ".build/artifacts/sparkle/Sparkle/LICENSE").write_text("GPL\n"), "MIT"),
        ):
            with tempfile.TemporaryDirectory() as temporary:
                bundle, package = self.sparkle_fixture(pathlib.Path(temporary))
                change(package)
                with self.assertRaisesRegex(ValueError, message, msg=name):
                    metadata.sparkle_component(bundle, package)


if __name__ == "__main__":
    unittest.main()
