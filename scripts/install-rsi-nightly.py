#!/usr/bin/env python3
"""Install a report-only 03:00 LaunchAgent. Offline unless a private provider file and budget are specified."""
import argparse
import hashlib
import os
from pathlib import Path
import plistlib
import shutil
import subprocess
import sys

from rsi_gate import TARGET_CASES


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--live-profile', type=Path, help='opt in to paid runs using this private provider JSON')
    parser.add_argument('--max-requests', type=int, help='hard nightly upstream request budget; required with --live-profile')
    parser.add_argument('--target-tool', choices=TARGET_CASES, help='score this tool’s success rate in the nightly report')
    args = parser.parse_args()
    if sys.platform != 'darwin':
        parser.error('this installer requires macOS')
    if (args.live_profile is None) != (args.max_requests is None) or (args.live_profile and not 0 < args.max_requests <= 500):
        parser.error('live scheduling requires --live-profile and --max-requests 1..500 together')
    extra = [] if not args.live_profile else ['--live', '--provider-file', str(args.live_profile.absolute()), '--max-requests', str(args.max_requests)]
    if args.target_tool:
        extra.extend(['--target-tool', args.target_tool])
    os.umask(0o077)
    scripts = Path(__file__).resolve().parent
    output = scripts.parent/'.artifacts/rsi'
    label = 'io.meldra.rsi-nightly'
    plist = Path.home()/'Library/LaunchAgents'/(label+'.plist')
    if plist.exists() or plist.is_symlink():
        sys.exit(f'Not replacing {plist}. Inspect or uninstall the existing job first.')
    go = shutil.which('go')
    if not go:
        sys.exit('Go must be installed before scheduling the batch.')
    names = ('rsi-nightly.py', 'rsi_cases.py', 'rsi_gate.py', 'rsi_provider.py', 'capability-e2e.py')
    if (scripts.parent/'.git').exists():
        dirty = subprocess.run(['git', '-C', str(scripts.parent), 'status', '--porcelain', '--',
                                *(str(Path('scripts')/n) for n in names)], capture_output=True, text=True, check=True).stdout
        if dirty.strip():
            sys.exit('Commit or discard local changes to the RSI harness scripts before installing.')
    files = {name: (scripts/name).read_bytes() for name in names}
    digest = hashlib.sha256(b''.join(files.values())).hexdigest()
    runner = Path.home()/'Library/Application Support/Meldra/RSI'/digest
    runner.mkdir(parents=True, exist_ok=True)
    for name, data in files.items():
        dest = runner/name
        if dest.exists():
            if dest.read_bytes() != data:
                sys.exit('Installed runner differs from its fingerprint.')
        else:
            with dest.open('xb') as f:
                f.write(data)
    output.mkdir(parents=True, exist_ok=True)
    plist.parent.mkdir(parents=True, exist_ok=True)
    with plist.open('xb') as f:
        plistlib.dump(dict(Label=label, ProgramArguments=[sys.executable, '-EsB', str(runner/'rsi-nightly.py'),
                           '--repo', str(scripts.parent), '--output', str(output), *extra],
                           EnvironmentVariables={'PATH': str(Path(go).parent)+':/usr/bin:/bin:/usr/sbin:/sbin'},
                           StartCalendarInterval={'Hour': 3, 'Minute': 0}, ProcessType='Background',
                           StandardOutPath=str(output/'launch.log'), StandardErrorPath=str(output/'launch.log')), f)
    try:
        subprocess.run(['launchctl', 'bootstrap', f'gui/{os.getuid()}', str(plist)], check=True)
    except (subprocess.CalledProcessError, OSError):
        plist.unlink(missing_ok=True)
        raise
    mode = f'live (at most {args.max_requests} requests)' if args.live_profile else 'offline'
    print(f'{label}: 03:00 local time, {mode}, report only. Reports: {output}')


if __name__ == '__main__':
    main()
