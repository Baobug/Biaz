#!/usr/bin/env python3
"""Compatibility entry point: build the unified companion, or the local GUI fixture."""
import hashlib
import argparse
import importlib.util
import json
import os
from pathlib import Path
import shutil
import subprocess
import zipfile

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location('baiz_android_build', ROOT / 'android-capture/build.py')
sdk_build = importlib.util.module_from_spec(spec)
spec.loader.exec_module(sdk_build)

def main():
    parser=argparse.ArgumentParser()
    parser.add_argument('--fixture',action='store_true',help='Build the local-only GUI test app instead of the UI driver')
    args=parser.parse_args()
    if not args.fixture:
        subprocess.run(['python3', str(ROOT/'android-capture/build.py')], check=True)
        return
    app=ROOT/'scripts/android-ui-fixture'
    package='com.baiz.guifixture'
    stem='baiz-ui-fixture'
    sdk = Path(os.environ.get('ANDROID_HOME', Path.home() / 'Library/Android/sdk'))
    license_file = sdk / 'licenses/android-sdk-license'
    if not license_file.is_file() or not license_file.stat().st_size:
        raise SystemExit('Android SDK license must already be accepted in the SDK installer.')
    platform = sdk_build.download_package('platform')
    build_tools = sdk_build.download_package('darwin')
    android = next(platform.rglob('android.jar'))
    tools = next(build_tools.rglob('aapt2')).parent
    java_home = Path(subprocess.check_output(['/usr/libexec/java_home'], text=True).strip())
    run = sdk_build.run
    out = ROOT / ('work/android-ui-fixture-build' if args.fixture else 'work/android-ui-build')
    if out.exists(): shutil.rmtree(out)
    classes, dex = out / 'classes', out / 'dex'
    classes.mkdir(parents=True); dex.mkdir()
    sources = sorted((app / 'src').rglob('*.java'))
    run(java_home / 'bin/javac', '-source', '8', '-target', '8', '-encoding', 'UTF-8', '-classpath', android, '-d', classes, *sources)
    jar = out / 'classes.jar'
    with zipfile.ZipFile(jar, 'w') as archive:
        for path in classes.rglob('*.class'): archive.write(path, path.relative_to(classes))
    run(java_home / 'bin/java', '-cp', tools / 'lib/d8.jar', 'com.android.tools.r8.D8', '--min-api', '26', '--lib', android, '--output', dex, jar)
    unsigned = out / 'unsigned.apk'
    run(tools / 'aapt2', 'link', '-I', android, '--manifest', app/'AndroidManifest.xml', '--min-sdk-version', '26', '--target-sdk-version', '35', '-o', unsigned)
    with zipfile.ZipFile(unsigned, 'a') as archive: archive.write(dex / 'classes.dex', 'classes.dex')
    aligned = out / 'aligned.apk'
    run(tools / 'zipalign', '-p', '4', unsigned, aligned)
    key = sdk_build.CACHE / 'capture-signing.p12'
    if not key.is_file(): raise SystemExit('Build android-capture first to create the local signing key.')
    result = ROOT / 'bin' / (stem+'.apk')
    run(java_home / 'bin/java', '-jar', tools / 'lib/apksigner.jar', 'sign', '--ks', key, '--ks-pass', 'pass:baiz-local-build', '--out', result, aligned)
    run(java_home / 'bin/java', '-jar', tools / 'lib/apksigner.jar', 'verify', result)
    manifest = {'package':package, 'version':1, 'sha256':hashlib.sha256(result.read_bytes()).hexdigest(), 'bytes':result.stat().st_size, 'source':str(app.relative_to(ROOT))}
    (ROOT / 'bin' / (stem+'.json')).write_text(json.dumps(manifest, indent=2)+'\n')
    print(json.dumps(manifest), flush=True)

if __name__ == '__main__': main()
