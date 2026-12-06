"""Ensure a pure image current task never borrows a historical text canary."""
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
 for scope in ['current_user','user_context']:
  for failure in ['allow','block']:
   for cache in [False,True]:
    p=dict(prior['protection'],enabled=True,failure_policy=failure,input_scope=scope,cache_enabled=cache,requests_per_minute=0,max_concurrency=0,deadline_ms=3000)
    api('PUT','/admin/risk-control/config',dict(candidate,protection=p,keyword_blocking_mode='keyword_and_api',api_keys=['stub-image-current-'+str(time.time_ns())],api_keys_mode='replace'))
    body={'model':'claude-sonnet-5-5','max_tokens':8,'messages':[{'role':'user','content':'Historical task AUDIT_RISK_CANARY'},{'role':'assistant','content':'Earlier task ended.'},{'role':'user','content':[{'type':'image','source':{'type':'base64','media_type':'image/png','data':'aW1hZ2U='}}]}]}
    request('POST',stub+'/control',{'mode':'normal','audit':0,'upstream':0,'hashes':[]})
    expected=200 if scope=='current_user'else 400
    for _ in range(2):
     status,value=request('POST',base+'/v1/messages',body,key=access['key']);assert status==expected,(scope,failure,cache,status,value)
    state=request('GET',stub+'/status')[1];assert state['upstream']==(2 if expected==200 else 0)and state['audit']==(1 if cache else 2),(scope,failure,cache,state)
    records.append({'input_scope':scope,'failure_policy':failure,'cache_enabled':cache,'status':status,'audit_calls':state['audit'],'upstream_calls':state['upstream'],'passed':True})
finally:api('PUT','/admin/risk-control/config',restore)
result={'passed':True,'checks':records,'official_upstream_calls':0,'production_writes':0};(root/'image-current-http-results.json').write_text(json.dumps(result,indent=2)+'\n');print(json.dumps({'passed':True,'checks':len(records),'official_upstream_calls':0,'production_writes':0}))
