# miglock

**零依赖 SQL 迁移安全与锁表风险静态检查工具，护航零停机发布。**

[![CI](https://github.com/zhaizhoux/miglock/actions/workflows/ci.yml/badge.svg)](https://github.com/zhaizhoux/miglock/actions/workflows/ci.yml)
[![Go Version](https://img.shields.io/badge/Go-1.22%2B-00ADD8?logo=go)](https://go.dev/)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](LICENSE)

[English](README.md) | [简体中文](README_CN.md)

`miglock` 在无需连接任何数据库的前提下，静态分析 SQL 迁移脚本（支持 `PostgreSQL`、`MySQL`、`SQLite`），提前拦截锁表 DDL、滚动发布破坏、事务冲突（`CONCURRENTLY` 误入事务块或 Goose 默认事务）、缺失 `lock_timeout` 以及无条件删表/删数据等生产事故隐患。

---

## 核心特性

- **12 条生产级锁表与安全规则（`MIG001`–`MIG012`）**：精准识别非并发建索引、事务内 `CONCURRENTLY`、`ADD COLUMN NOT NULL`、`ALTER COLUMN TYPE`、缺少 `NOT VALID` 的外键/检查约束、`DROP`/`RENAME` 滚动发布中断、缺失 `lock_timeout` 与无 `WHERE` 数据变更。
- **框架感知 SQL 词法解析器**：原生识别 **Goose**（`-- +goose Up`、`-- +goose Down`、`-- +goose NO TRANSACTION`、`StatementBegin`/`StatementEnd`）、**Atlas**、**Flyway**、**golang-migrate**、**Prisma** 与纯 SQL，正确处理 PostgreSQL `$tag$...$tag$` 与嵌套块注释。
- **Git 增量检查（`miglock diff`）**：只扫描相对基准分支（如 `origin/main`）新增或修改的 `.sql` 文件，历史遗留迁移绝不卡住新 PR。
- **CI 原生多格式输出**：支持终端彩色报告、`json`、`markdown`（PR 评论）、`sarif`（GitHub Code Scanning）及独立交互式 `--html` 报告。
- **零外部依赖与行级豁免**：纯 Go 标准库单二进制分发；支持 `-- miglock:ignore MIG006` 注释显式豁免已确认安全的清理迁移。

---

## 快速开始

### 一行安装

```bash
go install github.com/zhaizhoux/miglock/cmd/miglock@latest
```

### 零配置立即体验

```bash
miglock check --demo
```

### 扫描本地目录或 PR 增量变更

```bash
# 扫描目录下所有 SQL 迁移脚本
miglock check ./migrations

# 仅扫描相对 origin/main 新增/修改的迁移文件（推荐用于 CI）
miglock diff origin/main

# 输出 GitHub Code Scanning SARIF 或独立 HTML 报告
miglock check ./migrations --format sarif > miglock.sarif
miglock check ./migrations --html report.html
```

---

## 真实运行输出示例（`miglock check --demo --no-color`）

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

## 内置规则一览（`miglock rules`）

| 规则 | 级别 | 锁类型 / 风险 | 检测内容 |
| :--- | :---: | :--- | :--- |
| `MIG001` | `ERROR` | `SHARE` | `CREATE/DROP INDEX` 未加 `CONCURRENTLY`（阻塞并发写入） |
| `MIG002` | `ERROR` | `TX CONFLICT` | `CONCURRENTLY` 位于 `BEGIN...COMMIT` 或 Goose 默认事务内（上线必失败） |
| `MIG003` | `ERROR` | `ACCESS EXCLUSIVE` | `ADD COLUMN ... NOT NULL` 缺少 `DEFAULT` 或使用易失默认值（`now()`、`random()` 等） |
| `MIG004` | `ERROR` | `ACCESS EXCLUSIVE` | `ALTER COLUMN ... TYPE` / MySQL `MODIFY COLUMN`（全表重写锁表） |
| `MIG005` | `ERROR` | `ACCESS EXCLUSIVE` | `ADD CONSTRAINT FOREIGN KEY` / `CHECK` 未加 `NOT VALID` |
| `MIG006` | `ERROR` | `DATA LOSS` | `DROP TABLE` / `DROP COLUMN`（不可逆数据丢失且破坏旧版本实例） |
| `MIG007` | `ERROR` | `ROLLING BREAK` | `RENAME TABLE` / `RENAME COLUMN`（滚动发布期间导致旧 Pod 报错） |
| `MIG008` | `ERROR` | `DATA LOSS` | `TRUNCATE TABLE` 或无 `WHERE` 条件的 `DELETE` / `UPDATE` |
| `MIG009` | `WARN` | `LOCK QUEUE` | 锁表 DDL 未设置 `SET lock_timeout` / `innodb_lock_wait_timeout` |
| `MIG010` | `ERROR` | `ACCESS EXCLUSIVE` | 显式 `LOCK TABLE`、`VACUUM FULL` 或 `CLUSTER` |
| `MIG011` | `WARN` | `ACCESS EXCLUSIVE` | 内联 `ADD CONSTRAINT UNIQUE / PRIMARY KEY` 未使用 `USING INDEX` |
| `MIG012` | `INFO` | `SCHEMA HYGIENE` | PostgreSQL `VARCHAR(n)`/`CHAR(n)`（建议 `TEXT`）与无时区 `TIMESTAMP`（建议 `TIMESTAMPTZ`） |

### 行级豁免注释

```sql
-- miglock:ignore MIG006,MIG009
ALTER TABLE sessions DROP COLUMN legacy_token;
```

---

## 与现有方案对比

| 工具 | 需要连接数据库 | 多方言 (PG/MySQL/SQLite) | Goose / Flyway / Atlas 感知 | Git 增量检查 | 输出格式 | 依赖 |
| :--- | :---: | :---: | :---: | :---: | :--- | :---: |
| **miglock** | 否 | 支持 | 支持（`NO TRANSACTION`、`Down`） | 内置 | Text / JSON / MD / SARIF / HTML | **0（仅 Go 标准库）** |
| `strong_migrations` | 运行时（Rails） | PG / MySQL | 仅限 Rails ActiveRecord | 否 | Rails 异常 | Ruby / Rails |
| `squawk` | 否 | 仅 PostgreSQL | 纯 SQL | 否 | Text / JSON / GitHub | Rust / libpg_query |
| `atlas migrate lint` | 需要 Dev DB 容器 | 支持 | Atlas / 部分支持 | 内置 | Text / JSON | 重型 CLI + Docker |

---

## 许可证

[MIT](LICENSE)
