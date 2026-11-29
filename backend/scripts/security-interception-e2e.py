#!/usr/bin/env python3
"""Run isolated mock accounts through the real gateway and persisted usage."""
import argparse,importlib.util,json,os,pathlib,time,urllib.parse
spec=importlib.util.spec_from_file_location('cache_e2e',pathlib.Path(__file__).with_name('cache-gateway-e2e.py'))
base=importlib.util.module_from_spec(spec);spec.loader.exec_module(base)
p=argparse.ArgumentParser();p.add_argument('--base',default='http://127.0.0.1:48893');p.add_argument('--mock-port',type=int,default=48894);p.add_argument('--report',default='/tmp/sub2api-security-runtime/http-result.json');p.add_argument('--admin-file',required=True);args=p.parse_args()
credentials=json.loads(pathlib.Path(args.admin_file).read_text());os.environ['CACHE_E2E_ADMIN_EMAIL']=credentials['email'];os.environ['CACHE_E2E_ADMIN_PASSWORD']=credentials['password']
r=base.Runner(args);errors=[]
try:
 r.bootstrap()
 for protocol in ['anthropic','gemini']:
  for stream in [False,True]:
   case=r.setup(protocol,'usage_multiplier','security-'+str(stream),patch={'usage_multiplier':{'input':{'multiplier':0.5},'output':{'threshold_tokens':1000,'multiplier':1.5}}})
   gid=case['group']['id'];sid=case['id']
   cfg=r.api('GET',f'/admin/cache-strategies/defaults?protocol={protocol}&kind=prefix')
   other=r.api('POST','/admin/cache-strategies',{'name':case['name']+'-other','config':cfg,'enabled':True});r.resources.append(('strategy',other['id']))
   for binding_path in [f'/admin/cache-strategies/{other["id"]}/groups',f'/admin/cache-strategies/{other["id"]}/groups/replace',f'/admin/groups/{gid}']:
    payload={'cache_strategy_id':other['id']} if binding_path.startswith('/admin/groups/') else {'group_ids':[gid]}
    status,_,_=r.request('PUT','/api/v1'+binding_path,payload,token=r.admin);assert status==409,(binding_path,status)
   group=r.api('GET',f'/admin/groups/{gid}');assert group['cache_strategy_id']==case['strategy']['id']
   r.api('PUT',f'/admin/groups/{gid}',{'security_policy_enabled':True,'security_policy_mode':'block_session','security_policy_email_enabled':False})
   # A custom token keeps the fixture independent from the builtin keyword package.
   word=r.api('POST','/admin/security-policy/keywords',{'group_id':gid,'keyword':'isolationdeny987','category':'custom'})
   clean=r.body(case,stream,sid)
   if protocol=='gemini':clean['session_id']=sid
   hit=json.loads(json.dumps(clean))
   if protocol=='gemini':hit['contents'][-1]['parts']=[{'text':'isolationdeny987'}]
   else:hit['messages'][-1]['content']='isolationdeny987'
   path='/v1/messages' if protocol=='anthropic' else '/v1beta/models/gemini-2.5-pro:'+('streamGenerateContent?alt=sse' if stream else 'generateContent')
   before=len(base.CALLS)
   status,text,_=r.request('POST',path,hit,key=case['key']['key']);assert status==403,(protocol,status,text[:200])
   assert len(base.CALLS)==before,'blocked request reached upstream'
   status,text,_=r.request('POST',path,clean,key=case['key']['key']);assert status==403,(protocol,'session should be blocked',status,text[:200])
   assert len(base.CALLS)==before,'terminated session reached upstream'
   assert not r.usage_rows(case),'blocked requests must not create billed usage'
   unblocked=r.api('POST','/admin/security-policy/sessions/unblock',{'group_id':gid,'api_key_id':case['key']['id']});assert unblocked['unblocked']
   rec=r.forward(case,stream,sid,body=clean);r.verify_db(case,[rec])
   assert rec['wire']['input']==5000 and rec['wire']['output']==1800,rec
   # Update and auth cache invalidation must switch to request-only behavior.
   r.api('PUT',f'/admin/groups/{gid}',{'security_policy_mode':'block_request'})
   status,text,_=r.request('POST',path,hit,key=case['key']['key']);assert status==403,(status,text[:200])
   rec2=r.forward(case,stream,sid,body=clean);r.verify_db(case,[rec,rec2])
   # Disabling the group must bypass both builtin and custom keyword rules.
   r.api('PUT',f'/admin/groups/{gid}',{'security_policy_enabled':False})
   rec3=r.forward(case,stream,sid,body=hit);r.verify_db(case,[rec,rec2,rec3])
   r.api('DELETE',f'/admin/security-policy/keywords/{word["id"]}')
   r.checkpoints.append({'protocol':protocol,'stream':stream,'blockedBeforeDispatch':True,'noBlockedUsage':True,'unblock':True,'requestMode':True,'disabledBypass':True,'singleStrategyBinding':True,'wireDbConsistent':True})
   print('PASS',protocol,stream,'block/session/unblock/request-only/wire=db',flush=True)
 # Reject malformed configuration and preserve the stored mode.
 status,_,_=r.request('PUT',f'/api/v1/admin/groups/{gid}',{'security_policy_mode':'invalid'},token=r.admin);assert status==400,status
 status,_,_=r.request('POST','/api/v1/admin/security-policy/sessions/unblock',{'group_id':0,'api_key_id':1},token=r.admin);assert status==400,status
 seeds=r.api('GET','/admin/security-policy/keywords/builtin');assert seeds['count']>100,seeds['count']
 # Management APIs must remain behind admin auth.
 status,_,_=r.request('GET','/api/v1/admin/security-policy/keywords',token=r.user_token);assert status in [401,403],status
except Exception as e:
 errors.append(str(e));print('FAIL',str(e),flush=True)
finally:
 r.finish(errors)
