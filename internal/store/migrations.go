package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// migrations is the database schema history. Migration i+1 is recorded in
// schema_version once applied, so this list is frozen: an entry must never
// change or move, and nothing is added to it. New migrations go to
// namedMigrations.
var migrations = []string{
	`CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
	`CREATE TABLE targets (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		kind TEXT NOT NULL,             -- "repo" or "org"
		owner TEXT NOT NULL,
		repo TEXT NOT NULL DEFAULT '',
		installation_id INTEGER NOT NULL DEFAULT 0,
		enabled INTEGER NOT NULL DEFAULT 1,
		min_runners INTEGER NOT NULL DEFAULT 0,
		max_runners INTEGER NOT NULL DEFAULT 4,
		scale_set_name TEXT NOT NULL DEFAULT 'pitlane',
		scale_set_id INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL,
		UNIQUE(kind, owner, repo)
	)`,
	`CREATE TABLE jobs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		target_id INTEGER NOT NULL,
		job_id TEXT NOT NULL UNIQUE,
		run_id INTEGER NOT NULL DEFAULT 0,
		owner TEXT NOT NULL DEFAULT '',
		repo TEXT NOT NULL DEFAULT '',
		workflow_ref TEXT NOT NULL DEFAULT '',
		job_name TEXT NOT NULL DEFAULT '',
		event TEXT NOT NULL DEFAULT '',
		runner_name TEXT NOT NULL DEFAULT '',
		slot INTEGER NOT NULL DEFAULT -1,
		queued_at INTEGER NOT NULL DEFAULT 0,
		started_at INTEGER NOT NULL DEFAULT 0,
		finished_at INTEGER NOT NULL DEFAULT 0,
		result TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE INDEX jobs_queued ON jobs(queued_at DESC)`,
	`CREATE TABLE sessions (token TEXT PRIMARY KEY, login TEXT NOT NULL, expires_at INTEGER NOT NULL)`,
	`ALTER TABLE targets ADD COLUMN strict INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE targets ADD COLUMN max_job_minutes INTEGER NOT NULL DEFAULT 360`,
	// Runners Pitlane registered on GitHub and has not seen removed yet.
	`CREATE TABLE runners (
		runner_id INTEGER PRIMARY KEY,
		target_id INTEGER NOT NULL,
		name TEXT NOT NULL,
		created_at INTEGER NOT NULL
	)`,
	// Sessions now store the SHA-256 of their token: sessions stored with a
	// plaintext token are dropped (their users sign in again).
	`DELETE FROM sessions`,
	// Why the target must run strict ("" = not required or not known yet),
	// and when Pitlane switched it to strict on its own (0 = never).
	`ALTER TABLE targets ADD COLUMN strict_required TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE targets ADD COLUMN strict_forced_at INTEGER NOT NULL DEFAULT 0`,
	// An admin turned strict off on a target that must run strict (1).
	`ALTER TABLE targets ADD COLUMN strict_override INTEGER NOT NULL DEFAULT 0`,
	// Full workflow reference of a job ("owner/repo/.github/workflows/ci.yml@refs/heads/main"),
	// which keeps the branch, tag or pull request the job ran for.
	`ALTER TABLE jobs ADD COLUMN workflow_full_ref TEXT NOT NULL DEFAULT ''`,
	// Resources a job used, from the cgroups of its runner container and of
	// its slot (NULL: not measured). Wall time in milliseconds, memory peaks
	// in bytes, CPU time and pressure stall totals in microseconds.
	`ALTER TABLE jobs ADD COLUMN usage_wall_ms INTEGER`,
	`ALTER TABLE jobs ADD COLUMN runner_mem_peak INTEGER`,
	`ALTER TABLE jobs ADD COLUMN runner_cpu_usec INTEGER`,
	`ALTER TABLE jobs ADD COLUMN runner_cpu_some_usec INTEGER`,
	`ALTER TABLE jobs ADD COLUMN runner_io_full_usec INTEGER`,
	`ALTER TABLE jobs ADD COLUMN runner_mem_full_usec INTEGER`,
	`ALTER TABLE jobs ADD COLUMN slot_mem_peak INTEGER`,
	`ALTER TABLE jobs ADD COLUMN slot_cpu_usec INTEGER`,
	`ALTER TABLE jobs ADD COLUMN slot_cpu_some_usec INTEGER`,
	`ALTER TABLE jobs ADD COLUMN slot_io_full_usec INTEGER`,
	`ALTER TABLE jobs ADD COLUMN slot_mem_full_usec INTEGER`,
	// Users and roles (users.go). Logins compare case-insensitively, like
	// on GitHub.
	`CREATE TABLE users (
		login      TEXT PRIMARY KEY COLLATE NOCASE,
		role       TEXT NOT NULL,
		created_at INTEGER NOT NULL DEFAULT 0,
		created_by TEXT NOT NULL DEFAULT ''
	)`,
	// Every login of the former allow list (the allowed_users setting,
	// comma-separated) becomes an admin: everyone keeps the rights they had.
	`WITH RECURSIVE split(login, rest) AS (
		SELECT '', COALESCE((SELECT value FROM settings WHERE key = 'allowed_users'), '') || ','
		UNION ALL
		SELECT trim(substr(rest, 1, instr(rest, ',') - 1)), substr(rest, instr(rest, ',') + 1) FROM split WHERE rest <> ''
	)
	INSERT OR IGNORE INTO users (login, role, created_at, created_by)
	SELECT ltrim(login, '@'), 'admin', CAST(strftime('%s', 'now') AS INTEGER), 'migration' FROM split WHERE ltrim(login, '@') <> ''`,
	// Organization and team membership rules, checked at sign-in.
	`CREATE TABLE access_rules (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		org        TEXT NOT NULL COLLATE NOCASE,
		team       TEXT NOT NULL DEFAULT '' COLLATE NOCASE,
		role       TEXT NOT NULL,
		created_at INTEGER NOT NULL DEFAULT 0,
		created_by TEXT NOT NULL DEFAULT '',
		UNIQUE (org, team)
	)`,
	// The rules a session's user matched at sign-in ("org" or "org/team").
	`ALTER TABLE sessions ADD COLUMN memberships TEXT NOT NULL DEFAULT ''`,
	// Admin actions.
	`CREATE TABLE audit (
		id      INTEGER PRIMARY KEY AUTOINCREMENT,
		at      INTEGER NOT NULL,
		actor   TEXT NOT NULL,
		action  TEXT NOT NULL,
		subject TEXT NOT NULL DEFAULT '',
		detail  TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE INDEX audit_at ON audit(at DESC, id DESC)`,
	// Indexes for the job history (paginated, newest first, filtered by
	// repository), the runner lookups made for every job and the metrics
	// windows. jobs_recent replaces jobs_queued, which lacked the id tie-break.
	`CREATE INDEX jobs_recent ON jobs(queued_at DESC, id DESC)`,
	`DROP INDEX IF EXISTS jobs_queued`,
	`CREATE INDEX jobs_repo ON jobs(owner COLLATE NOCASE, repo COLLATE NOCASE, queued_at DESC, id DESC)`,
	`CREATE INDEX jobs_runner ON jobs(runner_name)`,
	`CREATE INDEX jobs_started ON jobs(started_at)`,
	`CREATE INDEX jobs_finished ON jobs(finished_at)`,
	// Highest anonymous memory (memory.stat anon) of a job's slot: its
	// memory.peak also counts the page cache (image layers, build contexts).
	`ALTER TABLE jobs ADD COLUMN slot_anon_peak INTEGER`,
	// Memory history of a job, for the admission's prediction.
	`CREATE INDEX jobs_by_name ON jobs(owner, repo, workflow_ref, job_name, id DESC)`,
	// The history is ordered by the queue time, or by the start when GitHub
	// sent none (queued_at = 0), so those jobs do not sink to the bottom.
	`CREATE INDEX jobs_recent2 ON jobs(COALESCE(NULLIF(queued_at, 0), started_at) DESC, id DESC)`,
	`CREATE INDEX jobs_repo2 ON jobs(owner COLLATE NOCASE, repo COLLATE NOCASE, COALESCE(NULLIF(queued_at, 0), started_at) DESC, id DESC)`,
	`DROP INDEX IF EXISTS jobs_recent`,
	`DROP INDEX IF EXISTS jobs_repo`,
}

// A migration with a stable name, recorded in schema_migrations. Unlike the
// numbered list above, order does not matter: at every start, each one the
// database has not recorded is applied, whatever the database already holds.
// Add every new migration here, never to the numbered list.
type namedMigration struct {
	id  string
	sql string
}

var namedMigrations = []namedMigration{
	// v1.5.0 added this column in the middle of the numbered list, so a
	// database upgraded from v1.4 never got it. A database that did get it
	// skips the duplicate column.
	{"20261208_targets_strict_override", `ALTER TABLE targets ADD COLUMN strict_override INTEGER NOT NULL DEFAULT 0`},
}

// migrate applies, in order, the migrations the database has not run yet.
// A database written by a newer Pitlane (more migrations than this binary
// knows) is left as is.
func (s *Store) migrate() error {
	ctx := context.Background()
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_version (v INTEGER NOT NULL)`); err != nil {
		return err
	}
	var applied int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(v), 0) FROM schema_version`).Scan(&applied); err != nil {
		return err
	}
	for i := applied; i < len(migrations); i++ {
		if err := s.applyMigration(ctx, i); err != nil {
			return err
		}
	}
	return s.migrateNamed(ctx)
}

// migrateNamed applies every named migration the database has not recorded.
// Ones recorded by a newer Pitlane that this binary does not know are left.
func (s *Store) migrateNamed(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (id TEXT PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		return err
	}
	for _, m := range namedMigrations {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE id = ?`, m.id).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		err := s.withTx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, m.sql); err != nil && !alreadyAdded(m.sql, err) {
				return fmt.Errorf("migration %s: %w", m.id, err)
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (id, applied_at) VALUES (?, ?)`, m.id, time.Now().Unix())
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// applyMigration runs migrations[i] and records it in one transaction, so a
// migration that fails leaves nothing behind and runs again on next start.
func (s *Store) applyMigration(ctx context.Context, i int) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil && !alreadyAdded(migrations[i], err) {
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO schema_version (v) VALUES (?)`, i+1)
		return err
	})
}

// alreadyAdded reports whether err only says the column an ADD COLUMN
// migration adds is already there.
func alreadyAdded(stmt string, err error) bool {
	return strings.Contains(stmt, "ADD COLUMN") && strings.Contains(err.Error(), "duplicate column name")
}
