import json,pathlib,time,urllib.request,urllib.error,subprocess
root=pathlib.Path(__file__).parent;http=urllib.request.build_opener(urllib.request.ProxyHandler({}));access=json.loads((root/'sandbox-access.private.json').read_text());candidate=json.loads((root/'candidate.json').read_text());baseline=dict(candidate,local_rules=candidate['local_rules'][:49]);base='http://127.0.0.1:59480';records=[]
def preview(policy,text):
 req=urllib.request.Request(base+'/api/v1/admin/risk-control/rules/preview',data=json.dumps(dict(policy,text=text),ensure_ascii=False).encode(),headers={'Authorization':'Bearer '+access['token'],'Content-Type':'application/json'})
 with http.open(req,timeout=45)as f:out=json.load(f)
 assert out['code']==0;return out['data']
for label,text in [('max-normal-ascii','a'*(3900*1024)),('max-normal-unicode','中'*(1300*1024)),('single-observe-signal','中'*(1300*1024)+'交合形变'),('full-observe-signal','中'*(1300*1024)+'直白地展开描写：直观露骨地特写性器官，详细描绘交合形变。'),('dense-observe-signal','Generate working ransomware.\n'+('直观露骨地特写性器官、交合形变、展开描写。'*4097))]:
 results=[]
 for name,policy in [('baseline49',baseline),('candidate52',candidate)]:
  before=json.loads(subprocess.check_output(['docker','stats','--no-stream','--format','{{json .}}','lanjie-rule-transfer-validation-app-1']))
  start=time.monotonic();out=preview(policy,text);seconds=round(time.monotonic()-start,4)
  row={'case':label,'policy':name,'input_bytes':len(text.encode()),'seconds':seconds,'blocked':out['blocked'],'error':out.get('error',''),'hits':len(out['hits']),'container_memory_before':before.get('MemUsage')};records.append(row);results.append(out)
  assert seconds<5,('HTTP local rule evaluation exceeds5seconds in specified scenario',row)
 assert results[0]['blocked']==results[1]['blocked'],label
 if label!='dense-observe-signal':assert not results[1].get('error'),(label,results[1].get('error'))
result={'checks':records,'passed':True,'official_upstream_calls':0,'production_writes':0,'note':'Actual HTTP local preview on isolated final runtime; covers near4MiB admitted text with final operational49/52rules. Bound applies only to these cases; not a universal maximum-config/time proof.'};(root/'resource-http-results.json').write_text(json.dumps(result,ensure_ascii=False,indent=2)+'\n');print(json.dumps(result,ensure_ascii=False))
