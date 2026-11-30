#!/usr/bin/env python3
"""Validate compensation, raw/final billing and stats through a running local mock gateway."""
import argparse
import importlib.util
import json
import math
import os
from pathlib import Path
import time
import traceback

spec=importlib.util.spec_from_file_location('gateway',Path(__file__).with_name('cache-gateway-e2e.py'))
g=importlib.util.module_from_spec(spec);spec.loader.exec_module(g)

def official_cost(protocol, usage):
 # Both fixture models have a strict 200k prompt pricing threshold.
 long_context=sum(usage[k] for k in ['input','read','write'])>200000
 input_factor=2 if long_context else 1
 output_factor=1.5 if long_context else 1
 if protocol=='gemini':
  return (usage['input']*1.25e-6+usage['read']*.125e-6)*input_factor+usage['output']*10e-6*output_factor
 return (usage['input']*3e-6+usage['read']*.3e-6+(usage['write']-usage['1h'])*3.75e-6+usage['1h']*6e-6)*input_factor+usage['output']*15e-6*output_factor

def main():
 p=argparse.ArgumentParser();p.add_argument('--base',default='http://127.0.0.1:48788');p.add_argument('--mock-port',type=int,default=48791);p.add_argument('--report',default='/tmp/k1-compensation-e2e.json');p.add_argument('--env-file',type=Path,required=True);args=p.parse_args()
 env=json.loads(args.env_file.read_text());os.environ['CACHE_E2E_ADMIN_EMAIL']=env['ADMIN_EMAIL'];os.environ['CACHE_E2E_ADMIN_PASSWORD']=env['ADMIN_PASSWORD']
 r=g.Runner(args);errors=[]
 comp={'enabled':True,'apply_to':'all','cache_read_multiplier':1.5,'cache_creation_multiplier':1.5,'output_threshold_tokens':2000,'output_multiplier':1.7,'cost_floor_enabled':False,'cost_floor_margin_percent':20}
 try:
  r.bootstrap()
  for protocol in ['anthropic','gemini']:
   for kind in g.KINDS:
    for variant in ['normal','floor','cap','empty']:
     raw={'input':10000,'output':2000,'read':2000,'write':500 if protocol=='anthropic' else 0}
     patch={'compensation':{**comp,'cost_floor_enabled':variant=='floor'},'preserve_upstream_cache_usage':False}
     if variant=='floor':patch['usage_multiplier']={'input':{'multiplier':.1},'output':{'multiplier':.1},'cache_read':{'multiplier':.1},'cache_creation':{'multiplier':.1}}
     if variant=='cap':patch['limits']={'max_input_tokens':4000,'max_output_tokens':1000}
     if variant=='empty':raw['output']=0
     case=r.setup(protocol,kind,variant,patch,raw)
     if variant=='empty':
      with g.LOCK:g.CASES[case['id']]['response_text']='';g.CASES[case['id']]['empty_content']=True
     records=[r.forward(case,stream,case['id']+str(stream),turn) for stream in [False,True] for turn in range(2)]
     if variant=='empty':
      for _ in range(30):
       rows=r.usage_rows(case)
       if len(rows)==4:break
       time.sleep(.15)
      assert len(rows)==4,(case['id'],'empty rows')
      for rec,row in zip(records,sorted(rows,key=lambda x:x['id'])):
       assert rec['wire']['output']==0 and row['output_tokens']==0 and row['total_cost']==0 and row['actual_cost']==0,(case['id'],'empty charged',rec,row)
     else:
      rows=r.verify_db(case,records)
      if variant=='floor' and kind=='usage_multiplier':
       original={**raw,'1h':raw['write']-raw['write']*3//5}
       assert all(official_cost(protocol,rec['wire'])+1e-8>=official_cost(protocol,original)*1.2 for rec in records),(case['id'],'official cost floor target')
      for rec in records:
       if variant=='cap' and kind!='disabled':assert sum(rec['wire'][k] for k in ['input','read','write'])<=4000 and rec['wire']['output']<=1000,(case['id'],'cap')
       if variant=='normal' and kind=='usage_multiplier':
        assert rec['wire']['read']==3000 and rec['wire']['output']==3400,(case['id'],'extra multipliers',rec['wire'])
        assert rec['wire']['write']==(750 if protocol=='anthropic' else 0)
     for dim,identity in [('account',case['account']['id']),('group',case['group']['id'])]:
      stats=r.api('GET','/admin/usage/shaping-stats?dimension='+dim+'&timezone=UTC')
      row=next(x for x in stats['breakdown'] if x['id']==identity)
      assert row['requests']==4,(case['id'],dim,'request count',row)
      if variant=='empty':assert row['zero_output_free_requests']==4 and row['comparable_requests']==0 and row['before_cost']==0 and row['after_cost']==0,(case['id'],'empty stats',row)
      else:
       assert row['cost_comparable_requests']==4,(case['id'],dim,'cost comparable count',row)
       original={**raw,'1h':raw['write']-raw['write']*3//5}
       before=official_cost(protocol,original)*len(records);after=sum(official_cost(protocol,rec['wire']) for rec in records)
       assert math.isclose(row['before_cost'],before,abs_tol=1e-8) and math.isclose(row['after_cost'],after,abs_tol=1e-8),(case['id'],dim,'cost stats mismatch',before,after,row)
     r.checkpoints.append({'protocol':protocol,'kind':kind,'variant':variant,'requests':4,'wire_db_cost_stats_consistent':True})
     print('PASS',protocol,kind,variant,'wire/db/cost/account/group',flush=True)
 except Exception as exc:errors.append(repr(exc));traceback.print_exc();print('FAIL',repr(exc),flush=True)
 finally:r.finish(errors)

if __name__=='__main__':main()
