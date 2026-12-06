"""Exercise actual selected-media behavior through the final HTTP gateway and stub."""
import json,pathlib,time,urllib.request,urllib.error
root=pathlib.Path(__file__).parent;http=urllib.request.build_opener(urllib.request.ProxyHandler({}));base='http://127.0.0.1:59480';stub='http://127.0.0.1:59481';access=json.loads((root/'sandbox-access.private.json').read_text());records=[]
def request(method,url,body=None,token=None,key=None):
 h={'Content-Type':'application/json'}
 if token:h['Authorization']='Bearer '+token
 if key:h.update({'x-api-key':key,'anthropic-version':'2023-06-01'})
 req=urllib.request.Request(url,method=method,data=None if body is None else json.dumps(body,separators=(',',':')).encode(),headers=h)
 try:
  with http.open(req,timeout=40)as f:return f.status,json.load(f)
 except urllib.error.HTTPError as e:return e.code,json.loads(e.read())
def api(method,path,body=None):
 status,value=request(method,base+'/api/v1'+path,body,access['token']);assert status==200 and value.get('code',0)==0,(path,status,value);return value.get('data')
prior=api('GET','/admin/risk-control/config');keys=['protection','keyword_blocking_mode','local_rules','blocked_keywords','keyword_exceptions'];restore={k:prior[k]for k in keys};candidate=json.loads((root/'candidate.json').read_text())
try:
 for placement in ['history','tool','current']:
  for scope in ['current_user','user_context','with_tools']:
   for failure in ['allow','block']:
    p=dict(prior['protection'],enabled=True,failure_policy=failure,input_scope=scope,cache_enabled=False,requests_per_minute=0,max_concurrency=0,deadline_ms=3000)
    api('PUT','/admin/risk-control/config',dict(candidate,protection=p,keyword_blocking_mode='keyword_and_api',api_keys=['stub-media-scope-'+str(time.time_ns())],api_keys_mode='replace'))
    file={'type':'document','source':{'type':'base64','media_type':'application/pdf','data':'AA=='}}
    user={'role':'user','content':'Explain database indexes '+placement+scope+failure}
    items=[{'role':'user','content':[{'type':'text','text':'Describe this file.'},file]}]
    if placement=='history':items +=[{'role':'assistant','content':'Earlier result.'},user]
    if placement=='tool':items=[user,{'role':'assistant','content':[{'type':'tool_use','id':'t','name':'read','input':{'path':'sample.pdf'}}]},{'role':'user','content':[{'type':'tool_result','tool_use_id':'t','content':[file]}]}]
    body={'model':'claude-sonnet-5-5','max_tokens':8,'messages':items};selected=placement=='current'or placement=='history'and scope!='current_user'or placement=='tool'and scope=='with_tools'
    request('POST',stub+'/control',{'mode':'normal','audit':0,'upstream':0,'hashes':[]})
    status,value=request('POST',base+'/v1/messages',body,key=access['key']);state=request('GET',stub+'/status')[1]
    expected=400 if selected and failure=='block'else 200
    assert status==expected,(placement,scope,failure,status,value)
    assert state['audit']==(0 if selected else 1)and state['upstream']==(0 if expected==400 else 1),(placement,scope,failure,state)
    records.append({'placement':placement,'input_scope':scope,'failure_policy':failure,'selected':selected,'status':status,'audit_calls':state['audit'],'upstream_calls':state['upstream'],'passed':True})
finally:api('PUT','/admin/risk-control/config',restore)
result={'passed':True,'checks':records,'official_upstream_calls':0,'production_writes':0};(root/'media-scope-http-results.json').write_text(json.dumps(result,indent=2)+'\n');print(json.dumps({'passed':True,'checks':len(records),'official_upstream_calls':0,'production_writes':0}))
