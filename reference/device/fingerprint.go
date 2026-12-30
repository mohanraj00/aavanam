package device

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
)

// Fingerprint returns a digest of the content of the file of the store: the objects, the bytes, the
// deferred checks, the `meta` row of the active set (DEV-SET-1) and the `meta` rows of the trust state
// (SGN-DEV-1), the requirement record (SGN-DEV-4), and the catalog of the output file (DEV-OUT-4). The read contexts, the import
// records and the derived tables have no effect on it.
// If the store cannot read the file, the text tells the error, and it is not a digest.
func (s *Store) Fingerprint() string {
	var lines []string
	type query struct{ table, sql string }
	queries := []query{
		{"objects", `SELECT ref, kind, canonical FROM main.objects`},
		{"payloads", `SELECT digest, size, data FROM main.payloads`},
		{"deferred", `SELECT digest, ref, x'' FROM main.deferred`},
		{"active_set", `SELECT key, x'', CAST(value AS BLOB) FROM main.meta WHERE key = 'active_set'`},
		{"trust", `SELECT CAST(key AS BLOB), CAST(value AS BLOB), x'' FROM main.meta WHERE key LIKE 'statement\_%' ESCAPE '\'`},
	}
	catalog := []query{
		{"candidates", `SELECT id, snapshot, json_array(hex(collection), hex(policy), hex(expected_head))
			FROM main.candidates`},
		{"conditional_candidates", `SELECT id, snapshot, json_array(hex(collection), hex(policy), hex(expected_head), hex(condition))
			FROM main.conditional_candidates`},
		{"publications", `SELECT candidate, seq, json_array(hex(receipt), hex(activation), hex(collection),
			hex(previous_head), hex(head)) FROM main.publications`},
	}
	var hasRequirements bool // SGN-DEV-4: a file of an earlier version has no such table
	if err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM main.sqlite_schema WHERE type = 'table' AND name = 'requirement_roots')`).
		Scan(&hasRequirements); err != nil {
		return "error: " + err.Error()
	}
	if hasRequirements {
		queries = append(queries,
			query{"requirement_roots", `SELECT CAST(statement AS BLOB), CAST(root AS BLOB), x'' FROM main.requirement_roots`},
			query{"required_roots", `SELECT CAST(statement AS BLOB), CAST(required AS BLOB), x'' FROM main.required_roots`})
	}
	for _, q := range catalog {
		has, err := s.hasCatalogTable(context.Background(), s.db, q.table)
		if err != nil {
			return "error: " + err.Error()
		}
		if has {
			queries = append(queries, q)
		}
	}
	for _, q := range queries {
		rows, err := s.db.Query(q.sql)
		if err != nil {
			return "error: " + err.Error()
		}
		for rows.Next() {
			var a, b, c []byte
			if err := rows.Scan(&a, &b, &c); err != nil {
				rows.Close()
				return "error: " + err.Error()
			}
			sum := sha256.Sum256(c)
			lines = append(lines, fmt.Sprintf("%s:%x:%x:%x", q.table, a, b, sum))
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return "error: " + err.Error()
		}
	}
	sort.Strings(lines)
	h := sha256.New()
	for _, line := range lines {
		h.Write([]byte(line))
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}
