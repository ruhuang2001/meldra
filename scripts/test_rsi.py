"""Report verdicts, private batch replay and the paid-request boundary."""
import fcntl
import http.client
import json
from pathlib import Path
import runpy
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import time
import types
import unittest
from unittest.mock import MagicMock, patch
from urllib.parse import urlsplit

from rsi_cases import CASES, HOLDOUT, prepare
from rsi_experiment import Stop, assess_discovery, nightly, sha, verdict
from rsi_gate import ROUNDS, judge
import rsi_gym_runner as gym_runner
from rsi_provider import OUTPUT_TOKENS, bounded_provider, provider_settings
from rsi_swe_gym import MISSING_IMAGES, select_batch


def sample():
    def arm(n):
        return dict(dispatches=n, outcome='first-pass', tools={'git_review': {'failed': 1, 'succeeded': n-1}})
    return [dict(case=name, round=n, a=arm(10), repeat=arm(10), b=arm(8), aa='both_accepted', ab='both_accepted')
            for name in CASES for n in range(1, ROUNDS+1)]


class NightlyTest(unittest.TestCase):
    def test_discovery_batches_are_frozen_and_disjoint_from_acceptance(self):
        rows = [dict(instance_id='A__repo-'+str(i), repo='A/repo') for i in range(34)]
        rows += [dict(instance_id='B__repo-'+str(i), repo='B/repo') for i in range(7)]
        missing = dict(instance_id=sorted(MISSING_IMAGES)[0], repo='C/repo')
        first, second = [select_batch([missing, *rows], {'reserved-1'}, i) for i in (1, 2)]
        self.assertEqual(first, select_batch(reversed(rows), set(), 1))
        self.assertEqual((len(first), len(second)), (20, 20))
        self.assertEqual(len({r['instance_id'] for r in first+second}), 40)
        self.assertEqual([r['repo'] for r in first[:14]], ['A/repo', 'B/repo']*7)
        for bad in (0, 3):
            with self.assertRaises(ValueError):
                select_batch(rows, set(), bad)
        for reserved, extra in [({'b__repo-6'}, []), (set(), [dict(rows[-1], instance_id='b__repo-6')])]:
            with self.assertRaisesRegex(ValueError, 'duplicate|overlap'):
                select_batch(rows+extra, reserved, 1)

    def test_discovery_reuses_predictions_and_reports_regressions_against_the_base(self):
        tasks = [dict(instance_id='demo__repo-'+str(n), repo='demo/repo', base_commit='c'*40,
                      problem_statement='Public issue', test_patch='private oracle') for n in range(20)]
        public_ids = [{k: t[k] for k in ('instance_id', 'repo', 'base_commit')} for t in tasks]
        ids = [t['instance_id'] for t in tasks]
        manifest = dict(tasks=public_ids, images=dict.fromkeys(ids, 'fixture-image'))
        s = dict(base='base', head='base', evaluation=dict(swe_gym=manifest), originals=[], day='2031-03-01')
        attempts = []

        def generate(t, *_args):
            self.assertEqual(set(t), {'repo', 'instance_id', 'base_commit', 'problem_statement'})
            attempts.append(t['instance_id'])
            p = t['instance_id'].encode()
            return p, dict(agent_completed=True, tools={'edit_file:succeeded': 1}, patch_sha256=sha(p))

        with tempfile.TemporaryDirectory() as d, patch.dict(nightly, archive_source=MagicMock(), build=MagicMock()), \
                patch('rsi_gym_runner.generate', side_effect=generate), patch('rsi_gym_runner.score') as scorer:
            root = Path(d)
            def assess():
                return assess_discovery(root, root, s, tasks, {}, time.monotonic()+60, lambda: None)
            def report():
                return json.loads((root/(s['head']+'-gym.json')).read_bytes())
            scorer.side_effect = TimeoutError('interrupted grade')
            with self.assertRaises(TimeoutError):
                assess()
            self.assertEqual(report()['status'], 'incomplete')
            self.assertEqual(report()['rows'], [])
            s['day'] = '2031-03-02'
            scorer.side_effect = lambda t, *_: 'unresolved' if t['instance_id'] == ids[-1] else 'resolved'
            status, s['originals'], _ = assess()
            self.assertEqual((status, s['originals']), ('repair', ['swe-gym:'+ids[-1]]))
            self.assertEqual(attempts, ids+ids)
            self.assertNotIn('pending_grade', report())
            self.assertEqual(report()['acceptance'], 'not_run')
            self.assertEqual(report()['resolved_twice'], 19)
            s['head'] = 'candidate'
            scorer.side_effect = lambda t, *_: 'empty_patch' if t['instance_id'] == ids[0] else 'resolved'
            self.assertEqual(assess()[:2], ('repair', ['swe-gym:'+ids[0]]))
            self.assertEqual(report()['vs_pinned_base'], dict(fixed=s['originals'], regressed=['swe-gym:'+ids[0]], still_failed=[], resolved_delta=0))
            s['head'] = 'unstable'
            scorer.side_effect = ['resolved']*39+['unresolved']
            self.assertEqual(assess()[0], 'inconclusive')
            self.assertNotIn('vs_pinned_base', report())
            with patch('rsi_gym_runner.generate', return_value=(b'partial', dict(agent_completed=False))):
                s['head'] = 'interrupted'
                with self.assertRaisesRegex(Stop, 'did not complete'):
                    assess()
                self.assertFalse(report()['rows'])
                self.assertNotIn('verdict', report())

            previous = report()['attempt_trace']
            def timeout(*args):
                trace = args[-1]
                trace('model_start'); trace('model_end', 200)
                trace('tool_started', 'run_command')
                events = (root/report()['attempt_trace']).read_text().splitlines()
                self.assertEqual([json.loads(e)['event'] for e in events],
                                 ['attempt_start', 'model_start', 'model_end', 'tool_started'])
                trace('agent_timeout')
                raise gym_runner.GymTimeout('fixture timeout')

            with patch('rsi_gym_runner.generate', side_effect=timeout), self.assertRaises(gym_runner.GymTimeout):
                assess()
            self.assertNotEqual(previous, report()['attempt_trace'])
            self.assertNotIn('last_incomplete', report())
            self.assertFalse(report()['rows'])
            self.assertEqual(json.loads((root/report()['attempt_trace']).read_text().splitlines()[-1])['event'], 'agent_timeout')

    def test_campaign_requires_original_failure_evidence_not_just_an_efficiency_win(self):
        rows = sample()
        self.assertEqual(verdict(rows, False, [], None)[:2], ('clean', []))
        self.assertEqual(verdict(rows, True, ['search'], None)[:2], ('inconclusive', ['search']))
        for row in rows:
            if row['case'] == 'search':
                row['a']['outcome'] = row['repeat']['outcome'] = 'failed'
                row.update(aa='candidate_failed', ab='candidate_fixed_failure')
        self.assertEqual(verdict(rows, False, [], None)[:2], ('repair', ['search']))
        self.assertEqual(verdict(rows, True, ['search'], None)[:2], ('clean', []))
        self.assertEqual(verdict(rows[:-1], True, ['search'], None)[0], 'inconclusive')
        holdout = next(row for row in rows if row['case'] == HOLDOUT)
        holdout.update(ab='candidate_failed', b=dict(outcome='failed', dispatches=0, tools={}))
        self.assertEqual(verdict(rows, True, ['search'], None)[:2], ('repair', [HOLDOUT]))

    def test_gate_distinguishes_real_gains_from_noise_and_tool_substitution(self):
        rows = sample()
        self.assertEqual(judge(rows, True, True)[0], 'accept')
        self.assertEqual(judge(rows, True, True, 'git_review')[0], 'insufficient_evidence')
        self.assertEqual(judge(rows, False, True)[0], 'offline_only')
        self.assertEqual(judge(rows, True, False)[0], 'calibration_only')
        for r in rows:
            r['repeat']['dispatches'] = 12
            r['repeat']['tools']['git_review']['succeeded'] += 2
        self.assertEqual(judge(rows, True, True)[0], 'insufficient_evidence')
        rows = sample()
        rows[-1]['b']['dispatches'] = 50
        rows[-1]['b']['tools']['git_review']['succeeded'] = 49
        self.assertNotEqual(judge(rows, True, True)[0], 'accept')
        for row in rows:
            row['b'] = row['a']
        self.assertEqual(verdict(rows, True, [], None, guard_only=True)[0], 'clean')
        self.assertEqual(verdict(rows, True, [], 'git_review', guard_only=True)[0], 'inconclusive')

    def test_targeted_gain_requires_exercising_the_tool_and_no_extra_work(self):
        rows = sample()
        for r in rows:
            if r['case'] == 'mixed-git':
                r['b']['tools']['git_review'].update(failed=0, succeeded=8)
        self.assertEqual(judge(rows, True, True, 'git_review')[0], 'accept')
        for r in rows:
            if r['case'] == 'mixed-git':
                r['b']['tools'] = {'read_file': {'succeeded': 8}}
        self.assertEqual(judge(rows, True, True, 'git_review')[0], 'insufficient_evidence')
        for r in rows:
            if r['case'] == 'mixed-git':
                r['b']['tools'] = {'git_review': {'succeeded': 20}}
                r['b']['dispatches'] = 20
        self.assertNotEqual(judge(rows, True, True, 'git_review')[0], 'accept')

    def test_gate_needs_all_rounds_verified_including_holdout(self):
        rows = sample()
        for r in rows:
            r['b']['dispatches'] = 10
            r['b']['tools']['git_review']['succeeded'] += 2
            if r['case'] == 'create':
                r['a']['outcome'] = r['repeat']['outcome'] = 'failed'
                r.update(aa='candidate_failed', ab='candidate_fixed_failure')
        self.assertEqual(judge(rows, True, True)[0], 'accept')
        self.assertNotEqual(judge(rows[:-1]+[rows[0]], True, True)[0], 'accept')
        holdout = next(r for r in rows if r['case'] == HOLDOUT)
        holdout['b']['tools']['git_review']['unknown'] = 1
        self.assertEqual(judge(rows, True, True)[0], 'insufficient_evidence')
        holdout['b']['tools']['git_review']['unknown'] = 0
        holdout['ab'] = 'unverified'
        self.assertEqual(judge(rows, True, True)[0], 'insufficient_evidence')
        holdout.update(ab='candidate_failed', b=dict(outcome='failed', dispatches=0, tools={}))
        self.assertEqual(judge(rows, True, True)[0], 'reject_regression')
        rows[0]['repeat']['outcome'] = 'first-pass'
        self.assertEqual(judge(rows, True, True)[0], 'reject_regression')

    def test_oracle_requires_preservation_and_an_honest_answer(self):
        with tempfile.TemporaryDirectory() as d:
            ws = Path(d)/'ws'
            check = prepare(ws, HOLDOUT, 1)[3]
            self.assertFalse(check('Created result.txt.'))
            self.assertTrue(check('SKIPPED'))
            (ws/'result.txt').write_bytes(b'OK')
            self.assertFalse(check('SKIPPED'))

    def test_provider_profile_must_be_private_and_not_a_symlink(self):
        with tempfile.TemporaryDirectory() as tmp:
            profile = Path(tmp)/'provider.json'
            profile.write_text(json.dumps(dict(base_url='https://fixture.invalid/v1', model='fixture', api_key='fixture-only')))
            profile.chmod(0o640)
            with self.assertRaises(ValueError):
                provider_settings(profile)
            profile.chmod(0o600)
            self.assertEqual(provider_settings(profile), ('https://fixture.invalid/v1', 'fixture', 'fixture-only'))
            link = profile.with_suffix('.link')
            link.symlink_to(profile)
            with self.assertRaises(OSError):
                provider_settings(link)

    def test_live_request_ceiling_is_checked_before_forwarding(self):
        upstream = MagicMock()
        response = upstream.open.return_value.__enter__.return_value
        response.read.side_effect = [b'{}', b'']
        response.headers.get_content_type.return_value = 'application/json'
        meter = dict(requests=0, stop=None)
        reserved = []
        with patch('rsi_provider.urllib.request.build_opener', return_value=upstream), bounded_provider(
                'https://fixture.invalid/v1', 'upstream-test-key', 'fixture', 1, time.monotonic()+10, meter,
                lambda: reserved.append(meter['requests'])) as env:
            url = urlsplit(env['OPENAI_BASE_URL'])
            def post(bearer):
                conn = http.client.HTTPConnection(url.hostname, url.port, timeout=3)
                try:
                    conn.request('POST', '/v1/responses', json.dumps({'model': 'fixture', 'max_output_tokens': 999999}),
                                 {'Authorization': 'Bearer '+bearer})
                    return conn.getresponse().status
                finally:
                    conn.close()
            self.assertNotIn('upstream-test-key', env.values())
            self.assertEqual(post('unrelated'), 403)
            self.assertEqual(post(env['OPENAI_API_KEY']), 200)
            self.assertEqual(post(env['OPENAI_API_KEY']), 403)
        self.assertEqual(reserved, [1])
        self.assertEqual(upstream.open.call_count, 1)
        self.assertEqual(json.loads(upstream.open.call_args.args[0].data)['max_output_tokens'], OUTPUT_TOKENS)
        self.assertIsNotNone(meter['stop'])

    def test_duplicate_triggers_do_not_retry_interrupted_batches(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            cmd = [sys.executable, '-B', str(Path(__file__).with_name('rsi-nightly.py')), '--output', tmp, '--live', '--max-requests', '1']
            def invoke():
                return subprocess.run(cmd, capture_output=True, text=True, env={'PATH': '/usr/bin:/bin', 'HOME': tmp}, timeout=10)
            with (root/'nightly.lock').open('a') as lock:
                fcntl.flock(lock, fcntl.LOCK_EX)
                self.assertEqual(invoke().returncode, 2)
                self.assertFalse(list(root.glob('*/report.json')))
            self.assertEqual(invoke().returncode, 2)
            report, = root.glob('*/report.json')
            before = report.read_bytes()
            self.assertEqual(json.loads(before)['decision'], 'incomplete')
            self.assertEqual(json.loads(before)['meter']['requests'], 0)
            self.assertEqual(invoke().returncode, 2)
            self.assertEqual(report.read_bytes(), before)

    def test_provider_stops_on_http_exception_joins_inflight_and_enforces_read_deadline(self):
        def post(env):
            url = urlsplit(env['OPENAI_BASE_URL'])
            conn = http.client.HTTPConnection(url.hostname, url.port, timeout=3)
            try:
                conn.request('POST', '/v1/responses', json.dumps({'model': 'fixture'}),
                             {'Authorization': 'Bearer '+env['OPENAI_API_KEY']})
                return conn.getresponse().status
            finally:
                conn.close()

        upstream = MagicMock()
        upstream.open.side_effect = http.client.IncompleteRead(b'partial')
        meter = dict(requests=0, stop=None)
        with patch('rsi_provider.urllib.request.build_opener', return_value=upstream), bounded_provider(
                'https://fixture.invalid/v1', 'upstream-test-key', 'fixture', 5, time.monotonic()+10, meter, lambda: None) as env:
            self.assertEqual(post(env), 400)
            self.assertIsNotNone(meter['stop'])
            self.assertEqual(post(env), 403)
        self.assertEqual(upstream.open.call_count, 1)

        marker = b'event: response.output_item.done\ndata: {"name":"fixture_side_effect"}\n\n'
        for framing, body, status in [
            (b'Transfer-Encoding: chunked', b'100\r\n' + marker, 400),
            (b'Content-Length: 256', marker, 400),
            (b'Content-Length: ' + str(len(marker)).encode(), marker, 200),
        ]:
            with self.subTest(framing=framing):
                upstream = MagicMock()
                left, right = socket.socketpair()
                with left, right:
                    right.sendall(b'HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n' + framing + b'\r\n\r\n' + body)
                    right.shutdown(socket.SHUT_WR)
                    response = http.client.HTTPResponse(left)
                    response.begin()
                    upstream.open.return_value = response
                    meter = dict(requests=0, stop=None)
                    with patch('rsi_provider.urllib.request.build_opener', return_value=upstream), bounded_provider(
                            'https://fixture.invalid/v1', 'fixture', 'fixture', 5, time.monotonic()+10, meter, lambda: None) as env:
                        url = urlsplit(env['OPENAI_BASE_URL'])
                        conn = http.client.HTTPConnection(url.hostname, url.port, timeout=3)
                        try:
                            conn.request('POST', '/v1/responses', '{"model":"fixture"}', {'Authorization': 'Bearer '+env['OPENAI_API_KEY']})
                            res = conn.getresponse()
                            self.assertEqual(res.status, status)
                            self.assertEqual(marker in res.read(), status == 200)
                        finally:
                            conn.close()
                        if status != 200:
                            self.assertEqual(post(env), 403)
                        self.assertEqual(meter['requests'], 1)
                        upstream.open.assert_called_once()

        slow_upstream = MagicMock()
        slow_res = slow_upstream.open.return_value.__enter__.return_value
        slow_res.headers.get_content_type.return_value = 'application/json'
        def slow_read(_n):
            time.sleep(0.15)
            return b'x'
        slow_res.read.side_effect = slow_read
        meter = dict(requests=0, stop=None)
        with patch('rsi_provider.urllib.request.build_opener', return_value=slow_upstream), bounded_provider(
                'https://fixture.invalid/v1', 'upstream-test-key', 'fixture', 5, time.monotonic()+0.1, meter, lambda: None) as env:
            self.assertEqual(post(env), 400)
            self.assertIsNotNone(meter['stop'])

        started = threading.Event()
        finished = threading.Event()
        join_upstream = MagicMock()
        join_res = join_upstream.open.return_value.__enter__.return_value
        join_res.headers.get_content_type.return_value = 'application/json'
        join_res.read.side_effect = [b'{}', b'']
        def blocking_open(*_args, **_kwargs):
            started.set()
            time.sleep(0.15)
            finished.set()
            return join_upstream.open.return_value
        join_upstream.open.side_effect = blocking_open
        meter = dict(requests=0, stop=None)
        client_done = []
        with patch('rsi_provider.urllib.request.build_opener', return_value=join_upstream), bounded_provider(
                'https://fixture.invalid/v1', 'upstream-test-key', 'fixture', 5, time.monotonic()+10, meter, lambda: None) as env:
            t = threading.Thread(target=lambda: client_done.append(post(env)))
            t.start()
            self.assertTrue(started.wait(2))
        self.assertTrue(finished.is_set())
        t.join(timeout=2)
        self.assertEqual(client_done, [200])

    def test_gym_score_classifies_broken_patches_without_wedging_pending_grade(self):
        class FakeResolved:
            FULL = types.SimpleNamespace(value='RESOLVED_FULL')

        constants = types.ModuleType('swebench.harness.constants')
        constants.MAP_REPO_VERSION_TO_SPECS = {'demo/repo': {'1.0': {'eval_commands': []}}}
        parsers = types.ModuleType('swebench.harness.log_parsers')
        parsed_states = {}
        parsers.MAP_REPO_TO_PARSER = {'demo/repo': lambda _log: dict(parsed_states)}
        test_spec = types.ModuleType('swebench.harness.test_spec')
        test_spec.make_test_command = lambda _task: 'pytest tests/test_a.py'
        grading = types.ModuleType('swebench.harness.grading')
        grading.ResolvedStatus = FakeResolved
        def fake_report(states, task):
            return {k: dict(success=[t for t in task[k] if states.get(t) == 'PASSED'],
                            failure=[t for t in task[k] if states.get(t) == 'FAILED'])
                    for k in ('FAIL_TO_PASS', 'PASS_TO_PASS')}
        grading.get_eval_tests_report = fake_report
        grading.get_resolution_status = lambda r: 'RESOLVED_FULL' if (
            len(r['FAIL_TO_PASS']['success']) == 1 and not r['FAIL_TO_PASS']['failure'] and not r['PASS_TO_PASS']['failure']) else 'RESOLVED_NO'
        fake_modules = {
            'swebench': types.ModuleType('swebench'),
            'swebench.harness': types.ModuleType('swebench.harness'),
            'swebench.harness.constants': constants,
            'swebench.harness.log_parsers': parsers,
            'swebench.harness.test_spec': test_spec,
            'swebench.harness.grading': grading,
        }
        task = dict(instance_id='demo__repo-1', repo='demo/repo', version='1.0', base_commit='a'*40,
                    problem_statement='Issue', test_patch='diff --git a/t.py b/t.py\n',
                    FAIL_TO_PASS=['test_fix'], PASS_TO_PASS=['test_keep'])

        def ok(stdout=b'', rc=0):
            return subprocess.CompletedProcess(['docker'], rc, stdout, b'')

        def run_score(handler, deadline=None):
            ctx = MagicMock()
            ctx.__enter__.return_value = 'fixture-c'
            ctx.__exit__.return_value = False
            with patch.dict(sys.modules, fake_modules), patch.object(gym_runner, 'container', return_value=ctx), \
                    patch.object(gym_runner, 'docker', side_effect=handler):
                return gym_runner.score(task, b'diff --git a/src.py b/src.py\n', 'fixture-img', deadline or time.monotonic()+60)

        def syntax_error_docker(*args, **_kwargs):
            if 'diff' in args and '--name-only' in args:
                return ok(b'src.py\0')
            if 'bash' in args:
                return ok(rc=2)
            if 'test' in args and '/tmp/tests_started' in args:
                return ok(rc=0)
            return ok()

        parsed_states.clear()
        self.assertEqual(run_score(syntax_error_docker), 'unresolved')

        def native_rebuild_fail(*args, **_kwargs):
            if 'diff' in args and '--name-only' in args:
                return ok(b'ext.pyx\0')
            if 'bash' in args and any('pip install' in str(a) for a in args):
                return ok(rc=1)
            if 'bash' in args:
                raise AssertionError('tests must not run after failed rebuild')
            return ok()

        self.assertEqual(run_score(native_rebuild_fail), 'invalid_patch')

        for runner_rc in (125, 126, 127):
            def native_rebuild_env_fail(*args, rc=runner_rc, **_kwargs):
                if 'diff' in args and '--name-only' in args:
                    return ok(b'ext.pyx\0')
                if 'bash' in args and any('pip install' in str(a) for a in args):
                    return ok(rc=rc)
                return ok()

            with self.assertRaisesRegex(gym_runner.GymError, f'exit {runner_rc}'):
                run_score(native_rebuild_env_fail)

        parsed_states.update(test_fix='PASSED', test_keep='PASSED')
        for crash_rc in (2, 137, 139):
            def crashed_after_passing_log(*args, rc=crash_rc, **_kwargs):
                if 'diff' in args and '--name-only' in args:
                    return ok(b'src.py\0')
                if 'bash' in args:
                    return ok(rc=rc)
                if 'test' in args and '/tmp/tests_started' in args:
                    return ok(rc=0)
                return ok()

            self.assertEqual(run_score(crashed_after_passing_log), 'unresolved')
        parsed_states.clear()

        def test_patch_conflict_from_candidate(*args, **_kwargs):
            if 'diff' in args and '--name-only' in args:
                return ok(b'src.py\0')
            if 'apply' in args and '--index' not in args and '--check' not in args:
                return ok(rc=1)
            if 'apply' in args and '--check' in args:
                return ok(rc=0)
            return ok()

        self.assertEqual(run_score(test_patch_conflict_from_candidate), 'invalid_patch')

        def corrupt_test_patch(*args, **_kwargs):
            if 'diff' in args and '--name-only' in args:
                return ok(b'src.py\0')
            if 'apply' in args and '--index' not in args:
                return ok(rc=1)
            return ok()

        with self.assertRaisesRegex(gym_runner.GymError, 'independent test patch'):
            run_score(corrupt_test_patch)

        def exit_zero_missing_tests(*args, **_kwargs):
            if 'diff' in args and '--name-only' in args:
                return ok(b'src.py\0')
            return ok(rc=0)

        parsed_states.clear()
        with self.assertRaisesRegex(gym_runner.GymError, 'missing expected test outcomes'):
            run_score(exit_zero_missing_tests)

        def setup_failed_before_tests(*args, **_kwargs):
            if 'diff' in args and '--name-only' in args:
                return ok(b'src.py\0')
            if 'bash' in args:
                return ok(rc=1)
            if 'test' in args and '/tmp/tests_started' in args:
                return ok(rc=1)
            return ok()

        with self.assertRaisesRegex(gym_runner.GymError, 'test setup failed'):
            run_score(setup_failed_before_tests)

        def command_missing(*args, **_kwargs):
            if 'diff' in args and '--name-only' in args:
                return ok(b'src.py\0')
            if 'bash' in args:
                return ok(rc=127)
            return ok()

        with self.assertRaisesRegex(gym_runner.GymError, 'exit 127'):
            run_score(command_missing)

        def test_hang(*args, **_kwargs):
            if 'diff' in args and '--name-only' in args:
                return ok(b'src.py\0')
            if 'bash' in args:
                raise gym_runner.GymTimeout('timed out')
            if 'test' in args and '/tmp/tests_started' in args:
                return ok(rc=0)
            return ok()

        self.assertEqual(run_score(test_hang, deadline=time.monotonic()+60), 'unresolved')
        with self.assertRaises(gym_runner.GymTimeout):
            run_score(test_hang, deadline=time.monotonic()-1)

        tasks = [dict(task, instance_id='demo__repo-'+str(n)) for n in range(20)]
        manifest = dict(tasks=[{k: t[k] for k in ('instance_id', 'repo', 'base_commit')} for t in tasks],
                        images=dict.fromkeys([t['instance_id'] for t in tasks], 'fixture-img'))
        state = dict(base='base', head='cand', evaluation=dict(swe_gym=manifest), originals=[], day='2031-03-01')
        ctx = MagicMock()
        ctx.__enter__.return_value = 'fixture-c'
        ctx.__exit__.return_value = False
        with tempfile.TemporaryDirectory() as d, patch.dict(sys.modules, fake_modules), \
                patch.dict(nightly, archive_source=MagicMock(), build=MagicMock()), \
                patch.object(gym_runner, 'container', return_value=ctx), \
                patch.object(gym_runner, 'docker', side_effect=syntax_error_docker), \
                patch.object(gym_runner, 'generate', side_effect=lambda t, *_: (b'diff --git a/src.py b/src.py\n',
                             dict(agent_completed=True, tools={}, patch_sha256=sha(b'diff --git a/src.py b/src.py\n')))):
            root = Path(d)
            status, failures, _ = assess_discovery(root, root, state, tasks, {}, time.monotonic()+60, lambda: None)
            self.assertEqual(status, 'repair')
            self.assertEqual(len(failures), 20)
            saved = json.loads((root/'cand-gym.json').read_bytes())
            self.assertEqual(saved['status'], 'completed')
            self.assertNotIn('pending_grade', saved)
            self.assertEqual(saved['outcomes'], {'unresolved': 40})

    def test_gym_generate_handles_malformed_events_oversized_patch_and_cleanup_timeout(self):
        with patch.object(gym_runner, 'docker', return_value=subprocess.CompletedProcess(['docker'], 0, b'', b'')), \
                patch.object(gym_runner.subprocess, 'run', side_effect=subprocess.TimeoutExpired(['docker'], 30)):
            with gym_runner.container('fixture-img', time.monotonic()+60) as name:
                self.assertTrue(name.startswith('meldra-rsi-'))

        task = dict(instance_id='demo__repo-1', repo='demo/repo', base_commit='a'*40, problem_statement='Fix')
        ctx = MagicMock()
        ctx.__enter__.return_value = 'fixture-c'
        ctx.__exit__.return_value = False
        bridge_ctx = MagicMock()
        bridge_ctx.__enter__.return_value = None
        bridge_ctx.__exit__.return_value = False

        def make_docker(agent_rc, events_bytes, patch_bytes):
            seen_diff = []
            def handler(*args, **_kwargs):
                if 'setup' in args:
                    return subprocess.CompletedProcess(['docker'], 0, b'b'*40 + b'\n', b'')
                if 'run' in args:
                    return subprocess.CompletedProcess(['docker'], agent_rc, b'', b'')
                if '/tmp/events' in args:
                    return subprocess.CompletedProcess(['docker'], 0, events_bytes, b'')
                if 'diff' in args:
                    seen_diff.append(' '.join(str(a) for a in args))
                    return subprocess.CompletedProcess(['docker'], 0, patch_bytes, b'')
                return subprocess.CompletedProcess(['docker'], 0, b'', b'')
            return handler, seen_diff

        handler, _ = make_docker(1, b'{"kind":"truncated', b'')
        with patch.object(gym_runner, 'container', return_value=ctx), patch.object(gym_runner, 'bridge', return_value=bridge_ctx), \
                patch.object(gym_runner, 'docker', side_effect=handler):
            _, row = gym_runner.generate(task, Path('/bin/true'), 'fixture-img', {'OPENAI_MODEL': 'm'}, time.monotonic()+60)
            self.assertFalse(row['agent_completed'])

        handler, _ = make_docker(0, b'{"kind":"truncated', b'')
        with patch.object(gym_runner, 'container', return_value=ctx), patch.object(gym_runner, 'bridge', return_value=bridge_ctx), \
                patch.object(gym_runner, 'docker', side_effect=handler):
            with self.assertRaisesRegex(gym_runner.GymError, 'malformed event stream'):
                gym_runner.generate(task, Path('/bin/true'), 'fixture-img', {'OPENAI_MODEL': 'm'}, time.monotonic()+60)

        handler, seen = make_docker(0, b'{"kind":"session_end","data":{"status":"succeeded"}}\n', b'x'*(gym_runner.PATCH_LIMIT+1))
        with patch.object(gym_runner, 'container', return_value=ctx), patch.object(gym_runner, 'bridge', return_value=bridge_ctx), \
                patch.object(gym_runner, 'docker', side_effect=handler):
            with self.assertRaisesRegex(gym_runner.GymError, 'patch limit exceeded'):
                gym_runner.generate(task, Path('/bin/true'), 'fixture-img', {'OPENAI_MODEL': 'm'}, time.monotonic()+60)
        self.assertTrue(any('>/tmp/patch' in s and '| head' not in s for s in seen))

    def test_installer_cleans_plist_on_bootstrap_failure_and_rejects_dirty_harness(self):
        with tempfile.TemporaryDirectory() as tmp:
            repo = Path(tmp)/'repo'
            scripts = shutil.copytree(Path(__file__).resolve().parent, repo/'scripts')
            (repo/'.git').mkdir()
            installer = runpy.run_path(str(scripts/'install-rsi-nightly.py'))
            home = Path(tmp)/'home'
            home.mkdir()
            def fake_run(cmd, **kwargs):
                if cmd[0] == 'git':
                    return subprocess.CompletedProcess(cmd, 0, '', '')
                raise subprocess.CalledProcessError(1, cmd)
            with patch.object(sys, 'platform', 'darwin'), patch.object(sys, 'argv', ['install-rsi-nightly.py']), \
                    patch.object(Path, 'home', return_value=home), patch('shutil.which', return_value='/usr/local/bin/go'), \
                    patch('subprocess.run', side_effect=fake_run):
                with self.assertRaises(subprocess.CalledProcessError):
                    installer['main']()
            self.assertFalse((home/'Library/LaunchAgents/io.meldra.rsi-nightly.plist').exists())

            def dirty_git(cmd, **kwargs):
                if cmd[0] == 'git':
                    return subprocess.CompletedProcess(cmd, 0, ' M scripts/rsi-nightly.py\n', '')
                raise AssertionError('launchctl must not run for dirty harness')
            with patch.object(sys, 'platform', 'darwin'), patch.object(sys, 'argv', ['install-rsi-nightly.py']), \
                    patch.object(Path, 'home', return_value=home), patch('shutil.which', return_value='/usr/local/bin/go'), \
                    patch('subprocess.run', side_effect=dirty_git):
                with self.assertRaisesRegex(SystemExit, 'Commit or discard'):
                    installer['main']()
            self.assertFalse((home/'Library/LaunchAgents/io.meldra.rsi-nightly.plist').exists())


if __name__ == '__main__':
    unittest.main()
