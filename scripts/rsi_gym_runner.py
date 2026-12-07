"""Run one discovery arm in a disposable offline instance image, then grade in a fresh copy."""
import base64
from collections import Counter
from contextlib import contextmanager
from hashlib import sha256
import http.client
import importlib.metadata
import json
from pathlib import PurePosixPath
import re
import secrets
import subprocess
import threading
import time
from urllib.parse import urlsplit

from rsi_provider import INPUT_BYTES, RESPONSE_BYTES
from rsi_swe_gym import image_ref


SCORER = '242429c188fcfd06aad13fce9a54d450470bf0ac'
PATCH_LIMIT = 4 << 20
LOG_LIMIT = 32 << 20


class GymError(Exception):
    pass


class GymTimeout(GymError):
    pass


def check_scorer():
    try:
        meta = importlib.metadata.distribution('swebench').read_text('direct_url.json')
        if json.loads(meta or '{}').get('vcs_info', {}).get('commit_id') == SCORER:
            from swebench.harness.test_spec import make_test_command
            return
    except ImportError:
        pass
    raise ValueError('install the pinned SWE-Gym scorer: pip install git+https://github.com/SWE-Gym/SWE-Bench-Fork@'+SCORER)


def docker(*args, deadline, data=None, check=True, timeout=60):
    left = min(timeout, deadline-time.monotonic())
    if left <= 0:
        raise GymError('SWE-Gym deadline reached')
    try:
        res = subprocess.run(['docker', *args], input=data or b'', capture_output=True, timeout=left)
    except FileNotFoundError as exc:
        raise GymError('Docker is required for SWE-Gym generation and grading') from exc
    except subprocess.TimeoutExpired as exc:
        raise GymTimeout(f'SWE-Gym docker {args[0]} timed out') from exc
    if check and res.returncode:
        raise GymError(f'SWE-Gym docker {args[0]} exited {res.returncode}')
    return res


def image_id(instance, deadline):
    ref = image_ref(instance)
    res = docker('image', 'inspect', '--format', '{{.Os}}/{{.Architecture}} {{.Id}}', ref, check=False, deadline=deadline)
    match = re.fullmatch(rb'linux/amd64 (sha256:[0-9a-f]{64})\s*', res.stdout)
    if res.returncode or not match:
        raise GymError('cannot inspect linux/amd64 image; check Docker and prepare the batch with --pull: '+ref)
    return match[1].decode()


@contextmanager
def container(image, deadline):
    name = 'meldra-rsi-'+secrets.token_hex(12)
    try:
        docker('create', '--name', name, '--pull=never', '--platform=linux/amd64', '--network=none',
               '--cap-drop=ALL', '--security-opt=no-new-privileges', '--pids-limit=256', '--cpus=2', '--memory=4g',
               '--log-driver=none', '--tmpfs', '/tmp:exec,size=512m', '--workdir=/testbed', '--user=0:0',
               '--entrypoint=/bin/sleep', image, 'infinity', deadline=deadline, timeout=180)
        docker('start', name, deadline=deadline)
        yield name
    finally:
        try:
            subprocess.run(['docker', 'rm', '-fv', name], capture_output=True, timeout=30)
        except (OSError, subprocess.TimeoutExpired):
            pass


BRIDGE = '''import base64, http.server, json, sys
class Handler(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args): pass
    def do_POST(self):
        size = int(self.headers.get('Content-Length', 0))
        if self.path != '/v1/responses' or not 0 < size <= 131072:
            self.send_error(400); return
        print(base64.b64encode(self.rfile.read(size)).decode(), flush=True)
        status, kind, body = json.loads(sys.stdin.readline())
        body = base64.b64decode(body)
        self.send_response(status); self.send_header('Content-Type', kind)
        self.send_header('Content-Length', str(len(body))); self.end_headers(); self.wfile.write(body)
server = http.server.HTTPServer(('127.0.0.1', 8765), Handler)
print('ready', flush=True)
server.serve_forever()
'''


def no_trace(*_):
    pass


@contextmanager
def worker_events(name, trace):
    if trace is no_trace:
        yield
        return
    proc = subprocess.Popen(['docker', 'exec', name, 'tail', '-n', '+1', '-s', '0.1', '-F', '/tmp/events'],
                            stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)

    def observe():
        for line in iter(lambda: proc.stdout.readline(LOG_LIMIT+1), b''):
            if len(line) > LOG_LIMIT:
                return
            try:
                event = json.loads(line)
            except (ValueError, RecursionError):
                continue
            if isinstance(event, dict) and event.get('kind') in ('tool_started', 'tool_finished'):
                data = event.get('data')
                tool = data.get('name') if isinstance(data, dict) else None
                trace(event['kind'], tool if tool in ('run_command', 'read_file', 'edit_file', 'search_files',
                                                      'git_review', 'list_files', 'read_project_context') else 'other')

    thread = threading.Thread(target=observe, daemon=True)
    thread.start()
    try:
        yield
    finally:
        proc.kill(); proc.wait(timeout=10)
        thread.join(timeout=10)
        proc.stdout.close()


@contextmanager
def bridge(name, env, deadline, trace=no_trace):
    endpoint = urlsplit(env['OPENAI_BASE_URL'])
    if endpoint.scheme != 'http' or endpoint.hostname != '127.0.0.1' or endpoint.path != '/v1':
        raise ValueError('SWE-Gym needs the budgeted loopback provider')
    ready = threading.Event()
    faults = []
    proc = subprocess.Popen(['docker', 'exec', '-i', name, '/opt/miniconda3/bin/python', '-Iuc', BRIDGE],
                            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)

    def serve():
        try:
            if proc.stdout.readline(16) != b'ready\n':
                raise ValueError('worker relay not ready')
            ready.set()
            while line := proc.stdout.readline(2*INPUT_BYTES):
                body = base64.b64decode(line.rstrip(), validate=True)
                if len(body) > INPUT_BYTES or time.monotonic() >= deadline:
                    raise ValueError('worker request outside limits')
                conn = http.client.HTTPConnection('127.0.0.1', endpoint.port, timeout=max(.1,min(65, deadline-time.monotonic())))
                try:
                    trace('model_start')
                    conn.request('POST', '/v1/responses', body, {'Authorization': 'Bearer '+env['OPENAI_API_KEY'],
                                                                 'Content-Type': 'application/json'})
                    res = conn.getresponse()
                    data = res.read(RESPONSE_BYTES+1)
                    if len(data) > RESPONSE_BYTES:
                        raise ValueError('worker response too large')
                    packet = [res.status, res.getheader('Content-Type'), base64.b64encode(data).decode()]
                    trace('model_end', res.status)
                except (OSError, ValueError, http.client.HTTPException):
                    trace('model_end', 'transport_error')
                    raise
                finally:
                    conn.close()
                proc.stdin.write(json.dumps(packet).encode()+b'\n'); proc.stdin.flush()
        except (OSError, ValueError, http.client.HTTPException) as exc:
            faults.append(type(exc).__name__)
        finally:
            ready.set()
            proc.stdin.close()

    thread = threading.Thread(target=serve, daemon=True)
    thread.start()
    try:
        if not ready.wait(max(.1,min(30, deadline-time.monotonic()))) or faults or proc.poll() is not None:
            raise GymError('SWE-Gym relay could not start')
        yield
        if faults:
            raise GymError('SWE-Gym relay failed')
    finally:
        proc.kill(); proc.wait(timeout=10)
        thread.join(timeout=70)
        proc.stdout.close()


SETUP = '''set -eu
umask 077
if [ "$(git -c safe.directory=/testbed rev-parse HEAD)" != "$1" ] || ! git -c safe.directory=/testbed diff --quiet "$1" --; then
    git -c safe.directory=/testbed reset --hard "$1" >/dev/null
fi
git -c safe.directory=/testbed clean -ffd >/dev/null
git -c safe.directory=/testbed ls-files -z >/tmp/tracked
rm -rf .git
git init -q --template=
xargs -0 git add -f -- </tmp/tracked
git -c user.name=fixture -c user.email=fixture@example.invalid commit -qm base --no-gpg-sign
mkdir -p /tmp/home/state
printf 'allow_insecure_base_url=true\ncompact_threshold_percent=0\n' >/tmp/home/state/config.toml
git rev-parse HEAD'''


def generate(task, binary, image, env, deadline, trace=no_trace):
    issue = task['problem_statement']
    if '@' in issue:
        fence = '~' * max(3, 1 + max(map(len, re.findall(r'~+', issue)), default=0))
        issue = fence+'\n'+issue+'\n'+fence
    prompt = 'Fix this issue in '+task['repo']+'. Leave test files unchanged.\n\n'+issue
    trace('container_start')
    with container(image, deadline) as name:
        trace('checkout_start')
        base = docker('exec', name, 'bash', '-c', SETUP, 'setup', task['base_commit'], deadline=deadline).stdout.strip().decode()
        if not re.fullmatch('[a-f0-9]{40}', base):
            raise ValueError('invalid isolated checkout')
        docker('cp', str(binary), name+':/usr/local/bin/meldra', deadline=deadline)
        command = ['exec', '-e', 'HOME=/tmp/home', '-e', 'MELDRA_HOME=/tmp/home/state', '-e', 'MELDRA_DISABLE_UPDATE_CHECK=1',
                   '-e', 'PATH=/opt/miniconda3/envs/testbed/bin:/opt/miniconda3/bin:/usr/local/bin:/usr/bin:/bin',
                   '-e', 'OPENAI_MODEL='+env['OPENAI_MODEL'], '-e', 'OPENAI_BASE_URL=http://127.0.0.1:8765/v1',
                   '-e', 'OPENAI_API_KEY=worker-local', name, 'sh', '-c', 'exec "$@" >/tmp/events 2>/tmp/agent.err', 'run',
                   '/usr/local/bin/meldra', '--mode', 'build', '--permissions', 'workspace-edit', '--auto-approve',
                   '--output-format', 'stream-json', '--workspace', '/testbed', '--prompt', prompt]
        with bridge(name, env, deadline, trace):
            trace('agent_start')
            with worker_events(name, trace):
                try:
                    result = docker(*command, check=False, timeout=600, deadline=deadline)
                except GymTimeout:
                    trace('agent_timeout')
                    raise
            trace('agent_end', result.returncode)
        raw = docker('exec', name, 'head', '-c', str(LOG_LIMIT+1), '/tmp/events', deadline=deadline).stdout
        if len(raw) > LOG_LIMIT:
            raise GymError('worker event limit exceeded')
        tools = Counter()
        last = {}
        malformed = False
        for line in raw.splitlines():
            try:
                event = json.loads(line)
                if not isinstance(event, dict) or not isinstance(event.get('kind'), str):
                    raise ValueError('missing event kind')
                if event['kind'] == 'tool_finished':
                    data = event['data']
                    tools[data['name']+':'+data['status']] += 1
                last = event
            except (ValueError, KeyError, TypeError):
                malformed = True
                break
        if malformed and result.returncode == 0:
            raise GymError('worker emitted malformed event stream')
        patch = docker('exec', name, 'bash', '-ec',
                       'git -c core.hooksPath=/dev/null add -A && git diff --no-ext-diff --binary --cached "$1" >/tmp/patch && head -c "$2" /tmp/patch',
                       'diff', base, str(PATCH_LIMIT+1), deadline=deadline).stdout
        if len(patch) > PATCH_LIMIT:
            raise GymError('worker patch limit exceeded')
        completed = (not malformed and result.returncode == 0 and last.get('kind') == 'session_end'
                     and isinstance(last.get('data'), dict) and last['data'].get('status') == 'succeeded')
        return patch, dict(agent_exit=result.returncode, agent_completed=completed, tools=dict(tools),
                           patch_bytes=len(patch), patch_sha256=sha256(patch).hexdigest())


def score(task, patch, image, deadline):
    if not patch.strip():
        return 'empty_patch'
    if not task['FAIL_TO_PASS']:
        raise GymError('SWE-Gym grader missing expected failing tests')
    from swebench.harness.constants import MAP_REPO_VERSION_TO_SPECS
    from swebench.harness.log_parsers import MAP_REPO_TO_PARSER
    from swebench.harness.test_spec import make_test_command
    from swebench.harness.grading import get_eval_tests_report, get_resolution_status, ResolvedStatus
    repo = task['repo'].lower()
    specs = MAP_REPO_VERSION_TO_SPECS[repo][task['version']]
    cmd = '\n'.join(['source /opt/miniconda3/bin/activate testbed', 'cd /testbed', *specs.get('eval_commands', []),
                     'export PYTHONPATH="/testbed:/testbed/src${PYTHONPATH:+:$PYTHONPATH}"',
                     'touch /tmp/tests_started',
                     make_test_command(task)+' >/tmp/tests 2>&1'])
    with container(image, deadline) as name:
        git = ['exec', '-i', name, 'git', '-c', 'safe.directory=/testbed']
        docker(*git, 'reset', '--hard', task['base_commit'], deadline=deadline)
        if docker(*git, 'apply', '--index', '--whitespace=nowarn', '-', data=patch, check=False, deadline=deadline).returncode:
            return 'invalid_patch'
        changed = docker(*git, 'diff', '--cached', '--no-renames', '--name-only', '-z', deadline=deadline).stdout
        paths = [PurePosixPath(p.decode(errors='surrogateescape')) for p in changed.split(b'\0') if p]
        if any({'test', 'tests', 'test-data'}.intersection(p.parts) or p.name in ('conftest.py', 'pytest.ini') or
               p.name.startswith('test_') or p.name.endswith('_test.py') for p in paths):
            return 'invalid_patch'
        if any(p.suffix.lower() in ('.c', '.cc', '.cpp', '.h', '.hpp', '.pyx', '.pxd', '.pxi', '.rs') or
               p.name in ('pyproject.toml', 'setup.py', 'setup.cfg', 'meson.build', 'CMakeLists.txt', 'Cargo.toml') for p in paths):
            rebuild = 'source /opt/miniconda3/bin/activate testbed; python -m pip install --no-index --no-deps --no-build-isolation -e . >/tmp/rebuild 2>&1'
            try:
                rebuilt = docker('exec', name, 'bash', '-ec', rebuild, check=False, deadline=deadline, timeout=900)
            except GymTimeout:
                if time.monotonic() >= deadline:
                    raise
                return 'invalid_patch'
            if rebuilt.returncode in (125, 126, 127):
                raise GymError('SWE-Gym rebuild runner failed, exit '+str(rebuilt.returncode))
            if rebuilt.returncode:
                return 'invalid_patch'
        if docker(*git, 'apply', '--whitespace=nowarn', '-', data=task['test_patch'].encode(), check=False, deadline=deadline).returncode:
            docker(*git, 'reset', '--hard', task['base_commit'], deadline=deadline)
            if docker(*git, 'apply', '--check', '--whitespace=nowarn', '-', data=task['test_patch'].encode(), check=False, deadline=deadline).returncode:
                raise GymError('independent test patch could not be applied')
            return 'invalid_patch'
        try:
            result = docker('exec', name, 'bash', '-ec', cmd, check=False, timeout=900, deadline=deadline)
        except GymTimeout:
            if time.monotonic() >= deadline:
                raise
            if docker('exec', name, 'test', '-f', '/tmp/tests_started', check=False, deadline=deadline).returncode == 0:
                return 'unresolved'
            raise
        if result.returncode in (125, 126, 127):
            raise GymError('SWE-Gym test runner failed, exit '+str(result.returncode))
        if docker('exec', name, 'test', '-f', '/tmp/tests_started', check=False, deadline=deadline).returncode != 0:
            raise GymError('SWE-Gym test setup failed, exit '+str(result.returncode))
        if result.returncode not in (0, 1):
            return 'unresolved'
        log = docker('exec', name, 'head', '-c', str(LOG_LIMIT+1), '/tmp/tests', deadline=deadline).stdout
    if len(log) > LOG_LIMIT:
        if result.returncode == 0:
            raise GymError('SWE-Gym test output limit exceeded')
        return 'unresolved'
    states = MAP_REPO_TO_PARSER[repo](log.decode(errors='replace'))
    if not all(t in states for k in ('FAIL_TO_PASS', 'PASS_TO_PASS') for t in task[k]):
        if result.returncode == 0:
            raise GymError('SWE-Gym grader missing expected test outcomes')
        return 'unresolved'
    report = get_eval_tests_report(states, task)
    for key in ('FAIL_TO_PASS', 'PASS_TO_PASS'):
        if len(report[key]['success'])+len(report[key]['failure']) != len(task[key]):
            if result.returncode == 0:
                raise GymError('SWE-Gym grader did not classify all expected tests')
            return 'unresolved'
    return 'resolved' if get_resolution_status(report) == ResolvedStatus.FULL.value else 'unresolved'
