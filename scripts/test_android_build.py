"""Hermetic tests for Android helper build-tool discovery; no SDK downloads."""
import importlib.util
from pathlib import Path
import secrets
import subprocess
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


class SigningTests(unittest.TestCase):
    def test_key_is_generated_once_and_the_secret_stays_out_of_argv(self):
        password = secrets.token_urlsafe(24)
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            key = root / 'capture-signing.p12'
            result = root / 'output.apk'

            def fake_run(*args, env=None):
                self.assertNotIn(password, args)
                if '-genkeypair' in args:
                    self.assertEqual(env[build.SIGNING_PASSWORD], password)
                    self.assertIn('-storepass:env', args)
                    staged = args[args.index('-keystore') + 1]
                    staged.write_bytes(b'fixture identity')
                elif 'sign' in args:
                    self.assertEqual(env[build.SIGNING_PASSWORD], password)
                    self.assertIn('env:' + build.SIGNING_PASSWORD, args)
                    self.assertEqual(args[args.index('--ks') + 1], key)
                    args[args.index('--out') + 1].write_bytes(b'signed fixture')

            with patch.object(build, 'CACHE', root), patch.dict('os.environ', {build.SIGNING_PASSWORD: password}), patch.object(build, 'run', side_effect=fake_run) as run:
                build.sign_apk('java', 'keytool', 'signer.jar', root / 'in.apk', result)
                build.sign_apk('java', 'keytool', 'signer.jar', root / 'in.apk', result, allow_create=False)
                self.assertEqual(sum('-genkeypair' in call.args for call in run.call_args_list), 1)
            self.assertEqual(key.read_bytes(), b'fixture identity')
            self.assertEqual(result.read_bytes(), b'signed fixture')

    def test_failed_signing_preserves_existing_identity_and_apk(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            key = root / 'capture-signing.p12'
            apk = root / 'output.apk'
            key.write_bytes(b'old identity')
            apk.write_bytes(b'old apk')
            with patch.object(build, 'CACHE', root), patch.dict('os.environ', {build.SIGNING_PASSWORD: secrets.token_urlsafe(24)}), patch.object(build, 'run', side_effect=subprocess.CalledProcessError(1, 'sign')) as run:
                with self.assertRaises(subprocess.CalledProcessError):
                    build.sign_apk('java', 'keytool', 'signer.jar', root / 'in.apk', apk)
                self.assertEqual(run.call_count, 1)
                self.assertIn('sign', run.call_args.args)
            self.assertEqual(key.read_bytes(), b'old identity')
            self.assertEqual(apk.read_bytes(), b'old apk')

    def test_noninteractive_build_requires_an_explicit_password(self):
        with patch.dict('os.environ', {}, clear=True), patch('sys.stdin.isatty', return_value=False):
            with self.assertRaisesRegex(SystemExit, build.SIGNING_PASSWORD):
                build.signing_environment(new_key=True)


if __name__ == '__main__':
    unittest.main()
