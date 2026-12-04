"""Hermetic tests for Android helper build-tool discovery; no SDK downloads."""
import importlib.util
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location('baiz_android_build', ROOT / 'android-capture' / 'build.py')
build = importlib.util.module_from_spec(spec)
spec.loader.exec_module(build)


class ToolchainDiscoveryTests(unittest.TestCase):
    def test_installed_tools_are_discovered_for_each_host(self):
        for system, suffix in [('Windows', '.exe'), ('Darwin', '')]:
            with self.subTest(system=system), tempfile.TemporaryDirectory() as temporary:
                sdk = Path(temporary)
                paths = ['platforms/android-35/android.jar',
                         'build-tools/35.0.0/aapt2' + suffix,
                         'build-tools/35.0.0/zipalign' + suffix,
                         'build-tools/35.0.0/lib/d8.jar',
                         'build-tools/35.0.0/lib/apksigner.jar']
                for item in paths:
                    path = sdk / item
                    path.parent.mkdir(parents=True, exist_ok=True)
                    path.write_bytes(b'fixture')
                android, tools = build.installed_toolchain(sdk, system)
                self.assertEqual(android, sdk / paths[0])
                self.assertEqual(tools, sdk / 'build-tools/35.0.0')

    def test_incomplete_sdk_is_not_used(self):
        with tempfile.TemporaryDirectory() as temporary:
            self.assertIsNone(build.installed_toolchain(Path(temporary), 'Windows'))

    def test_windows_sdk_and_jdk_paths_with_spaces(self):
        with tempfile.TemporaryDirectory(prefix='Baiz tools ') as temporary:
            root = Path(temporary)
            jdk = root / 'JDK folder'
            for name in ('java.exe', 'javac.exe', 'keytool.exe'):
                path = jdk / 'bin' / name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_bytes(b'fixture')
            with patch.dict('os.environ', {'JAVA_HOME': str(jdk), 'ANDROID_HOME': str(root / 'Android SDK')}, clear=True):
                self.assertEqual(build.sdk_root('Windows'), root / 'Android SDK')
                java, javac, keytool = build.java_executables('Windows')
                self.assertEqual([java.name, javac.name, keytool.name], ['java.exe', 'javac.exe', 'keytool.exe'])

    def test_incomplete_jdk_fails_before_build(self):
        with tempfile.TemporaryDirectory() as temporary, patch.dict('os.environ', {'JAVA_HOME': temporary}, clear=True):
            with self.assertRaisesRegex(SystemExit, 'JDK'):
                build.java_executables('Windows')


if __name__ == '__main__':
    unittest.main()
