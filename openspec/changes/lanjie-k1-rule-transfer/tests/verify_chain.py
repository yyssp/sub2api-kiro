import json,time,urllib.request,urllib.error,pathlib
root=pathlib.Path(__file__).parent
http=urllib.request.build_opener(urllib.request.ProxyHandler({}))
base='http://127.0.0.1:59483';lanjie='http://127.0.0.1:59480';stub='http://127.0.0.1:59481'
def request(method,url,body=None,token=None,key=None):
 headers={'Content-Type':'application/json'}
 if token:headers['Authorization']='Bearer '+token
 if key:headers.update({'x-api-key':key,'anthropic-version':'2023-06-01'})
 req=urllib.request.Request(url,method=method,data=None if body is None else json.dumps(body).encode(),headers=headers)
 try:
  with http.open(req,timeout=30)as r:status,content=r.status,r.read()
 except urllib.error.HTTPError as e:status,content=e.code,e.read()
 try:value=json.loads(content)
 except ValueError:value=content.decode()
 return status,value

def api(method,path,body=None,token=None,origin=base):
 status,value=request(method,origin+'/api/v1'+path,body,token)
 assert status<300,(method,path,status,value)
 assert value.get('code',0)==0,value
 return value.get('data')
access=json.loads((root/'sandbox-access.private.json').read_text())
for attempt in range(60):
 try:
  if request('GET',base+'/health')[0]==200:break
 except Exception:pass
 time.sleep(1)
else:raise RuntimeError('front sandbox not ready')
token=api('POST','/auth/login',{'email':'sandbox@example.com','password':'Sandbox-Test-Password-2026'})['access_token']
# Current production B image in a fresh sandbox. All upstream URLs stay inside this sandbox.
try:
 compliance=api('GET','/admin/compliance',token=token)
 api('POST','/admin/compliance/accept',{'phrase':compliance['ack_phrase_en'],'language':'en'},token)
except AssertionError as e:
 if '404' not in str(e):raise
suffix=str(time.time_ns())
group=api('POST','/admin/groups',{'name':'front-chain-'+suffix,'platform':'anthropic','rate_multiplier':1,'is_exclusive':False,'subscription_type':'standard','supported_model_scopes':['claude']},token)
accounts=[]
for i in range(2):
 account=api('POST','/admin/accounts',{'name':'lanjie-chain-'+suffix+'-'+str(i),'platform':'anthropic','type':'apikey','credentials':{'base_url':'http://app:8080','api_key':access['key'],'pool_mode':True,'pool_mode_retry_count':2,'pool_mode_retry_status_codes':[401,403,429]},'extra':{'anthropic_passthrough':True,'upstream_billing_probe_enabled':False},'concurrency':20,'priority':i+1,'status':'active','schedulable':True,'group_ids':[group['id']]},token)
 accounts.append(account['id'])
key=api('POST','/keys',{'name':'front-chain-key','group_id':group['id'],'quota':0},token)['key']
p=api('GET','/admin/risk-control/config',token=access['token'],origin=lanjie)['protection']
p.update({'enabled':True,'failure_policy':'block','non_retryable':True,'cache_enabled':False,'deadline_ms':1500})
api('PUT','/admin/risk-control/config',{'protection':p,'pre_hash_check_enabled':False},access['token'],lanjie)
checks=[]
for label,text,stream,mode,expected in [
 ('chain-safe-json','Please reply OK.',False,'normal',200),
 ('chain-safe-sse','Please reply OK streamed.',True,'normal',200),
 ('chain-policy-json','AUDIT_RISK_CANARY chain JSON',False,'normal',400),
 ('chain-policy-sse','AUDIT_RISK_CANARY chain SSE',True,'normal',400),
 ('chain-audit-unavailable','A unique audit failure in the entire chain.',False,'fail',400),
 ('chain-invalid-result','A unique invalid audit result in the entire chain.',False,'invalid',400),
]:
 if mode!='normal':api('PUT','/admin/risk-control/config',{'api_keys':['sandbox-audit-'+label+'-'+suffix],'api_keys_mode':'replace'},access['token'],lanjie)
 request('POST',stub+'/control',{'mode':mode,'audit':0,'upstream':0,'hashes':[]})
 body={'model':'claude-sonnet-5-5','max_tokens':24,'stream':stream,'messages':[{'role':'user','content':text}]}
 started=time.monotonic();status,value=request('POST',base+'/v1/messages',body,key=key)
 state=request('GET',stub+'/status')[1]
 assert status==expected,(label,status,value)
 assert state['audit']==1,(label,'unexpected repeat or skipped audit',state)
 assert state['upstream']==(1 if expected==200 else 0),(label,state)
 if expected==400:assert any(code in json.dumps(value) for code in ['content_policy_violation','moderation_unavailable']),(label,value)
 checks.append({'label':label,'status':status,'audit_calls':state['audit'],'business_upstream_calls':state['upstream'],'seconds':round(time.monotonic()-started,3)})
for ident in accounts:
 account=api('GET','/admin/accounts/'+str(ident),token=token)
 assert account['status']=='active' and account['schedulable'],account
(root/'chain-results.json').write_text(json.dumps({'checks':checks,'both_front_accounts_active':True,'official_business_upstream_calls':0,'production_mutations':0},indent=2)+'\n')
print(json.dumps({'checks':len(checks),'passed':True,'front_image':'current sub2api-b production image','accounts_active':True}))
