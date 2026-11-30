#!/usr/bin/env python3
import argparse,datetime,importlib.util,json,os,pathlib
spec=importlib.util.spec_from_file_location('cache',pathlib.Path(__file__).with_name('cache-gateway-e2e.py'));base=importlib.util.module_from_spec(spec);spec.loader.exec_module(base)
p=argparse.ArgumentParser();p.add_argument('--base',default='http://127.0.0.1:48893');p.add_argument('--mock-port',type=int,default=48894);p.add_argument('--report',default='/tmp/official-cost-e2e.json');p.add_argument('--admin-file',required=True);args=p.parse_args()
c=json.loads(pathlib.Path(args.admin_file).read_text());os.environ['CACHE_E2E_ADMIN_EMAIL']=c['email'];os.environ['CACHE_E2E_ADMIN_PASSWORD']=c['password']
r=base.Runner(args);errors=[]
try:
 r.bootstrap()
 for protocol in ['anthropic','gemini']:
  baseline=None
  for custom in [False,True]:
   case=r.setup(protocol,'usage_multiplier','official-'+str(custom),patch={'usage_multiplier':{'input':{'multiplier':2},'output':{'multiplier':2}}})
   model='gemini-2.5-pro' if protocol=='gemini' else 'claude-sonnet-4-5'
   if custom:r.api('PUT',f'/admin/groups/{case["group"]["id"]}',{'rate_multiplier':.1,'model_pricing':[{'platform':protocol,'models':[model],'billing_mode':'token','input_price':.001,'output_price':.002,'cache_read_price':.0005,'cache_write_price':.0015}]})
   records=[r.forward(case,stream,case['id']+str(stream)) for stream in [False,True]]
   # Persisted official-cost aggregates are independent from the business pricing override.
   import time
   for _ in range(30):
    rows=r.usage_rows(case)
    if len(rows)==2:break
    time.sleep(.15)
   assert len(rows)==2
   date=datetime.datetime.now(datetime.timezone.utc).date().isoformat()
   for dimension,identity in [('group',case['group']['id']),('account',case['account']['id'])]:
    stats=r.api('GET',f'/admin/usage/shaping-stats?dimension={dimension}&start_date={date}&end_date={date}&timezone=UTC')
    item=next(x for x in stats['breakdown'] if x['id']==identity)
    assert item['requests']==2 and item['comparable_requests']==2 and item['cost_comparable_requests']==2,item
    assert item['before_cost']>0 and abs(item['after_cost']/item['before_cost']-2)<1e-8,item
    if baseline is None:baseline=(item['before_cost'],item['after_cost'])
    assert abs(item['before_cost']-baseline[0])<1e-8 and abs(item['after_cost']-baseline[1])<1e-8,(protocol,custom,item,baseline)
   if custom:assert abs(sum(row['total_cost'] for row in rows)-item['after_cost'])>.1,'custom pricing did not differ'
   r.checkpoints.append({'protocol':protocol,'customPricing':custom,'requests':2,'officialBefore':item['before_cost'],'officialAfter':item['after_cost'],'percent':100,'customerTotal':sum(row['total_cost'] for row in rows),'accountGroupConsistent':True})
   print('PASS',protocol,'custom='+str(custom),'official',item['before_cost'],item['after_cost'],'requests=2',flush=True)
except Exception as e:errors.append(repr(e));print('FAIL',repr(e),flush=True)
finally:r.finish(errors)
