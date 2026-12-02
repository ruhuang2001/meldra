"""Report verdicts, private batch replay and the paid-request boundary."""
import fcntl
import http.client
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import time
import unittest
from unittest.mock import MagicMock, patch
from urllib.parse import urlsplit

from rsi_cases import CASES, HOLDOUT, prepare
from rsi_experiment import Stop, assess_discovery, nightly, sha, verdict
from rsi_gate import ROUNDS, judge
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
        response.read.return_value = b'{}'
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


if __name__ == '__main__':
    unittest.main()
