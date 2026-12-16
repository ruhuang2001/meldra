#!/usr/bin/env python3
"""Run Go tests and isolated real-binary suites, retaining reports even on failure."""
import argparse
from concurrent.futures import ThreadPoolExecutor, as_completed
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time

if not __debug__:
    raise SystemExit('Verification requires assertions; unset PYTHONOPTIMIZE and do not use -O.')


def checked_scenarios(report):
    if isinstance(report, dict):
        if report.get('passed', True) is not True:
            raise ValueError('suite reported failure')
        report = report.get('scenarios')
    if not isinstance(report, list) or not report or not all(check.get('passed') is True for check in report):
        raise ValueError('missing or failed scenarios')
    return len(report)


def sha256(path):
    digest = hashlib.sha256()
    with path.open('rb') as stream:
        for chunk in iter(lambda: stream.read(1 << 20), b''):
            digest.update(chunk)
    return digest.hexdigest()


def sources():
    names = subprocess.check_output(['git', 'ls-files', '-z', '--cached', '--others', '--exclude-standard', '--', '*.go', 'go.mod', 'go.sum'])
    return {os.fsdecode(name): sha256(Path(os.fsdecode(name))) if Path(os.fsdecode(name)).is_file() else None
            for name in names.split(b'\0') if name}


def run(command, directory, label, env=None):
    print('+ ' + ' '.join(map(str, command)), flush=True)
    with (directory / (label + '.log')).open('w') as log:
        process = subprocess.Popen(command, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, env=env)
        try:
            for line in process.stdout:
                print('[' + label + '] ' + line, end='', flush=True)
                log.write(line)
            if process.wait() != 0:
                raise RuntimeError(label + ' failed; see ' + str(directory / (label + '.log')))
        finally:
            if process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output-dir', '--dist', dest='output_dir', type=Path,
                        default=Path('.artifacts/checks'),
                        help='check evidence directory (separate from release artifacts)')
    parser.add_argument('--fast', action='store_true',
                        help='local feedback: ordinary Go tests and selected non-MCP E2E suites')
    parser.add_argument('--slow', action='store_true',
                        help='include E2E scenarios that deliberately wait past real deadlines')
    parser.add_argument('--e2e-workers', type=int, default=3,
                        help='maximum independent E2E suites in parallel (default: 3; use 1 for serial)')
    parser.add_argument('--source-root', type=Path, default=Path(__file__).resolve().parent.parent,
                        help='source checkout to verify (defaults to this script repository)')
    args = parser.parse_args()
    if args.e2e_workers < 1:
        parser.error('--e2e-workers must be positive')
    os.chdir(args.source_root.resolve())
    if not Path('go.mod').is_file() or not Path('scripts/capability-e2e.py').is_file():
        parser.error('source root must be a Meldra source checkout')
    args.output_dir.mkdir(parents=True, exist_ok=True)
    directory = Path(tempfile.mkdtemp(prefix='mcp-check-', dir=args.output_dir.resolve()))
    started = time.monotonic()
    summary = {'passed': False, 'directory': str(directory), 'sources': sources(),
               'mode': 'fast' if args.fast else 'full', 'e2e_workers': args.e2e_workers,
               'omitted_checks': ['race', 'MCP E2E suites', 'provider-compat-e2e', 'quality-of-life-e2e'] if args.fast else [],
               'suite_seconds': {}}
    print('MCP check artifacts: ' + str(directory), flush=True)
    try:
        gorace = (os.environ.get('GORACE', '') + ' atexit_sleep_ms=0').strip()
        if args.fast:
            run(['go', 'test', './...'], directory, 'go-test')
        else:
            run(['go', 'test', '-race', './...'], directory, 'go-test-race', dict(os.environ, GORACE=gorace))
        binary = directory / 'meldra'
        build_flags = [] if args.fast else ['-race']
        build_env = dict(os.environ, CGO_ENABLED='0') if args.fast else None
        run(['go', 'build', *build_flags, '-o', str(binary), '.'], directory, 'go-build', build_env)
        scripts = [] if args.fast else ['mcp-oauth-regression-e2e', 'mcp-e2e']
        if Path('scripts/compaction-e2e.py').exists():
            scripts.append('compaction-e2e')
        scripts.append('capability-e2e')
        if not args.fast and Path('scripts/web-e2e.py').exists():
            scripts.append('web-e2e')
        elif args.fast and Path('scripts/web-e2e.py').exists():
            summary['omitted_checks'].append('web E2E race fixture')
        if Path('scripts/swe-bench-lite.py').exists():
            scripts.append('swe-bench-adapter-e2e')
        else:
            summary['omitted_checks'].append('SWE-bench adapter absent from source revision')
        if Path('scripts/hooks-e2e.py').exists():
            scripts.append('hooks-e2e')
        scripts.extend(['stream-review-e2e', 'images-e2e', 'commands-e2e'])
        if not args.fast:
            scripts.extend(['mcp-auth-interaction-e2e', 'mcp-cli-e2e', 'mcp-input-e2e',
                            'provider-compat-e2e', 'quality-of-life-e2e'])
        summary['suite_order'] = scripts
        e2e_supports_slow = Path('scripts/mcp-e2e.py').exists() and '--slow' in Path('scripts/mcp-e2e.py').read_text()
        if e2e_supports_slow and not (args.fast or args.slow):
            summary['omitted_checks'].append('slow E2E scenarios (serve-approval-budget)')
        go_caches = json.loads(subprocess.check_output(['go', 'env', '-json', 'GOCACHE', 'GOMODCACHE'], text=True))
        for key in ('GOCACHE', 'GOMODCACHE'):
            if not go_caches.get(key) or not Path(go_caches[key]).is_absolute():
                raise RuntimeError(key + ' must resolve to an absolute cache path')
        summary['go_build_caches'] = go_caches

        def suite(script):
            suite_started = time.monotonic()
            output = directory / script
            fixture = directory / (script + '-environment')
            paths = {key: fixture / name for key, name in (
                ('HOME', 'home'), ('XDG_CACHE_HOME', 'cache'),
                ('XDG_CONFIG_HOME', 'config'), ('XDG_STATE_HOME', 'state'), ('TMPDIR', 'tmp'))}
            for path in paths.values():
                path.mkdir(mode=0o700, parents=True)
            env = dict(os.environ, **go_caches, **{key: str(path) for key, path in paths.items()},
                       PYTHONDONTWRITEBYTECODE='1', MELDRA_DISABLE_UPDATE_CHECK='1', GORACE=gorace)
            arguments = [] if script == 'swe-bench-adapter-e2e' else ['--binary', str(binary)]
            if script == 'capability-e2e':
                arguments.extend(['--controls', '--processes', '--stream-json'])
            if script == 'mcp-e2e' and args.slow and e2e_supports_slow:
                arguments.append('--slow')
            run([sys.executable, 'scripts/' + script + '.py', '--output', str(output), *arguments], directory, script, env)
            report = json.loads((output / 'report.json').read_text())
            return checked_scenarios(report), round(time.monotonic() - suite_started, 3)

        failures = []
        e2e_started = time.monotonic()
        with ThreadPoolExecutor(max_workers=args.e2e_workers) as executor:
            futures = {executor.submit(suite, script): script for script in scripts}
            for future in as_completed(futures):
                script = futures[future]
                try:
                    summary[script], summary['suite_seconds'][script] = future.result()
                except Exception as error:
                    failures.append(script + ': ' + str(error))
        summary['suite_failures'] = failures
        summary['e2e_elapsed_seconds'] = round(time.monotonic() - e2e_started, 3)
        if failures:
            raise RuntimeError('; '.join(failures))
        if sources() != summary['sources']:
            raise RuntimeError('Go sources changed during verification; run make check again')
        summary['passed'] = True
    except BaseException as error:
        summary['error'] = str(error)
        raise
    finally:
        summary['elapsed_seconds'] = round(time.monotonic() - started, 3)
        (directory / 'report.json').write_text(json.dumps(summary, indent=2) + '\n')
        checksums = {str(path.relative_to(directory)): sha256(path) for path in sorted(directory.rglob('*')) if path.is_file()}
        (directory / 'checksums.json').write_text(json.dumps(checksums, indent=2) + '\n')
        print('MCP check artifacts: ' + str(directory), flush=True)


if __name__ == '__main__':
    main()
