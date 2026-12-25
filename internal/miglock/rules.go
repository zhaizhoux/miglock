package miglock

import (
	"fmt"
	"regexp"
	"strings"
)

// AllRules returns metadata for all 12 built-in migration safety rules.
func AllRules() []RuleInfo {
	return []RuleInfo{
		{
			ID:          "MIG001",
			Name:        "non-concurrent-index",
			Severity:    SeverityError,
			LockLevel:   LockShare,
			Dialects:    []Dialect{DialectPostgres},
			Description: "CREATE/DROP INDEX without CONCURRENTLY blocks concurrent writes on the table.",
			Suggestion:  "Use CREATE [UNIQUE] INDEX CONCURRENTLY (or DROP INDEX CONCURRENTLY) outside a transaction block.",
		},
		{
			ID:          "MIG002",
			Name:        "concurrent-in-transaction",
			Severity:    SeverityError,
			LockLevel:   LockTxConflict,
			Dialects:    []Dialect{DialectPostgres},
			Description: "CONCURRENTLY index/reindex operations cannot run inside a transaction block and will fail at deploy time.",
			Suggestion:  "Remove BEGIN/COMMIT around CONCURRENTLY statements (or add `-- +goose NO TRANSACTION` for Goose migrations).",
		},
		{
			ID:          "MIG003",
			Name:        "add-column-not-null",
			Severity:    SeverityError,
			LockLevel:   LockAccessExclusive,
			Dialects:    []Dialect{DialectPostgres, DialectMySQL, DialectSQLite},
			Description: "Adding a NOT NULL column without a DEFAULT (or with a volatile default) fails on populated tables or rewrites the table under ACCESS EXCLUSIVE lock.",
			Suggestion:  "Add the column nullable first, backfill in batches, then add CHECK (col IS NOT NULL) NOT VALID and VALIDATE CONSTRAINT.",
		},
		{
			ID:          "MIG004",
			Name:        "alter-column-type",
			Severity:    SeverityError,
			LockLevel:   LockAccessExclusive,
			Dialects:    []Dialect{DialectPostgres, DialectMySQL},
			Description: "Changing a column's data type (ALTER COLUMN ... TYPE / MODIFY COLUMN) acquires ACCESS EXCLUSIVE lock and rewrites the table.",
			Suggestion:  "Use expand-and-contract: add a new column, dual-write, backfill in batches, switch reads, then drop the old column later.",
		},
		{
			ID:          "MIG005",
			Name:        "constraint-without-not-valid",
			Severity:    SeverityError,
			LockLevel:   LockAccessExclusive,
			Dialects:    []Dialect{DialectPostgres},
			Description: "Adding a FOREIGN KEY or CHECK constraint without NOT VALID scans the entire table under ACCESS EXCLUSIVE lock.",
			Suggestion:  "Add the constraint with NOT VALID first, then run ALTER TABLE ... VALIDATE CONSTRAINT ... in a separate step.",
		},
		{
			ID:          "MIG006",
			Name:        "destructive-drop",
			Severity:    SeverityError,
			LockLevel:   LockDataLoss,
			Dialects:    []Dialect{DialectPostgres, DialectMySQL, DialectSQLite},
			Description: "DROP TABLE / DROP COLUMN causes irreversible data loss and breaks running app instances during rolling deployments.",
			Suggestion:  "Deploy code that stops reading/writing the column or table first, then drop it in a follow-up migration (annotate with `-- miglock:ignore MIG006` once safe).",
		},
		{
			ID:          "MIG007",
			Name:        "rename-breaks-rolling-deploy",
			Severity:    SeverityError,
			LockLevel:   LockRollingBreak,
			Dialects:    []Dialect{DialectPostgres, DialectMySQL, DialectSQLite},
			Description: "RENAME TABLE / RENAME COLUMN immediately breaks queries from still-running old application pods during rolling deploys.",
			Suggestion:  "Use expand-and-contract (add a new column/view, migrate traffic, drop old column in a later release).",
		},
		{
			ID:          "MIG008",
			Name:        "unscoped-data-mutation",
			Severity:    SeverityError,
			LockLevel:   LockDataLoss,
			Dialects:    []Dialect{DialectPostgres, DialectMySQL, DialectSQLite},
			Description: "TRUNCATE TABLE or DELETE/UPDATE without a WHERE clause wipes or rewrites every row in the table.",
			Suggestion:  "Add an explicit WHERE clause (and batch large backfills) or annotate intentional full-table operations with `-- miglock:ignore MIG008`.",
		},
		{
			ID:          "MIG009",
			Name:        "missing-lock-timeout",
			Severity:    SeverityWarn,
			LockLevel:   LockQueuePileup,
			Dialects:    []Dialect{DialectPostgres, DialectMySQL},
			Description: "Locking DDL (ALTER TABLE / CREATE INDEX) without lock_timeout can queue behind a slow query and stall all subsequent reads and writes.",
			Suggestion:  "Prepend `SET lock_timeout = '2s';` (PostgreSQL) or `SET innodb_lock_wait_timeout = 2;` (MySQL) at the top of the migration.",
		},
		{
			ID:          "MIG010",
			Name:        "explicit-table-lock",
			Severity:    SeverityError,
			LockLevel:   LockAccessExclusive,
			Dialects:    []Dialect{DialectPostgres, DialectMySQL},
			Description: "Explicit LOCK TABLE, VACUUM FULL, or CLUSTER acquires an ACCESS EXCLUSIVE lock blocking all concurrent traffic.",
			Suggestion:  "Avoid LOCK TABLE / VACUUM FULL in online migrations; use pg_repack or incremental maintenance instead.",
		},
		{
			ID:          "MIG011",
			Name:        "unique-constraint-without-index",
			Severity:    SeverityWarn,
			LockLevel:   LockAccessExclusive,
			Dialects:    []Dialect{DialectPostgres},
			Description: "Adding a UNIQUE or PRIMARY KEY constraint inline builds the underlying index under ACCESS EXCLUSIVE lock.",
			Suggestion:  "Build the index first with CREATE UNIQUE INDEX CONCURRENTLY, then attach it with ADD CONSTRAINT ... UNIQUE USING INDEX ...",
		},
		{
			ID:          "MIG012",
			Name:        "schema-hygiene-type",
			Severity:    SeverityInfo,
			LockLevel:   LockHygiene,
			Dialects:    []Dialect{DialectPostgres},
			Description: "VARCHAR(n)/CHAR(n) length limits risk future rewrites, and TIMESTAMP without TIME ZONE causes timezone/DST bugs.",
			Suggestion:  "Prefer TEXT (with CHECK length constraint if needed) and TIMESTAMPTZ (TIMESTAMP WITH TIME ZONE) in PostgreSQL.",
		},
	}
}

var ruleByID = func() map[string]RuleInfo {
	m := make(map[string]RuleInfo)
	for _, r := range AllRules() {
		m[r.ID] = r
	}
	return m
}()

var (
	reCreateIndex      = regexp.MustCompile(`^CREATE\s+(?:UNIQUE\s+)?INDEX\b`)
	reDropIndex        = regexp.MustCompile(`^DROP\s+INDEX\b`)
	reReindex          = regexp.MustCompile(`^REINDEX\b`)
	reAlterTable       = regexp.MustCompile(`^ALTER\s+TABLE\b`)
	reAddColumn        = regexp.MustCompile(`\bADD\s+(?:COLUMN\s+)?(?:IF\s+NOT\s+EXISTS\s+)?`)
	reVolatileDefault  = regexp.MustCompile(`\bDEFAULT\s+[^,;\)]*\b(RANDOM|GEN_RANDOM_UUID|UUID_GENERATE_V[14]|CLOCK_TIMESTAMP|TIMEOFDAY|NEXTVAL)\s*\(`)
	reAlterColType     = regexp.MustCompile(`\bALTER\s+(?:COLUMN\s+)?\S+\s+(?:SET\s+DATA\s+)?TYPE\b`)
	reMySQLModifyCol   = regexp.MustCompile(`\b(MODIFY|CHANGE)\s+(?:COLUMN\s+)?`)
	reAddConstraint    = regexp.MustCompile(`\bADD\s+(?:CONSTRAINT\s+\S+\s+)?(FOREIGN\s+KEY|CHECK)\b`)
	reInlineReferences = regexp.MustCompile(`\bADD\s+(?:COLUMN\s+)?.*\bREFERENCES\b`)
	reAddUniqueOrPK    = regexp.MustCompile(`\bADD\s+(?:CONSTRAINT\s+\S+\s+)?(UNIQUE|PRIMARY\s+KEY)\b`)
	reAlterDrop        = regexp.MustCompile(`\bDROP\s+(?:COLUMN\s+)?(?:IF\s+EXISTS\s+)?([A-Z0-9_"` + "`" + `]+)`)
	reRenameCol        = regexp.MustCompile(`\bRENAME\s+(?:COLUMN\s+)?\S+\s+TO\b`)
	reTruncate         = regexp.MustCompile(`^TRUNCATE\b`)
	reDeleteFrom       = regexp.MustCompile(`^DELETE\s+FROM\b`)
	reUpdateSet        = regexp.MustCompile(`^UPDATE\s+\S+\s+SET\b`)
	reLockTable        = regexp.MustCompile(`^(LOCK\s+TABLES?\b|VACUUM\s+FULL\b|CLUSTER\b)`)
	reVarcharN         = regexp.MustCompile(`\b(VARCHAR|CHARACTER\s+VARYING|CHAR)\s*\(\s*\d+\s*\)`)
	reNaiveTimestamp   = regexp.MustCompile(`\bTIMESTAMP(?:\s*\(\s*\d+\s*\))?\b`)
)

var nonColumnDropKeywords = map[string]bool{
	"CONSTRAINT": true,
	"DEFAULT":    true,
	"NOT":        true,
	"IDENTITY":   true,
	"INDEX":      true,
	"KEY":        true,
	"PRIMARY":    true,
	"FOREIGN":    true,
	"CHECK":      true,
	"PARTITION":  true,
	"EXPRESSION": true,
	"STATISTICS": true,
}

func isAlterDropColumn(upper string) bool {
	if strings.Contains(upper, " DROP COLUMN ") {
		return true
	}
	matches := reAlterDrop.FindAllStringSubmatch(upper, -1)
	for _, m := range matches {
		if len(m) > 1 && !nonColumnDropKeywords[m[1]] {
			return true
		}
	}
	return false
}

// AnalyzeFile runs all enabled migration safety rules on a ParsedFile.
func AnalyzeFile(pf *ParsedFile, opts ScanOptions) (FileReport, []Finding) {
	fr := FileReport{
		Path:      pf.Path,
		Dialect:   pf.Dialect,
		Framework: pf.Framework,
	}

	var findings []Finding
	hasLockingDDL := false
	firstLockingLine := 0
	firstLockingStmt := ""
	firstLockingIgnored := false

	addFinding := func(stmt Statement, ruleID, msg string) {
		if opts.DisabledRule != nil && opts.DisabledRule[ruleID] {
			return
		}
		if stmt.IgnoreAll || stmt.IgnoredRules[ruleID] {
			fr.Suppressed++
			pf.SuppressedCount++
			return
		}
		info := ruleByID[ruleID]
		f := Finding{
			RuleID:     info.ID,
			RuleName:   info.Name,
			Severity:   info.Severity,
			LockLevel:  info.LockLevel,
			File:       pf.Path,
			Line:       stmt.Line,
			Dialect:    pf.Dialect,
			Framework:  pf.Framework,
			Message:    msg,
			Statement:  compactSnippet(stmt.Raw, 120),
			Suggestion: info.Suggestion,
		}
		findings = append(findings, f)
		switch info.Severity {
		case SeverityError:
			fr.Errors++
		case SeverityWarn:
			fr.Warnings++
		case SeverityInfo:
			fr.Infos++
		}
		if lockRank(info.LockLevel) > lockRank(fr.HighestLock) {
			fr.HighestLock = info.LockLevel
		}
	}

	for _, stmt := range pf.Statements {
		if stmt.IsDown && !opts.IncludeDown {
			continue
		}
		fr.Statements++
		pf.ActiveStatements++

		u := stmt.Normalized

		// Track whether this migration performs locking DDL for MIG009.
		isAlter := reAlterTable.MatchString(u)
		isCreateIdx := reCreateIndex.MatchString(u)
		isDropIdx := reDropIndex.MatchString(u)
		isReindex := reReindex.MatchString(u)
		isConcurrent := strings.Contains(u, "CONCURRENTLY")

		if (isAlter || (isCreateIdx && !isConcurrent) || (isDropIdx && !isConcurrent)) && !hasLockingDDL {
			hasLockingDDL = true
			firstLockingLine = stmt.Line
			firstLockingStmt = stmt.Raw
			firstLockingIgnored = stmt.IgnoreAll || stmt.IgnoredRules["MIG009"]
		}

		// MIG001: CREATE/DROP INDEX without CONCURRENTLY (Postgres)
		if pf.Dialect == DialectPostgres {
			if isCreateIdx && !isConcurrent {
				addFinding(stmt, "MIG001", "CREATE INDEX without CONCURRENTLY acquires a SHARE lock, blocking writes during index build.")
			} else if isDropIdx && !isConcurrent {
				addFinding(stmt, "MIG001", "DROP INDEX without CONCURRENTLY acquires an ACCESS EXCLUSIVE lock on the table.")
			}
		}

		// MIG002: CONCURRENTLY inside a transaction block (Postgres)
		if pf.Dialect == DialectPostgres && (isCreateIdx || isDropIdx || isReindex) && isConcurrent && stmt.InTransaction {
			msg := "CONCURRENTLY cannot run inside a transaction block and will fail at execution time."
			if pf.Framework == FrameworkGoose && !pf.GooseNoTx {
				msg = "Goose wraps migrations in a transaction by default; CONCURRENTLY will fail without `-- +goose NO TRANSACTION`."
			}
			addFinding(stmt, "MIG002", msg)
		}

		// ALTER TABLE checks
		if isAlter {
			// MIG003: ADD COLUMN ... NOT NULL without DEFAULT (or volatile default)
			if reAddColumn.MatchString(u) && strings.Contains(u, "NOT NULL") {
				hasDefault := strings.Contains(u, " DEFAULT ") || strings.Contains(u, " GENERATED ")
				if !hasDefault {
					addFinding(stmt, "MIG003", "ALTER TABLE ADD COLUMN ... NOT NULL without DEFAULT fails on non-empty tables and locks the table.")
				} else if pf.Dialect == DialectPostgres && reVolatileDefault.MatchString(u) {
					addFinding(stmt, "MIG003", "ADD COLUMN ... NOT NULL with a volatile DEFAULT forces a full table rewrite under ACCESS EXCLUSIVE lock.")
				}
			}

			// MIG004: ALTER COLUMN ... TYPE / MODIFY COLUMN
			if pf.Dialect == DialectPostgres && reAlterColType.MatchString(u) {
				addFinding(stmt, "MIG004", "ALTER COLUMN ... TYPE rewrites the table under ACCESS EXCLUSIVE lock, blocking all reads and writes.")
			}
			if pf.Dialect == DialectMySQL && reMySQLModifyCol.MatchString(u) && !strings.Contains(u, "ALGORITHM=INSTANT") {
				addFinding(stmt, "MIG004", "MODIFY/CHANGE COLUMN may trigger a blocking table copy in MySQL unless ALGORITHM=INSTANT is verified.")
			}

			// MIG005: ADD CONSTRAINT FOREIGN KEY / CHECK without NOT VALID (Postgres)
			if pf.Dialect == DialectPostgres && !strings.Contains(u, "NOT VALID") {
				if m := reAddConstraint.FindStringSubmatch(u); len(m) > 1 {
					addFinding(stmt, "MIG005", fmt.Sprintf("ADD CONSTRAINT %s without NOT VALID scans the full table under ACCESS EXCLUSIVE lock.", m[1]))
				} else if reInlineReferences.MatchString(u) {
					addFinding(stmt, "MIG005", "ADD COLUMN ... REFERENCES creates a foreign key synchronously under ACCESS EXCLUSIVE lock without NOT VALID.")
				}
			}

			// MIG006: ALTER TABLE ... DROP COLUMN
			if isAlterDropColumn(u) {
				addFinding(stmt, "MIG006", "DROP COLUMN causes irreversible data loss and breaks running app pods during rolling deploys.")
			}

			// MIG007: RENAME COLUMN / RENAME TO
			if reRenameCol.MatchString(u) {
				addFinding(stmt, "MIG007", "RENAME COLUMN breaks queries from currently running application instances during rolling deploys.")
			} else if strings.Contains(u, " RENAME TO ") {
				addFinding(stmt, "MIG007", "RENAME TABLE breaks queries from currently running application instances during rolling deploys.")
			}

			// MIG011: ADD CONSTRAINT UNIQUE / PRIMARY KEY without USING INDEX (Postgres)
			if pf.Dialect == DialectPostgres && reAddUniqueOrPK.MatchString(u) && !strings.Contains(u, "USING INDEX") {
				addFinding(stmt, "MIG011", "Adding UNIQUE / PRIMARY KEY inline builds an index under ACCESS EXCLUSIVE lock; pre-create with CONCURRENTLY + USING INDEX.")
			}
		}

		// MIG006: DROP TABLE
		if strings.HasPrefix(u, "DROP TABLE ") {
			addFinding(stmt, "MIG006", "DROP TABLE causes irreversible data loss and breaks running application pods referencing this table.")
		}

		// MIG007: MySQL top-level RENAME TABLE
		if strings.HasPrefix(u, "RENAME TABLE ") {
			addFinding(stmt, "MIG007", "RENAME TABLE breaks queries from currently running application instances during rolling deploys.")
		}

		// MIG008: TRUNCATE or DELETE/UPDATE without WHERE
		if reTruncate.MatchString(u) {
			addFinding(stmt, "MIG008", "TRUNCATE TABLE wipes all rows and acquires ACCESS EXCLUSIVE lock.")
		} else if reDeleteFrom.MatchString(u) && !strings.Contains(u, " WHERE ") {
			addFinding(stmt, "MIG008", "DELETE FROM without a WHERE clause deletes every row in the table.")
		} else if reUpdateSet.MatchString(u) && !strings.Contains(u, " WHERE ") {
			addFinding(stmt, "MIG008", "UPDATE without a WHERE clause rewrites every row in the table.")
		}

		// MIG010: Explicit LOCK TABLE / VACUUM FULL / CLUSTER
		if (pf.Dialect == DialectPostgres || pf.Dialect == DialectMySQL) && reLockTable.MatchString(u) {
			addFinding(stmt, "MIG010", "Explicit table lock (LOCK TABLE / VACUUM FULL / CLUSTER) blocks concurrent production traffic.")
		}

		// MIG012: Postgres schema hygiene (VARCHAR(N) / naive TIMESTAMP)
		if pf.Dialect == DialectPostgres && (strings.HasPrefix(u, "CREATE TABLE ") || isAlter) {
			if reVarcharN.MatchString(u) {
				addFinding(stmt, "MIG012", "VARCHAR(n)/CHAR(n) has no performance advantage over TEXT in PostgreSQL and makes future length increases harder.")
			} else if reNaiveTimestamp.MatchString(u) && !strings.Contains(u, "WITH TIME ZONE") && !strings.Contains(u, "TIMESTAMPTZ") {
				addFinding(stmt, "MIG012", "TIMESTAMP without TIME ZONE loses timezone context across DST/regions; prefer TIMESTAMPTZ.")
			}
		}
	}

	// MIG009: Missing lock_timeout for locking DDL migrations (Postgres / MySQL)
	if hasLockingDDL && !pf.HasLockTimeout && (pf.Dialect == DialectPostgres || pf.Dialect == DialectMySQL) {
		synth := Statement{
			Raw:          firstLockingStmt,
			Line:         firstLockingLine,
			IgnoreAll:    firstLockingIgnored,
			IgnoredRules: map[string]bool{},
		}
		if pf.Dialect == DialectPostgres {
			addFinding(synth, "MIG009", "Migration runs locking DDL without `SET lock_timeout`; a long query can trigger a lock-queue pileup outage.")
		} else {
			addFinding(synth, "MIG009", "Migration runs locking DDL without `SET innodb_lock_wait_timeout`; blocked DDL can stall production traffic.")
		}
	}

	return fr, findings
}

func lockRank(l LockLevel) int {
	switch l {
	case LockDataLoss:
		return 7
	case LockAccessExclusive:
		return 6
	case LockTxConflict:
		return 5
	case LockRollingBreak:
		return 4
	case LockShare:
		return 3
	case LockQueuePileup:
		return 2
	case LockHygiene:
		return 1
	default:
		return 0
	}
}

func compactSnippet(raw string, maxLen int) string {
	fields := strings.Fields(raw)
	joined := strings.Join(fields, " ")
	if len(joined) <= maxLen {
		return joined
	}
	if maxLen <= 3 {
		return joined[:maxLen]
	}
	return joined[:maxLen-3] + "..."
}

// ComputeGrade returns a 0..100 safety score and letter grade from finding counts.
func ComputeGrade(errorsCount, warningsCount, infosCount int) (int, string) {
	score := 100 - errorsCount*15 - warningsCount*5 - infosCount*1
	if score < 0 {
		score = 0
	}
	switch {
	case score == 100:
		return score, "A+"
	case score >= 90:
		return score, "A"
	case score >= 80:
		return score, "B"
	case score >= 65:
		return score, "C"
	case score >= 45:
		return score, "D"
	default:
		return score, "F"
	}
}
