package miglock

import (
	"path/filepath"
	"strings"
	"unicode"
)

// ParseSQL splits a SQL migration file into statements while preserving line
// numbers, handling comments (-- and nested /* */), quoted strings (”, "",
// “, and PostgreSQL $tag$...$tag$), Goose directives, and inline suppression
// comments (-- miglock:ignore MIG001 or -- miglock:ignore-all).
func ParseSQL(path, content string, forcedDialect Dialect) ParsedFile {
	pf := ParsedFile{
		Path:       path,
		Framework:  detectFramework(path, content),
		TotalLines: strings.Count(content, "\n") + 1,
	}

	raw := content
	n := len(raw)
	line := 1

	var curRaw strings.Builder
	var curNorm strings.Builder
	stmtStartLine := 0
	inDown := false
	gooseStmtBlock := false
	inExplicitTx := false

	// Suppression comments collected before or on a statement.
	pendingIgnore := map[string]bool{}
	pendingIgnoreAll := false

	// Track inline comments attached to the current statement.
	curIgnore := map[string]bool{}
	curIgnoreAll := false

	prevSpace := true

	appendNorm := func(b byte) {
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
			if !prevSpace && curNorm.Len() > 0 {
				curNorm.WriteByte(' ')
				prevSpace = true
			}
			return
		}
		if b >= 'a' && b <= 'z' {
			b -= 'a' - 'A'
		}
		curNorm.WriteByte(b)
		prevSpace = false
	}

	mergePendingIntoCur := func() {
		if pendingIgnoreAll {
			curIgnoreAll = true
			pendingIgnoreAll = false
		}
		for k := range pendingIgnore {
			curIgnore[k] = true
		}
		if len(pendingIgnore) > 0 {
			pendingIgnore = map[string]bool{}
		}
	}

	flush := func(endLine int) {
		norm := strings.TrimSpace(curNorm.String())
		rawText := strings.TrimSpace(curRaw.String())
		curRaw.Reset()
		curNorm.Reset()
		prevSpace = true

		if norm == "" {
			stmtStartLine = 0
			return
		}

		// Check transaction boundary changes.
		upper := norm
		startsTx := isBeginTx(upper)
		endsTx := isEndTx(upper)

		stmtInTx := inExplicitTx
		if pf.Framework == FrameworkGoose && !pf.GooseNoTx && !inDown {
			// Goose runs each migration inside a transaction unless -- +goose NO TRANSACTION is set.
			stmtInTx = true
		}
		if startsTx {
			inExplicitTx = true
			stmtInTx = true
		}
		if endsTx {
			inExplicitTx = false
		}

		// Track timeout settings.
		if hasLockTimeoutSetting(upper) {
			pf.HasLockTimeout = true
		}
		if hasStatementTimeoutSetting(upper) {
			pf.HasStmtTimeout = true
		}

		igCopy := make(map[string]bool, len(curIgnore))
		for k, v := range curIgnore {
			igCopy[k] = v
		}
		stmt := Statement{
			Raw:           rawText,
			Normalized:    norm,
			Line:          stmtStartLine,
			EndLine:       endLine,
			InTransaction: stmtInTx,
			IsDown:        inDown,
			IgnoredRules:  igCopy,
			IgnoreAll:     curIgnoreAll,
		}
		pf.Statements = append(pf.Statements, stmt)

		stmtStartLine = 0
		curIgnore = map[string]bool{}
		curIgnoreAll = false
	}

	handleComment := func(commentText string) {
		trimmed := strings.TrimSpace(commentText)
		lower := strings.ToLower(trimmed)

		// Goose directives
		if strings.HasPrefix(lower, "+goose") {
			pf.Framework = FrameworkGoose
			rest := strings.TrimSpace(lower[len("+goose"):])
			switch {
			case strings.HasPrefix(rest, "down"):
				flush(line)
				inDown = true
				pf.HasDownSection = true
			case strings.HasPrefix(rest, "up"):
				flush(line)
				inDown = false
			case strings.HasPrefix(rest, "no transaction"):
				pf.GooseNoTx = true
			case strings.HasPrefix(rest, "statementbegin"):
				gooseStmtBlock = true
			case strings.HasPrefix(rest, "statementend"):
				gooseStmtBlock = false
				flush(line)
			}
		}

		// Inline suppression: miglock:ignore-all or miglock:ignore MIG001 MIG002
		if idx := strings.Index(lower, "miglock:ignore-all"); idx >= 0 {
			if stmtStartLine == 0 {
				pendingIgnoreAll = true
			} else {
				curIgnoreAll = true
			}
			return
		}
		if idx := strings.Index(lower, "miglock:ignore"); idx >= 0 {
			rest := trimmed[idx+len("miglock:ignore"):]
			fields := strings.FieldsFunc(rest, func(r rune) bool {
				return unicode.IsSpace(r) || r == ',' || r == ':' || r == ';'
			})
			target := pendingIgnore
			if stmtStartLine != 0 {
				target = curIgnore
			}
			for _, f := range fields {
				up := strings.ToUpper(f)
				if strings.HasPrefix(up, "MIG") && len(up) == 6 {
					target[up] = true
				}
			}
		}
	}

	for i := 0; i < n; {
		ch := raw[i]

		// Line comment: -- ...
		if ch == '-' && i+1 < n && raw[i+1] == '-' {
			start := i + 2
			i += 2
			for i < n && raw[i] != '\n' {
				i++
			}
			handleComment(raw[start:i])
			if i < n && raw[i] == '\n' {
				if stmtStartLine != 0 {
					curRaw.WriteByte('\n')
				}
				line++
				i++
			}
			continue
		}

		// Block comment: /* ... */ (supports nesting)
		if ch == '/' && i+1 < n && raw[i+1] == '*' {
			depth := 1
			start := i + 2
			i += 2
			for i < n && depth > 0 {
				if raw[i] == '\n' {
					line++
					i++
					continue
				}
				if raw[i] == '/' && i+1 < n && raw[i+1] == '*' {
					depth++
					i += 2
					continue
				}
				if raw[i] == '*' && i+1 < n && raw[i+1] == '/' {
					depth--
					if depth == 0 {
						handleComment(raw[start:i])
					}
					i += 2
					continue
				}
				i++
			}
			appendNorm(' ')
			continue
		}

		// Single-quoted string literal: '...'
		if ch == '\'' {
			if stmtStartLine == 0 {
				stmtStartLine = line
				mergePendingIntoCur()
			}
			curRaw.WriteByte(ch)
			appendNorm(ch)
			i++
			for i < n {
				c := raw[i]
				curRaw.WriteByte(c)
				if c == '\n' {
					line++
				}
				if c == '\'' {
					if i+1 < n && raw[i+1] == '\'' {
						curRaw.WriteByte('\'')
						i += 2
						continue
					}
					appendNorm('\'')
					i++
					break
				}
				if c == '\\' && i+1 < n {
					curRaw.WriteByte(raw[i+1])
					if raw[i+1] == '\n' {
						line++
					}
					i += 2
					continue
				}
				i++
			}
			continue
		}

		// Double-quoted or backtick identifier: "..." or `...`
		if ch == '"' || ch == '`' {
			quote := ch
			if stmtStartLine == 0 {
				stmtStartLine = line
				mergePendingIntoCur()
			}
			curRaw.WriteByte(ch)
			appendNorm(ch)
			i++
			for i < n {
				c := raw[i]
				curRaw.WriteByte(c)
				appendNorm(c)
				if c == '\n' {
					line++
				}
				if c == quote {
					if i+1 < n && raw[i+1] == quote {
						curRaw.WriteByte(quote)
						appendNorm(quote)
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			continue
		}

		// PostgreSQL dollar-quoted string: $tag$...$tag$
		if ch == '$' {
			if tag, ok := matchDollarTag(raw, i); ok {
				if stmtStartLine == 0 {
					stmtStartLine = line
					mergePendingIntoCur()
				}
				curRaw.WriteString(tag)
				appendNorm('\'')
				i += len(tag)
				endIdx := strings.Index(raw[i:], tag)
				if endIdx < 0 {
					for i < n {
						if raw[i] == '\n' {
							line++
						}
						curRaw.WriteByte(raw[i])
						i++
					}
				} else {
					body := raw[i : i+endIdx]
					line += strings.Count(body, "\n")
					curRaw.WriteString(body)
					curRaw.WriteString(tag)
					i += endIdx + len(tag)
				}
				appendNorm('\'')
				continue
			}
		}

		// Statement terminator
		if ch == ';' && !gooseStmtBlock {
			if stmtStartLine != 0 {
				curRaw.WriteByte(';')
				flush(line)
			}
			i++
			continue
		}

		if ch == '\n' {
			if stmtStartLine != 0 {
				curRaw.WriteByte('\n')
			}
			appendNorm(' ')
			line++
			i++
			continue
		}

		if ch == ' ' || ch == '\t' || ch == '\r' {
			if stmtStartLine != 0 {
				curRaw.WriteByte(ch)
			}
			appendNorm(' ')
			i++
			continue
		}

		if stmtStartLine == 0 {
			stmtStartLine = line
			mergePendingIntoCur()
		}
		curRaw.WriteByte(ch)
		appendNorm(ch)
		i++
	}

	// Trailing statement without semicolon.
	if stmtStartLine != 0 {
		flush(line)
	}

	if forcedDialect != "" && forcedDialect != DialectAuto {
		pf.Dialect = forcedDialect
	} else {
		pf.Dialect = detectDialect(path, content, pf.Statements)
	}

	return pf
}

func matchDollarTag(s string, pos int) (string, bool) {
	if pos >= len(s) || s[pos] != '$' {
		return "", false
	}
	j := pos + 1
	if j < len(s) && s[j] == '$' {
		return "$$", true
	}
	if j >= len(s) || !(isIdentStart(s[j])) {
		return "", false
	}
	for j < len(s) && isIdentPart(s[j]) {
		j++
	}
	if j < len(s) && s[j] == '$' {
		return s[pos : j+1], true
	}
	return "", false
}

func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isIdentPart(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}

func isBeginTx(upper string) bool {
	return upper == "BEGIN" ||
		strings.HasPrefix(upper, "BEGIN ") ||
		strings.HasPrefix(upper, "START TRANSACTION")
}

func isEndTx(upper string) bool {
	return upper == "COMMIT" ||
		strings.HasPrefix(upper, "COMMIT ") ||
		upper == "END" ||
		strings.HasPrefix(upper, "END ") ||
		upper == "ROLLBACK" ||
		strings.HasPrefix(upper, "ROLLBACK ")
}

func hasLockTimeoutSetting(upper string) bool {
	if !strings.HasPrefix(upper, "SET ") {
		return false
	}
	return strings.Contains(upper, "LOCK_TIMEOUT") ||
		strings.Contains(upper, "INNODB_LOCK_WAIT_TIMEOUT") ||
		strings.Contains(upper, "BUSY_TIMEOUT")
}

func hasStatementTimeoutSetting(upper string) bool {
	if !strings.HasPrefix(upper, "SET ") {
		return false
	}
	return strings.Contains(upper, "STATEMENT_TIMEOUT") ||
		strings.Contains(upper, "MAX_EXECUTION_TIME")
}

func detectFramework(path, content string) Framework {
	lowerContent := strings.ToLower(content)
	if strings.Contains(lowerContent, "+goose ") {
		return FrameworkGoose
	}
	slashed := strings.ToLower(filepath.ToSlash(path))
	base := strings.ToLower(filepath.Base(path))
	switch {
	case strings.Contains(slashed, "/prisma/migrations/") || base == "migration.sql":
		return FrameworkPrisma
	case strings.Contains(slashed, "/supabase/migrations/"):
		return FrameworkSupabase
	case strings.Contains(slashed, "/drizzle/") || strings.Contains(lowerContent, "--> statement-breakpoint"):
		return FrameworkDrizzle
	case strings.Contains(slashed, "/alembic/"):
		return FrameworkAlembic
	case len(base) > 3 && (base[0] == 'v' || base[0] == 'u' || base[0] == 'r') && strings.Contains(base, "__"):
		return FrameworkFlyway
	default:
		return FrameworkSQL
	}
}

func detectDialect(path, content string, stmts []Statement) Dialect {
	slashed := strings.ToLower(filepath.ToSlash(path))
	switch {
	case strings.Contains(slashed, "postgres") || strings.Contains(slashed, "pg/") || strings.Contains(slashed, "supabase"):
		return DialectPostgres
	case strings.Contains(slashed, "mysql") || strings.Contains(slashed, "mariadb"):
		return DialectMySQL
	case strings.Contains(slashed, "sqlite"):
		return DialectSQLite
	}

	pgScore := 0
	mysqlScore := 0
	sqliteScore := 0

	lower := strings.ToLower(content)
	if strings.Contains(lower, "pragma ") || strings.Contains(lower, "autoincrement") || strings.Contains(lower, "without rowid") {
		sqliteScore += 3
	}
	if strings.Contains(lower, "engine=innodb") || strings.Contains(lower, "auto_increment") || strings.Contains(lower, "unsigned") || strings.Contains(lower, "innodb_lock_wait_timeout") {
		mysqlScore += 3
	}
	if strings.Contains(lower, "backtick") || strings.Contains(content, "`") {
		mysqlScore += 2
	}
	if strings.Contains(lower, "concurrently") || strings.Contains(lower, "timestamptz") || strings.Contains(lower, "jsonb") || strings.Contains(lower, "serial") || strings.Contains(lower, "not valid") || strings.Contains(lower, "lock_timeout") || strings.Contains(lower, "$$") {
		pgScore += 3
	}
	for _, s := range stmts {
		u := s.Normalized
		if strings.Contains(u, "MODIFY COLUMN") || strings.Contains(u, "CHANGE COLUMN") || strings.Contains(u, "ALGORITHM=") {
			mysqlScore += 2
		}
		if strings.Contains(u, "ALTER COLUMN") || strings.Contains(u, "USING INDEX") || strings.Contains(u, "CREATE EXTENSION") {
			pgScore += 2
		}
	}

	if mysqlScore > pgScore && mysqlScore > sqliteScore {
		return DialectMySQL
	}
	if sqliteScore > pgScore && sqliteScore > mysqlScore {
		return DialectSQLite
	}
	return DialectPostgres
}
