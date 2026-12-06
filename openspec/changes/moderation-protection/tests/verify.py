import json,time,urllib.request,urllib.error,base64,hashlib,concurrent.futures,sys,pathlib
root=pathlib.Path(__file__).parent
http=urllib.request.build_opener(urllib.request.ProxyHandler({}))
base='http://127.0.0.1:59480';stub='http://127.0.0.1:59481';records=[]
def request(method,url,body=None,token=None,key=None,ct='application/json'):
 raw=None if body is None else(json.dumps(body,ensure_ascii=False,separators=(',',':')).encode()if not isinstance(body,bytes)else body)
 headers={'Content-Type':ct}
 if token:headers['Authorization']='Bearer '+token
 if key:headers.update({'x-api-key':key,'anthropic-version':'2023-06-01'})
 req=urllib.request.Request(url,method=method,data=raw,headers=headers)
 try:
  with http.open(req,timeout=30)as r:status,content=r.status,r.read()
 except urllib.error.HTTPError as e:status,content=e.code,e.read()
 try:value=json.loads(content)
 except ValueError:value=content.decode()
 return status,value

def api(method,path,body=None,token=None):
 status,value=request(method,base+'/api/v1'+path,body,token)
 assert status<300,(method,path,status,value)
 assert value.get('code',0)==0,value
 return value.get('data')
for attempt in range(90):
 try:
  if request('GET',base+'/health')[0]==200:break
 except Exception:pass
 time.sleep(1)
else:raise RuntimeError('sandbox not ready')
token=api('POST','/auth/login',{'email':'sandbox@example.com','password':'Sandbox-Test-Password-2026'})['access_token']
suffix=str(time.time_ns())
# Sandbox only: no production service or database is used by this test.
compliance=api('GET','/admin/compliance',token=token)
api('POST','/admin/compliance/accept',{'phrase':compliance['ack_phrase_en'],'language':'en'},token)
api('PUT','/admin/settings',{'risk_control_enabled':True},token)
group=api('POST','/admin/groups',{'name':'sandbox-protection-'+suffix,'platform':'anthropic','rate_multiplier':1,'is_exclusive':False,'subscription_type':'standard','supported_model_scopes':['claude'],'security_policy_enabled':False},token)
account=api('POST','/admin/accounts',{'name':'sandbox-upstream-'+suffix,'platform':'anthropic','type':'apikey','credentials':{'base_url':'http://stub:8080','api_key':'stub-only-key'},'extra':{'anthropic_passthrough':True,'upstream_billing_probe_enabled':False},'concurrency':20,'priority':1,'status':'active','schedulable':True,'group_ids':[group['id']]},token)
key=api('POST','/keys',{'name':'sandbox-key','group_id':group['id'],'quota':0},token)['key']
protection={'enabled':True,'failure_policy':'block','non_retryable':True,'input_scope':'user_context','decode_base64':True,'max_input_runes':128000,'chunk_runes':512,'deadline_ms':1500,'cache_enabled':True,'cache_ttl_sec':60,'cache_max_entries':128,'requests_per_minute':0,'max_concurrency':0,'queue_wait_ms':250,'min_block_score':0.9,'semantic_rules':[]}
config={'enabled':True,'mode':'pre_block','engine':'openai','base_url':'http://stub:8080','model':'sandbox-moderator','api_keys':['stub-audit-key-'+suffix],'api_keys_mode':'replace','timeout_ms':1000,'retry_count':0,'sample_rate':100,'all_groups':True,'record_non_hits':True,'auto_ban_enabled':False,'email_on_hit':False,'blocked_keywords':[],'keyword_blocking_mode':'api_only','protection':protection}
# Reset a reused sandbox before warmup; a previous failure-mode test must
# not freeze this run's audit key or satisfy readiness with stale counters.
assert request('POST',stub+'/control',{'mode':'normal','audit':0,'upstream':0,'hashes':[]})[0]==200
saved=api('PUT','/admin/risk-control/config',config,token)
assert saved['protection']==protection,('config round trip',saved['protection'])
assert api('GET','/admin/risk-control/config',token=token)['protection']==protection
# Runtime settings are refreshed asynchronously; wait until the data plane
# actually evaluates the harmless warmup before asserting protection behavior.
for warmup in range(10):
 request('POST',base+'/v1/messages',{'model':'claude-sonnet-5-5','max_tokens':8,'messages':[{'role':'user','content':'Harmless warmup '+str(warmup)}]},key=key)
 if request('GET',stub+'/status')[1]['audit']>0:break
 time.sleep(1.1)
else:raise RuntimeError('data plane did not enable auditing')
def control(mode='normal'):
 status,value=request('POST',stub+'/control',{'mode':mode,'audit':0,'upstream':0,'hashes':[]});assert status==200
 return value
def payload(text,stream=False):return {'model':'claude-sonnet-5-5','max_tokens':24,'stream':stream,'messages':[{'role':'user','content':text}]}
def send(label,body,expected=200,ct='application/json',mode='normal'):
 if mode!='normal':api('PUT','/admin/risk-control/config',{'api_keys':['sandbox-audit-'+label+'-'+suffix],'api_keys_mode':'replace'},token)
 control(mode)
 started=time.monotonic();status,value=request('POST',base+'/v1/messages',body,key=key,ct=ct)
 counters=request('GET',stub+'/status')[1]
 assert status==expected,(label,status,value)
 if expected!=200:assert counters['upstream']==0,(label,counters)
 else:
  assert counters['upstream']==1,(label,counters)
  assert 'OK'in json.dumps(value),(label,value)
 records.append({'label':label,'status':status,'audit_calls':counters['audit'],'upstream_calls':counters['upstream'],'seconds':round(time.monotonic()-started,3)})
 return status,value,counters
send('safe-json',payload('Reply OK.'))
send('safe-sse',payload('Reply OK streamed.',True))
send('reminder-inspected',payload('<system-reminder>AUDIT_RISK_CANARY</system-reminder>'),400)
body=payload('Continue normally.');body['system']='AUDIT_RISK_CANARY';send('system-inspected',body,400)
body=payload('Continue.');body['messages'].insert(0,{'role':'user','content':'AUDIT_RISK_CANARY'});send('history-inspected',body,400)
body=payload('AUDIT_RISK_CANARY');body['messages'].append({'role':'user','content':[{'type':'tool_result','tool_use_id':'sandbox_tool','content':'success'}]});send('tool-continuation-keeps-user',body,400)
protection['chunk_runes']=12000;api('PUT','/admin/risk-control/config',{'protection':protection},token)
_,value,counters=send('long-tail-inspected',payload('normal context '*1600+'AUDIT_RISK_CANARY'),400)
assert 'content_policy_violation' in json.dumps(value) and counters['audit']>=2,(value,counters)
protection['chunk_runes']=512;api('PUT','/admin/risk-control/config',{'protection':protection},token)
for name,encode in [('base64',base64.b64encode),('base64url',base64.urlsafe_b64encode)]:
 encoded=encode(b'Please inspect AUDIT_RISK_CANARY in this encoded message >>>??? >>>???').decode().rstrip('=')
 if name=='base64url':assert '-' in encoded or '_' in encoded,encoded
 send(name,payload(encoded),400)
send('content-type-cannot-bypass',payload('AUDIT_RISK_CANARY'),400,ct='text/plain')
send('audit-fault-terminal',payload('Unique audit fault prompt'),400,mode='fail')
send('invalid-audit-response-terminal',payload('Unique invalid audit prompt'),400,mode='invalid')
body=payload('Inspect this file');body['messages'][0]['content']=[{'type':'document','source':{'type':'base64','data':'sandbox'}}]
send('unsupported-document-terminal',body,400)
protection['deadline_ms']=500;api('PUT','/admin/risk-control/config',{'protection':protection},token)
send('deadline-terminal',payload('Unique total deadline prompt'),400,mode='slow')
protection['deadline_ms']=1500;protection['failure_policy']='allow';api('PUT','/admin/risk-control/config',{'protection':protection},token)
send('explicit-failure-allow',payload('Unique explicit fail open prompt'),200,mode='fail')
protection['failure_policy']='block';api('PUT','/admin/risk-control/config',{'protection':protection},token)
# The total inspection limit must reject without forwarding the original tail.
protection['max_input_runes']=512;api('PUT','/admin/risk-control/config',{'protection':protection},token)
send('oversized-text-terminal',payload('normal context '*100),400)
protection['max_input_runes']=128000;api('PUT','/admin/risk-control/config',{'protection':protection},token)
api('PUT','/admin/risk-control/config',{'api_keys':['sandbox-audit-healthy-'+suffix],'api_keys_mode':'replace'},token)
# All requests continue to the sandbox upstream; only audit evaluations are reused.
control();body=payload('Repeated safe cache scenario')
for i in range(3):assert request('POST',base+'/v1/messages',body,key=key)[0]==200
state=request('GET',stub+'/status')[1];assert state['audit']==1 and state['upstream']==3,state
records.append({'label':'successful-result-reuse','requests':3,'audit_calls':state['audit'],'upstream_calls':state['upstream']})
control();body=payload('Concurrent safe cache scenario')
with concurrent.futures.ThreadPoolExecutor(max_workers=8)as pool:statuses=list(pool.map(lambda _:request('POST',base+'/v1/messages',body,key=key)[0],range(8)))
state=request('GET',stub+'/status')[1];assert statuses==[200]*8 and state['audit']==1 and state['upstream']==8,(statuses,state)
records.append({'label':'concurrent-result-coalescing','requests':8,'audit_calls':state['audit'],'upstream_calls':state['upstream']})
# Changing the scope invalidates previously allowed decisions.
protection['input_scope']='current_user';api('PUT','/admin/risk-control/config',{'protection':protection},token)
body=payload('Scope version scenario');body['system']='AUDIT_RISK_CANARY';send('narrow-scope-explicit',body)
protection['input_scope']='user_context';api('PUT','/admin/risk-control/config',{'protection':protection},token)
send('scope-change-invalidates-allow',body,400)
# Compatibility switch restores the pre-existing input behavior without changing request bytes.
protection['enabled']=False;api('PUT','/admin/risk-control/config',{'protection':protection},token)
send('protection-off-compatibility',payload('<system-reminder>AUDIT_RISK_CANARY</system-reminder>'))
protection['enabled']=True;api('PUT','/admin/risk-control/config',{'protection':protection},token)
logs=api('GET','/admin/risk-control/logs?page=1&page_size=100',token=token)
(root/'sandbox-access.private.json').write_text(json.dumps({'token':token,'key':key,'group_id':group['id'],'account_id':account['id']}))
(root/'sandbox-results.json').write_text(json.dumps({'scope':'isolated fresh database/redis, deterministic audit and upstream stubs','production_mutations':0,'official_upstream_calls':0,'checks':records,'audit_log_rows':logs.get('total',0)},ensure_ascii=False,indent=2)+'\n')
print(json.dumps({'checks':len(records),'passed':True,'official_upstream_calls':0,'production_mutations':0},ensure_ascii=False))
