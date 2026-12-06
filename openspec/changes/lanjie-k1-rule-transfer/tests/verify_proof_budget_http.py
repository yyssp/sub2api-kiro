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
old=api('GET','/admin/risk-control/config');candidate=json.loads((root/'candidate.json').read_text());enc=lambda x:base64.b64encode(x.encode()).decode();checks=[]
def rule(exception):return {'id':'proof-regression','name':'proof-regression','action':'block','scopes':['current_user'],'match':'any','unit':'message','window_chars':48,'conditions':[{'type':'contains','value':'DEFINITE_RISK'}],'exceptions':[exception],'not':[]}
fixtures=[
 ('multi-seed','AXB '*100+'q'*10000+'Z\nDEFINITE_RISK',rule({'type':'regex','value':'A.*?B|X.*Z','case_sensitive':True}),[],[],True),
 ('unicode-seed','甲X乙 '*100+'q'*10000+'Z\nDEFINITE_RISK',rule({'type':'regex','value':'甲.*?乙|X.*Z','case_sensitive':True}),[],[],True),
 ('local-anchored',enc('BEGIN'+'a '*16384+'END\nDEFINITE_RISK'),rule({'type':'regex','value':r'\ABEGIN(?s:.*)END'}),[],[],True),
 ('local-covered',enc('BEGIN'+'a '*16384+'DEFINITE_RISK END'),rule({'type':'regex','value':r'\ABEGIN(?s:.*)END'}),[],[],False),
 ('raw-legacy-start','LEGACY_RISK\n'+'A'*(300*1024),None,['LEGACY_RISK'],[{'keyword':'LEGACY_RISK','condition':{'type':'contains','value':'safe LEGACY_RISK'}}],True),
 ('raw-legacy-end','A'*(300*1024)+'\nLEGACY_RISK',None,['LEGACY_RISK'],[{'keyword':'LEGACY_RISK','condition':{'type':'contains','value':'safe LEGACY_RISK'}}],True),
 ('raw-legacy-known-mismatch','safeX LEGACY_RISK\n'+'A'*(300*1024),None,['LEGACY_RISK'],[{'keyword':'LEGACY_RISK','condition':{'type':'regex','value':r'safe\s+LEGACY_RISK'}}],True),
 ('raw-legacy-unicode-mismatch','ſafeX LEGACY_RISK\n'+'A'*(300*1024),None,['LEGACY_RISK'],[{'keyword':'LEGACY_RISK','condition':{'type':'regex','value':r'safe\s+LEGACY_RISK'}}],True),
 ('raw-legacy-word-boundary','A'*(300*1024)+' Xsafe LEGACY_RISK',None,['LEGACY_RISK'],[{'keyword':'LEGACY_RISK','condition':{'type':'word','value':'safe LEGACY_RISK'}}],True),
 ('raw-legacy-word-unicode','A'*(300*1024)+' 中safe LEGACY_RISK',None,['LEGACY_RISK'],[{'keyword':'LEGACY_RISK','condition':{'type':'word','value':'safe LEGACY_RISK'}}],True),
 ('raw-legacy-finite-repeat','A'*(300*1024)+' LEGACY_RISK',None,['LEGACY_RISK'],[{'keyword':'LEGACY_RISK','condition':{'type':'regex','value':'A{1000}SAFE LEGACY_RISK'}}],True),
 ('local-mixed-anchor',enc('BEGIN'+'a '*16384+'END\nDEFINITE_RISK'),rule({'type':'regex','value':r'\ABEGIN(?s:.*)END|SAFE DEFINITE_RISK','case_sensitive':True}),[],[],True),
 ('raw-legacy-finite-five','A'*(300*1024)+' LEGACY_RISK',None,['LEGACY_RISK'],[{'keyword':'LEGACY_RISK','condition':{'type':'regex','value':'A{1000}'*5+'SAFE LEGACY_RISK'}}],True),
 ('raw-legacy-finite-eight','A'*(300*1024)+' LEGACY_RISK',None,['LEGACY_RISK'],[{'keyword':'LEGACY_RISK','condition':{'type':'regex','value':'A{1000}'*8+'SAFE LEGACY_RISK','case_sensitive':True}}],True),
 ('raw-legacy-regex','LEGACY_RISK\n'+'A'*(300*1024),None,['LEGACY_RISK'],[{'keyword':'LEGACY_RISK','condition':{'type':'regex','value':r'safe\s+LEGACY_RISK'}}],True),
]
try:
 for count in [0,49,52]:
  for failure in ['allow','block']:
   for name,text,extra,keywords,exceptions,risk in fixtures:
    p=dict(old['protection'],enabled=True,decode_base64=True,failure_policy=failure,input_scope='current_user',max_input_runes=128000,cache_enabled=False,requests_per_minute=0,max_concurrency=0)
    saved=api('PUT','/admin/risk-control/config',{'enabled':True,'mode':'pre_block','keyword_blocking_mode':'keyword_only','blocked_keywords':keywords,'keyword_exceptions':exceptions,'local_rules':candidate['local_rules'][:count]+([extra]if extra else[]),'protection':p,'auto_ban_enabled':False,'email_on_hit':False,'all_groups':True,'record_non_hits':True})
    assert request('POST','/control',{'mode':'normal','audit':0,'upstream':0,'hashes':[]},upstream=True)[0]==200
    active_request_id=uuid.uuid4().hex
    body={'model':'claude-sonnet-5-5','max_tokens':16,'messages':[{'role':'user','content':text}]};status,value=request('POST','/v1/messages',body);expected=400 if risk else 200
    assert status==expected,(count,failure,name,status,expected,value)
    if risk:assert value['error'].get('code',value['error'].get('type'))=='content_policy_violation',(name,value)
    exact=[]
    for _ in range(40):
     logs=api('GET','/admin/risk-control/logs?page=1&page_size=100&search='+active_request_id)
     exact=[x for x in (logs.get('items')or logs.get('data')or[])if x.get('request_id')==active_request_id]
     if (risk and any(x.get('flagged')for x in exact))or(not risk and exact):break
     time.sleep(.1)
    assert exact,(name,'no exact audit receipt',active_request_id)
    assert any(x.get('flagged')for x in exact)==risk,(name,'guilt must match proof',exact)
    assert all(not x.get('error')for x in exact if x.get('flagged')),(name,'fault was misclassified',exact)
    state=request('GET','/status',upstream=True)[1];assert state['upstream']==int(not risk),(name,state)
    checks.append({'name':name,'request_id':active_request_id,'audit_log_ids':[x['id']for x in exact],'flagged':any(x.get('flagged')for x in exact),'base_rules':count,'failure':failure,'status':status,'expected':expected,'proof_error_code':value['error'].get('code',value['error'].get('type'))if risk else None,'upstream_calls':state['upstream']})
finally:
 restore={k:old[k]for k in ['enabled','mode','keyword_blocking_mode','blocked_keywords','keyword_exceptions','local_rules','protection','auto_ban_enabled','email_on_hit','all_groups','group_ids']};api('PUT','/admin/risk-control/config',restore)
result={'passed':len(checks)==90,'checks':checks,'production_writes':0,'official_upstream_calls':0};(root/'proof-budget-http-results.json').write_text(json.dumps(result,ensure_ascii=False,indent=2)+'\n');assert result['passed'];print(json.dumps({'passed':True,'checks':len(checks)}))
