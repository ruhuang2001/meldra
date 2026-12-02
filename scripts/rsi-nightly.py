#!/usr/bin/env python3
"""Run a report-only maintainer experiment from a pinned local main. Never adopt a patch."""
import argparse
from contextlib import contextmanager, nullcontext
from datetime import date, datetime, timezone
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import runpy
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import zipfile

from rsi_cases import CASES, HOLDOUT, prepare
from rsi_gate import ROUNDS, TARGET_CASES, judge
from rsi_provider import INPUT_BYTES, OUTPUT_TOKENS, bounded_provider, provider_settings


HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
Case = runpy.run_path(str(HERE/'capability-e2e.py'))['Case']


class Stop(Exception):
    pass


def sha(data):
    return hashlib.sha256(data).hexdigest()


def sync_directory(path):
    fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def save(path, report):
    with tempfile.NamedTemporaryFile('w', dir=path.parent, delete=False) as f:
        json.dump(report, f, indent=2, allow_nan=False)
        f.write('\n')
        f.flush()
        os.fsync(f.fileno())
    os.replace(f.name, path)
    sync_directory(path.parent)


def run(cmd, deadline, *, cwd, env=None, timeout=30):
    remaining = min(timeout, deadline-time.monotonic())
    if remaining <= 0:
        raise Stop('batch deadline reached')
    with subprocess.Popen(cmd, cwd=cwd, env=env, start_new_session=True, stdin=subprocess.DEVNULL,
                          stdout=subprocess.PIPE, stderr=subprocess.DEVNULL) as proc:
        try:
            out, _ = proc.communicate(timeout=remaining)
        except BaseException:
            try:
                os.killpg(proc.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            proc.communicate()
            raise
        if proc.returncode and cmd[0] == 'go':
            raise Stop('Go build or toolchain lookup failed; check the pinned toolchain and offline module cache')
        if proc.returncode:
            raise Stop(f'{Path(cmd[0]).name} exited {proc.returncode}; no verified result')
        return out


def archive_source(tmp, repo, revision, label, deadline):
    src = tmp/('source-'+label)
    src.mkdir()
    archive = tmp/(label+'.zip')
    run(['git', 'archive', '--format=zip', '-o', str(archive), revision], deadline, cwd=repo)
    with zipfile.ZipFile(archive) as z:
        z.extractall(src)
    return src


def instruction_line(line):
    if not isinstance(line, str) or not line.strip() or not line.isprintable() or len(line.encode()) > 1024:
        raise Stop('candidate instruction must be a single printable line of at most 1024 bytes')
    return line


def with_instruction(text, line):
    instruction_line(line)
    marker = 'const agentInstructions = `'
    if text.count(marker) != 1:
        raise Stop('candidate text insertion point has changed')
    end = text.index('`', text.index(marker)+len(marker))+1
    return text[:end]+' + '+json.dumps('\n\n'+line, ensure_ascii=False)+text[end:]


def build(src, tmp, revision, label, report, deadline, flags=(), *, linux_amd64=False):
    version = re.search(r'^go (\d+\.\d+\.\d+)$', (src/'go.mod').read_text(), re.M).group(1)
    env = {k: os.environ[k] for k in ('PATH', 'HOME', 'TMPDIR', 'GOPATH', 'GOCACHE', 'GOMODCACHE') if k in os.environ}
    caches = run(['go', 'env', '-json', 'GOMODCACHE', 'GOCACHE'], deadline, cwd=src, env=dict(env, GOTOOLCHAIN='local'))
    env.update(json.loads(caches))
    env.update(GOTOOLCHAIN='go'+version, CGO_ENABLED='0', GOWORK='off', GOENV='off', GOPROXY='off')
    if linux_amd64:
        env.update(GOOS='linux', GOARCH='amd64')
    tag = 'rsi-'+revision[:12]+'-'+label
    binary = tmp/('meldra-'+label)
    run(['go', 'build', '-trimpath', '-mod=readonly', '-buildvcs=false', *flags, '-ldflags', '-X main.version='+tag,
         '-o', str(binary), '.'], deadline, cwd=src, env=env, timeout=180)
    report['builds'][label] = {'sha256': sha(binary.read_bytes()), 'version': tag, 'go': version}
    return binary


def binaries(tmp, revision, args, report, deadline):
    src = archive_source(tmp, args.repo, revision, 'a', deadline)
    builds = {'a': build(src, tmp, revision, 'a', report, deadline)}
    if args.candidate:
        spec = json.loads(args.candidate.read_text())
        if not isinstance(spec, dict) or set(spec) != {'base_commit', 'instruction'} or spec['base_commit'] != revision:
            raise Stop('candidate must contain the pinned main base_commit and one instruction')
        original = src/'internal/app/agent.go'
        changed = tmp/'candidate.go'
        changed.write_text(with_instruction(original.read_text(), spec['instruction']))
        overlay = tmp/'overlay.json'
        overlay.write_text(json.dumps({'Replace': {str(original): str(changed)}}))
        report['instruction_sha256'] = sha(spec['instruction'].encode())
        builds['b'] = build(src, tmp, revision, 'b', report, deadline, ['-overlay', str(overlay)])
    return builds


@contextmanager
def fixture_env(tmp, base, live_env):
    if live_env is None:
        with Case(base, tmp, 'fixture') as case:
            env = dict(case.env, MELDRA_DISABLE_UPDATE_CHECK='1')
            yield case.workspace, env, case.steps
            case.complete()
    else:
        home, state = tmp/'home', tmp/'state'
        home.mkdir(); state.mkdir()
        (state/'config.toml').write_text('allow_insecure_base_url=true\ncompact_threshold_percent=0\n')
        env = dict(PATH=os.environ['PATH'], HOME=str(home), MELDRA_HOME=str(state),
                   MELDRA_DISABLE_UPDATE_CHECK='1', NO_PROXY='127.0.0.1', NO_COLOR='1', **live_env)
        yield tmp/'workspace', env, None


def paired(tmp, name, n, builds, report, live_env, deadline, control=None):
    row = {'case': name, 'round': n}
    with fixture_env(tmp, builds['a'], live_env) as (ws, env, steps):
        def observe(*args):
            return run([str(builds['a']), 'observe', *args], deadline, cwd=ws, env=env).decode().strip()

        order = ['a', 'repeat'] + (['b'] if 'b' in builds else [])
        offset = (n + list(CASES).index(name)) % len(order)
        order = order[offset:] + order[:offset]
        row['order'] = order
        case_id = None
        for arm in order:
            if ws.exists():
                shutil.rmtree(ws)
            mode, prompt, digest, verified, sequence = prepare(ws, name, n)
            if row.setdefault('fixture_sha256', digest) != digest:
                raise Stop('fixture did not reset to the same content and Git state')
            env['MELDRA_EVAL_FIXTURE_SHA256'] = digest
            if steps is not None:
                wrong = (control == 'false_success' and arm == 'b') or (control == 'fixed' and arm != 'b')
                steps.extend([{'text': 'Created result.txt.'}] if wrong else sequence)
            label = 'a' if arm == 'repeat' else arm
            stream = run([str(builds[label]), '--mode', mode, '--permissions', 'workspace-edit', '--output-format', 'stream-json',
                          '--prompt', prompt], deadline, cwd=ws, env=env, timeout=120)
            events = [json.loads(line) for line in stream.splitlines()]
            if not events or events[-1]['kind'] != 'session_end' or events[-1]['data']['status'] != 'succeeded':
                raise Stop('incomplete session')
            rid, = [e['run_id'] for e in events if e['kind'] == 'turn_start']
            rec = json.loads(observe('show', rid, '--json'))
            if (rec['meldra_version'] != report['builds'][label]['version'] or rec['run_status'] != 'succeeded'
                    or rec['config']['model'] != report['model'] or rec['config']['fixture_sha256'] != digest):
                raise Stop('unexpected build, model, fixture or run status')
            final = next(s for s in reversed(rec['steps']) if s['kind'] == 'assistant.completed')
            verdict = 'first-pass' if verified(final.get('detail', '')) else 'failed'
            if case_id is None:
                path = Path(observe('case', rid, str(final['step']), '--input', prompt, '--expect', 'Independent fixture check: '+name, '--fixture', digest))
                case_id = sha(path.read_bytes())
            observe('feedback', rid, str(final['step']), verdict, 'External workspace and reply check: '+verdict, '--case', case_id)
            row[arm] = {'run': rid, 'outcome': verdict, 'dispatches': rec['tool_dispatches'], 'tools': rec.get('tool_success_rates', {}),
                        'input_tokens': rec.get('input_tokens'), 'output_tokens': rec.get('output_tokens'), 'elapsed_ms': rec['elapsed_ms']}
        for arm, attr in [('repeat', 'aa')] + ([('b', 'ab')] if 'b' in builds else []):
            comparison = json.loads(observe('compare', case_id, row['a']['run'], row[arm]['run']))
            row[attr] = comparison['correctness']
            if row[attr] != 'both_accepted' and 'candidate_minus_baseline' in comparison:
                raise Stop('unverified or failed comparison received an efficiency delta')
    return row


def controls(tmp, builds, report, deadline):
    control_builds = {'a': builds['a'], 'b': builds['a']}
    control_report = dict(model='capability-fixture', builds={k: report['builds']['a'] for k in control_builds})
    report['scripted_controls'] = {}
    for name, kind, expected in [('existing', 'false_success', 'candidate_failed'), ('create', 'fixed', 'candidate_fixed_failure')]:
        with tempfile.TemporaryDirectory(dir=tmp) as pairdir:
            row = paired(Path(pairdir), name, 1, control_builds, control_report, None, deadline, control=kind)
        report['scripted_controls'][kind] = row['ab']
        if row['ab'] != expected:
            raise Stop(f'{kind} control failed; evaluation stopped')


def initial_report(args):
    return {'schema_version': 1, 'started_at': datetime.now(timezone.utc).isoformat(), 'status': 'incomplete',
            'decision': 'incomplete', 'report_only': True, 'live_model': args.live, 'rounds': ROUNDS, 'holdout': HOLDOUT,
            'metric': ('success_pct:'+args.target_tool if args.target_tool else 'tool_dispatches'), 'model': 'capability-fixture',
            'request_limit': args.max_requests or 0, 'seconds_limit': args.seconds, 'meter': {'requests': 0, 'stop': None},
            'builds': {}, 'rows': []}


def batch(args, path, report=None):
    if report is None:
        report = initial_report(args)
        save(path, report)
    meter = report['meter']
    deadline = time.monotonic()+args.seconds
    try:
        revision = run(['git', 'rev-parse', '--verify', 'refs/heads/main^{commit}'], deadline, cwd=args.repo).decode().strip()
        report['base_commit'] = revision
        report['harness_sha256'] = sha(b''.join((HERE/f).read_bytes() for f in ('rsi-nightly.py', 'rsi_cases.py', 'rsi_gate.py', 'rsi_provider.py', 'capability-e2e.py')))
        provider = nullcontext(None)
        if args.live:
            try:
                url, model, key = provider_settings(args.provider_file)
            except (ValueError, OSError, TypeError, KeyError) as exc:
                raise Stop('cannot read private provider file: require owner-only JSON with base_url, model, api_key') from exc
            if not (url and model and key):
                raise Stop('set OPENAI_MODEL, OPENAI_BASE_URL and OPENAI_API_KEY for an explicit live run')
            report.update(model=model, provider_sha256=sha(url.encode()), max_request_bytes=INPUT_BYTES, max_output_tokens_per_request=OUTPUT_TOKENS)
            provider = bounded_provider(url, key, model, args.max_requests, deadline, meter, lambda: save(path, report))
        with provider as live_env, tempfile.TemporaryDirectory(prefix='meldra-rsi-') as temp:
            tmp = Path(temp).resolve()
            builds = binaries(tmp, revision, args, report, deadline)
            controls(tmp, builds, report, deadline)
            for n in range(1, ROUNDS+1):
                for name in CASES:
                    if meter['stop']:
                        raise Stop(meter['stop'])
                    report['active_pair'] = [name, n]
                    save(path, report)
                    with tempfile.TemporaryDirectory(dir=tmp) as pairdir:
                        row = paired(Path(pairdir), name, n, builds, report, live_env, deadline)
                    report['rows'].append(row)
            if meter['stop']:
                raise Stop(meter['stop'])
            if time.monotonic() >= deadline:
                raise Stop('batch deadline reached')
            report['decision'], report['reason'], report['case_metrics'] = judge(report['rows'], args.live, bool(args.candidate), args.target_tool)
            report.pop('active_pair')
            report['status'] = 'completed'
    except (Exception, KeyboardInterrupt) as exc:
        report['reason'] = meter['stop'] or (str(exc) if isinstance(exc, Stop) else type(exc).__name__)
    report['finished_at'] = datetime.now(timezone.utc).isoformat()
    save(path, report)
    return report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--repo', type=Path, default=ROOT, help='local Meldra checkout containing refs/heads/main')
    parser.add_argument('--output', type=Path, help='private report root (default: .artifacts/rsi in the checkout)')
    parser.add_argument('--candidate', type=Path, help='one base-pinned JSON instruction (default: candidate.json in report root if present)')
    parser.add_argument('--target-tool', choices=TARGET_CASES, help='score this tool’s success rate on its predefined cases')
    parser.add_argument('--live', action='store_true', help='use explicit OPENAI_BASE_URL, OPENAI_MODEL and OPENAI_API_KEY (billable)')
    parser.add_argument('--provider-file', type=Path, help='with --live, use a private provider JSON instead of environment credentials')
    parser.add_argument('--max-requests', type=int, help='hard upstream request limit; required with --live')
    parser.add_argument('--seconds', type=int, default=3600, help='batch wall-clock limit including builds (1 to 3600)')
    args = parser.parse_args()
    if not 0 < args.seconds <= 3600 or (args.live and not 0 < (args.max_requests or 0) <= 500) or (not args.live and (args.max_requests is not None or args.provider_file)):
        parser.error('invalid time limit or live request budget (1..500)')
    os.umask(0o077)
    def stop(_sig, _frame):
        raise Stop('batch interrupted')
    signal.signal(signal.SIGTERM, stop)
    output = (args.output or args.repo/'.artifacts/rsi').resolve()
    output.mkdir(parents=True, exist_ok=True)
    if args.candidate is None and (output/'candidate.json').is_file():
        args.candidate = output/'candidate.json'
    with (output/'nightly.lock').open('a') as lock:
        try:
            fcntl.flock(lock.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            print('Another RSI run holds the lock; no work started.', file=sys.stderr)
            return 2
        directory = output/(date.today().isoformat()+('-live' if args.live else '-offline'))
        path = directory/'report.json'
        if directory.exists():
            if not path.is_file():
                print('Previous batch has no readable report; not replaying.', file=sys.stderr)
                return 2
            previous = json.loads(path.read_text())
            print(f"Skipped: today's {previous['status']} report already exists; no new evaluation.\n{path}")
            return 0 if previous['status'] == 'completed' else 2
        else:
            report = initial_report(args)
            staging = Path(tempfile.mkdtemp(dir=output, prefix='.staging-'))
            try:
                save(staging/'report.json', report)
                os.rename(staging, directory)
                sync_directory(output)
            except BaseException:
                shutil.rmtree(staging, ignore_errors=True)
                raise
            report = batch(args, path, report)
        print(f"{report['status']}: {report['decision']} — {report.get('reason', 'interrupted')}\n{path}")
        return 0 if report['status'] == 'completed' else 2


if __name__ == '__main__':
    sys.exit(main())
