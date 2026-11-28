package conformance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The dump of the release store 0.6.0 has only permitted statements (fixtures/README.md, issue #179).
func TestCheckDumpPermitsTheRelease060Dump(t *testing.T) {
	dump, err := os.ReadFile(filepath.Join("..", "..", "fixtures", "releases", "0.6.0", "backend", "postgresql.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckDump(string(dump)); err != nil {
		t.Error(err)
	}
}

// Each statement is not on the list. tests/test_release_dump.py has the same cases for tools/check_spec.py.
func TestCheckDumpRefusesAStatementThatIsNotOnTheList(t *testing.T) {
	cases := []struct{ statement, part string }{
		{"COPY public.objects FROM PROGRAM 'id';", "not a permitted statement"},
		{"CREATE EXTENSION plpgsql;", "not a permitted statement"},
		{"DO $$ BEGIN PERFORM pg_read_file('/etc/hostname'); END $$;", "not a permitted statement"},
		{"DROP TABLE public.objects;", "not a permitted statement"},
		{"SET session_preload_libraries = 'example';", "not a permitted statement"},
		{"SET standard_conforming_strings = off;", "not a permitted statement"},
		{"SELECT pg_catalog.pg_read_file('/etc/hostname');", "not a permitted statement"},
		{"INSERT INTO public.objects VALUES (pg_read_file('/etc/hostname'));", "not a permitted statement"},
		{"INSERT INTO public.objects SELECT 'a';", "not a permitted statement"},
		{"INSERT INTO public.objects VALUES ('a'); DROP TABLE public.objects;", "not a permitted statement"},
		{"CREATE TABLE public.copy AS SELECT 1;", "not a permitted statement"},
		{"CREATE TABLE public.copy (data) AS SELECT pg_catalog.pg_read_file('/etc/hostname');", "not a permitted statement"},
		{"CREATE TABLE public.other (a text DEFAULT pg_read_file('/etc/hostname'));", "not a permitted statement"},
		{"CREATE TABLE public.other (a regclass);", "not a permitted statement"},
		{"CREATE TABLE public.other (a text, CONSTRAINT c CHECK ((length(pg_read_file(a)) = 1)));", "not a permitted statement"},
		{"ALTER TABLE public.objects ADD COLUMN a text DEFAULT pg_read_file('/etc/hostname');", "not a permitted statement"},
		{"ALTER TABLE ONLY public.objects ALTER COLUMN ref TYPE text USING (pg_read_file('/etc/hostname'));", "not a permitted statement"},
		{"CREATE INDEX i ON public.objects USING btree (lo_import(collection));", "not a permitted statement"},
		{"CREATE INDEX i ON public.objects USING btree (ref) WHERE (pg_read_file('/etc/hostname') = ''::text);", "not a permitted statement"},
		{"CREATE TRIGGER t BEFORE DELETE ON public.objects FOR EACH ROW WHEN (pg_read_file('a') = '') EXECUTE FUNCTION public.aavanam_inserts_only();", "not a permitted statement"},
		{"CREATE TABLE other.objects (id integer);", "not a permitted statement"},
		{"CREATE FUNCTION public.other() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END $$;", "not a function of the list"},
		{"CREATE TRIGGER t BEFORE DELETE ON public.objects FOR EACH STATEMENT EXECUTE FUNCTION public.other();", "not a permitted statement"},
		{`INSERT INTO public.objects VALUES (E'a\';DROP TABLE public.objects;--');`, "a string with a prefix"},
		{"INSERT INTO public.objects VALUES ('a') /* a comment */;", "a block comment"},
		{"INSERT INTO public.objects VALUES ('a", "does not end"},
		{`\connect other`, "a backslash"},
		{"-- a comment\rSELECT pg_catalog.pg_read_file('/etc/hostname');", "not a permitted statement"},
		{"CREATE TABLE public.a$b (id integer);", "a dollar sign"},
		{"INSERT INTO public.objects VALUES (1$$; DROP TABLE public.objects; $$);", "a dollar sign"},
	}
	for _, c := range cases {
		err := CheckDump("SET statement_timeout = 0;\n\n" + c.statement + "\n")
		if err == nil || !strings.HasPrefix(err.Error(), "line 3: ") || !strings.Contains(err.Error(), c.part) {
			t.Errorf("%s: %v, want a problem at line 3 with %q", c.statement, err, c.part)
		}
	}
}

func TestCheckDumpReadsAStringAndACommentAsOnePart(t *testing.T) {
	text := "-- a comment; DROP TABLE public.objects;\n" +
		"INSERT INTO public.objects (id, name) VALUES ('a; DROP TABLE public.objects;', 'it''s', NULL, true, -1.5);\n"
	if err := CheckDump(text); err != nil {
		t.Error(err)
	}
}
