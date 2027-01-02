package userpg

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// CleanupFormat names the form of a CleanupReport.
const CleanupFormat = "aavanam/user-cleanup/v1"

// cleanupTables has each table that can have content of a user store or a name of one.
var cleanupTables = []string{"revisions", "requests", "erases", "stores"}

// notReached has each copy of an erased value that CleanUp does not remove.
var notReached = []string{
	"the write-ahead log and its archives",
	"each replica that is late",
	"each earlier backup of the database",
	"the log of the PostgreSQL server",
	"the blocks of the disk that the deleted files used",
}

// CleanupTable is the result of one table that the job wrote again.
type CleanupTable struct {
	Name string `json:"name"`
	// OldRowVersions is the number of old row versions that the new file still has, because a transaction can read them.
	OldRowVersions int64 `json:"old_row_versions"`
}

// CleanupReport is the record of one cleanup. It is for the operator: it does not change the field `cleanup` of a store
// (USR-SEA-10).
type CleanupReport struct {
	Format string `json:"format"`
	// Complete tells that no file of the tables has an old row version of an erase that was committed before Started.
	Complete bool `json:"complete"`
	// Started and Ended are times of the clock of the server.
	Started    time.Time      `json:"started"`
	Ended      *time.Time     `json:"ended"`
	Tables     []CleanupTable `json:"tables"`
	NotReached []string       `json:"not_reached"`
}

// CleanUp writes each table of the user stores again with VACUUM FULL, so its files have no old row version. This is the
// part of the cleanup after an erase that a client of the server can do. It stops each access to a table while it writes the
// table. It waits at most lockWait for the lock of a table: during this time, other calls wait behind it. It applies no
// schema change.
//
// An error before the first table gives a nil report. After an error at a later step, the report has the tables that are
// done, and Complete is false. Each table is a separate step, so a second run is safe.
func CleanUp(ctx context.Context, dsn string, lockWait time.Duration) (*CleanupReport, error) {
	if dsn == "" {
		return nil, errors.New("the PostgreSQL storage needs a DSN")
	}
	if lockWait < time.Millisecond {
		return nil, errors.New("the wait for a lock must be 1 ms or more") // 0 has no limit in PostgreSQL
	}
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("the PostgreSQL configuration is not valid")
	}
	var details []string
	config.ConnConfig.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) {
		if n.Detail != "" {
			details = append(details, n.Detail)
		}
	}
	conn, err := pgx.ConnectConfig(ctx, config.ConnConfig)
	if err != nil {
		return nil, errors.New("PostgreSQL does not answer: " + err.Error())
	}
	defer func() {
		last, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTime)
		defer cancel()
		_ = conn.Close(last)
	}()
	var version int
	if err := conn.QueryRow(ctx, `SELECT coalesce(max(version), 0) FROM aavanam_user.schema_migrations`).Scan(&version); err != nil {
		return nil, fmt.Errorf("the database has no user stores that this role can read: %w", err)
	}
	if version < 1 || version > len(migrations) { // a later version can have a table that this program does not know
		return nil, fmt.Errorf("the user stores have schema version %d, and this program knows 1 to %d", version, len(migrations))
	}
	if _, err := conn.Exec(ctx, fmt.Sprintf(`SET lock_timeout = %d; SET statement_timeout = 0`, lockWait.Milliseconds()),
		pgx.QueryExecModeSimpleProtocol); err != nil {
		return nil, err
	}
	report := &CleanupReport{Format: CleanupFormat, Tables: []CleanupTable{}, NotReached: notReached}
	if err := conn.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&report.Started); err != nil {
		return nil, err
	}
	old := int64(0)
	for _, name := range cleanupTables {
		details = nil
		if _, err := conn.Exec(ctx, `VACUUM (FULL, VERBOSE) aavanam_user.`+name, pgx.QueryExecModeSimpleProtocol); err != nil {
			return report, fmt.Errorf("the table %s: %w", name, err)
		}
		n, err := oldRowVersions(details)
		if err != nil {
			return report, fmt.Errorf("the table %s: %w", name, err)
		}
		report.Tables = append(report.Tables, CleanupTable{Name: name, OldRowVersions: n})
		old += n
	}
	var ended time.Time
	if err := conn.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&ended); err != nil {
		return report, err
	}
	report.Ended, report.Complete = &ended, old == 0
	return report, nil
}

var firstNumber = regexp.MustCompile(`^[^0-9\n]*([0-9]+)[^0-9\n]*(\n|$)`)

// oldRowVersions reads the message of VACUUM (FULL, VERBOSE) for one table. The first line of its detail has one number: the
// dead row versions that the new file keeps. PostgreSQL can translate the text, so only the number counts. If the role has no
// right to do the vacuum, PostgreSQL gives a warning with no detail, and no error. Thus a different form is an error.
func oldRowVersions(details []string) (int64, error) {
	if len(details) == 1 {
		if m := firstNumber.FindStringSubmatch(details[0]); m != nil {
			return strconv.ParseInt(m[1], 10, 64)
		}
	}
	return 0, errors.New("PostgreSQL gave no result of the vacuum. The role must be the owner of the tables, or it must have the right MAINTAIN")
}
