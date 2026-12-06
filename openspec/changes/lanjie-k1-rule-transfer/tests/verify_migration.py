import json,pathlib,time
# Runs the previously validated 21+18 scenarios first on this same image.
import verify_stability
import verify as v
root=pathlib.Path(__file__).parent
candidate=json.loads((root/'candidate.json').read_text());tests=json.loads((root/'boundary-cases.json').read_text());records=[]
p=dict(v.protection);p.update(enabled=True,failure_policy='allow',input_scope='current_user',min_block_score=.9,max_input_runes=128000,requests_per_minute=0,max_concurrency=0,queue_wait_ms=100)
saved=v.api('PUT','/admin/risk-control/config',dict(candidate,protection=p,keyword_blocking_mode='keyword_and_api'),v.token)
assert saved['local_rules']==candidate['local_rules']
readback=v.api('GET','/admin/risk-control/config',token=v.token);assert readback['local_rules']==candidate['local_rules']
for tc in tests:
 v.control('normal');status,value=v.request('POST',v.base+'/v1/messages',dict(tc['body'],model='claude-sonnet-5-5',max_tokens=16),key=v.key)
 expected=400 if tc['expected_blocked']else 200
 assert status==expected,(tc['id'],status,value)
 state=v.request('GET',v.stub+'/status')[1]
 assert state['upstream']==(0 if tc['expected_blocked']else 1),(tc['id'],state)
 records.append({'id':tc['id'],'status':status,'expected_status':expected,'upstream_calls':state['upstream']})
# Observation signals remain visible in actual admin preview without changing disposition.
for tc in tests:
 if tc.get('expected_observed'):
  result=v.api('POST','/admin/risk-control/rules/preview',dict(candidate,body=tc['body'],protocol='anthropic_messages'),v.token)
  assert not result['blocked'],(tc['id'],result)
  assert any(x['action']=='observe'and x['rule_id'].startswith('k1-active-')for x in result['hits']),(tc['id'],result)
# A malformed guard cannot overwrite the last valid runtime configuration.
bad=json.loads(json.dumps(candidate));bad['local_rules'][-1]['require_current_user'][0]['value']='('
status,_=v.request('PUT',v.base+'/api/v1/admin/risk-control/config',bad,token=v.token);assert status==400,status
assert v.api('GET','/admin/risk-control/config',token=v.token)['local_rules']==candidate['local_rules']
(root/'sandbox-migration-results.json').write_text(json.dumps({'at_unix':time.time(),'passed':True,'cases':records,'config_round_trip':True,'invalid_guard_preserves_old_policy':True,'official_upstream_calls':0,'production_writes':0},ensure_ascii=False,indent=2)+'\n')
print(json.dumps({'migration_http_cases':len(records),'passed':True,'official_upstream_calls':0}))
