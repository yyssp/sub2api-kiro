#!/usr/bin/env python3
"""Verify deployment presets against isolated mock accounts and persisted usage."""
import argparse,importlib.util,json,os,pathlib,datetime
root=pathlib.Path(__file__).resolve().parents[2]
spec=importlib.util.spec_from_file_location('cache',pathlib.Path(__file__).with_name('cache-gateway-e2e.py'));base=importlib.util.module_from_spec(spec);spec.loader.exec_module(base)
p=argparse.ArgumentParser();p.add_argument('--admin-file',required=True);p.add_argument('--base',default='http://127.0.0.1:48893');p.add_argument('--mock-port',type=int,default=48894);p.add_argument('--report',default='/tmp/gemini-profiles-result.json');args=p.parse_args()
credentials=json.loads(pathlib.Path(args.admin_file).read_text());os.environ['CACHE_E2E_ADMIN_EMAIL']=credentials['email'];os.environ['CACHE_E2E_ADMIN_PASSWORD']=credentials['password']
r=base.Runner(args);errors=[]
try:
 r.bootstrap();presets=json.loads((root/'deploy/examples/gemini-shaping-strategies.json').read_text())
 for preset in presets:
  case=r.setup('gemini',preset['config']['kind'],'tier',patch=preset['config']);records=[]
  for stream in [False,True]:
   for turn in [0,1]:
    rec=r.forward(case,stream,case['id']+str(stream),turn);records.append(rec);u=rec['wire'];assert u['input']>0 and u['output']>0 and u['write']==0
    assert u['input']+u['read']<=preset['config']['limits']['max_input_tokens'];assert u['output']!=1200,'preset output must differ from identity'
  r.verify_db(case,records)
  assert records[0]['wire']!=records[1]['wire'] or preset['config']['kind']=='usage_multiplier','cache algorithm must produce distinct cold/hot usage'
  date=datetime.datetime.now(datetime.timezone.utc).date().isoformat()
  for dimension,identity in [('group',case['group']['id']),('account',case['account']['id'])]:
   stats=r.api('GET',f'/admin/usage/shaping-stats?dimension={dimension}&start_date={date}&end_date={date}&timezone=UTC')
   aggregate=next(x for x in stats['breakdown'] if x['id']==identity)
   assert aggregate['comparable_requests']==4,aggregate
   assert aggregate['before_cache_hit_requests']==0,aggregate
   assert aggregate['after_cache_hit_requests']==sum(x['wire']['read']>0 for x in records),aggregate
   assert aggregate['after_cache_read_tokens']==sum(x['wire']['read'] for x in records),aggregate
   assert aggregate['before_input_tokens']==40000,aggregate
  for stream in [False,True]:
   with base.LOCK:base.CASES[case['id']]['raw']={'input':1100000,'output':100000,'read':0,'write':0}
   case['raw']=base.CASES[case['id']]['raw']
   rec=r.forward(case,stream,case['id']+'-extreme-'+str(stream));records.append(rec)
   assert rec['request_id'],'gateway must return request identity'
   case['verify_subset_ids']=[rec['request_id']];r.verify_db(case,[rec]);case.pop('verify_subset_ids')
   assert rec['wire']['input']+rec['wire']['read']<=preset['config']['limits']['max_input_tokens'],rec
   assert rec['wire']['output']<=min(20000,preset['config']['limits']['max_output_tokens']),rec
  # Validate all records using their individual upstream usage, including extremes.
  rows=r.usage_rows(case);assert len(rows)==len(records),(len(rows),len(records))
  assert all(row['input_tokens']>0 and row['output_tokens']>0 for row in rows)
  print('PASS',preset['name'],[x['wire'] for x in records[:2]],'cache stats=DB=wire; extreme bounded',flush=True)
except Exception as e:errors.append(repr(e));print('FAIL',repr(e),flush=True)
finally:r.finish(errors)
