package conformance

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
)

// The permitted statements of the PostgreSQL dump of a release store (fixtures/README.md, "Release stores").
// A program that loads the dump runs each statement, so the list permits only the full statement forms that the
// dump program writes for the tables and rows of the backend schema. A skeleton is a statement with ” for each string, "" for each quoted name and
// $$ for each dollar-quoted string. tools/check_spec.py has the same list.
const (
	dumpName  = `[a-z_][a-z0-9_]*`
	dumpValue = `(?:''|NULL|true|false|-?[0-9]+(?:\.[0-9]+)?(?:e[+-]?[0-9]+)?)`
	dumpSpace = " \t\r\n\f\v"
)

var dumpSet = map[string]bool{
	"SET statement_timeout = 0": true, "SET lock_timeout = 0": true, "SET idle_in_transaction_session_timeout = 0": true,
	"SET transaction_timeout = 0": true, "SET client_encoding = 'UTF8'": true, "SET standard_conforming_strings = on": true,
	"SELECT pg_catalog.set_config('search_path', '', false)": true, "SET check_function_bodies = false": true,
	"SET xmloption = content": true, "SET client_min_messages = warning": true, "SET row_security = off": true,
	"SET default_tablespace = ''": true, "SET default_table_access_method = heap": true,
}

var dumpTextForms = []*regexp.Regexp{
	regexp.MustCompile(`^SELECT pg_catalog\.setval\('public\.` + dumpName + `', [0-9]+, (?:true|false)\)$`),
}

const (
	dumpColumn = `(?:` + dumpName + `|"")`
	dumpType   = `(?:bigint|bytea|integer|text|timestamp with time zone)(?:\[\])?`
	// A part of a table definition: a column, or a check of the length of one column.
	dumpItem = `(?:` + dumpColumn + ` ` + dumpType + `(?: DEFAULT now\(\))?(?: NOT NULL)?(?: COLLATE pg_catalog\."")?` +
		`|CONSTRAINT ` + dumpName + ` CHECK \(\(octet_length\(` + dumpName + `\) = [0-9]+\)\))`
	dumpKey   = `(?:` + dumpName + `|sha256\(` + dumpName + `\))` // a part of an index key
	dumpEvent = `(?:INSERT|UPDATE|DELETE|TRUNCATE)`
)

// Each form is the full statement. No form permits a query, and a form permits a function call only by name.
var dumpForms = []*regexp.Regexp{
	regexp.MustCompile(`^INSERT INTO public\.` + dumpName + ` (?:\(` + dumpName + `(?:, ` + dumpName + `)*\) )?(?:OVERRIDING SYSTEM VALUE )?VALUES \(` + dumpValue + `(?:, ` + dumpValue + `)*\)$`),
	regexp.MustCompile(`^CREATE TABLE public\.` + dumpName + ` \( ?` + dumpItem + `(?:, ` + dumpItem + `)* ?\)$`),
	regexp.MustCompile(`^CREATE (?:UNIQUE )?INDEX ` + dumpName + ` ON public\.` + dumpName + ` USING btree \(` + dumpKey + `(?:, ` + dumpKey + `)*\)(?: WHERE \(` + dumpName + ` = ''::text\))?$`),
	regexp.MustCompile(`^ALTER TABLE ONLY public\.` + dumpName + ` ADD CONSTRAINT ` + dumpName + ` (?:PRIMARY KEY|UNIQUE) \(` + dumpName + `(?:, ` + dumpName + `)*\)$`),
	regexp.MustCompile(`^ALTER TABLE ONLY public\.` + dumpName + ` ALTER COLUMN ` + dumpName + ` SET STORAGE (?:PLAIN|MAIN|EXTERNAL|EXTENDED)$`),
	regexp.MustCompile(`^ALTER TABLE public\.` + dumpName + ` ALTER COLUMN ` + dumpName + ` ADD GENERATED ALWAYS AS IDENTITY ` +
		`\( ?SEQUENCE NAME public\.` + dumpName + ` START WITH [0-9]+ INCREMENT BY [0-9]+ NO MINVALUE NO MAXVALUE CACHE [0-9]+ ?\)$`),
	regexp.MustCompile(`^CREATE TRIGGER ` + dumpName + ` BEFORE ` + dumpEvent + `(?: OR ` + dumpEvent + `)* ON public\.` + dumpName + ` FOR EACH (?:ROW|STATEMENT) ` +
		`EXECUTE FUNCTION public\.(?:aavanam_inserts_only|aavanam_removal_only)\(\)$`),
}

// A function body can run each statement type. Thus a function is permitted only if the SHA-256 digest of its
// statement is on this list: the two trigger functions of the backend schema, which only raise an exception.
var dumpFunctions = map[string]bool{
	"b0340c96468d0bc5a9eb17bfef88671927356bbffc00cd4ff9d3dcc512cc7a58": true,
	"f2985dd4459697efef17d4e29d4f828aae8f0775ffe28a014890f88cecdf3b78": true,
}

type dumpStatement struct {
	line          int
	raw, skeleton string
}

func dumpWord(c byte) bool {
	return c == '_' || c >= 0x80 || c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
}

// dumpTag returns the opening tag of a dollar-quoted string at the start of text, or "".
func dumpTag(text string) string {
	for i := 1; i < len(text); i++ {
		c := text[i]
		if c == '$' {
			return text[:i+1]
		}
		letter := c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
		if !letter && !(i > 1 && c >= '0' && c <= '9') {
			return ""
		}
	}
	return ""
}

// flat replaces each run of white space with one space.
func flat(text string) string {
	return strings.Join(strings.FieldsFunc(text, func(r rune) bool { return r < 0x80 && strings.ContainsRune(dumpSpace, r) }), " ")
}

// dumpStatements splits a dump into its statements. It gives an error for text that it cannot split with
// certainty.
func dumpStatements(text string) ([]dumpStatement, error) {
	var statements []dumpStatement
	var raw, skeleton strings.Builder
	line, start := 1, 0
	for i := 0; i < len(text); {
		c := text[i]
		switch {
		case strings.HasPrefix(text[i:], "--"): // a comment to the end of the line: PostgreSQL ends it at \n or at \r
			end := strings.IndexAny(text[i:], "\r\n")
			if end < 0 {
				i = len(text)
			} else {
				i += end
			}
		case strings.IndexByte(dumpSpace, c) >= 0:
			if c == '\n' {
				line++
			}
			raw.WriteByte(c)
			skeleton.WriteByte(' ')
			i++
		case strings.HasPrefix(text[i:], "/*"):
			return nil, fmt.Errorf("line %d: a block comment is not permitted", line)
		case c == '\\':
			return nil, fmt.Errorf("line %d: a backslash outside a string is not permitted", line)
		case c == ';':
			if start != 0 {
				statements = append(statements, dumpStatement{start, strings.Trim(raw.String(), dumpSpace), flat(skeleton.String())})
			}
			raw.Reset()
			skeleton.Reset()
			start = 0
			i++
		default:
			if start == 0 {
				start = line
			}
			end, mark := i+1, string(c)
			tag := ""
			if c == '$' && !(i > 0 && dumpWord(text[i-1])) {
				tag = dumpTag(text[i:])
			}
			switch {
			case c == '\'' || c == '"':
				if c == '\'' && i > 0 && (dumpWord(text[i-1]) || text[i-1] == '&' || text[i-1] == '$') {
					return nil, fmt.Errorf("line %d: a string with a prefix is not permitted", line)
				}
				for {
					next := strings.IndexByte(text[end:], c)
					if next < 0 {
						return nil, fmt.Errorf("line %d: a string does not end", line)
					}
					end += next
					if end+1 >= len(text) || text[end+1] != c {
						break
					}
					end += 2
				}
				end, mark = end+1, string(c)+string(c)
			case tag != "":
				next := strings.Index(text[i+len(tag):], tag)
				if next < 0 {
					return nil, fmt.Errorf("line %d: a dollar-quoted string does not end", line)
				}
				end, mark = i+len(tag)+next+len(tag), "$$"
			case c == '$':
				return nil, fmt.Errorf("line %d: a dollar sign outside a string is not permitted", line)
			}
			raw.WriteString(text[i:end])
			skeleton.WriteString(mark)
			line += strings.Count(text[i:end], "\n")
			i = end
		}
	}
	if start != 0 {
		return nil, fmt.Errorf("line %d: the last statement does not end", start)
	}
	return statements, nil
}

func short(text string) string {
	if len(text) > 60 {
		return text[:60]
	}
	return text
}

// CheckDump gives an error for the first statement of the PostgreSQL dump of a release store that is not on the
// list of permitted statements. A program calls it before it loads the dump. The check reads a backslash in a
// string as a usual character, so the program also sets standard_conforming_strings to on for its connection.
func CheckDump(text string) error {
	statements, err := dumpStatements(text)
	if err != nil {
		return err
	}
	for _, s := range statements {
		if strings.HasPrefix(s.skeleton, "CREATE FUNCTION ") {
			sum := sha256.Sum256([]byte(s.raw))
			if !dumpFunctions[hex.EncodeToString(sum[:])] {
				return fmt.Errorf("line %d: not a function of the list: %s", s.line, short(s.skeleton))
			}
			continue
		}
		text, permitted := flat(s.raw), false
		if dumpSet[text] {
			permitted = true
		}
		for _, form := range dumpTextForms {
			permitted = permitted || form.MatchString(text)
		}
		for _, form := range dumpForms {
			permitted = permitted || form.MatchString(s.skeleton)
		}
		if !permitted {
			return fmt.Errorf("line %d: not a permitted statement: %s", s.line, short(s.skeleton))
		}
	}
	return nil
}
