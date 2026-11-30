#!/usr/bin/env python3
"""Exercise every compensation field through local HTTP routing and billing."""
import argparse
import copy
import importlib.util
import json
import math
import os
from pathlib import Path
import traceback
import urllib.parse

spec = importlib.util.spec_from_file_location('gateway', Path(__file__).with_name('cache-gateway-e2e.py'))
g = importlib.util.module_from_spec(spec)
spec.loader.exec_module(g)
FIELDS = {
 'enabled': [False, True],
 'apply_to': ['', 'all', 'stream', 'non_stream'],
 'cache_read_multiplier': [0, .25, 1, 1.5, 3],
 'cache_creation_multiplier': [0, .25, 1, 1.5, 3],
 'output_threshold_tokens': [0, 1999, 2000, 2001, 4000000],
 'output_multiplier': [0, .25, 1, 1.7, 3],
 'cost_floor_enabled': [False, True],
 'cost_floor_margin_percent': [0, 20, 200],
}
INVALID = {
 'enabled': ['invalid'], 'apply_to': ['invalid'],
 'cache_read_multiplier': [-1, 3.001], 'cache_creation_multiplier': [-1, 3.001],
 'output_threshold_tokens': [-1, 4000001], 'output_multiplier': [-1, 3.001],
 'cost_floor_enabled': ['invalid'], 'cost_floor_margin_percent': [-1, 200.001],
}
IDENTITY = {'enabled': True, 'apply_to': 'all', 'cache_read_multiplier': 1,
            'cache_creation_multiplier': 1, 'output_threshold_tokens': 2000,
            'output_multiplier': 1, 'cost_floor_enabled': False, 'cost_floor_margin_percent': 20}


def official(protocol, u):
 if protocol == 'gemini': return u['input'] * 1.25e-6 + u['read'] * .125e-6 + u['output'] * 10e-6
 return u['input'] * 3e-6 + u['read'] * .3e-6 + u['5m'] * 3.75e-6 + u['1h'] * 6e-6 + u['output'] * 15e-6


def trial_config(kind, compensation):
 # Remove unrelated randomness and state so each changed field has an exact,
 # independently calculated expected result. The ordinary stateful profiles
 # remain covered by the separate strategy-parameter and recorded-usage runs.
 field = {'multiplier': 1, 'min_tokens': 0, 'max_tokens': 0, 'jitter_ratio': 0, 'max_jitter_tokens': 0}
 profile = {k: copy.deepcopy(field) for k in ['input', 'output', 'cache_read', 'cache_creation']}
 profile.update(min_cost_ratio=0, cap_overflow_to_input=False)
 usage = {'enabled': True, 'preserve_upstream_cache_usage': True, 'output_uplift_enabled': False,
          'final_output_guard_enabled': False, 'skip_non_stream_usage_projection': False,
          'final_output_max_tokens': 0, 'final_cache_read_max_tokens': 0, 'final_cache_creation_max_tokens': 0}
 for bucket in ['input', 'output', 'cache_read', 'cache_creation']:
  usage[bucket] = {'mode': 'preserve', 'max_tokens': 0, 'target_tokens': 0,
                   'normal_max_multiplier': 1.1, 'move_delta_to_cache_read': False}
 return {'compensation': compensation, 'usage': usage, 'preserve_upstream_cache_usage': True,
         'cache_system': False, 'cache_tools': True, 'cache_history': False,
         'cache_tool_results': False, 'cache_current_user_stable_prefix': False,
         'hit_shaping': {'enabled': False}, 'creation_control': {'enabled': False},
         'cold_request_guard': False, 'reported_input_min_tokens': 0, 'reported_input_max_tokens': 0,
         'uncached_input_min_tokens': 0, 'uncached_input_max_tokens': 0, 'max_simulated_input_tokens': 0,
         'token_scale': 1, 'limits': {'max_input_tokens': 0, 'max_output_tokens': 0},
         'stable_segment': {'auto_cache_system': False, 'auto_cache_tools': False,
                            'auto_cache_history_message_ends': False, 'honor_explicit_cache_control': False,
                            'reported_input_min_tokens': 0, 'reported_input_max_tokens': 0},
         'tool_plus': {'shaping': profile, 'non_stream': {'mode': 'inherit'},
                       'small_request': {'enabled': False, 'disable_cache': False, 'mode': 'inherit'}},
         'usage_multiplier': {k: {'multiplier': 1, 'threshold_tokens': 0}
                              for k in ['input', 'output', 'cache_read', 'cache_creation']}}


def verify(runner, case, records):
 case['verify_subset_ids'] = [x['request_id'] for x in records]
 return runner.verify_db(case, records)


def scale(n, factor):
 return max(0, math.ceil(n * factor - 1e-10))


def main():
 p = argparse.ArgumentParser(description=__doc__)
 p.add_argument('--base', default='http://127.0.0.1:48788')
 p.add_argument('--mock-port', type=int, default=48791)
 p.add_argument('--report', default='/tmp/k1-compensation-parameters-e2e.json')
 p.add_argument('--env-file', type=Path, required=True)
 p.add_argument('--filter', default='')
 args = p.parse_args()
 assert urllib.parse.urlparse(args.base).hostname in ['localhost', '127.0.0.1'], 'isolated local replay only'
 env = json.loads(args.env_file.read_text())
 os.environ['CACHE_E2E_ADMIN_EMAIL'] = env['ADMIN_EMAIL']
 os.environ['CACHE_E2E_ADMIN_PASSWORD'] = env['ADMIN_PASSWORD']
 runner = g.Runner(args)
 errors = []
 try:
  runner.bootstrap()
  for protocol in ['anthropic', 'gemini']:
   for kind in g.KINDS:
    if args.filter and protocol + '/' + kind not in args.filter.split(','): continue
    raw = {'input': 10000, 'output': 2000, 'read': 2000, 'write': 500 if protocol == 'anthropic' else 0}
    case = runner.setup(protocol, kind, 'compensation-parameters', trial_config(kind, {**IDENTITY, 'enabled': False}), raw)
    body = {stream: runner.body(case, stream, case['id']) for stream in [False, True]}
    baseline = {}
    for stream in [False, True]:
     rec = runner.forward(case, stream, case['id'], body=body[stream])
     verify(runner, case, [rec])
     baseline[stream] = rec['wire']
    cached_raw = copy.deepcopy(raw)
    for field, values in FIELDS.items():
     for value in values:
      comp = {**IDENTITY, field: value}
      if field in ['cost_floor_enabled', 'cost_floor_margin_percent']:
       comp['cost_floor_enabled'] = value if field == 'cost_floor_enabled' else True
       raw = {**cached_raw, 'read': 0, 'write': 0}
      else: raw = copy.deepcopy(cached_raw)
      with g.LOCK: g.CASES[case['id']]['raw'] = raw
      case['raw'] = raw
      runner.update(case, {'compensation': comp})
      records = []
      for stream in [False, True]:
       rec = runner.forward(case, stream, case['id'], body=body[stream])
       records.append(rec)
       active = kind != 'disabled' and comp['enabled'] and comp['apply_to'] in ['', 'all', 'stream' if stream else 'non_stream']
       wire = rec['wire']
       if field in ['cost_floor_enabled', 'cost_floor_margin_percent']:
        if active and comp['cost_floor_enabled']:
         reference = {**raw, '5m': 0, '1h': 0}
         assert official(protocol, wire) + 1e-8 >= official(protocol, reference) * (1 + comp['cost_floor_margin_percent'] / 100), (protocol, kind, field, value, 'floor', wire)
        assert wire['read'] == 0 and wire['write'] == 0, (protocol, kind, field, value, 'uncached repair generated cache')
       else:
        expected = copy.deepcopy(baseline[stream])
        if active:
         expected['read'] = scale(expected['read'], comp['cache_read_multiplier'])
         original_write, original_hour = expected['write'], expected['1h']
         expected['write'] = scale(expected['write'], comp['cache_creation_multiplier']) if protocol == 'anthropic' else 0
         expected['1h'] = math.floor(expected['write'] * original_hour / original_write + .5) if original_write else 0
         expected['5m'] = expected['write'] - expected['1h']
         if comp['output_threshold_tokens'] > 0 and expected['output'] >= comp['output_threshold_tokens']:
          expected['output'] = max(1, scale(expected['output'], comp['output_multiplier']))
        assert wire == expected, (protocol, kind, field, value, stream, 'independent field result', wire, expected)
      verify(runner, case, records)
      runner.checkpoints.append({'protocol': protocol, 'kind': kind, 'field': field,
                                 'value': value, 'requests': 2, 'passed': True})
     for bad in INVALID[field]:
      cfg = copy.deepcopy(case['config'])
      cfg['compensation'] = {**IDENTITY, field: bad}
      status, text, _ = runner.request('PUT', '/api/v1/admin/cache-strategies/' + str(case['strategy']['id']),
                                     {'name': case['name'], 'config': cfg, 'expected_revision': case['strategy']['revision']}, token=runner.admin)
      assert 400 <= status < 500, (protocol, kind, field, 'invalid accepted', bad, status, text[:200])
      runner.checkpoints.append({'protocol': protocol, 'kind': kind, 'field': field,
                                 'invalid': bad, 'status': status, 'passed': True})
     print('PASS', protocol, kind, field, 'HTTP/wire/DB/price/validation', flush=True)
 except Exception as exc:
  errors.append(repr(exc))
  traceback.print_exc()
 finally:
  runner.finish(errors)


if __name__ == '__main__':
 main()
