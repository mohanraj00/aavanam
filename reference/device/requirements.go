package device

import (
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// requirementTable is the table of the requirement record of the device file (SGN-DEV-3). A store adds it
// in the transaction that adds its first row (DEV-MIG-5). The output file has no such table.
const requirementTable = `CREATE TABLE IF NOT EXISTS main.requirements (root TEXT NOT NULL, required TEXT NOT NULL,
	PRIMARY KEY (root, required)) WITHOUT ROWID`

// hasRequirements tells if the device file has the table `requirements`. A file with no such table has an
// empty record (DEV-MIG-1, SGN-DEV-3).
func (t deviceTx) hasRequirements() bool {
	var has bool
	err := t.q.QueryRowContext(t.ctx, `SELECT EXISTS (
		SELECT 1 FROM main.sqlite_schema WHERE type = 'table' AND name = 'requirements')`).Scan(&has)
	if err != nil {
		ops.Raise(err)
	}
	return has
}

// Required returns the required roots of the pairs of a root, in ascending order (ops.Requirements,
// SGN-SET-3). `activate_set` reads them in its transaction (DEV-SET-2).
func (t deviceTx) Required(root string) []string {
	if !t.hasRequirements() {
		return nil
	}
	rows, err := t.q.QueryContext(t.ctx, `SELECT required FROM main.requirements WHERE root = ? ORDER BY required`, root)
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

// PutRequired adds the rows of the pairs of an `ok` import, in the transaction of DEV-UPD-1
// (ops.RequirementWriter, SGN-SET-1, SGN-DEV-3). A row that the table has stays one row.
func (t deviceTx) PutRequired(roots, required []string) {
	if len(roots) == 0 || len(required) == 0 {
		return
	}
	t.exec(requirementTable)
	for _, root := range roots {
		for _, r := range required {
			t.exec(`INSERT OR IGNORE INTO main.requirements (root, required) VALUES (?, ?)`, root, r)
		}
	}
}

// DeleteRequired deletes each row of each root of the list, in the transaction of DEV-RMV-1
// (ops.RequirementWriter, SGN-SET-2, SGN-DEV-3). It adds no table.
func (t deviceTx) DeleteRequired(roots []string) {
	if len(roots) == 0 || !t.hasRequirements() {
		return
	}
	t.exec(`DELETE FROM main.requirements WHERE root IN (SELECT value FROM json_each(?))`, string(list(roots)))
}
