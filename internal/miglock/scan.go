package miglock

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

var skipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"vendor":       true,
	"dist":         true,
	"build":        true,
	".venv":        true,
	"__pycache__":  true,
	"target":       true,
}

// ScanPath scans a single SQL file or directory tree of SQL migration files.
func ScanPath(target string, opts ScanOptions) (Report, error) {
	info, err := os.Stat(target)
	if err != nil {
		return Report{}, fmt.Errorf("stat %q: %w", target, err)
	}

	var files []string
	if !info.IsDir() {
		files = []string{target}
	} else {
		err = filepath.WalkDir(target, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				name := d.Name()
				if p != target && (skipDirs[name] || strings.HasPrefix(name, ".")) {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.EqualFold(filepath.Ext(d.Name()), ".sql") {
				files = append(files, p)
			}
			return nil
		})
		if err != nil {
			return Report{}, fmt.Errorf("walk %q: %w", target, err)
		}
	}

	sort.Strings(files)
	inputs := make([]fileInput, 0, len(files))
	for _, f := range files {
		b, readErr := os.ReadFile(f)
		if readErr != nil {
			return Report{}, fmt.Errorf("read %q: %w", f, readErr)
		}
		display := f
		if info.IsDir() {
			if rel, relErr := filepath.Rel(target, f); relErr == nil {
				display = filepath.ToSlash(rel)
			}
		} else {
			display = filepath.ToSlash(f)
		}
		inputs = append(inputs, fileInput{Path: display, Content: string(b)})
	}

	return analyzeInputs(target, "check", "", inputs, opts), nil
}

// ScanGitDiff lints only SQL migration files added or modified relative to baseRef.
func ScanGitDiff(repoDir, baseRef string, opts ScanOptions) (Report, error) {
	if baseRef == "" {
		baseRef = "HEAD~1"
	}
	cmd := exec.Command("git", "-C", repoDir, "diff", "--name-only", "--diff-filter=AM", baseRef)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return Report{}, fmt.Errorf("git diff %s: %w (%s)", baseRef, err, strings.TrimSpace(string(out)))
	}

	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	var sqlPaths []string
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if strings.EqualFold(filepath.Ext(l), ".sql") {
			sqlPaths = append(sqlPaths, l)
		}
	}
	sort.Strings(sqlPaths)

	inputs := make([]fileInput, 0, len(sqlPaths))
	for _, rel := range sqlPaths {
		full := filepath.Join(repoDir, filepath.FromSlash(rel))
		b, readErr := os.ReadFile(full)
		if readErr != nil {
			return Report{}, fmt.Errorf("read %q: %w", rel, readErr)
		}
		inputs = append(inputs, fileInput{Path: filepath.ToSlash(rel), Content: string(b)})
	}

	return analyzeInputs(repoDir, "diff", baseRef, inputs, opts), nil
}

// ScanDemo runs miglock on a realistic built-in set of 4 SQL migrations so users
// can explore output formats and rules in 1 second with zero setup.
func ScanDemo(opts ScanOptions) Report {
	inputs := []fileInput{
		{
			Path: "migrations/001_add_users_index.sql",
			Content: `-- +goose Up
-- Unsafe: CONCURRENTLY inside Goose's default transaction, plus missing lock_timeout
CREATE INDEX idx_users_email ON users (email);
CREATE UNIQUE INDEX CONCURRENTLY idx_users_org_slug ON users (org_id, slug);
ALTER TABLE users ADD COLUMN role VARCHAR(32) NOT NULL;
ALTER TABLE users ADD COLUMN created_at TIMESTAMP;

-- +goose Down
DROP INDEX idx_users_email;
`,
		},
		{
			Path: "migrations/002_billing_refactor.sql",
			Content: `-- Breaking changes & table rewrite hazards
ALTER TABLE invoices ALTER COLUMN amount TYPE NUMERIC(14, 2);
ALTER TABLE invoices ADD CONSTRAINT fk_invoices_account FOREIGN KEY (account_id) REFERENCES accounts (id);
ALTER TABLE invoices RENAME COLUMN legacy_ref TO external_ref;
ALTER TABLE invoices DROP COLUMN deprecated_note;
DELETE FROM invoice_cache;
`,
		},
		{
			Path: "migrations/003_safe_zero_downtime.sql",
			Content: `-- +goose Up
-- +goose NO TRANSACTION
SET lock_timeout = '2s';
SET statement_timeout = '30s';

-- Zero-downtime expand step: nullable column + concurrent index + NOT VALID constraint
ALTER TABLE orders ADD COLUMN IF NOT EXISTS region TEXT;
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_orders_region ON orders (region);
ALTER TABLE orders ADD CONSTRAINT chk_orders_total CHECK (total_cents >= 0) NOT VALID;
ALTER TABLE orders VALIDATE CONSTRAINT chk_orders_total;

-- +goose Down
-- +goose NO TRANSACTION
DROP INDEX CONCURRENTLY IF EXISTS idx_orders_region;
`,
		},
		{
			Path: "migrations/004_intentional_cleanup.sql",
			Content: `SET lock_timeout = '2s';
-- Safe after v2.4 stopped referencing old_audit_logs
-- miglock:ignore MIG006
DROP TABLE IF EXISTS old_audit_logs;
`,
		},
	}

	return analyzeInputs("demo://migrations", "demo", "", inputs, opts)
}

type fileInput struct {
	Path    string
	Content string
}

func analyzeInputs(target, mode, baseRef string, inputs []fileInput, opts ScanOptions) Report {
	rep := Report{
		Version:   Version,
		Generated: time.Now().UTC(),
		Target:    target,
		Mode:      mode,
		BaseRef:   baseRef,
		Files:     make([]FileReport, 0, len(inputs)),
		Findings:  []Finding{},
	}

	for _, in := range inputs {
		pf := ParseSQL(in.Path, in.Content, opts.Dialect)
		fr, findings := AnalyzeFile(&pf, opts)
		rep.Files = append(rep.Files, fr)
		rep.Findings = append(rep.Findings, findings...)

		rep.Summary.FilesScanned++
		rep.Summary.Statements += fr.Statements
		rep.Summary.Errors += fr.Errors
		rep.Summary.Warnings += fr.Warnings
		rep.Summary.Infos += fr.Infos
		rep.Summary.Suppressed += fr.Suppressed
	}

	rep.Summary.TotalIssues = len(rep.Findings)
	rep.Summary.Score, rep.Summary.Grade = ComputeGrade(
		rep.Summary.Errors,
		rep.Summary.Warnings,
		rep.Summary.Infos,
	)

	sort.Slice(rep.Findings, func(i, j int) bool {
		if rep.Findings[i].File != rep.Findings[j].File {
			return rep.Findings[i].File < rep.Findings[j].File
		}
		if rep.Findings[i].Line != rep.Findings[j].Line {
			return rep.Findings[i].Line < rep.Findings[j].Line
		}
		return rep.Findings[i].RuleID < rep.Findings[j].RuleID
	})

	return rep
}
