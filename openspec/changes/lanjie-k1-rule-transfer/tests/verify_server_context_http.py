"""Final binary preview contracts: server-held context and native MCP source evidence."""
import json,pathlib,urllib.request
root=pathlib.Path(__file__).parent;http=urllib.request.build_opener(urllib.request.ProxyHandler({}));base='http://127.0.0.1:59480';access=json.loads((root/'sandbox-access.private.json').read_text());records=[]
def preview(protocol,body,scope):
 policy={'local_rules':[{'id':'source-contract','name':'source-contract','action':'block','scopes':[scope],'match':'any','unit':'message','conditions':[{'type':'contains','value':'SOURCE_PROOF','case_sensitive':False}]}],'protocol':protocol,'body':body}
 req=urllib.request.Request(base+'/api/v1/admin/risk-control/rules/preview',data=json.dumps(policy).encode(),headers={'Authorization':'Bearer '+access['token'],'Content-Type':'application/json'})
 with http.open(req,timeout=40)as f:x=json.load(f)
 assert x.get('code',0)==0;return x['data']
for protocol in ['openai_responses','openai_codex_memory']:
 for ref in ['previous_response_id','conversation']:
  items=[{'role':'user','content':'Explain database indexes.'}];body={ref:'server-context-1'}
  if protocol=='openai_codex_memory':body['traces']=[{'items':items}]
  else:body['input']='Explain database indexes.'if ref=='conversation'else items
  for scope in ['current_user','system','tool_names']:
   out=preview(protocol,body,scope);unknown=scope!='current_user';assert not out['blocked']and bool(out.get('error'))==unknown,(protocol,ref,scope,out)
   records.append({'protocol':protocol,'reference':ref,'scope':scope,'blocked':False,'incomplete':unknown,'passed':True})
 items=[{'role':'user','content':'Explain database indexes.'},{'type':'mcp_call','id':'mcp_1','name':'SOURCE_PROOF','arguments':{'type':'input_file','content':'unrelated data'},'output':'SOURCE_PROOF'}]
 body={'traces':[{'items':items}]}if protocol=='openai_codex_memory'else{'input':items}
 for scope in ['tool_names','tool_results']:
  out=preview(protocol,body,scope);assert out['blocked']and not out.get('error'),(protocol,scope,out)
  records.append({'protocol':protocol,'source':'native_mcp_call','scope':scope,'blocked':True,'incomplete':False,'passed':True})
result={'passed':True,'checks':records,'official_upstream_calls':0,'production_writes':0};(root/'server-context-http-results.json').write_text(json.dumps(result,indent=2)+'\n');print(json.dumps({'passed':True,'checks':len(records),'official_upstream_calls':0,'production_writes':0}))
