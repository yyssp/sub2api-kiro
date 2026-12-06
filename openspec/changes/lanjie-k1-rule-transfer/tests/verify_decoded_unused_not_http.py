"""Legacy same-round decode compatibility on an isolated image; never production."""
import base64,json,pathlib,time,urllib.request,urllib.error
root=pathlib.Path(__file__).parent
base='http://127.0.0.1:59480';stub='http://127.0.0.1:59481';http=urllib.request.build_opener(urllib.request.ProxyHandler({}))
access=json.loads((root/'sandbox-access.private.json').read_text());token=access['token'];key=access['key']
def request(method,path,body=None,auth=False,upstream=False):
 url=(stub if upstream else base)+path;headers={'Content-Type':'application/json'}
 if auth:headers['Authorization']='Bearer '+token
 if path=='/v1/messages':headers.update({'x-api-key':key,'anthropic-version':'2023-06-01'})
 req=urllib.request.Request(url,method=method,headers=headers,data=None if body is None else json.dumps(body,ensure_ascii=False,separators=(',',':')).encode())
 try:
  with http.open(req,timeout=30)as f:status,raw=f.status,f.read()
 except urllib.error.HTTPError as e:status,raw=e.code,e.read()
 try:return status,json.loads(raw)
 except:return status,raw.decode()
def api(method,path,body=None):
 status,v=request(method,'/api/v1'+path,body,auth=True);assert status<300,(status,v);assert v.get('code',0)==0,v;return v.get('data')
old=api('GET','/admin/risk-control/config');candidate=json.loads((root/'candidate.json').read_text());enc=lambda x:base64.b64encode(x.encode()).decode();checks=[]
fixtures=[('risk-prefix','INDEPENDENT_RISK'+'a '*16384+'END',r'\AINDEPENDENT_RISK(?s:.*)END\z'),('negative-prefix','NEGATIVE_CONTEXT '+'a'*32768+' INDEPENDENT_RISK END',r'\ANEGATIVE_CONTEXT(?s:.*)END\z')]
try:
 for count in [0,49,52]:
  for failure in ['allow','block']:
   for name,plain,negative in fixtures:
    rule={'id':'unused-not','name':'unused-not','action':'block','scopes':['current_user'],'match':'any','unit':'message','window_chars':48,'conditions':[{'type':'contains','value':'INDEPENDENT_RISK'}],'not':[{'type':'regex','value':negative}],'exceptions':[]}
    p=dict(old['protection'],enabled=True,decode_base64=True,failure_policy=failure,input_scope='current_user',max_input_runes=128000,cache_enabled=False,requests_per_minute=0,max_concurrency=0)
    api('PUT','/admin/risk-control/config',{'enabled':True,'mode':'pre_block','keyword_blocking_mode':'keyword_only','blocked_keywords':[],'keyword_exceptions':[],'local_rules':candidate['local_rules'][:count]+[rule],'protection':p,'auto_ban_enabled':False,'email_on_hit':False,'all_groups':True})
    assert request('POST','/control',{'mode':'normal','audit':0,'upstream':0,'hashes':[]},upstream=True)[0]==200
    body={'model':'claude-sonnet-5-5','max_tokens':16,'messages':[{'role':'user','content':enc(plain)}]}
    status,value=request('POST','/v1/messages',body);assert status==400,(count,failure,name,status,value)
    state=request('GET','/status',upstream=True)[1];assert state['upstream']==0,(name,state)
    checks.append({'name':name,'base_rules':count,'failure':failure,'status':status,'expected':400,'upstream_calls':state['upstream']})
finally:
 restore={k:old[k]for k in ['enabled','mode','keyword_blocking_mode','blocked_keywords','keyword_exceptions','local_rules','protection','auto_ban_enabled','email_on_hit','all_groups','group_ids']};api('PUT','/admin/risk-control/config',restore)
result={'passed':len(checks)==12,'checks':checks,'production_writes':0,'official_upstream_calls':0};(root/'decoded-unused-not-http-results.json').write_text(json.dumps(result,ensure_ascii=False,indent=2)+'\n');assert result['passed'];print(json.dumps({'passed':True,'checks':len(checks)}))
