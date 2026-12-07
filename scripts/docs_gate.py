"""Check the published Meldra pages and the release receipts advertised in the timeline."""
import argparse
from datetime import datetime, timezone
from html.parser import HTMLParser
import json
import os
from pathlib import Path, PurePosixPath
import posixpath
import re
import subprocess
import sys
from urllib.parse import unquote, urlsplit

from markdown_it import MarkdownIt
import yaml


REPO = 'ruhuang2001/meldra'
TIMELINE = 'docs/changelog.mdx'
RESERVED = {'/mcp', '/authed/mcp'}
ASSETS = {'meldra_checksums.txt'} | {
    f'meldra_{system}_{arch}.tar.gz' for system in ('Darwin', 'Linux') for arch in ('amd64', 'arm64')}
MARKDOWN = MarkdownIt('commonmark', {'html': True}).enable('table')


def require(ok, message):
    if not ok:
        raise ValueError(message)


def published(path):
    return path.suffix in ('.md', '.mdx') and path.parts[0] not in ('adr', 'proposals')


def git(*args):
    return subprocess.check_output(['git', *args])


def route(path):
    return '/' + path.with_suffix('').as_posix()


def internal_target(href, origin):
    url = urlsplit(href)
    if url.scheme or url.netloc or not url.path:
        return None
    path = posixpath.normpath(posixpath.join(posixpath.dirname(origin), unquote(url.path)))
    normalized = path.removesuffix('.mdx').removesuffix('.md')
    require(normalized not in RESERVED, f'{origin}: reserved destination {href}')
    return normalized


class HtmlLinks(HTMLParser):
    def __init__(self):
        super().__init__()
        self.hrefs = []

    def handle_starttag(self, tag, attrs):
        self.hrefs.extend(v for k, v in attrs if k == 'href' and v is not None)


def check_page(path, origin, visible, targets):
    text = path.read_text(encoding='utf-8')
    match = re.match(r'\A---\n(.*?)\n---(?:\n|$)', text, re.S)
    require(match, f'{path}: missing frontmatter')
    meta = yaml.safe_load(match[1])
    for field in (('title', 'description') if visible else ('title',)):
        require(isinstance(meta, dict) and isinstance(meta.get(field), str) and meta[field].strip(),
                f'{path}: missing or empty frontmatter {field}')
    html = HtmlLinks()
    hrefs = []
    tokens = MARKDOWN.parse(text[match.end():])
    for i, token in enumerate(tokens):
        if token.type == 'heading_open' and token.tag == 'h1':
            require(tokens[i+1].content.strip().casefold() != meta['title'].strip().casefold(),
                    f'{path}: repeated frontmatter title as H1')
        if token.type == 'html_block':
            hrefs.extend(t.attrGet('href') for t in MARKDOWN.parseInline(token.content)[0].children if t.type == 'link_open')
        for t in [token, *(token.children or [])]:
            if t.type == 'link_open':
                hrefs.append(t.attrGet('href'))
            elif t.type in ('html_block', 'html_inline'):
                html.feed(t.content)
            if t.type in ('html_block', 'html_inline', 'text'):
                require(not re.search(r'<[\w.:-]+\b[^<>]*\bhref\s*=\s*\{', t.content),
                        f'{path}: use a literal href in documentation components')
    html.close()
    for href in hrefs + html.hrefs:
        target = internal_target(href, origin)
        if target is not None:
            require(target in targets, f'{path}: unresolved link {href}')


def check_site(root, previous_files=(), previous_aliases=()):
    config = json.loads((root/'docs.json').read_bytes())
    files = [p.relative_to(root) for p in root.rglob('*') if p.is_file() and published(p.relative_to(root))]
    pages = {route(p): p for p in files}
    require(len(files) == len(pages), 'duplicate .md/.mdx route')
    require(not RESERVED.intersection(pages), 'page occupies a reserved MCP endpoint')
    require('/index' in pages and '/changelog' in pages, 'missing index or changelog')
    routes = pages.keys() | {'/'}
    seen = {}
    for group in config['navigation']['groups']:
        hidden = group.get('hidden', False)
        require(not hidden or group.get('searchable') is True, f"hidden group not searchable: {group['group']}")
        require(group['pages'], f"empty group: {group['group']}")
        for name in group['pages']:
            dest = '/' + name
            require(dest not in seen and dest in pages and dest not in RESERVED, f'bad/duplicate navigation page: {name}')
            require(hidden == dest.startswith('/engineering/'), f'incorrect visibility: {name}')
            seen[dest] = not hidden
    for item in [*config['navbar']['links'], config['navbar']['primary']]:
        dest = internal_target(item['href'], '/')
        if dest is not None:
            require(dest in routes, f'unknown navbar destination: {dest}')
            require(not dest.startswith('/engineering/'), f'hidden contributor page in navbar: {dest}')
            seen['/index' if dest == '/' else dest] = True
    require(pages.keys() == seen.keys(), f'unlisted pages: {sorted(pages.keys() - seen.keys())}')
    aliases = set()
    for entry in config['redirects']:
        src, dst = entry['source'], entry['destination']
        require(src.startswith('/') and src not in aliases and src not in routes, f'bad/duplicate redirect source {src}')
        require(dst in routes and dst not in RESERVED, f'{src}: invalid redirect destination {dst}')
        aliases.add(src)
    required = set(previous_aliases)
    for p in previous_files:
        if p not in files and published(p):
            required.update((route(p), '/' + p.as_posix()))
    require(required <= aliases | routes, f'lost routes: {sorted(required - aliases - routes)}')
    targets = routes | {'/' + p.relative_to(root).as_posix() for p in (root/'assets').rglob('*') if p.is_file()}
    for dest, p in sorted(pages.items()):
        check_page(root/p, dest, seen[dest], targets)
    print(f'{len(pages)} site pages, {len(aliases)} redirects checked')


TAG = r'v(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)'


def timeline(text):
    entries = {}
    for token in MARKDOWN.parse(text):
        if token.type in ('fence', 'code_block') or (token.type == 'html_block' and token.content.startswith('<!--')):
            require('<Update' not in token.content, 'timeline entry in code or comment')
    for comment in re.findall(r'\{\s*/\*(.*?)\*/\s*\}', text, re.S):
        require('<Update' not in comment, 'timeline entry in MDX comment')
    opening = rf'''<Update\s+label=(['"])(?P<tag>{TAG})\1\s+description=(['"])(?P<date>[^'"]+)\3\s*>'''
    blocks = list(re.finditer(r'^'+opening+r'\s*\n(?P<body>.*?)^</Update>[ \t]*$', text, re.M | re.S))
    require(blocks and len(blocks) == len(re.findall(r'<Update\b', text)) == text.count('</Update>'),
            'expected static, paired <Update label="vX.Y.Z" description="Month D, YYYY"> blocks')
    for block in blocks:
        tag, date = block['tag'], datetime.strptime(block['date'], '%B %d, %Y').date()
        require(tag not in entries, f'duplicate timeline entry {tag}')
        require(not entries or date <= entries[next(reversed(entries))], f'{tag}: timeline not newest first')
        links = {t.attrGet('href') for token in MARKDOWN.parse(block['body']) for t in token.children or [] if t.type == 'link_open'}
        github = 'https://github.com/'+REPO
        require(f'{github}/releases/tag/{tag}' in links, f'{tag}: wrong or missing release link')
        compare = re.escape(github) + rf'/compare/({TAG}(?:-[\w.-]+)?)\.\.\.{re.escape(tag)}'
        require(any((m := re.fullmatch(compare, link)) and m[1] != tag for link in links),
                f'{tag}: missing comparison ending at this tag')
        entries[tag] = date
    return entries


def github_release(tag):
    return json.loads(subprocess.check_output(['gh', 'api', '--hostname', 'github.com', '--method', 'GET',
                                               f'repos/{REPO}/releases/tags/{tag}'], timeout=30))


def check_timeline(current, previous=None, lookup=github_release):
    entries = timeline(current)
    if previous == current:
        print('Timeline identical to comparison tree; no GitHub release lookups')
        return
    if previous is not None:
        missing = timeline(previous).keys() - entries.keys()
        require(not missing, f'removed published entries: {sorted(missing)}')
    last = None
    for tag, date in entries.items():
        release = lookup(tag)
        require(release['tag_name'] == tag and release['draft'] is False and release['prerelease'] is False,
                f'{tag}: not the named published stable release')
        published_at = datetime.strptime(release['published_at'], '%Y-%m-%dT%H:%M:%SZ').replace(tzinfo=timezone.utc)
        require(published_at.date() == date, f'{tag}: published {published_at.date()} UTC, page says {date}')
        require(last is None or last >= published_at, f'{tag}: releases not in publication order')
        last = published_at
        uploaded = {a['name'] for a in release['assets'] if a['state'] == 'uploaded' and a['size'] > 0}
        require(ASSETS <= uploaded, f'{tag}: missing completed assets {sorted(ASSETS - uploaded)}')
        print(f'{tag}: {date} UTC, four uploaded archives and checksum present')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('check', choices=('site', 'timeline'))
    parser.add_argument('--base', default=os.getenv('DOCS_BASE'), help='previous commit; omit to check all advertised releases')
    args = parser.parse_args()
    base = None
    if args.base and args.base != '0'*40:
        base = git('rev-parse', '--verify', '--end-of-options', args.base+'^{commit}').decode().strip()
    if args.check == 'site':
        paths = git('ls-tree', '-rz', '--name-only', base, '--', 'docs').decode().split('\0') if base else []
        old = json.loads(git('show', f'{base}:docs/docs.json')) if 'docs/docs.json' in paths else {}
        check_site(Path('docs'), [PurePosixPath(p).relative_to('docs') for p in paths if p],
                   [r['source'] for r in old.get('redirects', [])])
    else:
        previous = git('show', f'{base}:{TIMELINE}').decode() if base else None
        check_timeline(Path(TIMELINE).read_text(encoding='utf-8'), previous)


if __name__ == '__main__':
    try:
        main()
    except (ValueError, KeyError, TypeError, OSError, subprocess.SubprocessError, yaml.YAMLError) as error:
        sys.exit(str(error))
