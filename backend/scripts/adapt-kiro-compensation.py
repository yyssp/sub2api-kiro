#!/usr/bin/env python3
"""Adapt effective kiro.rs compensation to existing route candidates; no network writes."""
import argparse
import copy
import json
from pathlib import Path


def adapt(runtime, candidates):
    runtime = runtime.get('config', runtime)
    if isinstance(runtime, str):
        runtime = json.loads(runtime)
    account = runtime.get('accounts', runtime.get('externalPools'))
    if not isinstance(account, dict):
        raise ValueError('effective accounts/externalPools config is required')

    def value(suffix):
        names = ['usageProjection' + suffix, 'externalPoolUsageProjection' + suffix]
        for name in names:
            if name in account:
                return account[name]
        raise ValueError('missing effective source value: ' + suffix)

    extra = {
        'enabled': True,
        'apply_to': 'all',
        'cache_read_multiplier': 1 + value('UpliftPercent') / 100,
        'cache_creation_multiplier': 1 + value('UpliftPercent') / 100,
        'output_threshold_tokens': value('OutputUpliftMinTokens'),
        'output_multiplier': 1 + value('OutputUpliftPercent') / 100,
        'cost_floor_enabled': value('CostFloorEnabled'),
        'cost_floor_margin_percent': value('CostFloorMarginPercent'),
    }
    retry = next((account[k] for k in ['streamPreOutputRetryEnabled', 'externalPoolStreamPreOutputRetryEnabled'] if k in account), None)
    timeout = next((account[k] for k in ['streamFirstOutputTimeoutSecs', 'externalPoolStreamFirstOutputTimeoutSecs'] if k in account), None)
    if retry is None or timeout is None:
        raise ValueError('missing effective stream retry/timeout values')
    result = copy.deepcopy(candidates)
    for route in result['routes']:
        cfg = route['strategy']['config']
        if cfg.get('kind') == 'disabled':
            # Source no_cache disables cache simulation, not its independent compensation.
            cfg['kind'] = 'usage_multiplier'
            cfg['usage']['enabled'] = True
            cfg['usage_multiplier'] = {name: {'threshold_tokens': 0, 'multiplier': 1}
                                       for name in ['input', 'output', 'cache_read', 'cache_creation']}
        if cfg.get('compensation') is not None:
            raise ValueError('existing compensation requires explicit review: ' + route['path'])
        cfg['compensation'] = copy.deepcopy(extra)
        if route.get('source_effective', {}).get('reportedUsage', {}).get('skipNonStreamUsageProjection'):
            cfg['compensation']['apply_to'] = 'stream'
        cfg['stream'] = {'pre_output_retry_enabled': retry, 'first_output_timeout_seconds': timeout}
    return result


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--runtime', type=Path, required=True)
    parser.add_argument('--candidates', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True)
    args = parser.parse_args()
    runtime = json.loads(args.runtime.read_text())
    if isinstance(runtime, list):
        runtime = next(row for row in runtime if row.get('id') == 'default')
    result = adapt(runtime, json.loads(args.candidates.read_text()))
    with args.output.open('x', opener=lambda path, flags: __import__('os').open(path, flags, 0o600)) as output:
        json.dump(result, output, ensure_ascii=False, indent=2)
    print(json.dumps({'routes': len(result['routes']), 'output': str(args.output)}))


if __name__ == '__main__':
    main()
