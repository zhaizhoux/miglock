package miglock

import "time"

// Version is the semantic version of miglock.
const Version = "0.1.0"

// Dialect identifies the target SQL engine.
type Dialect string

const (
	DialectAuto     Dialect = "auto"
	DialectPostgres Dialect = "postgres"
	DialectMySQL    Dialect = "mysql"
	DialectSQLite   Dialect = "sqlite"
)

// Framework identifies the migration layout convention.
type Framework string

const (
	FrameworkSQL      Framework = "sql"
	FrameworkGoose    Framework = "goose"
	FrameworkFlyway   Framework = "flyway"
	FrameworkPrisma   Framework = "prisma"
	FrameworkDrizzle  Framework = "drizzle"
	FrameworkSupabase Framework = "supabase"
	FrameworkAlembic  Framework = "alembic"
)

// Severity classifies the production risk of a finding.
type Severity string

const (
	SeverityError Severity = "error"
	SeverityWarn  Severity = "warn"
	SeverityInfo  Severity = "info"
)

// SeverityRank maps severities to comparable numeric levels.
func SeverityRank(s Severity) int {
	switch s {
	case SeverityError:
		return 3
	case SeverityWarn:
		return 2
	case SeverityInfo:
		return 1
	default:
		return 0
	}
}

// LockLevel describes the table lock or operational impact of a DDL hazard.
type LockLevel string

const (
	LockAccessExclusive LockLevel = "ACCESS EXCLUSIVE"
	LockShare           LockLevel = "SHARE"
	LockTxConflict      LockLevel = "TX CONFLICT"
	LockDataLoss        LockLevel = "DATA LOSS"
	LockRollingBreak    LockLevel = "ROLLING BREAK"
	LockQueuePileup     LockLevel = "LOCK QUEUE"
	LockHygiene         LockLevel = "SCHEMA HYGIENE"
)

// RuleInfo describes a built-in safety rule.
type RuleInfo struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Severity    Severity  `json:"severity"`
	LockLevel   LockLevel `json:"lock_level"`
	Dialects    []Dialect `json:"dialects"`
	Description string    `json:"description"`
	Suggestion  string    `json:"suggestion"`
}

// Statement represents a single parsed SQL statement with location and metadata.
type Statement struct {
	Raw           string
	Normalized    string // upper-cased whitespace-collapsed SQL without comments
	Line          int    // 1-based starting line of the first SQL token
	EndLine       int    // 1-based ending line
	InTransaction bool   // true if inside BEGIN ... COMMIT (or Goose implicit tx)
	IsDown        bool   // true if inside a -- +goose Down section
	IgnoredRules  map[string]bool
	IgnoreAll     bool
}

// ParsedFile contains parsed SQL statements and detected metadata for one file.
type ParsedFile struct {
	Path             string
	Dialect          Dialect
	Framework        Framework
	Statements       []Statement
	GooseNoTx        bool
	HasLockTimeout   bool
	HasStmtTimeout   bool
	HasDownSection   bool
	TotalLines       int
	ActiveStatements int
	SuppressedCount  int
}

// Finding is a single reported migration safety issue.
type Finding struct {
	RuleID     string    `json:"rule_id"`
	RuleName   string    `json:"rule_name"`
	Severity   Severity  `json:"severity"`
	LockLevel  LockLevel `json:"lock_level"`
	File       string    `json:"file"`
	Line       int       `json:"line"`
	Dialect    Dialect   `json:"dialect"`
	Framework  Framework `json:"framework"`
	Message    string    `json:"message"`
	Statement  string    `json:"statement"`
	Suggestion string    `json:"suggestion"`
}

// FileReport summarizes analysis for a single migration file.
type FileReport struct {
	Path        string    `json:"path"`
	Dialect     Dialect   `json:"dialect"`
	Framework   Framework `json:"framework"`
	Statements  int       `json:"statements"`
	Errors      int       `json:"errors"`
	Warnings    int       `json:"warnings"`
	Infos       int       `json:"infos"`
	Suppressed  int       `json:"suppressed"`
	HighestLock LockLevel `json:"highest_lock,omitempty"`
}

// Summary aggregates overall report metrics and safety grade.
type Summary struct {
	FilesScanned int    `json:"files_scanned"`
	Statements   int    `json:"statements"`
	TotalIssues  int    `json:"total_issues"`
	Errors       int    `json:"errors"`
	Warnings     int    `json:"warnings"`
	Infos        int    `json:"infos"`
	Suppressed   int    `json:"suppressed"`
	Score        int    `json:"score"`
	Grade        string `json:"grade"`
}

// Report is the complete output of a check or diff run.
type Report struct {
	Version   string       `json:"version"`
	Generated time.Time    `json:"generated_at"`
	Target    string       `json:"target"`
	Mode      string       `json:"mode"` // "check", "diff", or "demo"
	BaseRef   string       `json:"base_ref,omitempty"`
	Files     []FileReport `json:"files"`
	Findings  []Finding    `json:"findings"`
	Summary   Summary      `json:"summary"`
}

// ScanOptions controls how migrations are discovered and linted.
type ScanOptions struct {
	Dialect      Dialect
	IncludeDown  bool
	DisabledRule map[string]bool
}
