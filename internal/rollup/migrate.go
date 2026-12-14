package rollup

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	derrors "github.com/behaviorengineering/polypus/internal/errors"
)

const schemaVersion = 3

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

var migrateV2Statements = []string{
	`ALTER TABLE daily_rollup ADD COLUMN cost_usd_total REAL NOT NULL DEFAULT 0`,
	`ALTER TABLE daily_rollup ADD COLUMN chain_span_count INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE daily_rollup ADD COLUMN llm_span_count INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE daily_rollup ADD COLUMN batch_span_count INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE daily_rollup ADD COLUMN speech_span_count INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE daily_rollup ADD COLUMN transcription_span_count INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE daily_rollup ADD COLUMN embeddings_span_count INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE daily_rollup ADD COLUMN systemone_span_count INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE daily_rollup ADD COLUMN tool_span_count INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE daily_rollup ADD COLUMN tool_error_count INTEGER NOT NULL DEFAULT 0`,
	`CREATE TABLE IF NOT EXISTS daily_model_cost (day TEXT NOT NULL, model TEXT NOT NULL, cost REAL NOT NULL DEFAULT 0, tokens INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(day, model))`,
	`CREATE TABLE IF NOT EXISTS ingest_cursor (source TEXT NOT NULL PRIMARY KEY, last_end TEXT NOT NULL, last_ok TEXT NOT NULL)`,
}

var migrateV3Statements = []string{
	`ALTER TABLE daily_rollup ADD COLUMN latency_p50_ms REAL NOT NULL DEFAULT 0`,
	`ALTER TABLE daily_rollup ADD COLUMN latency_p90_ms REAL NOT NULL DEFAULT 0`,
	`ALTER TABLE daily_rollup ADD COLUMN latency_p99_ms REAL NOT NULL DEFAULT 0`,
	`ALTER TABLE daily_rollup ADD COLUMN http_429_count INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE daily_rollup ADD COLUMN http_503_count INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE daily_rollup ADD COLUMN intervention_count INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE daily_rollup ADD COLUMN stream_drop_count INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE daily_rollup ADD COLUMN annotation_score_mean REAL NOT NULL DEFAULT 0`,
}

func applyMigrations(ctx context.Context, db *sql.DB) error {
	const op = "rollup.applyMigrations"
	if _, err := db.ExecContext(ctx, migrateV1); err != nil {
		return derrors.Wrap(err, derrors.CodeInternal, op, "migrate v1")
	}
	ver, err := currentSchemaVersion(ctx, db)
	if err != nil {
		return err
	}
	if ver == 0 {
		if _, err := db.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (1, datetime('now'))`); err != nil {
			return derrors.Wrap(err, derrors.CodeInternal, op, "record migration v1")
		}
		ver = 1
	}
	if ver < 2 {
		for _, stmt := range migrateV2Statements {
			if _, err := db.ExecContext(ctx, stmt); err != nil {
				if isSQLiteDuplicateColumn(err) {
					continue
				}
				return derrors.Wrap(err, derrors.CodeInternal, op, "migrate v2").With("stmt", stmt)
			}
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (2, datetime('now'))`); err != nil {
			return derrors.Wrap(err, derrors.CodeInternal, op, "record migration v2")
		}
		ver = 2
	}
	if ver < 3 {
		for _, stmt := range migrateV3Statements {
			if _, err := db.ExecContext(ctx, stmt); err != nil {
				if isSQLiteDuplicateColumn(err) {
					continue
				}
				return derrors.Wrap(err, derrors.CodeInternal, op, "migrate v3").With("stmt", stmt)
			}
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (3, datetime('now'))`); err != nil {
			return derrors.Wrap(err, derrors.CodeInternal, op, "record migration v3")
		}
		ver = 3
	}
	if ver != schemaVersion {
		return derrors.New(derrors.CodeInternal, op, fmt.Sprintf("unexpected schema version %d", ver))
	}
	return nil
}

func currentSchemaVersion(ctx context.Context, db *sql.DB) (int, error) {
	const op = "rollup.currentSchemaVersion"
	var ver int
	err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&ver)
	if err != nil {
		return 0, derrors.Wrap(err, derrors.CodeInternal, op, "read migration")
	}
	return ver, nil
}

func isSQLiteDuplicateColumn(err error) bool {
	return err != nil && strings.Contains(err.Error(), "duplicate column name")
}
