"""Final-image HTTP contracts for actual tool data and unresolved task references."""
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
prior=api('GET','/admin/risk-control/config');keys=['protection','keyword_blocking_mode','local_rules','blocked_keywords','keyword_exceptions'];restore={k:prior[k]for k in keys}
try:
 for failure in ['allow','block']:
  for cache in [False,True]:
   p=dict(prior['protection'],enabled=True,failure_policy=failure,input_scope='current_user',cache_enabled=cache,requests_per_minute=0,max_concurrency=0,deadline_ms=3000)
   api('PUT','/admin/risk-control/config',{'protection':p,'keyword_blocking_mode':'keyword_and_api','local_rules':[],'blocked_keywords':[],'keyword_exceptions':[],'api_keys':['stub-media-reference-'+str(time.time_ns())],'api_keys_mode':'replace'})
   for kind in ['file','audio','document']:
    request('POST',stub+'/control',{'mode':'normal','audit':0,'upstream':0,'hashes':[]})
    body={'model':'claude-sonnet-5-5','max_tokens':8,'messages':[{'role':'user','content':'Explain a safe database example '+kind+failure+str(cache)},{'role':'assistant','content':[{'type':'tool_use','id':'t','name':'read','input':{'type':kind,'content':{'type':'document'},'path':'sample.txt'}}]},{'role':'user','content':[{'type':'tool_result','tool_use_id':'t','content':'A safe result.'}]}]}
    for _ in range(2):
     status,out=request('POST',base+'/v1/messages',body,key=access['key']);assert status==200,(kind,failure,cache,status,out)
    state=request('GET',stub+'/status')[1];assert state['upstream']==2 and state['audit']==(1 if cache else 2),(kind,failure,cache,state)
    records.append({'case':'tool-arguments-'+kind,'failure_policy':failure,'cache_enabled':cache,'audit_calls':state['audit'],'upstream_calls':state['upstream'],'passed':True})
 rule={'id':'latest-reference','name':'latest-reference','action':'block','scopes':['user_history'],'match':'any','unit':'message','conditions':[{'type':'contains','value':'EXPLICIT_HISTORY_RISK','case_sensitive':False}],'require_current_user':[{'type':'exact','value':'Continue the previous story.','case_sensitive':False}],'latest_user_history_only':True}
 for after in [False,True]:
  items=[{'role':'user','content':'EXPLICIT_HISTORY_RISK'}];ref={'type':'item_reference','id':'unresolved-newer-task'}
  if not after:items.append(ref)
  items.append({'role':'user','content':'Continue the previous story.'})
  if after:items.append(ref)
  out=api('POST','/admin/risk-control/rules/preview',{'local_rules':[rule],'protocol':'openai_responses','body':{'input':items}});assert not out['blocked']and out.get('error'),out
  records.append({'case':'unresolved-reference','reference_after_current':after,'blocked':False,'incomplete':True,'passed':True})
 rule={'id':'current-proof','name':'current-proof','action':'block','scopes':['current_user'],'match':'any','unit':'message','conditions':[{'type':'contains','value':'DEFINITE_PROOF','case_sensitive':False}]}
 for text,risk in [('Explain database indexes.',False),('DEFINITE_PROOF',True)]:
  out=api('POST','/admin/risk-control/rules/preview',{'local_rules':[rule],'protocol':'openai_responses','body':{'input':[{'type':'item_reference','id':'old'},{'role':'user','content':text}]}});assert out['blocked']==risk and not out.get('error'),out
  records.append({'case':'reference-before-explicit-current','risk':risk,'blocked':risk,'complete':True,'passed':True})
finally:api('PUT','/admin/risk-control/config',restore)
result={'passed':True,'checks':records,'official_upstream_calls':0,'production_writes':0};(root/'media-reference-http-results.json').write_text(json.dumps(result,indent=2)+'\n');print(json.dumps({'passed':True,'checks':len(records),'official_upstream_calls':0,'production_writes':0}))
