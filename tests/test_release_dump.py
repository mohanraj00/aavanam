"""The permitted statements of the PostgreSQL dump of a release store (fixtures/README.md, issue #179)."""
import shutil
import sys
import tempfile
import unittest
from pathlib import Path

from support import ROOT

sys.path.insert(0, str(ROOT / 'tools'))
import check_spec  # noqa: E402

RELEASE = ROOT / 'fixtures' / 'releases' / '0.6.0'
DUMP = RELEASE / 'backend' / 'postgresql.sql'

# Each entry: a statement that is not on the list, and a part of the problem that the check gives.
REFUSED = [
    ("COPY public.objects FROM PROGRAM 'id';", 'not a permitted statement'),
    ('CREATE EXTENSION plpgsql;', 'not a permitted statement'),
    ("DO $$ BEGIN PERFORM pg_read_file('/etc/hostname'); END $$;", 'not a permitted statement'),
    ('DROP TABLE public.objects;', 'not a permitted statement'),
    ("SET session_preload_libraries = 'example';", 'not a permitted statement'),
    ('SET standard_conforming_strings = off;', 'not a permitted statement'),
    ("SELECT pg_catalog.pg_read_file('/etc/hostname');", 'not a permitted statement'),
    ("INSERT INTO public.objects VALUES (pg_read_file('/etc/hostname'));", 'not a permitted statement'),
    ("INSERT INTO public.objects SELECT 'a';", 'not a permitted statement'),
    ("INSERT INTO public.objects VALUES ('a'); DROP TABLE public.objects;", 'not a permitted statement'),
    ('CREATE TABLE public.copy AS SELECT 1;', 'not a permitted statement'),
    ("CREATE TABLE public.copy (data) AS SELECT pg_catalog.pg_read_file('/etc/hostname');", 'not a permitted statement'),
    ("CREATE TABLE public.other (a text DEFAULT pg_read_file('/etc/hostname'));", 'not a permitted statement'),
    ('CREATE TABLE public.other (a regclass);', 'not a permitted statement'),
    ('CREATE TABLE public.other (a text, CONSTRAINT c CHECK ((length(pg_read_file(a)) = 1)));', 'not a permitted statement'),
    ("ALTER TABLE public.objects ADD COLUMN a text DEFAULT pg_read_file('/etc/hostname');", 'not a permitted statement'),
    ("ALTER TABLE ONLY public.objects ALTER COLUMN ref TYPE text USING (pg_read_file('/etc/hostname'));", 'not a permitted statement'),
    ('CREATE INDEX i ON public.objects USING btree (lo_import(collection));', 'not a permitted statement'),
    ("CREATE INDEX i ON public.objects USING btree (ref) WHERE (pg_read_file('/etc/hostname') = ''::text);", 'not a permitted statement'),
    ("CREATE TRIGGER t BEFORE DELETE ON public.objects FOR EACH ROW WHEN (pg_read_file('a') = '') "
     'EXECUTE FUNCTION public.aavanam_inserts_only();', 'not a permitted statement'),
    ('CREATE TABLE other.objects (id integer);', 'not a permitted statement'),
    ('CREATE FUNCTION public.other() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END $$;',
     'not a function of the list'),
    ('CREATE TRIGGER t BEFORE DELETE ON public.objects FOR EACH STATEMENT EXECUTE FUNCTION public.other();',
     'not a permitted statement'),
    ("INSERT INTO public.objects VALUES (E'a\\';DROP TABLE public.objects;--');", 'a string with a prefix'),
    ("INSERT INTO public.objects VALUES ('a') /* a comment */;", 'a block comment'),
    ("INSERT INTO public.objects VALUES ('a", 'does not end'),
    ('\\connect other', 'a backslash'),
    ("-- a comment\rSELECT pg_catalog.pg_read_file('/etc/hostname');", 'not a permitted statement'),
    ('CREATE TABLE public.a$b (id integer);', 'a dollar sign'),
    ("INSERT INTO public.objects VALUES (1$$; DROP TABLE public.objects; $$);", 'a dollar sign'),
]


class DumpStatements(unittest.TestCase):
    def test_the_dump_of_release_0_6_0_has_only_permitted_statements(self):
        self.assertEqual(check_spec.dump_problems(DUMP.read_text(encoding='utf-8')), [])

    def test_a_statement_that_is_not_on_the_list_is_refused(self):
        for statement, part in REFUSED:
            with self.subTest(statement=statement):
                problems = check_spec.dump_problems('SET statement_timeout = 0;\n\n' + statement + '\n')
                self.assertEqual(len(problems), 1, problems)
                self.assertIn(part, problems[0])
                self.assertTrue(problems[0].startswith('line 3: '), problems[0])

    def test_a_semicolon_in_a_string_or_a_comment_does_not_end_a_statement(self):
        text = ("-- a comment; DROP TABLE public.objects;\n"
                "INSERT INTO public.objects (id, name) VALUES ('a; DROP TABLE public.objects;', 'it''s', NULL, true, -1.5);\n")
        self.assertEqual(check_spec.dump_problems(text), [])

    def test_the_check_of_a_release_store_reads_the_dump(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder) / 'releases'
            shutil.copytree(RELEASE, root / '0.6.0')
            self.assertEqual(check_spec.check_releases(root), [])
            dump = root / '0.6.0' / 'backend' / 'postgresql.sql'
            text = dump.read_bytes()
            for more in (b"\nCOPY public.objects FROM PROGRAM 'id';\n", b"\n-- a comment\rDROP TABLE public.objects;\n"):
                dump.write_bytes(text + more)
                problems = check_spec.check_releases(root)
                self.assertEqual(len(problems), 1, problems)
                self.assertIn('backend/postgresql.sql: line', problems[0])
                self.assertIn('not a permitted statement', problems[0])


if __name__ == '__main__':
    unittest.main()
