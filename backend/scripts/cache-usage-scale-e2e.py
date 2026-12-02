#!/usr/bin/env python3
"""Verify direct upstream scaling through the local gateway and persisted usage."""
import argparse
import copy
import importlib.util
from pathlib import Path

spec = importlib.util.spec_from_file_location('gateway_e2e', Path(__file__).with_name('cache-gateway-e2e.py'))
g = importlib.util.module_from_spec(spec)
spec.loader.exec_module(g)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--base', default='http://127.0.0.1:48788')
    parser.add_argument('--mock-port', type=int, default=48791)
    parser.add_argument('--report', default='/tmp/cache-usage-scale-e2e.json')
    parser.add_argument('--compat-only', action='store_true')
    args = parser.parse_args()
    runner = g.Runner(args)
    errors = []
    try:
        runner.bootstrap()
        if args.compat_only:
            raw = {'input': 2000, 'output': 1200, 'read': 4000, 'write': 1000}
            for wire in ['chat', 'responses']:
                g.scenario(runner, 'anthropic', 'usage_scale', 'compat-' + wire,
                           {'usage_scale': {'input': {'multiplier': .5}, 'output': {'multiplier': 1.5, 'max_tokens': 1700}, 'cache_read': {'multiplier': 2}, 'cache_creation': {'multiplier': .5}}},
                           raw, turns=1, wire=wire,
                           checks=lambda c,r,t: g.require({k:r['wire'][k] for k in c['raw']} == {'input':1000, 'output':1700, 'read':8000, 'write':500}, (c['id'],'compat',r['wire'])))
            return
        for protocol in ['anthropic', 'gemini']:
            raw = {'input': 2000, 'output': 1200, 'read': 4000, 'write': 1000 if protocol == 'anthropic' else 0}
            rules = {
                'input': {'condition': 'gte', 'threshold_tokens': 2000, 'multiplier': .5, 'max_tokens': 900},
                'output': {'condition': 'gt', 'threshold_tokens': 1000, 'multiplier': 1.5, 'max_tokens': 1700},
                'cache_read': {'condition': 'between', 'threshold_tokens': 3000, 'upper_tokens': 4000, 'multiplier': 2, 'max_tokens': 7500},
                'cache_creation': {'condition': 'lte', 'threshold_tokens': 1000, 'multiplier': .5, 'max_tokens': 400},
            }
            patch = {'usage_scale': rules, 'limits': {'max_input_tokens': 1, 'max_output_tokens': 1},
                     'compensation': {'enabled': True, 'output_multiplier': 3, 'cache_read_multiplier': 3, 'cache_creation_multiplier': 3}}
            expected = {'input': 900, 'output': 1700, 'read': 7500, 'write': 400 if protocol == 'anthropic' else 0}
            def check(case, rec, turn, want=expected):
                g.require({k: rec['wire'][k] for k in want} == want, (case['id'], 'independent conditions/caps', rec['wire'], want))
            g.scenario(runner, protocol, 'usage_scale', 'independent-conditions-caps', patch, raw, turns=2, checks=check)
            for field, bucket in [('input','input'), ('output','output'), ('cache_read','read')] + ([('cache_creation','write')] if protocol == 'anthropic' else []):
                for condition, value, wanted in [('gt',1000,1000), ('gt',1001,501), ('lt',999,500), ('lte',1000,500), ('eq',1000,500), ('neq',1000,1000), ('gte',1000,500), ('between',1000,500)]:
                    special = copy.deepcopy(raw)
                    special[bucket] = value
                    rule = {'condition': condition, 'threshold_tokens': 1000, 'upper_tokens': 1500, 'multiplier': .5, 'max_tokens': 4000000}
                    def boundary(case, rec, turn, key=bucket, target=wanted):
                        g.require(rec['wire'][key] == target, (case['id'], key, rec['wire'], target))
                    g.scenario(runner, protocol, 'usage_scale', f'{field}-{condition}-{value}', {'usage_scale': {field: rule}}, special, turns=1, checks=boundary)
            zero = dict.fromkeys(raw, 0)
            g.scenario(runner, protocol, 'usage_scale', 'upstream-zero-with-content', {}, zero, turns=1,
                       checks=lambda c,r,t: g.require(all(r['wire'][k] == 0 for k in ['input','output','read','write']), (c['id'],'zero repaired',r['wire'])))
            for mode in ['zero-multiplier','zero-cap']:
                zero_rules = {field: {'multiplier': 0 if mode == 'zero-multiplier' else 1, 'max_tokens': 4000000 if mode == 'zero-multiplier' else 0} for field in rules}
                g.scenario(runner, protocol, 'usage_scale', mode, {'usage_scale': zero_rules}, raw, turns=1,
                           checks=lambda c,r,t: g.require(all(r['wire'][k] == 0 for k in ['input','output','read','write']), (c['id'],'zero rule ignored',r['wire'])))
            g.scenario(runner, protocol, 'usage_scale', 'disabled-preserves', {'usage': {'enabled': False}, 'usage_scale': rules}, raw, turns=1,
                       checks=lambda c,r,t: g.require({k:r['wire'][k] for k in c['raw']} == c['raw'], (c['id'],'disabled',r['wire'])))
    except Exception as error:
        errors.append(repr(error))
    finally:
        runner.finish(errors)


if __name__ == '__main__':
    main()
