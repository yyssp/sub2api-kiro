#!/usr/bin/env python3
"""Adapt effective kiro.rs compensation to existing route candidates; no network writes."""
import argparse
import copy
import json
from pathlib import Path


def adapt_account_semantics(runtime, route):
    cfg = route['strategy']['config']
    source = route.get('source_effective', {})
    cache_type = source.get('cacheType')
    # Migration snapshots predate the final route resolver; the explicit
    # runtime patch remains authoritative for no_cache and strategy selection.
    overrides = runtime.get('cachePolicy', {}).get('pathOverrides', {})
    matches = [(prefix, patch) for prefix, patch in overrides.items()
               if route['path'] == prefix or route['path'].startswith(prefix.rstrip('/') + '/')]
    if matches:
        patch = max(matches, key=lambda item: len(item[0]))[1]
        cache_type = patch.get('cacheType') or cache_type
    if cache_type and cache_type != 'bounded_high_cache':
        cfg['hit_shaping']['enabled'] = False
    if cfg.get('kind') == 'stable_segment_cache':
        # Source stable-segment accounts have no ordinary reported policy.
        # Keep the independent segment split and its input range unchanged.
        for field in ['cache_system', 'cache_tools', 'cache_history', 'cache_tool_results']:
            cfg[field] = True
        cfg.update(ratio_mode='uniform', coverage_ratio=1, usage_ratio=1, read_ratio=1,
                   creation_ratio=1, token_scale=1, cold_request_guard=False,
                   incremental_create_enabled=True)
        cfg['creation_control']['enabled'] = False
        for field in ['max_coverage_tokens', 'max_new_creation_tokens_per_request',
                      'max_simulated_input_tokens', 'scale_min_input_tokens',
                      'cap_jitter_min_tokens', 'cap_jitter_max_tokens',
                      'reported_input_min_tokens', 'reported_input_max_tokens',
                      'uncached_input_min_tokens', 'uncached_input_max_tokens']:
            cfg[field] = 0
        for field in ['input', 'output', 'cache_read', 'cache_creation']:
            cfg['usage'][field].update(mode='preserve', max_tokens=0, target_tokens=0,
                                       move_delta_to_cache_read=False)
        cfg['usage'].update(output_uplift_enabled=False, output_uplift_percent=0,
                            output_uplift_min_tokens=0, final_output_guard_enabled=False)
        for field, value in cfg['usage'].items():
            if field.startswith('final_') and type(value) is int:
                cfg['usage'][field] = 0
    if cache_type != 'no_cache':
        return
    # Reuse the ordinary uncached request projection; the multiplier strategy
    # preserves upstream cache buckets and therefore has different semantics.
    cfg['kind'] = 'prefix'
    for field in ['cache_system', 'cache_tools', 'cache_history', 'cache_tool_results',
                  'cache_current_user_stable_prefix', 'preserve_upstream_cache_usage']:
        cfg[field] = False
    cfg['creation_control']['enabled'] = False
    cfg['token_scale'] = 1
    for field in ['max_simulated_input_tokens', 'scale_min_input_tokens', 'cap_jitter_min_tokens',
                  'cap_jitter_max_tokens', 'reported_input_min_tokens', 'reported_input_max_tokens',
                  'uncached_input_min_tokens', 'uncached_input_max_tokens']:
        cfg[field] = 0
    cfg['usage'].update(enabled=True, preserve_upstream_cache_usage=False,
                        output_uplift_enabled=False, output_uplift_percent=0,
                        output_uplift_min_tokens=0, final_output_guard_enabled=False,
                        skip_non_stream_usage_projection=False)
    for field in ['input', 'output', 'cache_read', 'cache_creation']:
        cfg['usage'][field].update(mode='raw', max_tokens=0, target_tokens=0,
                                   move_delta_to_cache_read=False)
    for field, value in cfg['usage'].items():
        if field.startswith('final_') and type(value) is int:
            cfg['usage'][field] = 0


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
        adapt_account_semantics(runtime, route)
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
