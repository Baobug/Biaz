#!/usr/bin/env python3
"""Verify automatic HTTP/HTTPS capture using local origins and a fake BaizAgent only."""
import contextlib
import gzip
import json
import os
import pathlib
import socket
import ssl
import subprocess
import tempfile
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from fake_device import write_fake_adb

ROOT = pathlib.Path(__file__).resolve().parents[1]


def api(base, path, body=None, method=None):
    request = urllib.request.Request(base + path, data=None if body is None else json.dumps(body).encode(), headers={'Content-Type': 'application/json'}, method=method)
    with urllib.request.urlopen(request, timeout=10) as response:
        return json.load(response)


class Origin(BaseHTTPRequestHandler):
    def do_GET(self):
        self.reply()

    def do_POST(self):
        self.reply()

    def reply(self):
        assert not self.headers.get('Proxy-Authorization')
        if self.path == '/redirect':
            self.send_response(302)
            self.send_header('Location', '/api/items?account=B')
            self.end_headers()
            return
        data = self.rfile.read(int(self.headers.get('Content-Length', '0')))
        status = 401 if self.path == '/unauthorized' else 500 if self.path == '/error' else 200
        content = json.dumps({'synthetic': True, 'account': 'A', 'source': self.path, 'request': data.decode(), 'token': 'synthetic-target-token-visible'}, ensure_ascii=False).encode()
        compressed = self.path == '/gzip'
        if compressed:
            content = gzip.compress(content)
        self.send_response(status)
        self.send_header('Content-Type', 'application/json')
        self.send_header('Content-Length', str(len(content)))
        self.send_header('Set-Cookie', 'synthetic-one=1')
        self.send_header('Set-Cookie', 'synthetic-two=2')
        if compressed:
            self.send_header('Content-Encoding', 'gzip')
        self.end_headers()
        self.wfile.write(content)

    def log_message(self, *args):
        pass


FAKE = r'''#!/usr/bin/env python3
import json,sys,os,pathlib,tomllib,subprocess
if '--version' in sys.argv:
 print('codex synthetic traffic smoke');sys.exit(0)
def emit(value):print(json.dumps(value),flush=True)
for line in sys.stdin:
 m=json.loads(line);n=m.get('id');method=m.get('method')
 if method=='initialize':emit({'id':n,'result':{}})
 if method in ('thread/start','thread/resume'):emit({'id':n,'result':{'thread':{'id':'synthetic-root'}}})
 if method=='turn/start':
  emit({'id':n,'result':{'turn':{'id':'synthetic-turn'}}})
  config=tomllib.loads((pathlib.Path(os.environ['BAIZ_AGENT_HOME'])/'config.toml').read_text())
  env=config.get('shell_environment_policy',{}).get('set',{})
  assert 'HTTP_PROXY' not in os.environ and 'HTTPS_PROXY' not in os.environ
  if 'HTTPS_PROXY' in env:
   child={**os.environ,**env}
   def curl(url,*args):
    raw=subprocess.check_output(['curl','--silent','--show-error','--max-time','5','--location','-H','Authorization: Bearer synthetic-target-credential','-H','Cookie: account=A',*args,url],env=child)
    return raw
   for url in __HTTP_URLS__:curl(url)
   curl(__HTTP_POST__,'--data','{"account":"A","secret":"synthetic-request-value"}','-H','Content-Type: application/json')
   curl(__HTTPS_URL__)
  output={'summary':'仅本地合成流量采集验证','steps':['本地请求与响应记录'],'dynamic_validation':{'status':'blocked','detail':'没有测试真实目标或调用真实模型；仅验证采集功能'},'findings':[]}
  emit({'method':'item/completed','params':{'threadId':'synthetic-root','turnId':'synthetic-turn','item':{'type':'agentMessage','text':json.dumps(output)}}})
  emit({'method':'turn/completed','params':{'threadId':'synthetic-root','turn':{'id':'synthetic-turn','status':'completed'}}})
'''


def main():
    port = int(os.environ.get('BAIZ_TEST_PORT', '39095'))
    with socket.socket() as probe:
        probe.bind(('127.0.0.1', port))
    qa = os.environ.get('BAIZ_QA_DIR')
    with (contextlib.nullcontext(qa) if qa else tempfile.TemporaryDirectory(prefix='baiz-traffic-smoke-')) as directory:
        root = pathlib.Path(directory).resolve()
        root.mkdir(parents=True, exist_ok=True)
        adb = write_fake_adb(root)
        ca, key = root / 'origin.pem', root / 'origin.key'
        config = root / 'origin.cnf'
        config.write_text('[req]\ndistinguished_name=dn\nx509_extensions=v3\nprompt=no\n[dn]\nCN=localhost\n[v3]\nsubjectAltName=IP:127.0.0.1,DNS:localhost\nbasicConstraints=critical,CA:TRUE\nkeyUsage=critical,digitalSignature,keyEncipherment,keyCertSign\n')
        subprocess.run(['openssl', 'req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '1', '-config', str(config), '-keyout', str(key), '-out', str(ca)], check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        key.chmod(0o600)
        origin = ThreadingHTTPServer(('127.0.0.1', 0), Origin)
        secure = ThreadingHTTPServer(('127.0.0.1', 0), Origin)
        tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        tls.load_cert_chain(ca, key)
        secure.socket = tls.wrap_socket(secure.socket, server_side=True)
        for server in (origin, secure):
            threading.Thread(target=server.serve_forever, daemon=True).start()
        http_url, https_url = f'http://127.0.0.1:{origin.server_port}', f'https://127.0.0.1:{secure.server_port}'
        fake = root / 'fake-codex'
        fake.write_text(FAKE.replace('__HTTP_URLS__', repr([http_url + path for path in ['/api/items?account=A', '/redirect', '/unauthorized', '/error', '/gzip']])).replace('__HTTP_POST__', repr(http_url + '/api/session')).replace('__HTTPS_URL__', repr(https_url + '/api/tls')))
        fake.chmod(0o700)
        base = f'http://127.0.0.1:{port}'
        binary = os.environ.get('BAIZ_TEST_BIN', str(ROOT / 'bin/baiz'))
        env = {**os.environ, 'BAIZ_CODEX_BIN': str(fake), 'BAIZ_TRAFFIC_UPSTREAM_CA': str(ca)}
        with (root / 'server.log').open('w+') as log:
            process = subprocess.Popen([binary, '-addr', f'127.0.0.1:{port}', '-data-dir', str(root / 'data'), '-web-dir', str(ROOT / 'web/dist-next'), '-adb-bin', str(adb), '-emulator-bin', '/not-used/emulator'], env=env, stdout=log, stderr=log)
            try:
                for _ in range(100):
                    try:
                        api(base, '/healthz')
                        break
                    except (OSError, urllib.error.URLError):
                        if process.poll() is not None:
                            raise AssertionError('QA server exited')
                        time.sleep(.1)
                else:
                    raise AssertionError('QA server did not start')
                api(base, '/api/runtime/config/providers/synthetic', {'name': '本地合成执行器', 'enabled': True, 'base_url': 'http://127.0.0.1:9/v1', 'model': 'synthetic', 'token': 'synthetic-model-secret'}, 'PUT')
                api(base, '/api/devices/emulator-5554/register', {})
                project = api(base, '/api/projects', {'name': '流量审计合成验证', 'scope': [http_url, https_url], 'device_serial': 'emulator-5554'})
                foreign = api(base, '/api/projects', {'name': '隔离项目', 'scope': [], 'device_serial': 'emulator-5554'})
                task = api(base, '/api/tasks', {'project_id': project['id'], 'name': 'HTTP 与 HTTPS 联合采集验证', 'module': 'both', 'entry': http_url, 'goal': '仅验证本地合成流量；禁止访问真实目标', 'mode': 'native', 'runtime': {'provider_id': 'synthetic', 'network': True, 'guard_enabled': False, 'timeout_seconds': 30}})
                api(base, f"/api/tasks/{task['id']}/start", {})
                for _ in range(150):
                    current = api(base, f"/api/tasks/{task['id']}")
                    if current['status'] in ('failed', 'completed'):
                        assert current['status'] == 'completed', current['events'][-4:]
                        break
                    time.sleep(.1)
                else:
                    raise AssertionError('Task did not finish')
                suffix = urllib.parse.urlencode({'project_id': project['id'], 'task_id': task['id']})
                flows = api(base, '/api/traffic?' + suffix)
                assert flows['total'] == 16 and len(flows['captures']) >= 2, flows
                assert {item['module'] for item in flows['entries']} == {'backend','reverse'}
                assert flows['plaintext'] == 16
                assert not api(base,'/api/state')['knowledge'], 'task auto-sedimented knowledge'
                assert all(item['module'] in ('backend','reverse') and item['state'] == 'completed' for item in flows['entries'])
                assert {item['status'] for item in flows['entries']} == {200, 302, 401, 500}
                assert any(item['scheme'] == 'https' for item in flows['entries'])
                for item in flows['entries']:
                    detail = api(base, f"/api/traffic/{item['id']}?" + suffix)
                    assert detail['request']['headers']['Authorization'] == ['Bearer synthetic-target-credential']
                    assert 'Proxy-Authorization' not in detail['request']['headers']
                    if item['path'] != '/redirect':
                        assert 'synthetic-target-token-visible' in detail['response']['text']
                        assert len(detail['response']['headers']['Set-Cookie']) == 2
                    if item['method'] == 'POST':
                        assert 'synthetic-request-value' in detail['request']['text']
                assert api(base, '/api/traffic?' + suffix + '&status=4xx')['total'] == 2
                assert api(base, '/api/traffic?' + suffix + '&method=POST')['total'] == 2
                assert api(base, '/api/traffic?' + suffix + '&q=account%3DB')['total'] == 2
                try:
                    api(base, f"/api/traffic/{flows['entries'][0]['id']}?project_id={foreign['id']}")
                    raise AssertionError('Foreign project read allowed')
                except urllib.error.HTTPError as error:
                    assert error.code == 404
                case = {'project_id': project['id'], 'task_id': task['id'], 'flows': flows['total'], 'base': base}
                (root / 'case.json').write_text(json.dumps(case, indent=2) + '\n')
                print('traffic smoke passed: 16 HTTP/HTTPS plaintext flows across both directions; redirect, gzip, raw credentials, scope and manual-only knowledge verified')
            finally:
                process.terminate()
                process.wait(timeout=10)
                for server in (origin, secure):
                    server.shutdown()
                    server.server_close()


if __name__ == '__main__':
    main()
