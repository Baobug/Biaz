"""Local-only Android fixture shared by HTTP smoke tests; never invokes real ADB."""
from pathlib import Path
import io
import zipfile
import os
import sys


def write_fake_adb(root):
    root = Path(root)
    data = io.BytesIO()
    with zipfile.ZipFile(data, 'w') as archive:
        archive.writestr('AndroidManifest.xml', '<manifest package="com.baiz.demo"/>')
    apk = root / 'synthetic.apk'
    apk.write_bytes(data.getvalue())
    binary = root / 'fake-adb'
    binary.write_text('''#!/usr/bin/env python3
import sys,pathlib
args=sys.argv[1:]
if args==['version']:
 print('Android Debug Bridge version 1.0.41');sys.exit(0)
if args==['devices','-l']:
 print('List of devices attached\\nemulator-5554 device model:Pixel_Demo\\nphone-demo device model:Demo_Phone');sys.exit(0)
if len(args)<3 or args[0]!='-s' or args[1]not in ('emulator-5554','phone-demo'):
 sys.exit(2)
serial=args[1];args=args[2:]
if args==['get-state']:print('device')
elif args==['shell','getprop']:print('[ro.product.model]: [Pixel Demo]\\n[ro.build.version.release]: [16]\\n[ro.kernel.qemu]: ['+('1'if serial=='emulator-5554'else'0')+']')
elif args==['shell','id']:print('uid=2000(shell) gid=2000(shell)')
elif args==['shell','pm','list','packages','-3']:print('package:com.baiz.demo\\npackage:com.example.app')
elif args[:3]==['shell','pm','path']:print('package:/data/app/com.baiz.demo/base.apk')
elif args[:3]==['shell','dumpsys','package']:print('Synthetic package metadata; versionName=1.0')
elif args[:4]==['shell','stat','-c','%s']:print(pathlib.Path(__APK__).stat().st_size)
elif args and args[0]=='pull':pathlib.Path(args[-1]).write_bytes(pathlib.Path(__APK__).read_bytes())
else:
 print('unsupported synthetic ADB operation',file=sys.stderr);sys.exit(2)
'''.replace('__APK__', repr(str(apk))))
    binary.chmod(0o700)
    if os.name == 'nt':
        script = root / 'fake-adb.py'
        binary.rename(script)
        launcher = root / 'fake-adb.cmd'
        launcher.write_text('@"' + sys.executable + '" "' + str(script) + '" %*\r\n', encoding='utf-8')
        return launcher
    return binary
