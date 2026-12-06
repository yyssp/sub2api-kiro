#!/usr/bin/env python3
"""Run every package and every discovered service test with bounded CI parallelism.

Weights only choose ordering. Every discovered Test, Fuzz seed and Example runs
exactly once; new names automatically enter the schedule. No private cases,
production endpoints or credentials belong in this runner or its weights.
"""
from __future__ import annotations
import argparse
import collections
import concurrent.futures
import datetime as dt
import hashlib
import json
import os
from pathlib import Path
import re
import signal
import subprocess
import threading
import time

SERVICE_SUFFIX = '/internal/service'
STORAGE_REQUIRED = {
    '/internal/repository': ['TestSettingRepoSuite', 'TestConcurrencyCacheSuite'],
    '/internal/service': ['TestRedisKiroCooldownStoreSharesCooldownAcrossInstances', 'TestRedisKiroCooldownStoreUsesExpectedTTLs'],
    '/internal/securityaudit': ['TestPromptAuditConfigCASSecretRoundTripInvalidationAndTTL', 'TestRedisPayloadStoreRoundTripTTLNamespaceAndDelete', 'TestPromptAuditMigrationSchemaAndLeakageGate', 'TestPromptAuditRepositoryAdmissionClaimFencingAndEventTransaction'],
}


def save(path: Path, value: object) -> None:
    path.write_text(json.dumps(value, ensure_ascii=False, indent=2) + '\n')


def digest(path: Path) -> str:
    return hashlib.sha256(path.read_bytes()).hexdigest()


def events(path: Path) -> list[dict]:
    output = []
    for line in path.read_text().splitlines():
        try:
            value = json.loads(line)
        except ValueError:
            continue
        if isinstance(value, dict):
            output.append(value)
    return output


def duration_seconds(value: str) -> int:
    assert re.fullmatch(r'(?:[1-9][0-9]*[hms])+', value), 'Use a Go duration such as 35m or 1h30m'
    return sum(int(n) * {'h': 3600, 'm': 60, 's': 1}[unit] for n, unit in re.findall(r'([0-9]+)([hms])', value))


def distribute(names: list[str], count: int, weights: dict[str, float]) -> list[list[str]]:
    assert names and len(names) == len(set(names)) and 1 <= count <= len(names)
    chunks = [[] for _ in range(count)]
    costs = [0.0] * count
    def cost(name: str) -> float:
        return float(weights.get(name, 2.0 if name.startswith(('TestLocalRules', 'TestModeration')) else 0.05))
    assert all(value > 0 for value in map(cost, names)), 'Scheduling weights must be positive'
    for name in sorted(names, key=lambda item: (-cost(item), item)):
        index = min(range(count), key=lambda item: (costs[item], item))
        chunks[index].append(name)
        costs[index] += cost(name)
    assert collections.Counter(name for chunk in chunks for name in chunk) == collections.Counter(names)
    return chunks


def audit_coverage(all_events: list[dict], names: list[str], packages: list[str], service: str, tag: str) -> dict:
    assert not any(event.get('Action') == 'fail' for event in all_events), 'At least one test or package failed'
    seen = collections.Counter(event['Test'] for event in all_events if event.get('Action') == 'run' and event.get('Package') == service and event.get('Test') and '/' not in event['Test'])
    expected = collections.Counter(names)
    assert seen == expected, {'missing': list((expected - seen).elements()), 'extra': list((seen - expected).elements())}
    terminal = collections.Counter(event['Test'] for event in all_events if event.get('Action') in ('pass', 'skip') and event.get('Package') == service and event.get('Test') and '/' not in event['Test'])
    assert terminal == expected, 'Every discovered service test needs exactly one terminal event'
    started = {event['Package'] for event in all_events if event.get('Action') == 'start'}
    ended = {event['Package'] for event in all_events if not event.get('Test') and event.get('Action') in ('pass', 'skip')}
    assert started == ended == set(packages), 'Every listed package needs a start and terminal event'
    outputs = ''.join(event.get('Output', '') for event in all_events)
    assert not any('ok ' in line and '(cached)' in line for line in outputs.splitlines()), 'Result caches do not establish a fresh run'
    if tag == 'integration':
        assert not any(message in outputs for message in ('docker is not available; skipping', 'Docker 未启用', 'skipping integration tests (start Docker')), 'Docker-dependent tests were silently skipped'
        passed = {(event['Package'], event.get('Test')) for event in all_events if event.get('Action') == 'pass'}
        for suffix, required in STORAGE_REQUIRED.items():
            matching = [package for package in packages if package.endswith(suffix)]
            assert len(matching) == 1
            assert all((matching[0], name) in passed for name in required), 'Required PostgreSQL/Redis cases did not actually pass: ' + suffix
    return {
        'packages': len(packages), 'serviceTopLevelTestsExactlyOnce': len(names),
        'testsPassed': sum(event.get('Action') == 'pass' and bool(event.get('Test')) for event in all_events),
        'skips': [{'package': event['Package'], 'test': event.get('Test')} for event in all_events if event.get('Action') == 'skip'],
        'allDiscoveredCoverageVerified': True,
    }


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--tag', choices=['unit', 'integration'], required=True)
    parser.add_argument('--shards', type=int, default=8)
    parser.add_argument('--workers', type=int, default=4)
    parser.add_argument('--timeout', default='35m')
    parser.add_argument('--artifact-dir', default=None)
    parser.add_argument('--weights', default=str(Path(__file__).with_name('ci_test_weights.json')))
    args = parser.parse_args()
    assert 1 <= args.workers <= args.shards <= 32
    hard_timeout = duration_seconds(args.timeout) + 120
    backend = Path(__file__).resolve().parents[1]
    repo = Path(subprocess.check_output(['git', 'rev-parse', '--show-toplevel'], cwd=backend, text=True).strip())
    revision = subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=repo, text=True).strip()
    assert not subprocess.check_output(['git', 'status', '--porcelain', '--untracked-files=no'], cwd=repo, text=True).strip(), 'Start from a clean tracked checkout'
    folder = Path(args.artifact_dir).resolve() if args.artifact_dir else backend / 'test-results' / args.tag
    folder.mkdir(parents=True, exist_ok=False)
    tracked = subprocess.check_output(['git', 'ls-files', 'backend', '.github/workflows'], cwd=repo, text=True).splitlines()
    source = {name: digest(repo / name) for name in tracked}
    save(folder / 'source-start.json', {'sourceCommit': revision, 'files': source})
    environment = dict(os.environ, CI='true')
    children: set[subprocess.Popen] = set()
    children_lock = threading.Lock()
    def stop_children() -> None:
        with children_lock:
            live = list(children)
        for child in live:
            if child.poll() is None:
                try:
                    os.killpg(child.pid, signal.SIGTERM)
                except ProcessLookupError:
                    pass
    def interrupt(signum, _frame) -> None:
        stop_children()
        raise SystemExit(128 + signum)
    for signum in (signal.SIGINT, signal.SIGTERM):
        signal.signal(signum, interrupt)
    def run(command: list[str], log: Path, cwd: Path = backend, limit: int = hard_timeout) -> int:
        with log.open('w') as stream:
            process = subprocess.Popen(command, cwd=cwd, env=environment, stdout=stream, stderr=subprocess.STDOUT, start_new_session=True)
            with children_lock:
                children.add(process)
            try:
                return process.wait(timeout=limit)
            except subprocess.TimeoutExpired:
                os.killpg(process.pid, signal.SIGTERM)
                try:
                    process.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    os.killpg(process.pid, signal.SIGKILL)
                    process.wait()
                return 124
            finally:
                with children_lock:
                    children.discard(process)
    result = {'sourceCommit': revision, 'tag': args.tag, 'passed': False, 'startedAtUTC': dt.datetime.now(dt.timezone.utc).isoformat()}
    save(folder / 'summary.json', result)
    try:
        if args.tag == 'integration':
            assert environment.get('PROMPT_AUDIT_TEST_POSTGRES_DSN') and environment.get('PROMPT_AUDIT_TEST_REDIS_ADDR'), 'Integration CI requires its dedicated PostgreSQL/Redis service endpoints'
            assert run(['docker', 'info', '--format', '{{.ServerVersion}}'], folder / 'docker-info.log', limit=30) == 0
        packages = subprocess.check_output(['go', 'list', '-mod=readonly', '-tags=' + args.tag, './...'], cwd=backend, env=environment, text=True).splitlines()
        matching = [name for name in packages if name.endswith(SERVICE_SUFFIX)]
        assert len(matching) == 1
        service = matching[0]
        binary = folder / 'service.test'
        assert run(['go', 'test', '-c', '-mod=readonly', '-tags=' + args.tag, '-p', '1', '-o', str(binary), './internal/service'], folder / 'compile.log', limit=1800) == 0, 'Service compile failed; inspect compile.log'
        listing = subprocess.check_output([str(binary), '-test.list=.'], cwd=backend, env=environment, text=True)
        (folder / 'discovery.log').write_text(listing)
        names = [line for line in listing.splitlines() if re.fullmatch(r'(?:Test|Fuzz|Example)\S+', line)]
        weight_data = json.loads(Path(args.weights).read_text())
        weights = weight_data['weights']
        chunks = distribute(names, args.shards, weights)
        save(folder / 'manifest.json', {'sourceCommit': revision, 'tag': args.tag, 'allPackages': packages, 'serviceTopLevelDiscovered': len(names), 'shards': chunks, 'noTestExclusions': True, 'weightFileSHA256': digest(Path(args.weights)), 'schedulingOnly': True})
        commands = {'other-packages': (['go', 'test', '-json', '-count=1', '-mod=readonly', '-tags=' + args.tag, '-timeout=' + args.timeout, '-p', '2', *[name for name in packages if name != service]], backend)}
        for index, chunk in enumerate(chunks):
            pattern = '^(' + '|'.join(re.escape(name) for name in sorted(chunk)) + ')$'
            assert len(pattern.encode()) < 125000, 'Argument too long; increase shard count without excluding tests'
            commands['service-' + str(index)] = (['go', 'tool', 'test2json', '-p', service, '-t', str(binary), '-test.v=test2json', '-test.timeout=' + args.timeout, '-test.run=' + pattern], backend / 'internal/service')
        def one(name: str) -> dict:
            command, cwd = commands[name]
            code = run(command, folder / (name + '.jsonl'), cwd)
            status = {'name': name, 'sourceCommit': revision, 'exitCode': code, 'finishedAtUTC': dt.datetime.now(dt.timezone.utc).isoformat()}
            save(folder / (name + '-status.json'), status)
            print(json.dumps(status), flush=True)
            return status
        with concurrent.futures.ThreadPoolExecutor(max_workers=args.workers) as pool:
            statuses = list(pool.map(one, commands))
        assert all(status['exitCode'] == 0 for status in statuses), 'At least one shard or package command failed'
        all_events = [event for name in commands for event in events(folder / (name + '.jsonl'))]
        result.update(audit_coverage(all_events, names, packages, service, args.tag))
        assert all(digest(repo / name) == value for name, value in source.items()), 'Tracked source changed during validation'
        save(folder / 'source-end.json', {'sourceCommit': revision, 'files': source})
        result.update({'passed': True, 'finishedAtUTC': dt.datetime.now(dt.timezone.utc).isoformat(), 'resultCacheDisabled': True, 'parallelWorkers': args.workers, 'sourceFrozen': True})
    except BaseException as error:
        result.update({'passed': False, 'errorType': type(error).__name__, 'error': str(error)[:4000], 'finishedAtUTC': dt.datetime.now(dt.timezone.utc).isoformat()})
        raise
    finally:
        stop_children()
        save(folder / 'summary.json', result)
        print(json.dumps({key: value for key, value in result.items() if key != 'skips'}), flush=True)


if __name__ == '__main__':
    main()
