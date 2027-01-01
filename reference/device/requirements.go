package device

import (
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// requirementTables are the two tables of the requirement record of the device file (SGN-DEV-4). A row of
// `requirement_roots` is one root of an entry, and a row of `required_roots` is one required root of an
// entry. A store adds the tables in the transaction that adds their first rows (DEV-MIG-5). The output file
// has no such table.
var requirementTables = []string{
	`CREATE TABLE IF NOT EXISTS main.requirement_roots (statement TEXT NOT NULL, root TEXT NOT NULL,
	PRIMARY KEY (statement, root)) WITHOUT ROWID`,
	`CREATE TABLE IF NOT EXISTS main.required_roots (statement TEXT NOT NULL, required TEXT NOT NULL,
	PRIMARY KEY (statement, required)) WITHOUT ROWID`,
}

// hasRequirements tells if the device file has the tables of the requirement record. A file with no such
// table has an empty record (DEV-MIG-1, SGN-DEV-4).
func (t deviceTx) hasRequirements() bool {
	var has bool
	defer t.diag.Dependency(t.diag.Now())
	err := t.q.QueryRowContext(t.ctx, `SELECT EXISTS (
		SELECT 1 FROM main.sqlite_schema WHERE type = 'table' AND name = 'requirement_roots')`).Scan(&has)
	if err != nil {
		ops.Raise(err)
	}
	return has
}

// Required returns the required roots of the pairs of a root, in ascending order (ops.Requirements,
// SGN-SET-3, SGN-SET-5). `activate_set` reads them in its transaction (DEV-SET-2).
func (t deviceTx) Required(root string) []string {
	if !t.hasRequirements() {
		return nil
	}
	defer t.diag.Dependency(t.diag.Now())
	rows, err := t.q.QueryContext(t.ctx, `SELECT DISTINCT q.required FROM main.requirement_roots r
		JOIN main.required_roots q ON q.statement = r.statement WHERE r.root = ? ORDER BY q.required`, root)
	if err != nil {
		ops.Raise(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var required string
		if err := rows.Scan(&required); err != nil {
			ops.Raise(err)
		}
		out = append(out, required)
	}
	if err := rows.Err(); err != nil {
		ops.Raise(err)
	}
	return out
}

// PutRequired adds the rows of the entry of an `ok` import, in the transaction of DEV-UPD-1
// (ops.RequirementWriter, SGN-SET-5, SGN-DEV-4): one row for each root and one for each required root, not
// one for each pair. A row that a table has stays one row.
func (t deviceTx) PutRequired(statement string, roots, required []string) {
	if len(roots) == 0 || len(required) == 0 {
		return
	}
	for _, table := range requirementTables {
		t.exec(table)
	}
	for _, root := range roots {
		t.exec(`INSERT OR IGNORE INTO main.requirement_roots (statement, root) VALUES (?, ?)`, statement, root)
	}
	for _, r := range required {
		t.exec(`INSERT OR IGNORE INTO main.required_roots (statement, required) VALUES (?, ?)`, statement, r)
	}
}

// DeleteRequired deletes the rows of each root of the list, then the required roots of each entry with no
// root, in the transaction of DEV-RMV-3 (ops.RequirementWriter, SGN-SET-2, SGN-DEV-4). It adds no table.
func (t deviceTx) DeleteRequired(roots []string) {
	if len(roots) == 0 || !t.hasRequirements() {
		return
	}
	t.exec(`DELETE FROM main.requirement_roots WHERE root IN (SELECT value FROM json_each(?))`, string(list(roots)))
	t.exec(`DELETE FROM main.required_roots WHERE statement NOT IN (SELECT statement FROM main.requirement_roots)`)
}
