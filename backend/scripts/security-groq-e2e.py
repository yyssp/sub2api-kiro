#!/usr/bin/env python3
"""Exercise Groq audit through an isolated running gateway; requires an empty audit pool."""
import importlib.util,pathlib,argparse,json,os,threading,time
from http.server import BaseHTTPRequestHandler,ThreadingHTTPServer
root=pathlib.Path(__file__).resolve().parents[2]
spec=importlib.util.spec_from_file_location('cache',root/'backend/scripts/cache-gateway-e2e.py');base=importlib.util.module_from_spec(spec);spec.loader.exec_module(base)
parser=argparse.ArgumentParser();parser.add_argument('--admin-file',required=True);parser.add_argument('--base',default='http://127.0.0.1:48893');parser.add_argument('--mock-port',type=int,default=48894);parser.add_argument('--guard-port',type=int,default=48895);parser.add_argument('--report',default='/tmp/security-groq-result.json');args=parser.parse_args()
credentials=json.loads(pathlib.Path(args.admin_file).read_text());os.environ['CACHE_E2E_ADMIN_EMAIL']=credentials['email'];os.environ['CACHE_E2E_ADMIN_PASSWORD']=credentials['password']
r=base.Runner(args);errors=[];calls=[];mode='safe';old=None
class Guard(BaseHTTPRequestHandler):
 def log_message(self,*a):pass
 def do_POST(self):
  payload=json.loads(self.rfile.read(int(self.headers['Content-Length'])));calls.append(payload)
  assert payload['model']=='openai/gpt-oss-safeguard-20b';assert payload['response_format']['type']=='json_schema';assert payload['max_completion_tokens']==256
  status=503 if mode=='error' else 200
  self.send_response(status);self.send_header('Content-Type','application/json');self.end_headers()
  content={'safety':mode,'categories':['pii'] if mode=='unsafe' else [],'rationale':'local mock classification'}
  self.wfile.write(json.dumps({'choices':[{'message':{'content':json.dumps(content)}}]}).encode())
s=ThreadingHTTPServer(('127.0.0.1',args.guard_port),Guard);threading.Thread(target=s.serve_forever,daemon=True).start()
try:
 r.bootstrap();case=r.setup('anthropic','usage_multiplier','groq',patch={'usage_multiplier':{'input':{'multiplier':0.5}}})
 old=r.api('GET','/admin/prompt-audit/config');assert not old['endpoints'] and not old['enabled'],'requires isolated empty audit pool'
 config={'expected_config_version':old['config_version'],'enabled':True,'blocking_enabled':True,'store_pass_events':True,'strategy':'priority','worker_count':1,'queue_capacity':100,'scanners':['pii'],'all_groups':False,'group_ids':[case['group']['id']],'endpoints':[{'id':'local-groq-e2e','name':'Isolated mock Groq','protocol':'groq_safeguard','base_url':f'http://127.0.0.1:{args.guard_port}','token':'local-mock-only','timeout_ms':1000,'input_limit':512,'tpm_limit':100000,'enabled':True}]}
 saved=r.api('PUT','/admin/prompt-audit/config',config)
 for mode in ['safe','unsafe','error']:
  before=len(base.CALLS);count=len(calls);body=r.body(case,False,'groq-'+mode);body['system']=[{'type':'text','text':'source-system'}];body['messages']=[{'role':'user','content':'user-canary-'+mode}]
  if mode=='safe':
   rec=r.forward(case,False,'groq-safe',body=body);r.verify_db(case,[rec]);assert rec['wire']['input']==5000
  else:
   status,text,_=r.request('POST','/v1/messages',body,key=case['key']['key']);assert status==(403 if mode=='unsafe' else 503),(mode,status,text);assert len(base.CALLS)==before
  assert len(calls)>count,(mode,'audit missing')
  messages=calls[-1]['messages'];assert [m['role'] for m in messages]==['system','system','user'],messages
  assert messages[-1]['content']=='user-canary-'+mode
  r.checkpoints.append({'mode':mode,'audited':True,'preDispatch':True});print('PASS Groq',mode,flush=True)
 data=r.api('GET','/admin/prompt-audit/events?page_size=100');events=data.get('items',data.get('events',[]));assert len(events)>=2, [(e.get('decision'),e.get('group_id')) for e in events]
except Exception as e:errors.append(repr(e));print('FAIL',repr(e),flush=True)
finally:
 if old and not old['endpoints'] and not old['enabled']:
  current=r.api('GET','/admin/prompt-audit/config');restore={k:old[k] for k in ['enabled','blocking_enabled','blocking_latest_turn_only','store_pass_events','groq_safeguard_policy','strategy','worker_count','queue_capacity','scanners','all_groups','group_ids'] if k in old};restore.update(expected_config_version=current['config_version'],endpoints=[]);r.api('PUT','/admin/prompt-audit/config',restore)
 s.shutdown();r.finish(errors)
