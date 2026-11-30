#!/usr/bin/env python3
"""Exercise built-in keyword settings against an isolated gateway, DB and mock upstream."""
import argparse,importlib.util,json,os,pathlib
spec=importlib.util.spec_from_file_location('cache',pathlib.Path(__file__).with_name('cache-gateway-e2e.py'));base=importlib.util.module_from_spec(spec);spec.loader.exec_module(base)
p=argparse.ArgumentParser();p.add_argument('--base',default='http://127.0.0.1:48893');p.add_argument('--mock-port',type=int,default=48894);p.add_argument('--report',default='/tmp/security-builtin-result.json');p.add_argument('--admin-file',required=True);args=p.parse_args()
c=json.loads(pathlib.Path(args.admin_file).read_text());os.environ['CACHE_E2E_ADMIN_EMAIL']=c['email'];os.environ['CACHE_E2E_ADMIN_PASSWORD']=c['password']
r=base.Runner(args);errors=[];original=None;custom=[]
def selection(words):return [{'keyword':word['keyword'],'enabled':word['enabled']} for word in words]
def set_words(changes):return r.api('PUT','/admin/security-policy/keywords/builtin',{'keywords':changes})
def change(word,enabled):return {'keyword':word,'enabled':enabled}
try:
 r.bootstrap();original=r.api('GET','/admin/security-policy/keywords/builtin')['keywords'];assert len(original)==126
 # Isolation is required because these settings affect every enabled group.
 groups=r.api('GET','/admin/groups?page=1&page_size=100');groups=groups.get('items',[]) if isinstance(groups,dict) else groups
 assert not any(g.get('security_policy_enabled') for g in groups),'requires isolated DB without active group policies'
 for protocol in ['anthropic','gemini']:
  for stream in [False,True]:
   set_words([change('破解教程',True)])
   case=r.setup(protocol,'usage_multiplier','builtin-'+str(stream),patch={'usage_multiplier':{'input':{'multiplier':0.5}}});gid=case['group']['id']
   r.api('PUT',f'/admin/groups/{gid}',{'security_policy_enabled':True,'security_policy_mode':'block_request','security_policy_email_enabled':False})
   body=r.body(case,stream,case['id']);path='/v1/messages' if protocol=='anthropic' else '/v1beta/models/gemini-2.5-pro:'+('streamGenerateContent?alt=sse' if stream else 'generateContent')
   if protocol=='anthropic':body['messages'][-1]['content']='破解教程'
   else:body['contents'][-1]['parts']=[{'text':'破解教程'}]
   def blocked():
    before=len(base.CALLS);status,text,_=r.request('POST',path,body,key=case['key']['key']);assert status==403,(status,text[:200]);assert len(base.CALLS)==before
   blocked();assert not r.usage_rows(case)
   set_words([change('破解教程',False)])
   actual=r.api('GET','/admin/security-policy/keywords/builtin')['keywords'];assert next(w for w in actual if w['keyword']=='破解教程')['enabled'] is False
   records=[r.forward(case,stream,case['id'],body=body)];r.verify_db(case,records)
   set_words([change(w['keyword'],False) for w in original])
   words=r.api('GET','/admin/security-policy/keywords/builtin')['keywords'];assert all(not w['enabled'] for w in words)
   records.append(r.forward(case,stream,case['id'],body=body));r.verify_db(case,records)
   word=r.api('POST','/admin/security-policy/keywords',{'group_id':gid,'keyword':'破解教程','category':'custom'});custom.append(word['id'])
   blocked();r.api('DELETE',f'/admin/security-policy/keywords/{word["id"]}');custom.remove(word['id'])
   set_words([change('破解教程',True)]);blocked()
   set_words([change('破解教程',False)]);records.append(r.forward(case,stream,case['id'],body=body));r.verify_db(case,records)
   r.checkpoints.append({'protocol':protocol,'stream':stream,'enabledBlocks':True,'disabledAllows':True,'allOffAllows':True,'sameCustomStillBlocks':True,'reenableBlocks':True,'wireDbCost':True})
   print('PASS',protocol,stream,'builtin enable/disable/all-off/custom-independence/wire=db=cost',flush=True)
 before=r.api('GET','/admin/security-policy/keywords/builtin')
 for changes in [[],[{'keyword':'破解教程'}],[change('unknown',False)],[change('破解教程',False),change('破解教程',True)],[change('破解教程',True),change('unknown',False)]]:
  status,_,_=r.request('PUT','/api/v1/admin/security-policy/keywords/builtin',{'keywords':changes},token=r.admin);assert status==400,status
 assert before==r.api('GET','/admin/security-policy/keywords/builtin')
 status,_,_=r.request('PUT','/api/v1/admin/security-policy/keywords/builtin',{'keywords':[change('破解教程',True)]},token=r.user_token);assert status in [401,403],status
except Exception as e:errors.append(repr(e));print('FAIL',repr(e),flush=True)
finally:
 for word_id in custom:
  try:r.api('DELETE',f'/admin/security-policy/keywords/{word_id}')
  except Exception as e:errors.append(repr(e))
 if original:
  try:set_words(selection(original))
  except Exception as e:errors.append(repr(e))
 r.finish(errors)
