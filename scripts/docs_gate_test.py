import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import Mock

from docs_gate import check_site, check_timeline


PAGE = '---\ntitle: Home\ndescription: A page.\n---\n'
UPDATE = '''<Update label="v1.0.0" description="January 2, 2026">
[Release](https://github.com/ruhuang2001/meldra/releases/tag/v1.0.0)
[Compare](https://github.com/ruhuang2001/meldra/compare/v0.9.0...v1.0.0)
</Update>
'''
OLDER = UPDATE.replace('v0.9.0', 'v0.8.0').replace('v1.0.0', 'v0.9.0').replace('January 2', 'January 1')
UPLOADS = ('meldra_Darwin_amd64.tar.gz', 'meldra_Darwin_arm64.tar.gz', 'meldra_Linux_amd64.tar.gz',
           'meldra_Linux_arm64.tar.gz', 'meldra_checksums.txt')


class SiteTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        (self.root/'engineering').mkdir()
        (self.root/'index.md').write_text(PAGE)
        (self.root/'engineering/checks.md').write_text('---\ntitle: Checks\n---\n')
        (self.root/'changelog.mdx').write_text(PAGE)
        self.config = {'navigation': {'groups': [{'group': 'Start', 'pages': ['index']},
                       {'group': 'Contributing', 'pages': ['engineering/checks'], 'hidden': True, 'searchable': True}]},
                       'navbar': {'links': [{'href': '/changelog'}], 'primary': {'href': '/'}},
                       'redirects': [{'source': '/mcp', 'destination': '/index'}]}

    def check(self, *args):
        (self.root/'docs.json').write_text(json.dumps(self.config))
        check_site(self.root, *args)

    def test_visible_metadata_and_h1(self):
        for bad in ('', '---\ntitle: X\n---\n', PAGE.replace('Home', '[]'), PAGE+'# Home\n'):
            (self.root/'index.md').write_text(bad)
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                self.check()

    def test_reserved_links_and_nav(self):
        self.check()
        for bad in ('[bad](/mcp)', '<Card href="/authed/mcp?x" />', '[bad][alias]\n\n[alias]: /mcp',
                    '<Note>\n[bad](/mcp)\n</Note>', '<Card href={"/" + "mcp"} />', '[bad](./missing.md)'):
            (self.root/'index.md').write_text(PAGE + bad)
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                self.check()
        (self.root/'index.md').write_text(PAGE+'```md\n[example](/mcp)\n```\n')
        self.check()
        self.config['redirects'][0]['destination'] = '/authed/mcp'
        with self.assertRaisesRegex(ValueError, 'redirect destination'):
            self.check()

    def test_missing_page_or_incorrect_visibility(self):
        (self.root/'new.md').write_text(PAGE)
        with self.assertRaisesRegex(ValueError, 'unlisted pages'):
            self.check()
        self.config['navigation']['groups'][0]['pages'].append('new')
        self.config['navigation']['groups'][1]['searchable'] = False
        with self.assertRaisesRegex(ValueError, 'not searchable'):
            self.check()

    def test_route_continuity(self):
        moved = [Path('guides/old.md')]
        old_aliases = ['/older']
        for route in ('/older', '/guides/old', '/guides/old.md'):
            with self.assertRaisesRegex(ValueError, 'lost routes'):
                self.check(moved, old_aliases)
            self.config['redirects'].append({'source': route, 'destination': '/index'})
        self.check(moved, old_aliases)


class TimelineTest(unittest.TestCase):
    def setUp(self):
        self.release = dict(tag_name='v1.0.0', draft=False, prerelease=False, published_at='2026-01-02T01:00:00Z',
                            assets=[dict(name=n, state='uploaded', size=900) for n in UPLOADS])
        self.lookup = Mock(return_value=self.release)

    def test_remote_check_only_when_needed(self):
        check_timeline(UPDATE, UPDATE, self.lookup)
        self.lookup.assert_not_called()
        check_timeline(UPDATE+'\n', UPDATE, self.lookup)
        self.lookup.assert_called_once_with('v1.0.0')
        self.lookup.side_effect = OSError('offline')
        with self.assertRaisesRegex(OSError, 'offline'):
            check_timeline(UPDATE, lookup=self.lookup)

    def test_false_metadata(self):
        for change in (dict(draft=True), dict(prerelease=True), dict(tag_name='v1.0.1'),
                       dict(published_at='2026-01-01T23:59:59Z')):
            with self.subTest(change=change), self.assertRaises(ValueError):
                check_timeline(UPDATE, lookup=lambda _: self.release | change)

    def test_false_download_readiness(self):
        for a in self.release['assets']:
            for change in (dict(name='wrong-asset'), dict(state='starter'), dict(size=0)):
                assets = [x | change if x == a else x for x in self.release['assets']]
                with self.subTest(asset=a['name'], change=change), self.assertRaisesRegex(ValueError, 'missing completed assets'):
                    check_timeline(UPDATE, lookup=lambda _: self.release | {'assets': assets})

    def test_changed_timeline_checks_even_unchanged_entries(self):
        current = UPDATE + OLDER
        old_release = self.release | dict(tag_name='v0.9.0', published_at='2026-01-01T01:00:00Z')
        check_timeline(current, OLDER, Mock(side_effect=[self.release, old_release]))
        with self.assertRaisesRegex(ValueError, 'v0.9.0: missing completed assets'):
            check_timeline(current, OLDER, Mock(side_effect=[self.release, old_release | dict(assets=[])]))
        with self.assertRaisesRegex(ValueError, 'not in publication order'):
            check_timeline(current.replace('January 1', 'January 2'), lookup=Mock(side_effect=[
                self.release, old_release | dict(published_at='2026-01-02T02:00:00Z')]))

    def test_malformed_removed_or_hidden_entry(self):
        for bad in ('', UPDATE+UPDATE, UPDATE.replace('label=', 'date='), UPDATE.replace('</Update>', ''),
                    UPDATE.replace('releases/tag/', 'releases/missing/'), UPDATE.replace('v0.9.0...', 'v1.0.0...'),
                    UPDATE.replace('...v1.0.0', '...v0.8.0'), OLDER+UPDATE,
                    '```md\n'+UPDATE+'```', '<!--\n'+UPDATE+'-->', '{/*\n'+UPDATE+'*/}'):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                check_timeline(bad, lookup=self.lookup)
        with self.assertRaisesRegex(ValueError, 'removed published entries'):
            check_timeline(UPDATE, UPDATE+OLDER, self.lookup)
        self.lookup.assert_not_called()


if __name__ == '__main__':
    unittest.main()
