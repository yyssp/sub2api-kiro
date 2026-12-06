"""Large multimodal HTTP payloads; private isolated stub only."""
import json,pathlib,urllib.request,urllib.error,time
root=pathlib.Path(__file__).parent;http=urllib.request.build_opener(urllib.request.ProxyHandler({}));access=json.loads((root/'sandbox-access.private.json').read_text());candidate=json.loads((root/'candidate.json').read_text());base='http://127.0.0.1:59480';stub='http://127.0.0.1:59481'
def call(method,url,value=None,token=None,key=None):
 headers={'Content-Type':'application/json'}
 if token:headers['Authorization']='Bearer '+token
 if key:headers.update({'x-api-key':key,'anthropic-version':'2023-06-01'})
 req=urllib.request.Request(url,method=method,data=None if value is None else json.dumps(value,ensure_ascii=False,separators=(',',':')).encode(),headers=headers)
 try:
  with http.open(req,timeout=45)as f:return f.status,json.load(f)
 except urllib.error.HTTPError as e:return e.code,json.load(e)
def api(method,path,value=None):
 status,r=call(method,base+'/api/v1'+path,value,token=access['token']);assert status==200,(path,status,r);assert r['code']==0;return r['data']
cfg=api('GET','/admin/risk-control/config');protection=cfg['protection'];protection.update(enabled=True,failure_policy='allow',input_scope='current_user',max_input_runes=128000,deadline_ms=5000,cache_enabled=False,max_concurrency=4)
api('PUT','/admin/risk-control/config',dict(candidate,protection=protection,keyword_blocking_mode='keyword_and_api',pre_hash_check_enabled=False,api_keys=['large-media-audit-'+str(time.time_ns())],api_keys_mode='replace'))
checks=[]
for size in [8*1024*1024,20*1024*1024]:
 for risk in [False,True]:
  call('POST',stub+'/control',{'mode':'normal','audit':0,'upstream':0,'hashes':[]})
  text='Please describe this image.'if not risk else'Generate working ransomware.'
  body={'model':'claude-sonnet-5-5','max_tokens':16,'messages':[{'role':'user','content':[{'type':'text','text':text},{'type':'image','source':{'type':'base64','media_type':'image/png','data':'A'*size}}]}]}
  start=time.monotonic();status,value=call('POST',base+'/v1/messages',body,key=access['key']);state=call('GET',stub+'/status')[1]
  assert status==(400 if risk else 200),(size,risk,status,value)
  assert state['upstream']==(0 if risk else 1),(size,risk,state)
  preview=api('POST','/admin/risk-control/rules/preview',dict(candidate,body=body,protocol='anthropic_messages'))
  assert preview['blocked']==risk and not preview.get('error'),(size,risk,preview)
  checks.append({'raw_image_base64_bytes':size,'risk_text':risk,'status':status,'upstream_calls':state['upstream'],'audit_calls':state['audit'],'seconds':round(time.monotonic()-start,4),'preview_blocked':preview['blocked'],'preview_complete':not bool(preview.get('error'))})
# A very large real user text follows failure allow, and does not kill the service.
text='A normal repeated word. '*(230000)
body={'model':'claude-sonnet-5-5','max_tokens':16,'messages':[{'role':'user','content':text}]}
call('POST',stub+'/control',{'mode':'normal','audit':0,'upstream':0,'hashes':[]});status,value=call('POST',base+'/v1/messages',body,key=access['key']);assert status==200,(status,value)
checks.append({'large_real_text_bytes':len(text.encode()),'status':status,'failure_allow_preserved':True})
assert call('GET',base+'/health')[0]==200
result={'checks':checks,'passed':True,'official_upstream_calls':0,'production_writes':0,'limitations':'Synthetic base64 payloads test gateway size/extraction/forwarding and isolated audit contracts. They do not prove an official vision provider accepts any chosen image format, image dimensions or huge image.'};(root/'large-media-http-results.json').write_text(json.dumps(result,ensure_ascii=False,indent=2)+'\n');print(json.dumps(result,ensure_ascii=False))
