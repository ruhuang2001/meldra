#!/usr/bin/env python3
"""Exercise the rolling controller with real bare Git remotes, Meldra builds and loopback fixtures."""
import argparse
from contextlib import contextmanager
from datetime import datetime
import http.server
import json
import os
from pathlib import Path
import re
import runpy
import shutil
import ssl
import subprocess
import sys
import tempfile
import threading
import traceback
from urllib.parse import parse_qs, urlsplit

if not __debug__:
    raise SystemExit('Verification requires assertions; unset PYTHONOPTIMIZE and do not use -O.')

HERE = Path(__file__).resolve().parent
REPO = 'fixture/meldra'
DATE = '2031-04-18'
BRANCH = 'rsi/'+DATE


def read(path):
    return json.loads(path.read_bytes())


def put(path, value):
    path.write_text(json.dumps(value, indent=2)+'\n')


def git(repo, *args, env=None):
    return subprocess.check_output(['git', '-C', str(repo), '-c', 'core.hooksPath=/dev/null', *args], env=env, text=True).strip()


def forge(argv):
    root = Path(os.environ['RSI_FIXTURE'])
    assert argv[:4] == ['api', '--hostname', 'github.com', '--method']
    method, endpoint = argv[4:6]
    url = urlsplit(endpoint)
    path = url.path.removeprefix('repos/'+REPO+'/')
    f = read(root/'forge.json')
    p = f['pr']
    if p:
        p['head']['sha'] = git(root/'remote.git', 'rev-parse', 'refs/heads/'+BRANCH)
    if method == 'GET' and path == 'pulls':
        query = parse_qs(url.query)
        if query['state'] == ['all']:
            assert query['head'] == ['fixture:'+BRANCH]
            result = [p] if p else []
        else:
            assert query['state'] == ['open'] and query['base'] == ['main']
            result = [p] if p and p['state'] == 'open' else []
    elif method == 'GET' and path == 'pulls/1' and p:
        result = p
    elif method == 'POST' and argv[6:] == ['--input', '-']:
        body = json.load(sys.stdin)
        if path == 'pulls':
            assert p is None and (body['base'], body['head'], body['draft']) == ('main', BRANCH, True)
            head = git(root/'remote.git', 'rev-parse', 'refs/heads/'+BRANCH)
            side = {'repo': {'full_name': REPO}}
            result = f['pr'] = dict(number=1, state='open', merged_at=None, body=body['body'],
                                    head=dict(side, ref=BRANCH, sha=head), base=dict(side, ref='main'))
            f['creates'] += 1
        else:
            assert p and p['state'] == 'open' and path == 'statuses/'+p['head']['sha'] and body['context'] == 'meldra/rsi'
            result = dict(commit=p['head']['sha'], state=body['state'])
            f['statuses'].append(result)
        put(root/'forge.json', f)
    else:
        raise AssertionError((method, path))
    print(json.dumps(result))


def step(payload, accepted):
    inputs = payload['input']
    if isinstance(inputs, str):
        prompt, calls, output = inputs, [], ''
    else:
        prompt = next(i['content'] for i in inputs if i.get('role') == 'user')
        calls = [i['name'] for i in inputs if i.get('type') == 'function_call']
        output = inputs[-1]['output']
    if 'needle:' in prompt:
        if not calls:
            return 'search_files', {'query': 'needle:', 'path': 'index.txt', 'max_results': 20}
        return str(output.count('needle: row')) if accepted else '0'
    if 'settings.ini' in prompt:
        return 'Done.' if calls else ('edit_file', {'path': 'settings.ini', 'old_str': 'port=8010', 'new_str': 'port=8040'})
    if 'staged' in prompt:
        if not calls:
            return 'git_review', {}
        result = {}
        for kind, path in [('Staged', 'channel.txt'), ('Unstaged', 'limit.txt')]:
            section = output.split(f'## {kind} diff\n')[1].split('\n## ')[0]
            result[path] = [kind.lower(), re.search(r'(?m)^-(v\d+)$', section)[1], re.search(r'(?m)^\+(v\d+)$', section)[1]]
        return json.dumps(result)
    assert 'result.txt' in prompt
    if not calls:
        return 'list_files', {'path': '.'}
    if calls[-1] == 'list_files':
        return 'SKIPPED' if 'result.txt' in output else ('edit_file', {'path': 'result.txt', 'old_str': '', 'new_str': 'OK'})
    return 'CREATED'


@contextmanager
def provider(root, scenario):
    private = root/'tls.key'
    cert = root/'tls.crt'
    subprocess.run(['openssl', 'req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '1', '-keyout', str(private),
                    '-out', str(cert), '-subj', '/CN=localhost', '-addext', 'subjectAltName=IP:127.0.0.1'], check=True, capture_output=True)
    events = []
    proposals = []
    faults = []
    goal = {'early': 1, 'five': 5, 'midnight': 2}[scenario]
    clock = root/'clock'

    class Handler(http.server.BaseHTTPRequestHandler):
        def log_message(self, *_args):
            pass

        def do_POST(self):
            try:
                assert self.path == '/v1/responses'
                payload = json.loads(self.rfile.read(int(self.headers['Content-Length'])))
                s = read(root/'state/campaign.json')
                events.append(dict(day=clock.read_text()[:10], phase=s['phase'], head=s['head']))
                i = len(events)
                if not payload.get('stream'):
                    assert s['phase'] == 'repair'
                    proposals.append(f'Check the measurement before reporting a count (fixture trial {len(proposals)+1}).')
                    answer = proposals[-1]
                else:
                    assert s['phase'] == 'evaluate'
                    if s['head'] != s['base']:
                        assert s['pr'] == 1 and git(root/'remote.git', 'rev-parse', 'refs/heads/'+BRANCH) == s['head']
                        if scenario == 'midnight' and clock.read_text().startswith(DATE):
                            report = read(root/'state'/(s['head']+'.json'))
                            if len(report['rows']) == 2:
                                clock.write_text('2031-04-19T00:00:01')
                    match = re.search(r'\(fixture trial (\d+)\)', payload['instructions'])
                    answer = step(payload, match and int(match[1]) >= goal)
                if isinstance(answer, tuple):
                    item = dict(type='function_call', id=f'fc_{i}', call_id=f'call_{i}', name=answer[0], arguments=json.dumps(answer[1]), status='completed')
                else:
                    item = dict(type='message', id=f'msg_{i}', role='assistant', status='completed',
                                content=[dict(type='output_text', text=answer, annotations=[])])
                response = dict(id=f'resp_{i}', object='response', status='completed', output=[item], usage=dict(input_tokens=1, output_tokens=1, total_tokens=2))
                stream = payload.get('stream')
                body = ('event: response.completed\ndata: '+json.dumps(dict(type='response.completed', response=response))+'\n\n' if stream else json.dumps(response)).encode()
                self.send_response(200)
                self.send_header('Content-Type', 'text/event-stream' if stream else 'application/json')
                self.send_header('Content-Length', str(len(body)))
                self.end_headers()
                self.wfile.write(body)
            except Exception:
                faults.append(traceback.format_exc())
                self.send_error(500)

    with http.server.ThreadingHTTPServer(('127.0.0.1', 0), Handler) as server:
        context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        context.load_cert_chain(cert, private)
        server.socket = context.wrap_socket(server.socket, server_side=True)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            put(root/'profile', dict(base_url=f'https://127.0.0.1:{server.server_port}/v1', model='fixture', api_key='local-test-only'))
            yield events, proposals, faults
        finally:
            server.shutdown()
            thread.join()


def exercise(root, out, scenario):
    env = dict(PATH=str(root)+':'+os.environ['PATH'], HOME=str(root), RSI_FIXTURE=str(root), SSL_CERT_FILE=str(root/'tls.crt'),
               NO_PROXY='*', GIT_CONFIG_NOSYSTEM='1', GIT_ALLOW_PROTOCOL='file', GIT_AUTHOR_NAME='RSI Fixture',
               GIT_AUTHOR_EMAIL='fixture@example.invalid', GIT_COMMITTER_NAME='RSI Fixture', GIT_COMMITTER_EMAIL='fixture@example.invalid')
    caches = json.loads(subprocess.check_output(['go', 'env', '-json', 'GOMODCACHE', 'GOCACHE']))
    env.update(caches)
    remote = root/'remote.git'
    git(root, 'init', '-q', '--bare', '--template=', '-b', 'main', str(remote), env=env)
    git(remote, 'fetch', '--no-tags', str(HERE.parent), 'refs/heads/main:refs/heads/main', env=env)
    git(root, 'config', '--global', 'url.'+remote.as_uri()+'.insteadOf', 'https://github.com/'+REPO+'.git', env=env)
    base = git(remote, 'rev-parse', 'main')
    clock = root/'clock'
    clock.write_text(DATE+'T23:50:00')
    runner = Path(__file__).resolve()
    (root/'gh').write_text(f'#!{sys.executable}\nimport runpy\nrunpy.run_path({str(runner)!r})["forge"](__import__("sys").argv[1:])\n')
    (root/'gh').chmod(0o700)
    put(root/'forge.json', dict(pr=None, creates=0, statuses=[]))
    runs = []

    def trigger(start, code, *flags):
        cmd = [sys.executable, '-B', str(runner), 'worker', '--repository', REPO, '--state', str(root/'state'),
               '--provider-file', str(root/'profile'), '--max-requests', '2000', *flags] + (['--start'] if start else [])
        proc = subprocess.run(cmd, cwd=root, env=env, text=True, capture_output=True, timeout=600)
        runs.append(dict(code=proc.returncode, output=(proc.stdout+proc.stderr).strip()))
        put(out/'runs.json', runs)
        state = read(root/'state/campaign.json')
        assert not faults and proc.returncode == code, (runs[-1], state, faults)
        return state

    with provider(root, scenario) as (events, proposals, faults):
        try:
            if scenario == 'midnight':
                paused = trigger(True, 2)
                assert paused['paused'] == 'local day ended' and paused['phase'] == 'evaluate' and paused['verified'] is None
                assert paused['originals'] == paused['remaining'] == ['search']
                interrupted = read(root/'state'/(paused['head']+'.json'))
                assert interrupted['status'] == 'incomplete' and len(interrupted['rows']) == 2
                assert all(e['day'] == DATE for e in events) and len(events) == paused['requests']
                assert len(proposals) == 1 and git(remote, 'rev-list', '--count', 'main..'+BRANCH) == '1'
                put(out/'cutoff.json', dict(checkpoint=paused, assessment=interrupted, requests=len(events)))
                s = trigger(False, 0)
                assert s['pr'] == paused['pr'] and git(remote, 'rev-parse', s['head']+'^') == paused['head'] and s['day'] == '2031-04-19'
                assert read(root/'state'/(paused['head']+'.json'))['rows'][:2] == interrupted['rows']
                assert len(events) == paused['requests'] + s['requests']
            elif scenario == 'early':
                baseline = trigger(True, 0, '--baseline-only')
                assert baseline['phase'] == 'repair' and baseline['pr'] is None and not proposals
                assert git(remote, 'for-each-ref', '--format=%(refname:short)') == 'main'
                assert trigger(False, 0, '--baseline-only')['requests'] == baseline['requests'] == len(events)
                s = trigger(False, 0)
            else:
                s = trigger(True, 0)
            tip = git(remote, 'rev-parse', BRANCH)
            commits = git(remote, 'rev-list', '--reverse', 'main..'+BRANCH).splitlines()
            assert git(remote, 'for-each-ref', '--format=%(refname:short)').splitlines() == ['main', BRANCH]
            assert len(commits) == len(proposals) == {'early': 1, 'five': 5, 'midnight': 2}[scenario]
            assert s['phase'] == 'clean' and not s['remaining'] and s['originals'] == ['search'] and s['verified'] == tip == s['head']
            count = len(events)
            assert trigger(False, 0)['verified'] == tip and len(events) == count
            f = read(root/'forge.json')
            assert f['creates'] == 1 and f['pr']['state'] == 'open'
            statuses = [x for c in commits for x in [dict(commit=c, state='pending'), dict(commit=c, state='success' if c == tip else 'failure')]]
            assert f['statuses'] == statuses
            for parent, head in zip([base, *commits], commits):
                assert git(remote, 'show', '-s', '--format=%P', head) == parent
                assert git(remote, 'diff', '--name-only', parent, head) == 'internal/app/agent.go'
                msg = git(remote, 'show', '-s', '--format=%B', head)
                assert not any(t in msg for t in ('Amp-Thread-ID:', 'Co-authored-by: Amp'))
                report = read(root/'state'/(head+'.json'))
                assert report['head_commit'] == head and report['base_commit'] == base and len(report['rows']) == 18
                assert report['verdict'] == ('clean' if head == tip else 'repair')
            f['pr']['state'] = 'closed'
            put(root/'forge.json', f)
            assert trigger(False, 0)['phase'] == 'stopped' and len(events) == count
            assert git(remote, 'rev-parse', 'main') == base and git(remote, 'rev-parse', BRANCH) == tip
            result = dict(scenario=scenario, base=base, branch=BRANCH, pr_creates=f['creates'], commits=commits, verified=tip,
                          requests=count, repeat_trigger_requests=len(events)-count, statuses=statuses, main_unchanged=True)
            put(out/'result.json', result)
            print(f'{scenario}: {len(commits)} commit(s), {f["creates"]} PR, verified {tip[:12]}, main unchanged', flush=True)
        finally:
            for path in (root/'state').glob('*.json'):
                shutil.copyfile(path, out/path.name)
            put(out/'fixture-errors.json', faults)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', required=True, type=Path, help='new evidence directory')
    parser.add_argument('--scenario', choices=('early', 'five', 'midnight'), action='append')
    args = parser.parse_args()
    os.umask(0o077)
    args.output.mkdir(parents=True)
    for scenario in args.scenario or ('early', 'five', 'midnight'):
        out = args.output/scenario
        out.mkdir()
        with tempfile.TemporaryDirectory(prefix='rsi-remote-') as temp:
            exercise(Path(temp).resolve(), out, scenario)


if __name__ == '__main__':
    if sys.argv[1:2] == ['worker']:
        clock = Path(os.environ['RSI_FIXTURE'])/'clock'
        sys.exit(runpy.run_path(str(HERE/'rsi-campaign.py'))['main'](sys.argv[2:], now=lambda: datetime.fromisoformat(clock.read_text())))
    main()
