#!/usr/bin/env python3
"""Exercise actual creation-window expiry through local HTTP dispatch and billing."""
import argparse
import copy
import importlib.util
import json
import os
from pathlib import Path
import time
import traceback
import urllib.parse

spec=importlib.util.spec_from_file_location('parameters',Path(__file__).with_name('k1-compensation-parameters-e2e.py'))
p=importlib.util.module_from_spec(spec);spec.loader.exec_module(p);g=p.g

def main():
 parser=argparse.ArgumentParser(description=__doc__)
 parser.add_argument('--base',default='http://127.0.0.1:48788')
 parser.add_argument('--mock-port',type=int,default=48791)
 parser.add_argument('--env-file',type=Path,required=True)
 parser.add_argument('--report',required=True)
 args=parser.parse_args();assert urllib.parse.urlparse(args.base).hostname in ['localhost','127.0.0.1']
 env=json.loads(args.env_file.read_text());os.environ['CACHE_E2E_ADMIN_EMAIL']=env['ADMIN_EMAIL'];os.environ['CACHE_E2E_ADMIN_PASSWORD']=env['ADMIN_PASSWORD']
 runner=g.Runner(args);errors=[]
 try:
  runner.bootstrap()
  for kind in ['prefix','tool_aware','stable_segment_cache','prefix_tool_plus','bounded_high_cache']:
   for stream in [False,True]:
    cfg=p.trial_config(kind,{**p.IDENTITY,'enabled':False})
    cfg.update(cache_system=True,cache_tools=False,preserve_upstream_cache_usage=False,usage_ratio=1,token_scale=1,min_cacheable_tokens=0,max_new_creation_tokens_per_request=0)
    cfg['usage']['preserve_upstream_cache_usage']=False
    cfg['creation_control']={'enabled':True,'min_creation_delta_tokens':0,'min_successful_requests_between':0,'min_creation_interval_seconds':0,'max_creation_tokens_per_event':2500,'creation_budget_window_seconds':2,'max_creation_tokens_per_window':3000}
    cfg['stable_segment'].update(auto_cache_system=True,min_total_input_tokens=0,min_segment_tokens=0)
    case=runner.setup('anthropic',kind,'window-expiry',cfg,{'input':10000,'output':1200,'read':0,'write':0})
    records=[]
    for turn in range(3):
     if turn==2:time.sleep(2.2)
     body=runner.body(case,stream,case['id'],turn)
     body['system'][0]['text']='fresh prefix '+str(turn)+' '+body['system'][0]['text']
     rec=runner.forward(case,stream,case['id'],turn,body=body);records.append(rec)
     written=rec['wire']['write']
     assert written<=2500,(kind,stream,turn,'event cap',written)
     if turn==0:assert written>0,(kind,stream,'first creation suppressed')
     if turn==1:
      assert records[0]['wire']['write']+written<=3000,(kind,stream,'window budget')
      if kind=='prefix_tool_plus':assert written==0 or written>=1024,(kind,stream,'fragment creation',written)
     if turn==2:assert written>0,(kind,stream,'window did not expire')
    runner.verify_db(case,records)
    runner.checkpoints.append({'kind':kind,'stream':stream,'writes':[r['wire']['write'] for r in records],'passed':True})
    print('PASS',kind,stream,'first/window/expiry HTTP/DB',flush=True)
 except Exception as exc:
  errors.append(repr(exc));traceback.print_exc()
 finally:runner.finish(errors)

if __name__=='__main__':main()
