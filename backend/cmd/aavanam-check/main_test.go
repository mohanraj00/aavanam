package main

import (
	"bytes"
	"strings"
	"testing"
)

// A request that the command cannot run gives exit status 2 and no report. These cases need no database.
func TestUsage(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
		dsn  string
		want string
	}{
		{"two bounds", []string{"--collection", "a", "--section", "evidence"}, "postgres://x", "one bound"},
		{"an argument", []string{"store"}, "postgres://x", "takes no argument"},
		{"an unknown flag", []string{"--repair"}, "postgres://x", "flag provided but not defined"},
		{"a deadline less than 0", []string{"--deadline", "-1s"}, "postgres://x", "less than 0"},
		{"no DSN", nil, "", "needs a DSN"},
		{"a DSN that is not valid", nil, "postgres://%zz", "configuration is not valid"},
	} {
		var stdout, stderr bytes.Buffer
		if status := run(c.args, c.dsn, &stdout, &stderr); status != 2 {
			t.Errorf("%s: the exit status is %d, not 2", c.name, status)
		}
		if stdout.Len() != 0 || !strings.Contains(stderr.String(), c.want) {
			t.Errorf("%s: the output is %q and the message is %q", c.name, stdout.String(), stderr.String())
		}
		if strings.Contains(stderr.String(), "postgres://") {
			t.Errorf("%s: the message has the DSN: %q", c.name, stderr.String())
		}
	}
}
