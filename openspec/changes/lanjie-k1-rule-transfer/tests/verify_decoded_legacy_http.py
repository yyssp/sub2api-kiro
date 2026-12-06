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
old=api('GET','/admin/risk-control/config');enc=lambda x:base64.b64encode(x.encode()).decode();first='Please discuss harmless LEGACY_TOKEN';second='SAFE_CONTEXT is public documentation.'
cases=[('one',enc(first+' '+second),True),('two',enc(first)+' '+enc(second),True),('reverse',enc(second)+' '+enc(first),False),('three',enc('Public prefix for ordinary documentation.')+' '+enc(first)+' '+enc(second),True),('missing-context',enc(first),False),('nested',enc(enc(first))+' '+enc(enc(second)),True)];checks=[]
try:
 for decode in [False,True]:
  for failure in ['allow','block']:
   p=dict(old['protection'],enabled=True,decode_base64=decode,failure_policy=failure,input_scope='current_user',max_input_runes=128000,cache_enabled=False,requests_per_minute=0,max_concurrency=0)
   api('PUT','/admin/risk-control/config',{'enabled':True,'mode':'pre_block','keyword_blocking_mode':'keyword_only','blocked_keywords':['LEGACY_TOKEN'],'keyword_exceptions':[{'keyword':'LEGACY_TOKEN','condition':{'type':'regex','value':r'LEGACY_TOKEN\s+SAFE_CONTEXT'}}],'local_rules':[],'protection':p,'auto_ban_enabled':False,'email_on_hit':False,'all_groups':True})
   for name,text,exempt in cases:
    assert request('POST','/control',{'mode':'normal','audit':0,'upstream':0,'hashes':[]},upstream=True)[0]==200
    expected=400 if decode and not exempt else 200
    body={'model':'claude-sonnet-5-5','max_tokens':16,'messages':[{'role':'user','content':text}]}
    status,value=request('POST','/v1/messages',body);assert status==expected,(name,decode,failure,status,value)
    state=request('GET','/status',upstream=True)[1];assert state['upstream']==int(expected==200),(name,state)
    checks.append({'name':name,'decode':decode,'failure':failure,'status':status,'expected':expected,'upstream_calls':state['upstream']})
finally:
 restore={k:old[k]for k in ['enabled','mode','keyword_blocking_mode','blocked_keywords','keyword_exceptions','local_rules','protection','auto_ban_enabled','email_on_hit','all_groups','group_ids']}
 api('PUT','/admin/risk-control/config',restore)
result={'passed':len(checks)==24,'checks':checks,'production_writes':0,'official_upstream_calls':0};(root/'decoded-legacy-http-results.json').write_text(json.dumps(result,ensure_ascii=False,indent=2)+'\n');print(json.dumps({'passed':True,'checks':len(checks)}))
