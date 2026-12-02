#!/usr/bin/env python3
"""Start or resume one maintainer experiment. Publish candidates to a rolling PR; never merge it."""
import argparse
from datetime import datetime, time as wall_time, timedelta
import fcntl
import json
import os
from pathlib import Path
import re
import secrets
import signal
import subprocess
import sys
import time
from urllib.parse import urlencode

from rsi_experiment import Stop, assess, assess_discovery, fingerprint, propose, save, sha, with_instruction
from rsi_gate import TARGET_CASES
from rsi_gym_runner import GymError, check_scorer, image_id
from rsi_provider import bounded_provider, provider_settings
from rsi_swe_gym import DEFAULT_CACHE, load_batch


SOURCE = 'internal/app/agent.go'


class Window:
    def __init__(self, now=datetime.now):
        self.now = now
        start = now()
        self.day = start.date().isoformat()
        midnight = datetime.combine(start.date()+timedelta(days=1), wall_time.min)
        self.deadline = time.monotonic() + midnight.timestamp() - start.timestamp()

    def open(self):
        return self.now().date().isoformat() == self.day and time.monotonic() < self.deadline

    def check(self):
        if not self.open():
            raise Stop('local day ended')


class Remote:
    def __init__(self, root, repository, window):
        self.repo = root/'objects.git'
        self.repository, self.window = repository, window
        self.url = 'https://github.com/'+repository+'.git'
        self.owner = repository.split('/')[0]

    def command(self, args, *, cwd=None, data=None, raw=False):
        self.window.check()
        env = dict(os.environ, GIT_TERMINAL_PROMPT='0', GH_PROMPT_DISABLED='1')
        res = subprocess.run(args, cwd=cwd or self.repo, env=env, input=data or b'', capture_output=True,
                             timeout=max(.01, min(60, self.window.deadline-time.monotonic())))
        if res.returncode:
            action = next((v for v in args if v in ('api', 'fetch', 'push', 'commit-tree', 'ls-remote')), 'operation')
            raise Stop(f'{args[0]} {action} failed; inspect remote access and campaign state')
        return res.stdout.decode() if raw else res.stdout.decode().rstrip('\n')

    def git(self, *args, **kwargs):
        return self.command(['git', '-c', 'core.hooksPath=/dev/null', '-c', 'gc.auto=0', *args], **kwargs)

    def api(self, path, fields=None):
        args = ['gh', 'api', '--hostname', 'github.com', '--method', 'POST' if fields else 'GET', 'repos/'+self.repository+'/'+path]
        data = None
        if fields:
            args += ['--input', '-']
            data = json.dumps(fields).encode()
        return json.loads(self.command(args, data=data))

    def base(self):
        self.git('init', '-q', '--bare', '--template=', str(self.repo), cwd=self.repo.parent)
        self.git('fetch', '--no-tags', self.url, 'refs/heads/main:refs/heads/baseline')
        return self.git('rev-parse', '--verify', 'refs/heads/baseline^{commit}')

    def tip(self, branch):
        ref = 'refs/heads/'+branch
        listing = self.git('ls-remote', '--refs', self.url, ref)
        if not listing:
            return None
        head, name = listing.split()
        if name != ref or not re.fullmatch('[0-9a-f]{40}', head):
            raise Stop('unexpected remote ref')
        return head

    def commit(self, state):
        parent = state['head']
        original = self.git('cat-file', 'blob', state['base']+':'+SOURCE, raw=True)
        changed = with_instruction(original, state['proposal']).encode()
        self.git('read-tree', parent)
        blob = self.git('hash-object', '-w', '--stdin', data=changed)
        self.git('update-index', '--cacheinfo', f'100644,{blob},{SOURCE}')
        tree = self.git('write-tree')
        if tree == self.git('rev-parse', parent+'^{tree}'):
            raise Stop('generator repeated the current candidate')
        targets = sorted({'SWE-Gym discovery' if n.startswith('swe-gym:') else n for n in state['remaining']})
        msg = 'fix(agent): refine instructions for '+', '.join(targets)
        commit = self.git('commit-tree', tree, '-p', parent, '-m', msg)
        if self.git('log', '-1', '--format=%B', commit) != msg:
            raise Stop('unexpected experimental commit message')
        self.git('update-ref', 'refs/heads/experiment', commit)
        return commit

    def pull(self, state):
        if state['pr']:
            return self.api(f"pulls/{state['pr']}")
        query = urlencode(dict(state='all', head=self.owner+':'+state['branch'], per_page=2))
        pulls = self.api('pulls?'+query)
        if len(pulls) > 1:
            raise Stop('ambiguous PR history; not creating or adopting a PR')
        return pulls[0] if pulls else None

    def check_other_campaigns(self, s):
        page = 1
        while True:
            pulls = self.api(f'pulls?state=open&base=main&per_page=100&page={page}')
            for p in pulls:
                head = p['head']
                if ((head['repo'] or {}).get('full_name', '').lower() == self.repository.lower() and
                        re.fullmatch(r'rsi/\d{4}-\d\d-\d\d', head['ref']) and s['marker'] not in (p['body'] or '')):
                    raise Stop('another RSI PR is open; resume its original state directory')
            if len(pulls) < 100:
                return
            page += 1

    def inspect(self, s):
        p = self.pull(s)
        if p:
            if (p['head']['ref'] != s['branch'] or p['base']['ref'] != 'main' or
                    p['base']['repo']['full_name'].lower() != self.repository.lower() or
                    (s['pr'] and s['pr'] != p['number']) or (not s['pr'] and s['marker'] not in (p['body'] or ''))):
                raise Stop('PR identity changed or branch belongs to another campaign')
            if p['state'] == 'closed':
                s.update(pr=p['number'], phase='stopped', verified=None, reason='PR merged' if p['merged_at'] else 'PR closed')
                raise Stop(s['reason'])
            if p['state'] != 'open' or p['head']['repo']['full_name'].lower() != self.repository.lower() or p.get('auto_merge'):
                raise Stop('expected an open same-repository PR with auto-merge disabled')
        tip = self.tip(s['branch'])
        expected = s['head'] if s['head'] != s['base'] else None
        if tip != expected and not (s['pending'] and tip == s['pending']):
            raise Stop('remote branch moved outside this campaign; not overwriting or certifying it')
        if p and (tip != p['head']['sha'] or tip is None):
            raise Stop('PR and remote branch heads disagree')
        if p:
            s['pr'] = p['number']
        return tip

    def publish(self, s):
        tip = self.inspect(s)
        if not s['pr']:
            self.check_other_campaigns(s)
        head = s['pending']
        if tip != head:
            self.git('push', '--no-follow-tags', '--recurse-submodules=no', self.url, head+':refs/heads/'+s['branch'])
        if self.inspect(s) != head:
            raise Stop('pushed commit not visible')
        if not s['pr']:
            pr = self.api('pulls', dict(head=s['branch'], base='main', draft=True, title='RSI experiment: '+s['branch'],
                                       body='Rolling RSI discovery experiment. Failed candidates remain in history. '
                                       'Independent acceptance is separate from the discovery status. '
                                       'Review the meldra/rsi status on the current commit before merging.\n\n'+s['marker']))
            s['pr'] = pr['number']
        self.inspect(s)

    def status(self, head, state):
        descriptions = {'pending': 'Evaluating this commit', 'success': 'All campaign checks passed on this commit',
                        'failure': 'Not verified: see the private per-commit report'}
        self.api('statuses/'+head, dict(context='meldra/rsi', state=state, description=descriptions[state]))


def drive(args, window):
    root = args.state.resolve()
    remote = Remote(root, args.repository, window)
    try:
        url, model, key = provider_settings(args.provider_file)
    except (ValueError, OSError, TypeError, KeyError) as exc:
        raise Stop('cannot read --provider-file: expected owner-only JSON with base_url, model and api_key') from exc
    discovery = args.swe_gym_batch is not None
    identity = dict(model=model, provider_sha256=sha(url.encode()), harness_sha256=fingerprint(discovery), target_tool=args.target_tool)
    if discovery:
        try:
            check_scorer()
            manifest, tasks = load_batch(args.swe_gym_cache, args.swe_gym_batch)
            manifest['images'] = {t['instance_id']: image_id(t['instance_id'], window.deadline) for t in tasks}
        except ValueError as exc:
            raise Stop(str(exc)) from exc
        identity['swe_gym'] = manifest
    path = root/'campaign.json'
    if path.exists():
        s = json.loads(path.read_bytes())
        if (s['schema'] != 1 or s['repository'] != args.repository or s['evaluation'] != identity or
                s['daily_limit'] != args.max_requests or not re.fullmatch(r'rsi/\d{4}-\d\d-\d\d', s['branch'])):
            raise Stop('campaign configuration changed; not reusing its evidence')
    else:
        if not args.start:
            raise Stop('no checkpoint; --start is required for a new campaign')
        base = remote.base()
        s = dict(schema=1, repository=args.repository, evaluation=identity, daily_limit=args.max_requests, phase='evaluate',
                 branch='rsi/'+window.day, marker='<!-- meldra-rsi:'+secrets.token_hex(16)+' -->', pr=None, base=base,
                 head=base, pending=None, proposal=None, instruction=None, originals=[], remaining=[], verified=None,
                 day=window.day, requests=0, reason='Baseline not evaluated.')
        save(path, s)
    if s['phase'] == 'stopped':
        print(s['reason'])
        return 0
    if args.baseline_only and (s['head'] != s['base'] or s['pending'] or s['pr']):
        raise Stop('--baseline-only cannot resume a published or pending candidate')
    if window.day < s['day']:
        raise Stop('local date moved backwards')
    if s['day'] != window.day:
        s.update(day=window.day, requests=0, paused=None)
    meter = dict(requests=s['requests'], stop=None)

    def checkpoint():
        s['requests'] = meter['requests']
        save(path, s)

    def admit():
        window.check()
        if meter['stop']:
            raise Stop(meter['stop'])

    def admit_pair():
        admit()
        if s['pr']:
            remote.inspect(s)

    try:
        remote.inspect(s)
        if s.get('paused'):
            raise Stop(s['paused'])
        if s['phase'] != 'clean':
            if not s['pr']:
                remote.check_other_campaigns(s)
            with bounded_provider(url, key, model, args.max_requests, window.deadline, meter, checkpoint, admit=window.open) as env:
                while True:
                    admit()
                    remote.inspect(s)
                    if s['phase'] == 'evaluate':
                        result, remaining, reason = assess(root, remote.repo, s, env, window.deadline, admit_pair)
                        if discovery:
                            g, failures, diagnostics = assess_discovery(root, remote.repo, s, tasks, env, window.deadline, admit_pair)
                            result = ('inconclusive' if 'inconclusive' in (g, result) else
                                      'repair' if 'repair' in (g, result) else 'clean')
                            remaining = remaining + failures
                            reason += ' '+diagnostics
                        remote.inspect(s)
                        if s['pr']:
                            remote.status(s['head'], 'success' if result == 'clean' else 'failure')
                        s.update(remaining=remaining, reason=reason)
                        if result == 'inconclusive':
                            raise Stop('inconclusive assessment: '+reason)
                        if result == 'clean':
                            s.update(phase='clean', verified=s['head'])
                            break
                        if s['head'] == s['base']:
                            s['originals'] = remaining
                        s['phase'] = 'repair'
                    elif s['phase'] == 'repair':
                        if args.baseline_only:
                            break
                        if meter['requests'] >= args.max_requests:
                            raise Stop('daily request budget exhausted')
                        if s['proposal'] is None:
                            line = propose(env, s['remaining'], s['instruction'], s['reason'],
                                           max(.01, min(65, window.deadline-time.monotonic())))
                            if line == s['instruction']:
                                s['reason'] = 'Previous proposal repeated the current instruction; try a different repair.'
                            else:
                                s['proposal'] = line
                        else:
                            s.update(pending=remote.commit(s), verified=None, phase='publish')
                    elif s['phase'] == 'publish':
                        remote.publish(s)
                        remote.status(s['pending'], 'pending')
                        s.update(head=s['pending'], pending=None, instruction=s['proposal'], proposal=None, verified=None, phase='evaluate')
                    else:
                        raise Stop('unknown campaign phase')
                    checkpoint()
        checkpoint()
        print(f"{s['branch']}: {s['phase']} at {s['head']} (PR {s['pr']}); {path}")
        return 0
    except (Exception, KeyboardInterrupt) as exc:
        reason = 'local day ended' if not window.open() else (meter['stop'] or (str(exc) if isinstance(exc, (Stop, GymError)) else type(exc).__name__))
        if s['phase'] == 'clean':
            s.update(phase='evaluate', verified=None)
        s['paused'] = reason
        checkpoint()
        print(f"{s['branch']}: {s['phase']} at {s['head']}; {reason}; {path}", file=sys.stderr)
        return 0 if s['phase'] == 'stopped' else 2


def main(argv=None, now=datetime.now):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--repository', required=True, help='same-repository GitHub slug, owner/name; HTTPS Git and gh must be authenticated')
    parser.add_argument('--state', required=True, type=Path, help='private persistent campaign directory; reuse it on every trigger')
    parser.add_argument('--start', action='store_true', help='allow starting if there is no checkpoint; otherwise resume it')
    parser.add_argument('--baseline-only', action='store_true', help='measure the pinned baseline and stop before proposing or publishing a candidate')
    parser.add_argument('--provider-file', required=True, type=Path, help='private live provider JSON (billable)')
    parser.add_argument('--max-requests', required=True, type=int, help='hard daily request limit shared by proposals and evaluations (1..5000)')
    parser.add_argument('--target-tool', choices=TARGET_CASES)
    parser.add_argument('--swe-gym-batch', type=int, metavar='N', help='add the Nth fixed discovery batch (20 issues; Verified is reserved)')
    parser.add_argument('--swe-gym-cache', type=Path, default=DEFAULT_CACHE, help='pinned dataset cache for SWE-Gym mode')
    args = parser.parse_args(argv)
    if args.swe_gym_batch is not None and args.swe_gym_batch < 1:
        parser.error('--swe-gym-batch starts at 1')
    if not re.fullmatch(r'[a-zA-Z0-9][a-zA-Z0-9-]*/[\w.-]+', args.repository, re.ASCII) or args.repository.split('/')[-1] in ('.', '..') or not 1 <= args.max_requests <= 5000:
        parser.error('invalid repository or daily request limit')
    if any(k in os.environ for k in ('GIT_DIR', 'GIT_COMMON_DIR', 'GIT_WORK_TREE', 'GIT_INDEX_FILE', 'GIT_OBJECT_DIRECTORY', 'GIT_NAMESPACE')):
        parser.error('run outside Git hooks or forced Git directory/index settings')
    os.umask(0o077)
    args.state.mkdir(parents=True, exist_ok=True)
    if args.state.stat().st_mode & 0o077 or args.state.stat().st_uid != os.getuid():
        parser.error('--state must be an owner-only directory')
    def stop(_sig, _frame):
        raise Stop('campaign interrupted')
    signal.signal(signal.SIGTERM, stop)
    try:
        with (args.state/'campaign.lock').open('a') as lock:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            return drive(args, Window(now))
    except (Exception, KeyboardInterrupt) as exc:
        message = str(exc) if isinstance(exc, (Stop, GymError)) else type(exc).__name__
        print('Campaign not started: '+message, file=sys.stderr)
        return 2


if __name__ == '__main__':
    sys.exit(main())
