#!/usr/bin/env python3
"""Verify deployment presets against isolated mock accounts and persisted usage."""
import argparse,importlib.util,json,os,pathlib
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
  print('PASS',preset['name'],[x['wire'] for x in records[:2]],flush=True)
except Exception as e:errors.append(repr(e));print('FAIL',repr(e),flush=True)
finally:r.finish(errors)
