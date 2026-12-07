"""Evaluate immutable campaign commits with the nightly's paired trials and external oracles."""
import base64
from collections import Counter
import json
from pathlib import Path
import runpy
import tempfile
import threading
import time
import urllib.request

from rsi_cases import CASES, HOLDOUT
from rsi_gate import ROUNDS, judge
import rsi_gym_runner as gym
from rsi_provider import NoRedirect, RESPONSE_BYTES
from rsi_swe_gym import BATCH_SIZE, PUBLIC


HERE = Path(__file__).resolve().parent
nightly = runpy.run_path(str(HERE/'rsi-nightly.py'))
Stop, save, sha, with_instruction = (nightly[k] for k in ('Stop', 'save', 'sha', 'with_instruction'))
PAIRS = [(name, n) for n in range(1, ROUNDS + 1) for name in CASES]


def fingerprint(discovery=False):
    files = ('rsi-campaign.py', 'rsi_experiment.py', 'rsi-nightly.py', 'rsi_gate.py', 'rsi_cases.py', 'rsi_provider.py', 'capability-e2e.py')
    if discovery:
        files += ('rsi_swe_gym.py', 'rsi_gym_runner.py')
    return sha(b''.join((HERE/f).read_bytes() for f in files))


def propose(env, remaining, previous, reason, timeout):
    task = {name: CASES[name][1] for name in remaining if name in CASES and name != HOLDOUT}
    payload = dict(model=env['OPENAI_MODEL'], input=json.dumps(dict(tasks=task, previous=previous, assessment=reason)),
                   instructions='Propose one general instruction for a coding agent to address the reported discovery failures. '
                   'It replaces the previous experimental instruction, not the agent’s existing operating or approval rules. '
                   'Return just one printable line, at most 1024 UTF-8 bytes. Do not mention fixture names, values or expected answers.')
    req = urllib.request.Request(env['OPENAI_BASE_URL']+'/responses', data=json.dumps(payload).encode(),
                                 headers={'Authorization': 'Bearer '+env['OPENAI_API_KEY'], 'Content-Type': 'application/json'})
    direct = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())
    with direct.open(req, timeout=timeout) as res:
        response = json.loads(res.read(RESPONSE_BYTES + 1))
    messages = [item for item in response['output'] if item['type'] != 'reasoning']
    if response['status'] != 'completed' or len(messages) != 1 or messages[0]['type'] != 'message':
        raise Stop('generator returned no single completed message')
    part, = messages[0]['content']
    if part['type'] != 'output_text':
        raise Stop('generator returned no instruction')
    return nightly['instruction_line'](part['text'].strip())


def verdict(rows, candidate, originals, tool, *, guard_only=False):
    decision, reason, _ = judge(rows, True, candidate, tool)
    if not candidate:
        if decision != 'calibration_only':
            return 'inconclusive', list(CASES), reason
        failed = sorted({r['case'] for r in rows if r['a']['outcome'] == 'failed'})
        return ('repair' if failed else 'clean'), failed, ('Reproduced on the pinned base.' if failed else 'All baseline cases passed.')
    failed = sorted({r['case'] for r in rows if r['b']['outcome'] == 'failed' or r['ab'] == 'candidate_required_rework'})
    if failed and decision == 'reject_regression':
        return 'repair', failed, reason
    unverified = sorted({r['case'] for r in rows if r['case'] in originals and r['ab'] != 'candidate_fixed_failure'})
    if decision == 'accept' and not unverified:
        return 'clean', [], reason
    if guard_only and not tool and not originals and decision == 'insufficient_evidence' and reason.startswith('No repeatable gain'):
        return 'clean', [], 'Synthetic regression checks passed; no synthetic efficiency gain.'
    if decision == 'insufficient_evidence' and 'regressed beyond its A/A noise' in reason:
        return 'repair', [reason.split(':', 1)[0]], reason
    return 'inconclusive', unverified or list(originals), reason if not unverified else 'Original failure did not reproduce in every pair.'


def assess(root, repo, state, env, deadline, admit):
    base, head = state['base'], state['head']
    path = root/(head+'.json')
    identity = dict(base_commit=base, head_commit=head, **state['evaluation'])
    fresh = dict(**identity, builds={}, rows=[], status='incomplete')
    report = json.loads(path.read_bytes()) if path.exists() else fresh
    if any(report[k] != v for k, v in identity.items()):
        raise Stop('assessment fingerprint mismatch')
    candidate = base != head
    if report.get('verdict') == 'inconclusive' and report['assessed_on'] < state['day']:
        save(root/(head+'-'+report['assessed_on']+'.json'), report)
        report = fresh
    done = [(r['case'], r['round']) for r in report['rows']]
    if done != PAIRS[:len(done)] or (report['status'] == 'completed' and done != PAIRS):
        raise Stop('invalid pair checkpoint')
    if report['status'] != 'completed':
        with tempfile.TemporaryDirectory(prefix='meldra-rsi-') as temp:
            tmp = Path(temp).resolve()
            previous = dict(report['builds'])
            binaries = {}
            for label, revision in ([('a', base), ('b', head)] if candidate else [('a', base)]):
                src = nightly['archive_source'](tmp, repo, revision, label, deadline)
                binaries[label] = nightly['build'](src, tmp, revision, label, report, deadline)
                if label in previous and previous[label] != report['builds'][label]:
                    raise Stop('build fingerprint changed while resuming a commit')
            nightly['controls'](tmp, binaries, report, deadline)
            for name, n in PAIRS[len(done):]:
                report['next_pair'] = [name, n]
                save(path, report)
                admit()
                with tempfile.TemporaryDirectory(dir=tmp) as pairdir:
                    row = nightly['paired'](Path(pairdir), name, n, binaries, report, env, deadline)
                report['rows'].append(row)
                save(path, report)
            report.pop('next_pair', None)
            report['status'] = 'completed'
    admit()
    result, remaining, reason = verdict(report['rows'], candidate, [n for n in state['originals'] if n in CASES],
                                        state['evaluation']['target_tool'], guard_only='swe_gym' in identity)
    report.update(verdict=result, remaining=remaining, reason=reason, assessed_on=state['day'])
    save(path, report)
    return result, remaining, reason


def assess_discovery(root, repo, state, tasks, env, deadline, admit):
    identity = state['evaluation']
    manifest = identity['swe_gym']
    head = state['head']
    path = root/(head+'-gym.json')
    expected = [(t['instance_id'], n) for n in (1, 2) for t in tasks]
    provenance = dict(evaluation=identity, base_commit=state['base'], head_commit=head)
    fresh = dict(provenance, builds={}, rows=[], status='incomplete', acceptance='not_run')
    report = json.loads(path.read_bytes()) if path.exists() else fresh
    if (any(report[k] != v for k, v in provenance.items()) or len(tasks) != BATCH_SIZE or
            manifest['tasks'] != [{k: t[k] for k in ('instance_id', 'repo', 'base_commit')} for t in tasks]):
        raise Stop('SWE-Gym assessment provenance changed')
    if report.get('verdict') == 'inconclusive' and report['assessed_on'] < state['day']:
        save(root/(head+'-gym-'+report['assessed_on']+'.json'), report)
        report = fresh
    done = [(r['instance_id'], r['repeat']) for r in report['rows']]
    if (done != expected[:len(done)] or (report['status'] == 'completed' and done != expected) or
            (done == expected and 'pending_grade' in report) or
            any(not r['agent_completed'] or r['verdict'] not in ('resolved', 'unresolved', 'empty_patch', 'invalid_patch') for r in report['rows'])):
        raise Stop('invalid SWE-Gym checkpoint')
    if done != expected:
        by_id = {t['instance_id']: t for t in tasks}
        with tempfile.TemporaryDirectory(prefix='meldra-gym-') as d:
            tmp = Path(d).resolve()
            src = nightly['archive_source'](tmp, repo, head, 'gym', deadline)
            previous = report['builds'].get('gym')
            binary = nightly['build'](src, tmp, head, 'gym', report, deadline, linux_amd64=True)
            if previous and report['builds']['gym'] != previous:
                raise Stop('SWE-Gym build changed on resume')
            for instance, n in expected[len(done):]:
                admit()
                task = by_id[instance]
                image = manifest['images'][instance]
                report['active'] = [instance, n]
                save(path, report)
                if 'pending_grade' not in report:
                    with tempfile.NamedTemporaryFile('w', prefix='attempt-', suffix='.jsonl', dir=root, delete=False) as log:
                        report.pop('last_incomplete', None)
                        report['attempt_trace'] = Path(log.name).name
                        save(path, report)
                        start = time.monotonic()
                        lock = threading.Lock()

                        def trace(kind, detail=None):
                            with lock:
                                log.write(json.dumps(dict(ms=int((time.monotonic()-start)*1000), event=kind, detail=detail))+'\n')
                                log.flush()

                        trace('attempt_start')
                        patch, row = gym.generate({k: task[k] for k in PUBLIC}, binary, image, env, deadline, trace)
                    if not row['agent_completed']:
                        report['last_incomplete'] = dict(row, instance_id=instance, repeat=n)
                        save(path, report)
                        raise Stop('SWE-Gym agent did not complete; partial patch excluded from grading')
                    report['pending_grade'] = dict(row, instance_id=instance, repeat=n, patch=base64.b64encode(patch).decode())
                    save(path, report)
                row = dict(report['pending_grade'])
                patch = base64.b64decode(row.pop('patch'), validate=True)
                if not row['agent_completed'] or (row['instance_id'], row['repeat'], row['patch_sha256']) != (instance, n, sha(patch)):
                    raise Stop('SWE-Gym pending prediction mismatch')
                admit()
                row['verdict'] = gym.score(task, patch, image, deadline)
                report.pop('pending_grade')
                report['rows'].append(row)
                save(path, report)
    admit()
    failures = set()
    outcomes = Counter()
    failed_tools = Counter()
    unstable = False
    for task in tasks:
        rows = [r for r in report['rows'] if r['instance_id'] == task['instance_id']]
        results = {r['verdict'] == 'resolved' for r in rows}
        unstable |= len(results) != 1
        if results != {True}:
            failures.add('swe-gym:'+task['instance_id'])
        for r in rows:
            outcomes[r['verdict']] += 1
            if r['verdict'] != 'resolved':
                failed_tools.update(r['tools'])
    result = 'inconclusive' if unstable else ('repair' if failures else 'clean')
    reason = ('Disagreeing SWE-Gym repeats. ' if unstable else '')+f'SWE-Gym discovery: {len(tasks)-len(failures)}/{len(tasks)} resolved twice. '
    reason += 'Attempt outcomes: '+json.dumps(outcomes, sort_keys=True)+'. Tool outcomes on unsuccessful attempts: '+json.dumps(failed_tools, sort_keys=True)+'.'
    if head != state['base'] and not unstable:
        original = {f for f in state['originals'] if f.startswith('swe-gym:')}
        report['vs_pinned_base'] = dict(fixed=sorted(original-failures), regressed=sorted(failures-original),
                                        still_failed=sorted(failures & original), resolved_delta=len(original)-len(failures))
    report.pop('active', None)
    report.update(status='completed', verdict=result, resolved_twice=len(tasks)-len(failures), outcomes=dict(outcomes),
                  unsuccessful_tools=dict(failed_tools), reason=reason, assessed_on=state['day'])
    save(path, report)
    return result, sorted(failures), reason
