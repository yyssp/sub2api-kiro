#!/usr/bin/env python3
"""Verify source output evidence semantics through local HTTP and billing."""
import argparse
import copy
import importlib.util
import json
import os
from pathlib import Path
import traceback
import urllib.parse

spec = importlib.util.spec_from_file_location('parameters', Path(__file__).with_name('k1-compensation-parameters-e2e.py'))
p = importlib.util.module_from_spec(spec)
spec.loader.exec_module(p)
g = p.g


def main():
 parser = argparse.ArgumentParser(description=__doc__)
 parser.add_argument('--base', default='http://127.0.0.1:48788')
 parser.add_argument('--mock-port', type=int, default=48791)
 parser.add_argument('--env-file', type=Path, required=True)
 parser.add_argument('--report', required=True)
 args = parser.parse_args()
 assert urllib.parse.urlparse(args.base).hostname in ['localhost', '127.0.0.1']
 env = json.loads(args.env_file.read_text())
 os.environ['CACHE_E2E_ADMIN_EMAIL'] = env['ADMIN_EMAIL']
 os.environ['CACHE_E2E_ADMIN_PASSWORD'] = env['ADMIN_PASSWORD']
 runner = g.Runner(args)
 errors = []
 try:
  runner.bootstrap()
  for protocol in ['anthropic', 'gemini']:
   for kind in g.KINDS:
    raw = {'input': 10000, 'output': 1, 'read': 0, 'write': 0}
    case = runner.setup(protocol, kind, 'output-evidence', p.trial_config(kind, p.IDENTITY), raw)
    for stream in [False, True]:
     body = runner.body(case, stream, case['id'])
     for scenario, text, upstream, active, cap in [
      ('underreported', 'a response with many real output tokens ' * 20, 1, True, 20000),
      ('disabled', 'a response with many real output tokens ' * 20, 1, False, 20000),
      ('upstream-higher', 'OK', 2000, True, 20000),
      ('request-cap', 'a response with many real output tokens ' * 20, 1, True, 2),
      ('zero-content', '   ', 0, True, 20000),
      ('zero-with-content', 'a real reply', 0, True, 20000),
     ]:
      comp = {**p.IDENTITY, 'enabled': active, 'output_threshold_tokens': 2, 'output_multiplier': 2}
      runner.update(case, {'compensation': comp})
      with g.LOCK:
       g.CASES[case['id']]['response_text'] = text
       g.CASES[case['id']]['raw'] = {**raw, 'output': upstream}
      payload = copy.deepcopy(body)
      if protocol == 'anthropic': payload['max_tokens'] = cap
      else: payload['generationConfig']['maxOutputTokens'] = cap
      rec = runner.forward(case, stream, case['id'], body=payload)
      case['verify_subset_ids'] = [rec['request_id']]
      rows = []
      for _ in range(30):
       rows = runner.usage_rows(case)
       if rows: break
       g.time.sleep(.15)
      assert len(rows) == 1, (protocol, kind, stream, scenario, 'missing billing')
      row = rows[0]
      baseline = row['raw_output_tokens']
      output = rec['wire']['output']
      shaping = active and kind != 'disabled'
      if scenario == 'underreported':
       assert (baseline > 1) == (shaping and protocol == 'anthropic'), (protocol, kind, scenario, baseline)
      if scenario == 'disabled': assert baseline == output == 1
      if scenario == 'upstream-higher': assert baseline == 2000
      if scenario == 'zero-content':
       assert baseline == output == 0
       assert row['total_cost'] == row['actual_cost'] == 0, (protocol, kind, 'empty reply billed', row)
      else:
       assert baseline > 0 and output > 0
       if shaping:
        expected = min(cap, baseline * 2 if baseline >= 2 else baseline)
        assert output == expected, (protocol, kind, stream, scenario, baseline, output, expected)
       else: assert output == min(cap, baseline) or scenario == 'upstream-higher' and output == baseline
      assert row['output_tokens'] == output
      if scenario != 'zero-content':
       price = 15e-6 if protocol == 'anthropic' else 10e-6
       assert abs(row['output_cost'] - output * price) < 1e-8
      runner.checkpoints.append({'protocol': protocol, 'kind': kind, 'stream': stream,
                                 'scenario': scenario, 'upstream_output': upstream,
                                 'effective_raw_output': baseline, 'final_output': output, 'passed': True})
    print('PASS', protocol, kind, 'output evidence HTTP/billing', flush=True)
 except Exception as exc:
  errors.append(repr(exc))
  traceback.print_exc()
 finally:
  runner.finish(errors)


if __name__ == '__main__':
 main()
