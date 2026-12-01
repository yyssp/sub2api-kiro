#!/usr/bin/env python3
"""Validate complete migrated strategy configurations through local HTTP billing."""
import argparse
import copy
import importlib.util
import json
import os
from pathlib import Path
import traceback
import urllib.parse

spec=importlib.util.spec_from_file_location('gateway',Path(__file__).with_name('cache-gateway-e2e.py'));g=importlib.util.module_from_spec(spec);spec.loader.exec_module(g)

def main():
 p=argparse.ArgumentParser(description=__doc__)
 p.add_argument('--base',default='http://127.0.0.1:48788');p.add_argument('--mock-port',type=int,default=48791)
 p.add_argument('--env-file',type=Path,required=True);p.add_argument('--input',type=Path,required=True);p.add_argument('--report',required=True)
 args=p.parse_args();assert urllib.parse.urlparse(args.base).hostname in ['localhost','127.0.0.1']
 env=json.loads(args.env_file.read_text());os.environ['CACHE_E2E_ADMIN_EMAIL']=env['ADMIN_EMAIL'];os.environ['CACHE_E2E_ADMIN_PASSWORD']=env['ADMIN_PASSWORD']
 runner=g.Runner(args);errors=[]
 try:
  runner.bootstrap()
  for strategy in json.loads(args.input.read_text())['strategies']:
   cfg=strategy['config'];kind=cfg['kind']
   case=runner.setup('anthropic',kind,'migrated-'+str(strategy['id']),cfg,{'input':10000,'output':2500,'read':0,'write':0})
   records=[]
   for stream in [False,True]:
    session=case['id']+'-'+str(stream)
    for turn in [0,1]:
     body=runner.body(case,stream,session,turn);body['system'][0]['text']='stable reference source '*5000
     rec=runner.forward(case,stream,session,turn,body=body);records.append(rec)
     u=rec['wire'];assert u['input']>0 and u['output']>0
     if kind=='stable_segment_cache':
      assert u['read']+u['write']>0,(strategy['id'],stream,turn,'stable segment caches lost',u)
      if turn==0:assert u['write']>0,(strategy['id'],'cold write missing',u)
      else:assert u['read']>0,(strategy['id'],'hot read missing',u)
     if strategy['name'].endswith('/na'):assert u['read']==u['write']==0,(strategy['id'],'no_cache leaked upstream buckets')
   rows=runner.verify_db(case,records)
   runner.checkpoints.append({'source_strategy_id':strategy['id'],'source_name':strategy['name'],'kind':kind,'requests':4,'raw_costs':[r['raw_total_cost'] for r in rows],'final_costs':[r['total_cost'] for r in rows],'wire':[r['wire'] for r in records],'passed':True})
   print('PASS',strategy['id'],strategy['name'],kind,'configured HTTP/cold/hot/stream/nonstream/DB/price',flush=True)
 except Exception as exc:
  errors.append(repr(exc));traceback.print_exc()
 finally:runner.finish(errors)

if __name__=='__main__':main()
