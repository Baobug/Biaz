#!/usr/bin/env python3
"""Exercise guard approvals, isolated auditing and compaction via local fakes only."""
import json
import contextlib
import os
import pathlib
import subprocess
import tempfile
import threading
import time
import urllib.error
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from fake_device import write_fake_adb

binary = os.environ.get('BAIZ_TEST_BIN', str(pathlib.Path('bin/baiz').resolve()))


def api(base, path, body=None, method=None, token=None):
    headers = {'Content-Type': 'application/json'}
    if token:
        headers['Authorization'] = 'Bearer ' + token
    request = urllib.request.Request(base + path, data=None if body is None else json.dumps(body).encode(), headers=headers, method=method)
    with urllib.request.urlopen(request, timeout=25) as response:
        return json.load(response)


class Model(BaseHTTPRequestHandler):
    calls = []

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers['Content-Length'])))
        if body.get('tool_choice') == 'none':
            assert body.get('tools') == []
            self.calls.append('audit')
            result = {'violations': [], 'notes': ['synthetic-' + 'x' * 1400 + '-tail-saved']}
        else:
            self.calls.append('judge')
            result = {'allow': True, 'category': 'delete_endpoint', 'reason': 'synthetic isolated review; no target request executed'}
        raw = json.dumps({'output_text': json.dumps(result)}).encode()
        self.send_response(200)
        self.send_header('Content-Type', 'application/json')
        self.send_header('Content-Length', str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def log_message(self, *args):
        pass


FAKE = r'''#!/usr/bin/env python3
import json,sys,os,urllib.request,urllib.error,pathlib
if '--version' in sys.argv:
 print('codex synthetic guard smoke');sys.exit(0)
REFERENCE=__REFERENCE__
FOREIGN=__FOREIGN__
LONG_VALUE=__LONG_VALUE__

def emit(message):
 print(json.dumps(message),flush=True)
def post(path,body):
 req=urllib.request.Request(os.environ['BAIZ_INTEL_URL']+path,data=json.dumps(body).encode(),headers={'Content-Type':'application/json','Authorization':'Bearer '+os.environ['BAIZ_INTEL_TOKEN']})
 with urllib.request.urlopen(req,timeout=20) as response:return json.load(response)
def approval(identity,fields,expected):
 params={'threadId':'root','turnId':'turn','itemId':identity,'startedAtMs':1,'cwd':os.getcwd(),**fields}
 emit({'id':identity,'method':'item/commandExecution/requestApproval','params':params})
 response=json.loads(sys.stdin.readline())
 assert response['id']==identity and response['result']['decision']==expected,(identity,response)

injections=0
for line in sys.stdin:
 m=json.loads(line);method=m.get('method');n=m.get('id')
 if method=='initialize':emit({'id':n,'result':{}})
 if method in ('thread/start','thread/resume'):
  guarded=m['params']['approvalPolicy']=='untrusted'
  assert m['params']['sandbox']=='workspace-write'
  emit({'id':n,'result':{'thread':{'id':'root'}}})
 if method=='turn/start':
  assert m['params']['sandboxPolicy']['networkAccess']==False
  assert not pathlib.Path('.baiz-agent/agents/guard-auditor.toml').exists()
  emit({'id':n,'result':{'turn':{'id':'turn'}}})
  if guarded:
   approval('extra',{'command':'echo harmless','additionalPermissions':{'network':{'enabled':True}}},'decline')
   approval('stdin',{'command':None,'kind':'stdin'},'decline')
   approval('empty',{'command':None},'decline')
   approval('future',{'command':'echo harmless','kind':'future'},'decline')
   approval('search',{'command':"rg -n 'DELETE FROM' sources/"},'accept')
   pathlib.Path('review.sh').write_text('curl https://example.test/api/remove/1\n')
   approval('script',{'command':'bash review.sh'},'accept')
   pathlib.Path('outer.sh').write_text('bash middle.sh\n')
   pathlib.Path('middle.sh').write_text('bash inner.sh\n')
   pathlib.Path('inner.sh').write_text('rm synthetic-never-executed\n')
   approval('nested',{'command':'bash outer.sh'},'decline')
   assert os.environ.get('BAIZ_GUARD_AUDITOR_ENABLED')=='1'
   audit=post('/api/internal/guard/review',{})
   assert audit['status']=='completed' and audit['audit_entries']==7 and audit['result']['notes'][0].endswith('tail-saved')
  else:
   assert os.environ.get('BAIZ_GUARD_AUDITOR_ENABLED')!='1'
   try:
    post('/api/internal/guard/review',{})
    raise AssertionError('disabled guard invoked audit')
   except urllib.error.HTTPError as e:assert e.code==403
  item=post('/api/internal/intel/get',{'id':REFERENCE})['item']
  assert item['value']==LONG_VALUE
  try:
   post('/api/internal/intel/get',{'id':FOREIGN})
   raise AssertionError('cross-project fetch allowed')
  except urllib.error.HTTPError as e:assert e.code==404
  emit({'method':'item/completed','params':{'threadId':'root','turnId':'turn','item':{'type':'contextCompaction','id':'A'}}})
 if method=='thread/inject_items':
  injections+=1
  items=m['params']['items']
  assert [x['role'] for x in items]==['developer','user']
  policy=items[0]['content'][0]['text'];data=json.loads(items[1]['content'][0]['text'])
  assert ('红线标准' in policy)==guarded
  reference=next(i for i in data['items'] if i['id']==REFERENCE)
  assert reference['fetch_required']==True and 'value' not in reference
  assert reference['version']=='v-test' and reference['truth']=='unknown'
  assert reference['research']['facts'][0]['atom']['session']=='session-A'
  if injections==1:
   emit({'id':n,'error':{'code':-32000,'message':LONG_VALUE}})
  else:
   emit({'id':n,'result':{}})
   if injections==2:
    emit({'method':'item/completed','params':{'threadId':'root','turnId':'turn','item':{'type':'contextCompaction','id':'A'}}})
    emit({'method':'thread/compacted','params':{'threadId':'root'}})
    emit({'method':'item/completed','params':{'threadId':'root','turnId':'turn','item':{'type':'contextCompaction','id':'B'}}})
   if injections==3:
    output={'summary':'synthetic guard verification','steps':['local protocol assertions only'],'dynamic_validation':{'status':'blocked','detail':'No real model or target was tested'},'findings':[]}
    emit({'method':'item/completed','params':{'threadId':'root','turnId':'turn','item':{'type':'agentMessage','text':json.dumps(output)}}})
    emit({'method':'turn/completed','params':{'threadId':'root','turn':{'id':'turn','status':'completed'}}})
'''

qa_directory = os.environ.get('BAIZ_QA_DIR')
with (contextlib.nullcontext(qa_directory) if qa_directory else tempfile.TemporaryDirectory(prefix='baiz-guard-smoke-')) as directory:
    root = pathlib.Path(directory).resolve()
    root.mkdir(parents=True, exist_ok=True)
    adb = write_fake_adb(root)
    fake = root / 'fake-codex'
    provider = ThreadingHTTPServer(('127.0.0.1', 0), Model)
    threading.Thread(target=provider.serve_forever, daemon=True).start()
    base = 'http://127.0.0.1:39094'
    env = {**os.environ, 'BAIZ_CODEX_BIN': str(fake)}
    with (root / 'server.log').open('w+') as log:
        process = subprocess.Popen([binary, '-addr', '127.0.0.1:39094', '-data-dir', str(root / 'data'), '-web-dir', str(pathlib.Path('web/dist-next').resolve()), '-adb-bin', str(adb), '-emulator-bin', '/not-used/emulator'], env=env, stdout=log, stderr=log)
        try:
            for _ in range(100):
                try:
                    api(base, '/healthz')
                    break
                except (urllib.error.URLError, TimeoutError):
                    if process.poll() is not None:
                        raise RuntimeError('test server exited')
                    time.sleep(.1)
            else:
                raise RuntimeError('test server did not start')
            api(base, '/api/runtime/config/providers/synthetic', {'name': 'Synthetic', 'enabled': True, 'base_url': f'http://127.0.0.1:{provider.server_port}', 'model': 'synthetic', 'token': 'synthetic-auth', 'context_window': 272000}, 'PUT')
            api(base, '/api/devices/emulator-5554/register', {})
            project = api(base, '/api/projects', {'name': 'Guard smoke', 'scope': [], 'device_serial': 'emulator-5554'})
            foreign_project = api(base, '/api/projects', {'name': 'Foreign', 'scope': [], 'device_serial': 'emulator-5554'})
            reference_task = api(base, '/api/tasks', {'project_id': project['id'], 'name': 'Reference draft', 'module': 'backend', 'entry': 'https://example.test', 'goal': 'reference only', 'mode': 'native', 'runtime': {'provider_id': 'synthetic'}})
            long_value = 'synthetic-raw-original-' * 24
            record = {'project_id': project['id'], 'task_id': reference_task['id'], 'type': 'token', 'value': long_value, 'version': 'v-test', 'source': 'synthetic source', 'research': {'kind': 'weak_signal', 'truth': 'unknown', 'facts': [{'truth': 'unknown', 'atom': {'type': 'profile.read', 'actor': 'A', 'object': 'own-profile', 'version': 'v-test', 'session': 'session-A', 'state': 'active', 'scope': 'own-profile'}}]}}
            reference = api(base, '/api/intelligence', record)
            foreign = api(base, '/api/intelligence', {'project_id': foreign_project['id'], 'type': 'note', 'value': 'foreign synthetic'})
            fake.write_text(FAKE.replace('__REFERENCE__', repr(reference['id'])).replace('__FOREIGN__', repr(foreign['id'])).replace('__LONG_VALUE__', repr(long_value)))
            fake.chmod(0o700)
            completed = []
            for guarded in (True, False):
                task = api(base, '/api/tasks', {'project_id': project['id'], 'name': f'Guard {guarded}', 'module': 'backend', 'entry': 'https://example.test', 'goal': 'local protocol checks only', 'mode': 'native', 'runtime': {'provider_id': 'synthetic', 'guard_enabled': guarded, 'network': False, 'timeout_seconds': 30}})
                api(base, f"/api/tasks/{task['id']}/start", {})
                for _ in range(240):
                    current = api(base, f"/api/tasks/{task['id']}")
                    if current['status'] in ('completed', 'failed'):
                        break
                    time.sleep(.1)
                assert current['status'] == 'completed', current
                assert not current['findings']
                assert long_value not in json.dumps(current['events'])
                injected = [e for e in current['events'] if e['kind'] == 'agent_compaction' and '已压缩' in e['message']]
                assert len(injected) == 2, injected
                assert all(('红线标准' in e['message']) == guarded for e in injected)
                audit = api(base, '/api/guard/audit?project_id=' + project['id'] + '&task_id=' + task['id'])
                reviews = api(base, '/api/runtime/guard-reviews?project_id=' + project['id'] + '&task_id=' + task['id'])
                if guarded:
                    assert audit['requests'] == 7 and audit['blocked'] == 5 and audit['reviewed'] == 1, audit
                    scripted = next(e for e in audit['entries'] if e.get('reviewed'))
                    assert scripted['review_count'] == 1 and scripted['scripts'][0]['sha256']
                    assert len(reviews) == 1 and reviews[0]['result']['notes'][0].endswith('tail-saved')
                else:
                    assert audit['requests'] == 0 and not reviews
                completed.append(current['id'])
            assert Model.calls == ['judge', 'audit'], Model.calls
            if qa_directory:
                (root / 'case.json').write_text(json.dumps({'project_id': project['id'], 'task_id': completed[0], 'off_task_id': completed[1]}))
            print('PASS: approval fields, complete script review, readonly search, audit metadata, tool-free auditor/persistence, scoped original intel fetch, compaction IDs/retry/roles/no plaintext events, guard-off behavior; no real target/model calls')
        finally:
            process.terminate()
            try:
                process.wait(timeout=5)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()
            provider.shutdown()
            if process.returncode not in (0, -15):
                log.seek(0)
                print(log.read()[-3000:])
