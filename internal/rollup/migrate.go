package rollup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	derrors "github.com/behaviorengineering/polypus/internal/errors"
)

const schemaVersion = 1

// migrateV1 is the bootstrap schema. Later versions MUST be numbered statements
// applied once via schema_migrations, not extra CREATE TABLE IF NOT EXISTS on every open.
const migrateV1 = `
CREATE TABLE IF NOT EXISTS schema_migrations (
	version INTEGER NOT NULL PRIMARY KEY,
	applied_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS daily_rollup (
	day TEXT NOT NULL PRIMARY KEY,
	cheap_count INTEGER NOT NULL DEFAULT 0,
	strong_count INTEGER NOT NULL DEFAULT 0,
	other_count INTEGER NOT NULL DEFAULT 0,
	token_prompt INTEGER NOT NULL DEFAULT 0,
	token_completion INTEGER NOT NULL DEFAULT 0,
	token_total INTEGER NOT NULL DEFAULT 0,
	fail_cloudflare INTEGER NOT NULL DEFAULT 0,
	fail_polypus_breaker INTEGER NOT NULL DEFAULT 0,
	fail_switchyard INTEGER NOT NULL DEFAULT 0,
	fail_leaf INTEGER NOT NULL DEFAULT 0,
	hop_count INTEGER NOT NULL DEFAULT 0,
	hop_sum_ms INTEGER NOT NULL DEFAULT 0,
	hop_max_ms INTEGER NOT NULL DEFAULT 0,
	llm_error_count INTEGER NOT NULL DEFAULT 0,
	trace_count INTEGER NOT NULL DEFAULT 0,
	fail_open_total INTEGER NOT NULL DEFAULT 0
);
`

func applyMigrations(ctx context.Context, db *sql.DB) error {
	const op = "rollup.applyMigrations"
	if _, err := db.ExecContext(ctx, migrateV1); err != nil {
		return derrors.Wrap(err, derrors.CodeInternal, op, "migrate v1")
	}
	var got int
	err := db.QueryRowContext(ctx, `SELECT version FROM schema_migrations WHERE version = ?`, schemaVersion).Scan(&got)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = db.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, datetime('now'))`, schemaVersion)
		if err != nil {
			return derrors.Wrap(err, derrors.CodeInternal, op, "record migration")
		}
		return nil
	}
	if err != nil {
		return derrors.Wrap(err, derrors.CodeInternal, op, "read migration")
	}
	if got != schemaVersion {
		return derrors.New(derrors.CodeInternal, op, fmt.Sprintf("unexpected schema version %d", got))
	}
	return nil
}
