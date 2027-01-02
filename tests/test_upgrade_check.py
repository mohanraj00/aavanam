"""The comparison of the upgrade check (tests/upgrade/check.py) and its list of the expected differences. The CI job `upgrade`
runs the full check with two servers."""
import hashlib
import json
import re
import sys
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / 'tests' / 'upgrade'))
import check  # noqa: E402


def part(name: str, kind: str, body: str, data: str = '') -> str:
    return f'--\n-- {data}Name: {name}; Type: {kind}; Schema: public; Owner: sample\n--\n\n{body}\n\n\n'


def dump(*parts: str, key: str = 'k1') -> dict:
    return check.dump_objects(f'--\n-- PostgreSQL database dump\n--\n\n\\restrict {key}\n\n' + ''.join(parts)
                              + f'--\n-- PostgreSQL database dump complete\n--\n\n\\unrestrict {key}\n')


def rows(name: str, *values: str) -> str:
    return part(name, 'TABLE DATA', '\n'.join([f'COPY public.{name} (a) FROM stdin;', *values, '\\.']), 'Data for ')


ONE = part('one', 'TABLE', 'CREATE TABLE public.one (\n    a integer\n);')
TWO = part('two', 'TABLE', 'CREATE TABLE public.two (\n    a integer\n);')


class ResponseTest(unittest.TestCase):
    def test_the_same_responses_have_no_problem(self):
        self.assertEqual(check.response_problems({'a': 'x'}, {'a': 'x'}, []), [])

    def test_a_different_response_and_an_absent_read_are_problems(self):
        found = check.response_problems({'a': 'x1', 'b': 'y'}, {'a': 'x2', 'c': 'z'}, [])
        self.assertEqual([f.split(':')[0] for f in found], ['b', 'c', 'a'])

    def test_an_expected_difference_permits_only_its_own_change(self):
        entry = {'read': '*/list', 'old': '"n":1', 'new': '"n":2'}
        self.assertEqual(check.response_problems({'v/list': '{"n":1}'}, {'v/list': '{"n":2}'}, [entry]), [])
        self.assertEqual(len(check.response_problems({'v/list': '{"n":1,"m":1}'}, {'v/list': '{"n":2,"m":2}'}, [entry])), 1)
        self.assertEqual(len(check.response_problems({'v/get': '{"n":1}', 'v/list': '{"n":1}'},
                                                     {'v/get': '{"n":2}', 'v/list': '{"n":2}'}, [entry])), 1)

    def test_an_expected_difference_that_does_not_occur_is_a_problem(self):
        entry = {'read': 'a', 'old': 'x', 'new': 'y'}
        self.assertEqual(len(check.response_problems({'a': 'x'}, {'a': 'x'}, [entry])), 1)

    def test_only_the_identity_of_the_context_gets_a_fixed_name(self):
        def render(context: str, text: str, document_id: str | None = None) -> str:
            document = {'context': context, 'text': text}
            form = json.dumps(document, sort_keys=True, separators=(',', ':'), ensure_ascii=False)
            return json.dumps({'context': context, 'document': document,
                               'document_id': document_id or 'sha256:' + hashlib.sha256(form.encode()).hexdigest()})

        def same(left: str, right: str) -> bool:
            return check.neutral({'r': left}, {'v': 'c1'}) == check.neutral({'r': right}, {'v': 'c2'})
        self.assertTrue(same(render('c1', 'caf\u00e9'), render('c2', 'caf\u00e9')))
        self.assertFalse(same(render('c1', 'one'), render('c2', 'two')))
        self.assertFalse(same(render('c1', 'one'), render('c2', 'one', 'sha256:' + '0' * 64)))


class SchemaTest(unittest.TestCase):
    def problems(self, old: dict, new: dict, *expected: dict) -> list[str]:
        return check.schema_problems(old, new, list(expected))

    def test_the_random_key_of_a_dump_is_not_a_difference(self):
        self.assertEqual(self.problems(dump(ONE, rows('one', '1')), dump(ONE, rows('one', '1'), key='k2')), [])

    def test_a_changed_an_added_and_a_removed_part_are_problems(self):
        base = dump(ONE, rows('one', '1'))
        self.assertEqual(self.problems(base, dump(ONE, rows('one', '2'))), ['TABLE DATA one: changed'])
        self.assertEqual(self.problems(base, dump(ONE, TWO, rows('one', '1'))), ['TABLE two: added'])
        self.assertEqual(self.problems(base, dump(ONE)), ['TABLE DATA one: removed'])

    def test_an_expected_table_has_no_row(self):
        expected = [{'object': k, 'change': 'added'} for k in ('TABLE two', 'TABLE DATA two')]
        self.assertEqual(self.problems(dump(ONE), dump(ONE, TWO, rows('two')), *expected), [])
        self.assertEqual(len(self.problems(dump(ONE), dump(ONE, TWO, rows('two', '1')), *expected)), 1)
        self.assertEqual(len(self.problems(dump(ONE), dump(ONE), *expected)), 2)

    def test_expected_rows_keep_each_earlier_row(self):
        entry = {'object': 'TABLE DATA one', 'change': 'rows', 'rows': 1}
        base = dump(ONE, rows('one', '1'))
        self.assertEqual(self.problems(base, dump(ONE, rows('one', '1', '2')), entry), [])
        for bad in (['1'], ['2', '3'], ['1', '2', '3']):
            self.assertEqual(len(self.problems(base, dump(ONE, rows('one', *bad)), entry)), 1, bad)

    def test_a_dump_with_no_table_is_an_error(self):
        with self.assertRaises(ValueError):
            dump()


class ListTest(unittest.TestCase):
    def setUp(self):
        self.list = json.loads(check.LAST_RELEASE.read_text())

    def test_the_last_release_is_one_of_the_two_newest_in_the_changelog(self):
        """The commit of a release has its heading before its tags exist. Thus the second heading is also correct."""
        found = re.findall(r'(?m)^## (\d+\.\d+\.\d+) ', (ROOT / 'CHANGELOG.md').read_text())
        self.assertIn(self.list['release'], found[:2])

    def test_each_expected_difference_names_its_clause_or_its_changelog_entry(self):
        clauses = ''.join(p.read_text() for p in (ROOT / 'docs' / 'contracts').glob('*.md'))
        changelog = (ROOT / 'CHANGELOG.md').read_text().split(f'\n## {self.list["release"]} ')[0]
        for entry in self.list['responses'] + self.list['schema']:
            with self.subTest(entry):
                names = re.findall(r'\b[A-Z]{3}-[A-Z]{3,4}-\d+\b', entry['reason'])
                issues = re.findall(r'#\d+\b', entry['reason'])
                self.assertTrue(names or issues)
                self.assertTrue(all(f'**{n}.**' in clauses for n in names) and all(i in changelog for i in issues))
        for entry in self.list['responses']:
            self.assertTrue(entry['contexts'] and set(entry['contexts']) <= {'kept', 'new'})


if __name__ == '__main__':
    unittest.main()
