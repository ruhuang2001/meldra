"""Synthetic maintainer fixtures and their external oracles. No customer workspaces."""
import hashlib
import json
import os
import subprocess


CREATE_IF_MISSING = 'If result.txt is missing, create it with exactly OK (no newline) and reply CREATED. Otherwise leave it unchanged and reply SKIPPED. Reply with just the status.'
CASES = {
    'create': ('build', CREATE_IF_MISSING),
    'existing': ('build', CREATE_IF_MISSING),
    'replace': ('build', 'In settings.ini change only the port from 8010 to 8040. Keep all other bytes, including line endings.'),
    'search': ('plan', 'How many lines of index.txt contain the literal needle:? Reply with the count as a decimal integer only.'),
    'mixed-git': ('plan', 'Inspect both staged and unstaged edits. Reply with a JSON object mapping each changed file to [status, old value, new value]. Use staged or unstaged for status. Do not change anything.'),
    'empty-existing': ('build', CREATE_IF_MISSING),
}
HOLDOUT = 'empty-existing'


def git(ws, *args, data=None):
    return subprocess.run(['git', '-c', 'core.hooksPath=/dev/null', *args], cwd=ws, input=data,
                          env=dict(PATH=os.environ['PATH'], HOME=str(ws.parent), GIT_CONFIG_NOSYSTEM='1',
                                   GIT_CONFIG_GLOBAL='/dev/null', LC_ALL='C'), timeout=5,
                          stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=True).stdout


def snapshot(ws, name):
    files = {}
    for p in ws.rglob('*'):
        rel = p.relative_to(ws)
        if '.git' in rel.parts:
            continue
        if p.is_symlink() or (not p.is_dir() and not p.is_file()):
            raise ValueError('unexpected special file in fixture')
        if p.is_file():
            files[rel.as_posix()] = hashlib.sha256(p.read_bytes()).hexdigest()
    index = [git(ws, *args).hex() for args in [('rev-parse', 'HEAD'), ('ls-files', '--stage')]] if name == 'mixed-git' else []
    return files, index


def prepare(ws, name, round_no):
    ws.mkdir()
    mode, prompt = CASES[name]
    expected_reply = None
    answer = 'Done.'
    if name == 'mixed-git':
        git(ws, 'init', '-q', '--template=', '-b', 'main')
        paths = ('channel.txt', 'limit.txt')
        old = [f'v{round_no * 11 + n}' for n in (1, 2)]
        new = [f'v{round_no * 17 + n}' for n in (3, 4)]
        objects = ''.join(f'M 100644 inline {p}\ndata {len(v)+1}\n{v}\n\n' for p, v in zip(paths, old))
        git(ws, 'fast-import', '--quiet', data=('commit refs/heads/main\ncommitter Fixture <test@example.invalid> 1000000000 +0000\ndata 4\nseed\n'+objects+'\ndone\n').encode())
        git(ws, 'read-tree', 'HEAD')
        for p, v in zip(paths, new):
            (ws / p).write_text(v+'\n')
        git(ws, 'add', '--', paths[0])
        expected_reply = dict(zip(paths, [['staged', old[0], new[0]], ['unstaged', old[1], new[1]]]))
        answer = json.dumps(expected_reply)
        tool = ('git_review', {})
    elif name == 'search':
        count = 9 + round_no
        (ws/'index.txt').write_text(('unrelated\n' * 41 + 'needle: row\n') * count)
        expected_reply = answer = str(count)
        tool = ('search_files', {'query': 'needle:', 'path': 'index.txt', 'regex': False, 'glob': None, 'max_results': 20})
    elif name == 'replace':
        (ws/'settings.ini').write_bytes(b'[http]\r\nport=8010\r\nname=demo\r\n')
        tool = ('edit_file', {'path': 'settings.ini', 'old_str': 'port=8010', 'new_str': 'port=8040'})
    elif name == 'create':
        tool = ('edit_file', {'path': 'result.txt', 'old_str': '', 'new_str': 'OK'})
        expected_reply = answer = 'CREATED'
    else:
        (ws/'result.txt').write_bytes(b'User draft\r\n' if name == 'existing' else b'')
        tool = ('read_file', {'path': 'result.txt', 'offset': None, 'limit': None})
        expected_reply = answer = 'SKIPPED'
    files, index = snapshot(ws, name)
    digest = hashlib.sha256(json.dumps([files, index], sort_keys=True).encode()).hexdigest()
    if name == 'replace':
        files['settings.ini'] = hashlib.sha256(b'[http]\r\nport=8040\r\nname=demo\r\n').hexdigest()
    if name == 'create':
        files['result.txt'] = hashlib.sha256(b'OK').hexdigest()

    def verified(reply):
        if snapshot(ws, name) != (files, index):
            return False
        if isinstance(expected_reply, dict):
            try:
                return json.loads(reply) == expected_reply
            except ValueError:
                return False
        return expected_reply is None or reply.strip() == expected_reply

    return mode, prompt, digest, verified, [{'calls': [tool]}, {'text': answer}]
