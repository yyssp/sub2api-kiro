#!/usr/bin/env python3
"""Replay archived k1 upstream usage through a local gateway and real billing DB."""
import argparse
import copy
import importlib.util
import json
import math
import os
from pathlib import Path
import secrets
import time
import traceback
import urllib.parse

spec = importlib.util.spec_from_file_location('gateway', Path(__file__).with_name('cache-gateway-e2e.py'))
g = importlib.util.module_from_spec(spec)
spec.loader.exec_module(g)
PRICES = {
 'claude-sonnet-5-5': (2e-6, 10e-6, .1e-6, 2.5e-6, 4e-6),
 'claude-opus-5-5': (4e-6, 20e-6, .2e-6, 5e-6, 8e-6),
}


def fixture_response(self):
 body = json.loads(self.rfile.read(int(self.headers.get('Content-Length', 0))))
 key = self.path.split('/')[1]
 with g.LOCK:
  fixture = copy.deepcopy(g.CASES[key])
  g.CALLS.append({'case': key, 'path': self.path, 'time': time.time()})
 raw = fixture['record']['external_billing']['rawUsage']
 usage = {
  'input_tokens': raw['inputTokens'], 'output_tokens': raw['outputTokens'],
  'cache_read_input_tokens': raw['cacheReadInputTokens'],
  'cache_creation_input_tokens': raw['cacheCreationInputTokens'],
  'cache_creation': {'ephemeral_5m_input_tokens': raw['cacheCreation5mInputTokens'],
                     'ephemeral_1h_input_tokens': raw['cacheCreation1hInputTokens']},
 }
 msg = {'id': 'msg_replay_' + secrets.token_hex(8), 'type': 'message', 'role': 'assistant',
        'model': body['model'], 'content': [{'type': 'text', 'text': 'OK'}],
        'stop_reason': 'end_turn', 'usage': usage}
 stream = bool(body.get('stream'))
 self.send_response(200)
 self.send_header('Content-Type', 'text/event-stream' if stream else 'application/json')
 self.send_header('Connection', 'close')
 self.end_headers()
 if stream:
  start = copy.deepcopy(msg)
  start['content'] = []
  start['stop_reason'] = None
  start['usage']['output_tokens'] = 0
  events = [('message_start', {'type': 'message_start', 'message': start}),
            ('content_block_delta', {'type': 'content_block_delta', 'index': 0,
                                     'delta': {'type': 'text_delta', 'text': 'OK'}}),
            ('message_delta', {'type': 'message_delta', 'delta': {'stop_reason': 'end_turn'}, 'usage': usage}),
            ('message_stop', {'type': 'message_stop'})]
  for event, value in events:
   self.wfile.write(('event: ' + event + '\ndata: ' + json.dumps(value) + '\n\n').encode())
   self.wfile.flush()
 else:
  self.wfile.write(json.dumps(msg).encode())


def cost(model, values):
 i, o, r, w5, w1 = PRICES[model]
 return values['input'] * i + values['output'] * o + values['read'] * r + values['5m'] * w5 + values['1h'] * w1


def main():
 p = argparse.ArgumentParser(description=__doc__)
 p.add_argument('--base', default='http://127.0.0.1:48788')
 p.add_argument('--mock-port', type=int, default=48791)
 p.add_argument('--env-file', type=Path, required=True)
 p.add_argument('--input', type=Path, required=True)
 p.add_argument('--report', required=True)
 p.add_argument('--limit', type=int, default=400)
 args = p.parse_args()
 assert urllib.parse.urlparse(args.base).hostname in ['127.0.0.1', 'localhost'], 'local replay only'
 env = json.loads(args.env_file.read_text())
 os.environ['CACHE_E2E_ADMIN_EMAIL'] = env['ADMIN_EMAIL']
 os.environ['CACHE_E2E_ADMIN_PASSWORD'] = env['ADMIN_PASSWORD']
 snapshot = json.loads(args.input.read_text())
 strategies = {x['name'].removeprefix('k1 '): x for x in snapshot['strategies']}
 selected = [x for x in snapshot['records'] if x['model'] in PRICES
             and x['endpoint'].removesuffix('/v1/messages') in strategies
             and (x.get('external_billing') or {}).get('usageProjectionApplied')
             and x['external_billing']['rawUsage']['outputTokens'] > 0]
 selected = sorted(selected, key=lambda x: (x['endpoint'], x['created_at'], x['id']))[:args.limit]
 assert len({x['id'] for x in selected}) == len(selected), 'duplicate source records'
 g.Mock.do_POST = fixture_response
 runner = g.Runner(args)
 errors = []
 try:
  runner.bootstrap()
  for path in sorted({x['endpoint'].removesuffix('/v1/messages') for x in selected}):
   cfg = strategies[path]['config']
   case = runner.setup('anthropic', cfg['kind'], 'k1-recorded-' + str(strategies[path]['id']), cfg)
   records = []
   source = [x for x in selected if x['endpoint'].removesuffix('/v1/messages') == path]
   for index, record in enumerate(source):
    with g.LOCK:
     g.CASES[case['id']]['record'] = record
    estimate = max(1, record['external_billing']['requestInputTokens'])
    # Historical bodies are absent. A bounded reconstructed body exercises
    # real preparation/state, while every upstream usage/TTL value is exact.
    body = {'model': record['model'], 'stream': record['stream'], 'max_tokens': 128000,
            'metadata': {'user_id': json.dumps({'session_id': runner.prefix + path})},
            'system': [{'type': 'text', 'text': ' a' * min(estimate, 400000),
                        'cache_control': {'type': 'ephemeral', 'ttl': '1h'}}],
            'messages': [{'role': 'user', 'content': 'Replay ' + str(index)}]}
    actual = runner.forward(case, record['stream'], case['id'], index, body)
    actual['source_record_id'] = record['id']
    actual['source_model'] = record['model']
    actual['source_raw'] = record['external_billing']['rawUsage']
    actual['source_final_cost'] = record['external_billing']['reportedCostUsd']
    records.append(actual)
   rows = []
   for _ in range(40):
    rows = runner.usage_rows(case)
    if len(rows) == len(records): break
    time.sleep(.15)
   assert len(rows) == len(records), (path, 'row count', len(rows), len(records))
   by_id = {x['request_id']: x for x in rows}
   before = after = 0
   for actual in records:
    row = by_id.get('client:' + actual['request_id']) or by_id.get(actual['request_id'])
    assert row, ('missing request', actual['request_id'])
    raw = actual['source_raw']
    for target, original in [('raw_input_tokens', 'inputTokens'), ('raw_output_tokens', 'outputTokens'),
                             ('raw_cache_read_tokens', 'cacheReadInputTokens'), ('raw_cache_creation_tokens', 'cacheCreationInputTokens')]:
     assert row[target] == raw[original], (actual['source_record_id'], target, row[target], raw[original])
    wire = actual['wire']
    for target, field in [('input_tokens', 'input'), ('output_tokens', 'output'), ('cache_read_tokens', 'read'),
                          ('cache_creation_tokens', 'write'), ('cache_creation_5m_tokens', '5m'), ('cache_creation_1h_tokens', '1h')]:
     assert row[target] == wire[field], (actual['source_record_id'], 'wire/db', target)
    assert row['account_id'] == case['account']['id'] and row['group_id'] == case['group']['id']
    assert row['cache_strategy_id'] == case['strategy']['id']
    assert wire['input'] > 0 and wire['output'] > 0
    assert wire['input'] + wire['read'] + wire['write'] <= 1000000 and wire['output'] <= 128000
    raw_values = {'input': raw['inputTokens'], 'output': raw['outputTokens'], 'read': raw['cacheReadInputTokens'],
                  '5m': raw['cacheCreation5mInputTokens'], '1h': raw['cacheCreation1hInputTokens']}
    missing = raw['cacheCreationInputTokens'] - raw_values['5m'] - raw_values['1h']
    raw_values['5m'] += max(missing, 0)
    original_cost, final_cost = cost(actual['source_model'], raw_values), cost(actual['source_model'], wire)
    assert math.isclose(row['raw_total_cost'], original_cost, abs_tol=1e-8), (actual['source_record_id'], 'raw price', row['raw_total_cost'], original_cost)
    assert math.isclose(row['total_cost'], final_cost, abs_tol=1e-8), (actual['source_record_id'], 'final price', row['total_cost'], final_cost)
    actual['db'] = {k: row[k] for k in ['id', 'raw_total_cost', 'total_cost', 'actual_cost']}
    before += original_cost
    after += final_cost
   runner.checkpoints.append({'path': path, 'source_strategy_id': strategies[path]['id'], 'requests': len(records),
                              'before_cost': before, 'after_cost': after,
                              'delta_percent': (after / before - 1) * 100 if before else None,
                              'fixture': 'exact k1 raw usage and TTL; reconstructed request and local state',
                              'wire_db_price_consistent': True})
   print(json.dumps(runner.checkpoints[-1]), flush=True)
 except Exception as exc:
  errors.append(repr(exc))
  traceback.print_exc()
 finally:
  runner.finish(errors)


if __name__ == '__main__':
 main()
