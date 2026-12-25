package miglock

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func hasRule(findings []Finding, id string) bool {
	for _, f := range findings {
		if f.RuleID == id {
			return true
		}
	}
	return false
}

func TestParseSQLCommentsQuotesAndDollarBlocks(t *testing.T) {
	sql := `
-- Leading comment with DROP TABLE users; inside
/* Outer /* nested DROP TABLE fake; */ comment */
CREATE FUNCTION bump() RETURNS void AS $fn$
BEGIN
  -- Semicolons inside dollar-quoted body must not split
  PERFORM 1;
  DELETE FROM temp_x;
END;
$fn$ LANGUAGE plpgsql;

SET lock_timeout = '2s';
-- miglock:ignore MIG006
DROP TABLE old_table;
`
	pf := ParseSQL("migrations/010_func.sql", sql, DialectPostgres)
	if len(pf.Statements) != 3 {
		t.Fatalf("expected 3 statements, got %d", len(pf.Statements))
	}
	if !pf.HasLockTimeout {
		t.Fatalf("expected HasLockTimeout=true")
	}
	if !pf.Statements[2].IgnoredRules["MIG006"] {
		t.Fatalf("expected MIG006 ignored on statement 2")
	}

	_, findings := AnalyzeFile(&pf, ScanOptions{Dialect: DialectPostgres})
	if hasRule(findings, "MIG006") || hasRule(findings, "MIG008") {
		t.Fatalf("unexpected findings from comments/dollar-quoted body/ignored stmt: %+v", findings)
	}
}

func TestAllTwelveRulesPositiveAndSafeRewrites(t *testing.T) {
	cases := []struct {
		name    string
		dialect Dialect
		unsafe  string
		safe    string
		ruleID  string
	}{
		{
			name:    "MIG001 non-concurrent index",
			dialect: DialectPostgres,
			unsafe:  "SET lock_timeout = '2s';\nCREATE INDEX idx_u_email ON users(email);",
			safe:    "SET lock_timeout = '2s';\nCREATE INDEX CONCURRENTLY idx_u_email ON users(email);",
			ruleID:  "MIG001",
		},
		{
			name:    "MIG002 concurrent inside explicit tx",
			dialect: DialectPostgres,
			unsafe:  "BEGIN;\nCREATE INDEX CONCURRENTLY idx_u_email ON users(email);\nCOMMIT;",
			safe:    "CREATE INDEX CONCURRENTLY idx_u_email ON users(email);",
			ruleID:  "MIG002",
		},
		{
			name:    "MIG002 concurrent inside Goose default tx",
			dialect: DialectPostgres,
			unsafe:  "-- +goose Up\nCREATE INDEX CONCURRENTLY idx_u_email ON users(email);",
			safe:    "-- +goose Up\n-- +goose NO TRANSACTION\nCREATE INDEX CONCURRENTLY idx_u_email ON users(email);",
			ruleID:  "MIG002",
		},
		{
			name:    "MIG003 add column not null without default",
			dialect: DialectPostgres,
			unsafe:  "SET lock_timeout = '2s';\nALTER TABLE users ADD COLUMN role TEXT NOT NULL;",
			safe:    "SET lock_timeout = '2s';\nALTER TABLE users ADD COLUMN role TEXT NOT NULL DEFAULT 'member';",
			ruleID:  "MIG003",
		},
		{
			name:    "MIG003 add column not null volatile default",
			dialect: DialectPostgres,
			unsafe:  "SET lock_timeout = '2s';\nALTER TABLE users ADD COLUMN token TEXT NOT NULL DEFAULT gen_random_uuid();",
			safe:    "SET lock_timeout = '2s';\nALTER TABLE users ADD COLUMN token TEXT;",
			ruleID:  "MIG003",
		},
		{
			name:    "MIG004 alter column type postgres",
			dialect: DialectPostgres,
			unsafe:  "SET lock_timeout = '2s';\nALTER TABLE invoices ALTER COLUMN amount TYPE NUMERIC(14,2);",
			safe:    "SET lock_timeout = '2s';\nALTER TABLE invoices ADD COLUMN amount_v2 NUMERIC(14,2);",
			ruleID:  "MIG004",
		},
		{
			name:    "MIG004 modify column mysql",
			dialect: DialectMySQL,
			unsafe:  "SET innodb_lock_wait_timeout = 2;\nALTER TABLE invoices MODIFY COLUMN amount DECIMAL(14,2);",
			safe:    "SET innodb_lock_wait_timeout = 2;\nALTER TABLE invoices MODIFY COLUMN amount DECIMAL(14,2), ALGORITHM=INSTANT;",
			ruleID:  "MIG004",
		},
		{
			name:    "MIG005 add foreign key without not valid",
			dialect: DialectPostgres,
			unsafe:  "SET lock_timeout = '2s';\nALTER TABLE orders ADD CONSTRAINT fk_user FOREIGN KEY (user_id) REFERENCES users(id);",
			safe:    "SET lock_timeout = '2s';\nALTER TABLE orders ADD CONSTRAINT fk_user FOREIGN KEY (user_id) REFERENCES users(id) NOT VALID;\nALTER TABLE orders VALIDATE CONSTRAINT fk_user;",
			ruleID:  "MIG005",
		},
		{
			name:    "MIG006 drop column vs drop constraint",
			dialect: DialectPostgres,
			unsafe:  "SET lock_timeout = '2s';\nALTER TABLE users DROP COLUMN legacy;",
			safe:    "SET lock_timeout = '2s';\nALTER TABLE users DROP CONSTRAINT IF EXISTS chk_legacy;",
			ruleID:  "MIG006",
		},
		{
			name:    "MIG007 rename column",
			dialect: DialectPostgres,
			unsafe:  "SET lock_timeout = '2s';\nALTER TABLE users RENAME COLUMN handle TO username;",
			safe:    "SET lock_timeout = '2s';\nALTER TABLE users ADD COLUMN username TEXT;",
			ruleID:  "MIG007",
		},
		{
			name:    "MIG008 unscoped delete/update/truncate",
			dialect: DialectPostgres,
			unsafe:  "DELETE FROM sessions;",
			safe:    "DELETE FROM sessions WHERE expires_at < NOW();",
			ruleID:  "MIG008",
		},
		{
			name:    "MIG009 missing lock_timeout",
			dialect: DialectPostgres,
			unsafe:  "ALTER TABLE users ADD COLUMN bio TEXT;",
			safe:    "SET lock_timeout = '2s';\nALTER TABLE users ADD COLUMN bio TEXT;",
			ruleID:  "MIG009",
		},
		{
			name:    "MIG010 explicit lock table",
			dialect: DialectPostgres,
			unsafe:  "SET lock_timeout = '2s';\nLOCK TABLE users IN ACCESS EXCLUSIVE MODE;",
			safe:    "SET lock_timeout = '2s';\nSELECT 1;",
			ruleID:  "MIG010",
		},
		{
			name:    "MIG011 inline unique constraint without using index",
			dialect: DialectPostgres,
			unsafe:  "SET lock_timeout = '2s';\nALTER TABLE users ADD CONSTRAINT uq_email UNIQUE (email);",
			safe:    "SET lock_timeout = '2s';\nCREATE UNIQUE INDEX CONCURRENTLY uq_email_idx ON users(email);\nALTER TABLE users ADD CONSTRAINT uq_email UNIQUE USING INDEX uq_email_idx;",
			ruleID:  "MIG011",
		},
		{
			name:    "MIG012 varchar and naive timestamp",
			dialect: DialectPostgres,
			unsafe:  "CREATE TABLE events (name VARCHAR(64), occurred_at TIMESTAMP);",
			safe:    "CREATE TABLE events (name TEXT, occurred_at TIMESTAMPTZ);",
			ruleID:  "MIG012",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pfUnsafe := ParseSQL("m.sql", tc.unsafe, tc.dialect)
			_, fUnsafe := AnalyzeFile(&pfUnsafe, ScanOptions{Dialect: tc.dialect})
			if !hasRule(fUnsafe, tc.ruleID) {
				t.Fatalf("expected %s on unsafe SQL, got %+v", tc.ruleID, fUnsafe)
			}

			pfSafe := ParseSQL("m.sql", tc.safe, tc.dialect)
			_, fSafe := AnalyzeFile(&pfSafe, ScanOptions{Dialect: tc.dialect})
			if hasRule(fSafe, tc.ruleID) {
				t.Fatalf("did not expect %s on safe SQL, got %+v", tc.ruleID, fSafe)
			}
		})
	}
}

func TestGooseDownSkippedByDefault(t *testing.T) {
	sql := `
-- +goose Up
SET lock_timeout = '2s';
ALTER TABLE items ADD COLUMN note TEXT;

-- +goose Down
DROP TABLE items;
`
	pf := ParseSQL("001_items.sql", sql, DialectPostgres)
	_, fDefault := AnalyzeFile(&pf, ScanOptions{Dialect: DialectPostgres})
	if hasRule(fDefault, "MIG006") {
		t.Fatalf("expected Down section skipped by default, got %+v", fDefault)
	}

	pf2 := ParseSQL("001_items.sql", sql, DialectPostgres)
	_, fInc := AnalyzeFile(&pf2, ScanOptions{Dialect: DialectPostgres, IncludeDown: true})
	if !hasRule(fInc, "MIG006") {
		t.Fatalf("expected MIG006 when IncludeDown=true, got %+v", fInc)
	}
}

func TestScanDemoAndRenderers(t *testing.T) {
	rep := ScanDemo(ScanOptions{})
	if rep.Summary.FilesScanned != 4 {
		t.Fatalf("expected 4 demo files, got %d", rep.Summary.FilesScanned)
	}
	if rep.Summary.Errors == 0 || rep.Summary.Suppressed == 0 {
		t.Fatalf("expected demo errors and suppressed finding, got %+v", rep.Summary)
	}

	// Verify safe file 003 has 0 findings
	for _, fr := range rep.Files {
		if strings.Contains(fr.Path, "003_safe_zero_downtime.sql") && (fr.Errors+fr.Warnings+fr.Infos) != 0 {
			t.Fatalf("expected 003_safe_zero_downtime.sql to be clean, got %+v", fr)
		}
		if strings.Contains(fr.Path, "004_intentional_cleanup.sql") && (fr.Errors != 0 || fr.Suppressed != 1) {
			t.Fatalf("expected 004_intentional_cleanup.sql suppressed=1 errors=0, got %+v", fr)
		}
	}

	txt := RenderText(rep, false)
	if !strings.Contains(txt, "Safety Score:") || !strings.Contains(txt, "MIG001") {
		t.Fatalf("unexpected text output: %s", txt)
	}

	jOut, err := RenderJSON(rep)
	if err != nil {
		t.Fatalf("RenderJSON error: %v", err)
	}
	var decoded Report
	if err := json.Unmarshal([]byte(jOut), &decoded); err != nil {
		t.Fatalf("invalid JSON output: %v", err)
	}

	md := RenderMarkdown(rep)
	if !strings.Contains(md, "| Severity | Rule |") {
		t.Fatalf("unexpected markdown output: %s", md)
	}

	sarif, err := RenderSARIF(rep)
	if err != nil {
		t.Fatalf("RenderSARIF error: %v", err)
	}
	if !strings.Contains(sarif, `"version": "2.1.0"`) || !strings.Contains(sarif, `"MIG001"`) {
		t.Fatalf("unexpected SARIF output: %s", sarif)
	}

	htmlOut := RenderHTML(rep)
	if !strings.Contains(htmlOut, "<!doctype html>") || !strings.Contains(htmlOut, "MIG001") {
		t.Fatalf("unexpected HTML output")
	}
}

func TestScanGitDiff(t *testing.T) {
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}

	runGit("init", "-q")
	migDir := filepath.Join(dir, "migrations")
	if err := os.MkdirAll(migDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Commit 1: legacy unsafe migration that should NOT be flagged in diff against HEAD~1
	if err := os.WriteFile(filepath.Join(migDir, "001_legacy.sql"), []byte("DROP TABLE legacy;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-qm", "legacy")

	// Commit 2: new safe migration
	if err := os.WriteFile(filepath.Join(migDir, "002_new.sql"), []byte("SET lock_timeout = '2s';\nALTER TABLE orders ADD COLUMN tag TEXT;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-qm", "new safe migration")

	rep, err := ScanGitDiff(dir, "HEAD~1", ScanOptions{})
	if err != nil {
		t.Fatalf("ScanGitDiff failed: %v", err)
	}
	if rep.Summary.FilesScanned != 1 || rep.Summary.Errors != 0 {
		t.Fatalf("expected 1 new clean file in diff, got %+v", rep.Summary)
	}
}
