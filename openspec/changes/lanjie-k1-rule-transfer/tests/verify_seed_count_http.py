"""Legacy same-round decode compatibility on an isolated image; never production."""
import base64,json,pathlib,time,urllib.request,urllib.error,uuid
root=pathlib.Path(__file__).parent
base='http://127.0.0.1:59480';stub='http://127.0.0.1:59481';http=urllib.request.build_opener(urllib.request.ProxyHandler({}))
access=json.loads((root/'sandbox-access.private.json').read_text());token=access['token'];key=access['key']
def request(method,path,body=None,auth=False,upstream=False):
 url=(stub if upstream else base)+path;headers={'Content-Type':'application/json'}
 if auth:headers['Authorization']='Bearer '+token
 if path=='/v1/messages':headers.update({'x-api-key':key,'anthropic-version':'2023-06-01','X-Request-ID':active_request_id})
 req=urllib.request.Request(url,method=method,headers=headers,data=None if body is None else json.dumps(body,ensure_ascii=False,separators=(',',':')).encode())
 try:
  with http.open(req,timeout=30)as f:status,raw=f.status,f.read()
 except urllib.error.HTTPError as e:status,raw=e.code,e.read()
 try:return status,json.loads(raw)
 except:return status,raw.decode()
def api(method,path,body=None):
 status,v=request(method,'/api/v1'+path,body,auth=True);assert status<300,(status,v);assert v.get('code',0)==0,v;return v.get('data')
old=api('GET','/admin/risk-control/config');checks=[]
try:
 for count in [4095,4096,4097]:
  for reverse in [False,True]:
   for failure in ['allow','block']:
    text='AB '+'x '*(count-1)+'INDEPENDENT_RISK'
    if reverse:text='x '*(count-1)+'AB INDEPENDENT_RISK'
    rule={'id':'seed-count','name':'seed-count','action':'block','scopes':['current_user'],'match':'any','unit':'message','window_chars':48,'conditions':[{'type':'contains','value':'INDEPENDENT_RISK'}],'exceptions':[{'type':'regex','value':'AB|x','case_sensitive':True}],'not':[]}
    p=dict(old['protection'],enabled=True,decode_base64=False,failure_policy=failure,input_scope='current_user',max_input_runes=128000,cache_enabled=False,requests_per_minute=0,max_concurrency=0)
    api('PUT','/admin/risk-control/config',{'enabled':True,'mode':'pre_block','keyword_blocking_mode':'keyword_only','blocked_keywords':[],'keyword_exceptions':[],'local_rules':[rule],'protection':p,'auto_ban_enabled':False,'email_on_hit':False,'all_groups':True,'record_non_hits':True})
    assert request('POST','/control',{'mode':'normal','audit':0,'upstream':0,'hashes':[]},upstream=True)[0]==200
    active_request_id=uuid.uuid4().hex;body={'model':'claude-sonnet-5-5','max_tokens':16,'messages':[{'role':'user','content':text}]};definite=count<=4096;expected=400 if definite or failure=='block'else 200
    status,value=request('POST','/v1/messages',body);assert status==expected,(count,reverse,failure,status,expected,value)
    exact=[]
    for _ in range(40):
     logs=api('GET','/admin/risk-control/logs?page=1&page_size=100&search='+active_request_id);exact=[x for x in (logs.get('items')or logs.get('data')or[])if x.get('request_id')==active_request_id]
     if exact:break
     time.sleep(.1)
    assert exact,(count,reverse,failure,'missing exact audit row');assert any(x.get('flagged')for x in exact)==definite,(count,reverse,failure,exact)
    state=request('GET','/status',upstream=True)[1];assert state['upstream']==int(expected==200),(count,state)
    checks.append({'count':count,'reverse':reverse,'failure':failure,'status':status,'expected':expected,'flagged':definite,'request_id':active_request_id,'audit_log_ids':[x['id']for x in exact],'upstream_calls':state['upstream']})
finally:
 restore={k:old[k]for k in ['enabled','mode','keyword_blocking_mode','blocked_keywords','keyword_exceptions','local_rules','protection','auto_ban_enabled','email_on_hit','all_groups','group_ids']};api('PUT','/admin/risk-control/config',restore)
result={'passed':len(checks)==12,'checks':checks,'production_writes':0,'official_upstream_calls':0};(root/'seed-count-http-results.json').write_text(json.dumps(result,ensure_ascii=False,indent=2)+'\n');assert result['passed'];print(json.dumps({'passed':True,'checks':len(checks)}))
