# miglock

**Zero-dependency SQL migration safety & lock-risk linter for zero-downtime deployments.**

[![CI](https://github.com/zhaizhoux/miglock/actions/workflows/ci.yml/badge.svg)](https://github.com/zhaizhoux/miglock/actions/workflows/ci.yml)
[![Go Version](https://img.shields.io/badge/Go-1.22%2B-00ADD8?logo=go)](https://go.dev/)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](LICENSE)

[English](README.md) | [简体中文](README_CN.md)

`miglock` statically analyzes SQL migration files (`PostgreSQL`, `MySQL`, `SQLite`) and catches table-locking DDL, rolling-deploy breaks, transaction conflicts (`CONCURRENTLY` inside a transaction or Goose default tx), missing `lock_timeout`, and destructive data mutations **before** they hit production — with zero database connection and zero external dependencies.

---

## Core Features

- **12 Production Lock & Safety Rules (`MIG001`–`MIG012`)**: Detects non-concurrent indexes, `CONCURRENTLY`-in-transaction traps, `ADD COLUMN NOT NULL`, `ALTER COLUMN TYPE`, `FOREIGN KEY` / `CHECK` without `NOT VALID`, `DROP`/`RENAME` rolling-deploy breaks, missing `lock_timeout`, and unscoped `DELETE`/`UPDATE`/`TRUNCATE`.
- **Framework-Aware SQL Lexer**: Natively understands **Goose** (`-- +goose Up`, `-- +goose Down`, `-- +goose NO TRANSACTION`, `StatementBegin`/`StatementEnd`), **Atlas**, **Flyway**, **golang-migrate**, **Prisma**, and plain SQL — including PostgreSQL `$tag$...$tag$` dollar-quoted blocks and nested `/* ... */` comments.
- **Git Diff Mode (`miglock diff`)**: Lints only newly added or modified `.sql` migrations compared against any Git ref (e.g. `origin/main`), so legacy migrations never block PRs.
- **CI-Ready Outputs**: Emits human-readable ANSI terminal output, `json`, `markdown` (PR comments), `sarif` (GitHub Code Scanning), and standalone interactive `--html` reports.
- **Inline Suppression & Zero Dependencies**: Single pure-Go binary using only the standard library; supports `-- miglock:ignore MIG006` annotations for intentional cleanup migrations.

---

## Quick Start

### Install (one command)

```bash
go install github.com/zhaizhoux/miglock/cmd/miglock@latest
```

### Try instantly with zero setup

```bash
miglock check --demo
```

### Lint a migrations directory or PR diff

```bash
# Lint all SQL migrations in a directory
miglock check ./migrations

# Lint only migrations changed since origin/main (ideal for CI)
miglock diff origin/main

# Generate GitHub Code Scanning SARIF or standalone HTML report
miglock check ./migrations --format sarif > miglock.sarif
miglock check ./migrations --html report.html
```

---

## Example Output (`miglock check --demo --no-color`)

```text
miglock v0.1.0  (demo: demo://migrations)
Safety Score: 0/100 (F)  |  Files: 4  |  Statements: 17  |  Issues: 8 error, 2 warn, 2 info  |  Suppressed: 1

FILES
  FAIL  migrations/001_add_users_index.sql          postgres/goose  (4 stmts, 3 err, 1 warn, 2 info)  [ACCESS EXCLUSIVE]
  FAIL  migrations/002_billing_refactor.sql         postgres/sql  (5 stmts, 5 err, 1 warn, 0 info)  [DATA LOSS]
  PASS  migrations/003_safe_zero_downtime.sql       postgres/goose  (6 stmts, 0 err, 0 warn, 0 info)
  PASS  migrations/004_intentional_cleanup.sql      postgres/sql  (2 stmts, 0 err, 0 warn, 0 info)

FINDINGS (12)

  ERROR MIG001 [SHARE] migrations/001_add_users_index.sql:3
    CREATE INDEX without CONCURRENTLY acquires a SHARE lock, blocking writes during index build.
    SQL: CREATE INDEX idx_users_email ON users (email);
    Fix: Use CREATE [UNIQUE] INDEX CONCURRENTLY (or DROP INDEX CONCURRENTLY) outside a transaction block.

  WARN  MIG009 [LOCK QUEUE] migrations/001_add_users_index.sql:3
    Migration runs locking DDL without `SET lock_timeout`; a long query can trigger a lock-queue pileup outage.
    SQL: CREATE INDEX idx_users_email ON users (email);
    Fix: Prepend `SET lock_timeout = '2s';` (PostgreSQL) or `SET innodb_lock_wait_timeout = 2;` (MySQL) at the top of the migration.

  ERROR MIG002 [TX CONFLICT] migrations/001_add_users_index.sql:4
    Goose wraps migrations in a transaction by default; CONCURRENTLY will fail without `-- +goose NO TRANSACTION`.
    SQL: CREATE UNIQUE INDEX CONCURRENTLY idx_users_org_slug ON users (org_id, slug);
    Fix: Remove BEGIN/COMMIT around CONCURRENTLY statements (or add `-- +goose NO TRANSACTION` for Goose migrations).
...
```

---

## Built-in Rules (`miglock rules`)

| Rule | Severity | Lock / Risk | What It Catches |
| :--- | :---: | :--- | :--- |
| `MIG001` | `ERROR` | `SHARE` | `CREATE/DROP INDEX` without `CONCURRENTLY` (blocks writes) |
| `MIG002` | `ERROR` | `TX CONFLICT` | `CONCURRENTLY` inside `BEGIN...COMMIT` or Goose default tx (fails at deploy time) |
| `MIG003` | `ERROR` | `ACCESS EXCLUSIVE` | `ADD COLUMN ... NOT NULL` without `DEFAULT` or with volatile `DEFAULT` (`now()`, `random()`, `gen_random_uuid()`) |
| `MIG004` | `ERROR` | `ACCESS EXCLUSIVE` | `ALTER COLUMN ... TYPE` / MySQL `MODIFY COLUMN` (full table rewrite) |
| `MIG005` | `ERROR` | `ACCESS EXCLUSIVE` | `ADD CONSTRAINT FOREIGN KEY` / `CHECK` without `NOT VALID` |
| `MIG006` | `ERROR` | `DATA LOSS` | `DROP TABLE` / `DROP COLUMN` (irreversible loss & rolling-deploy breakage) |
| `MIG007` | `ERROR` | `ROLLING BREAK` | `RENAME TABLE` / `RENAME COLUMN` (breaks running old pods) |
| `MIG008` | `ERROR` | `DATA LOSS` | `TRUNCATE TABLE` or `DELETE` / `UPDATE` without `WHERE` |
| `MIG009` | `WARN` | `LOCK QUEUE` | Locking DDL without `SET lock_timeout` / `innodb_lock_wait_timeout` |
| `MIG010` | `ERROR` | `ACCESS EXCLUSIVE` | Explicit `LOCK TABLE`, `VACUUM FULL`, or `CLUSTER` |
| `MIG011` | `WARN` | `ACCESS EXCLUSIVE` | Inline `ADD CONSTRAINT UNIQUE / PRIMARY KEY` without `USING INDEX` |
| `MIG012` | `INFO` | `SCHEMA HYGIENE` | PostgreSQL `VARCHAR(n)`/`CHAR(n)` (prefer `TEXT`) and naive `TIMESTAMP` (prefer `TIMESTAMPTZ`) |

### Inline Suppression

```sql
-- miglock:ignore MIG006,MIG009
ALTER TABLE sessions DROP COLUMN legacy_token;
```

---

## GitHub Actions Integration (PR Diff + SARIF)

```yaml
name: Migration Safety Check
on: [pull_request]

jobs:
  miglock:
    runs-on: ubuntu-latest
    permissions:
      security-events: write
      contents: read
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0
      - uses: actions/setup-go@v5
        with:
          go-version: "1.24"
      - run: go install github.com/zhaizhoux/miglock/cmd/miglock@v0.1.0
      - run: miglock diff origin/${{ github.base_ref }} --format sarif > miglock.sarif
      - uses: github/codeql-action/upload-sarif@v3
        if: always()
        with:
          sarif_file: miglock.sarif
```

---

## Comparison

| Tool | Live DB Required | Multi-Dialect (PG/MySQL/SQLite) | Goose / Flyway / Atlas Aware | Git Diff Mode | Output Formats | Dependencies |
| :--- | :---: | :---: | :---: | :---: | :--- | :---: |
| **miglock** | No | Yes | Yes (`NO TRANSACTION`, `Down`) | Built-in | Text, JSON, MD, SARIF, HTML | **0 (Go stdlib)** |
| `strong_migrations` | Runtime (Rails) | PG / MySQL | Rails ActiveRecord only | No | Rails exception | Ruby / Rails |
| `squawk` | No | PostgreSQL only | Plain SQL | No | Text, JSON, GitHub | Rust / libpg_query |
| `atlas migrate lint` | Dev DB container | Yes | Atlas / partial | Built-in | Text, JSON | Heavy CLI + Docker |

---

## License

[MIT](LICENSE)
