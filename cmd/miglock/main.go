package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/zhaizhoux/miglock/internal/miglock"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stdout)
		return 0
	}

	sub := args[0]
	switch sub {
	case "-h", "--help", "help":
		printUsage(stdout)
		return 0
	case "-v", "--version", "version":
		fmt.Fprintf(stdout, "miglock v%s\n", miglock.Version)
		return 0
	case "rules":
		return runRules(args[1:], stdout, stderr)
	case "check":
		return runCheck(args[1:], stdout, stderr)
	case "diff":
		return runDiff(args[1:], stdout, stderr)
	default:
		// Convenience: `miglock --demo` or `miglock ./migrations` delegates to `check`.
		if strings.HasPrefix(sub, "-") || fileExists(sub) {
			return runCheck(args, stdout, stderr)
		}
		fmt.Fprintf(stderr, "miglock: unknown command %q (run `miglock --help`)\n", sub)
		return 2
	}
}

func runRules(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("rules", flag.ContinueOnError)
	fs.SetOutput(stderr)
	format := fs.String("format", "text", "output format: text|json")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	rules := miglock.AllRules()
	if *format == "json" {
		b, err := json.MarshalIndent(rules, "", "  ")
		if err != nil {
			fmt.Fprintf(stderr, "miglock: encode json: %v\n", err)
			return 2
		}
		fmt.Fprintln(stdout, string(b))
		return 0
	}
	fmt.Fprintf(stdout, "miglock v%s — Built-in SQL Migration Safety Rules (%d)\n\n", miglock.Version, len(rules))
	for _, r := range rules {
		fmt.Fprintf(stdout, "  %-6s  %-5s  %-16s  %s\n", r.ID, strings.ToUpper(string(r.Severity)), "["+string(r.LockLevel)+"]", r.Name)
		fmt.Fprintf(stdout, "          %s\n", r.Description)
	}
	return 0
}

func runCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	demo := fs.Bool("demo", false, "run on built-in showcase migrations with zero setup")
	dialect := fs.String("dialect", "auto", "SQL dialect: auto|postgres|mysql|sqlite")
	format := fs.String("format", "text", "output format: text|json|markdown|sarif")
	htmlPath := fs.String("html", "", "write standalone interactive HTML report to file")
	failOn := fs.String("fail-on", "error", "exit 1 threshold: error|warn|info|none")
	disable := fs.String("disable", "", "comma-separated rule IDs to disable (e.g. MIG009,MIG012)")
	includeDown := fs.Bool("include-down", false, "also lint -- +goose Down sections")
	noColor := fs.Bool("no-color", false, "disable ANSI colors in text output")

	if err := fs.Parse(reorderFlags(args)); err != nil {
		return 2
	}

	opts, err := buildScanOptions(*dialect, *disable, *includeDown)
	if err != nil {
		fmt.Fprintf(stderr, "miglock: %v\n", err)
		return 2
	}

	var rep miglock.Report
	if *demo {
		rep = miglock.ScanDemo(opts)
	} else {
		target := "."
		if fs.NArg() > 0 {
			target = fs.Arg(0)
		}
		rep, err = miglock.ScanPath(target, opts)
		if err != nil {
			fmt.Fprintf(stderr, "miglock: %v\n", err)
			return 2
		}
	}

	return emitReport(rep, *format, *htmlPath, *failOn, !*noColor && isTerminal(stdout), stdout, stderr)
}

func runDiff(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repoDir := fs.String("dir", ".", "git repository directory")
	dialect := fs.String("dialect", "auto", "SQL dialect: auto|postgres|mysql|sqlite")
	format := fs.String("format", "text", "output format: text|json|markdown|sarif")
	htmlPath := fs.String("html", "", "write standalone interactive HTML report to file")
	failOn := fs.String("fail-on", "error", "exit 1 threshold: error|warn|info|none")
	disable := fs.String("disable", "", "comma-separated rule IDs to disable")
	includeDown := fs.Bool("include-down", false, "also lint -- +goose Down sections")
	noColor := fs.Bool("no-color", false, "disable ANSI colors in text output")

	if err := fs.Parse(reorderFlags(args)); err != nil {
		return 2
	}

	opts, err := buildScanOptions(*dialect, *disable, *includeDown)
	if err != nil {
		fmt.Fprintf(stderr, "miglock: %v\n", err)
		return 2
	}

	baseRef := "HEAD~1"
	if fs.NArg() > 0 {
		baseRef = fs.Arg(0)
	}

	rep, err := miglock.ScanGitDiff(*repoDir, baseRef, opts)
	if err != nil {
		fmt.Fprintf(stderr, "miglock: %v\n", err)
		return 2
	}

	return emitReport(rep, *format, *htmlPath, *failOn, !*noColor && isTerminal(stdout), stdout, stderr)
}

func buildScanOptions(dialectStr, disableStr string, includeDown bool) (miglock.ScanOptions, error) {
	d := miglock.Dialect(strings.ToLower(strings.TrimSpace(dialectStr)))
	switch d {
	case "", miglock.DialectAuto:
		d = miglock.DialectAuto
	case miglock.DialectPostgres, miglock.DialectMySQL, miglock.DialectSQLite:
	default:
		return miglock.ScanOptions{}, fmt.Errorf("invalid dialect %q (use auto|postgres|mysql|sqlite)", dialectStr)
	}

	disabled := map[string]bool{}
	for _, part := range strings.Split(disableStr, ",") {
		p := strings.ToUpper(strings.TrimSpace(part))
		if p != "" {
			disabled[p] = true
		}
	}
	return miglock.ScanOptions{
		Dialect:      d,
		IncludeDown:  includeDown,
		DisabledRule: disabled,
	}, nil
}

func emitReport(rep miglock.Report, format, htmlPath, failOn string, color bool, stdout, stderr io.Writer) int {
	switch strings.ToLower(format) {
	case "text":
		fmt.Fprint(stdout, miglock.RenderText(rep, color))
	case "json":
		out, err := miglock.RenderJSON(rep)
		if err != nil {
			fmt.Fprintf(stderr, "miglock: json encode: %v\n", err)
			return 2
		}
		fmt.Fprint(stdout, out)
	case "markdown", "md":
		fmt.Fprint(stdout, miglock.RenderMarkdown(rep))
	case "sarif":
		out, err := miglock.RenderSARIF(rep)
		if err != nil {
			fmt.Fprintf(stderr, "miglock: sarif encode: %v\n", err)
			return 2
		}
		fmt.Fprint(stdout, out)
	default:
		fmt.Fprintf(stderr, "miglock: invalid format %q (use text|json|markdown|sarif)\n", format)
		return 2
	}

	if htmlPath != "" {
		if err := os.WriteFile(htmlPath, []byte(miglock.RenderHTML(rep)), 0o644); err != nil {
			fmt.Fprintf(stderr, "miglock: write html %q: %v\n", htmlPath, err)
			return 2
		}
	}

	return exitCodeForThreshold(rep, failOn)
}

func exitCodeForThreshold(rep miglock.Report, failOn string) int {
	switch strings.ToLower(strings.TrimSpace(failOn)) {
	case "none", "never":
		return 0
	case "error":
		if rep.Summary.Errors > 0 {
			return 1
		}
		return 0
	case "warn", "warning":
		if rep.Summary.Errors > 0 || rep.Summary.Warnings > 0 {
			return 1
		}
		return 0
	case "info":
		if rep.Summary.TotalIssues > 0 {
			return 1
		}
		return 0
	default:
		return 2
	}
}

// reorderFlags lets flags appear after positional arguments (e.g. `miglock check ./migrations --format json`).
func reorderFlags(args []string) []string {
	var flags, pos []string
	boolFlags := map[string]bool{
		"--demo": true, "-demo": true,
		"--include-down": true, "-include-down": true,
		"--no-color": true, "-no-color": true,
		"-h": true, "--help": true,
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
			if !strings.Contains(a, "=") && !boolFlags[a] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		} else {
			pos = append(pos, a)
		}
	}
	return append(flags, pos...)
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func isTerminal(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	if err != nil {
		return false
	}
	return (st.Mode() & os.ModeCharDevice) != 0
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, `miglock v%s — Zero-dependency SQL migration lock & zero-downtime safety linter

Usage:
  miglock check [path] [flags]      Lint SQL migration file or directory (default: .)
  miglock diff [base-ref] [flags]   Lint only added/modified .sql files vs git base-ref (default: HEAD~1)
  miglock rules [--format json]     List all 12 built-in safety rules (MIG001–MIG012)
  miglock version                   Print version

Flags:
  --demo                  Run on built-in showcase migrations (zero setup)
  --dialect <name>        SQL dialect: auto|postgres|mysql|sqlite (default: auto)
  --format <fmt>          Output format: text|json|markdown|sarif (default: text)
  --html <file>           Write standalone interactive HTML dashboard
  --fail-on <level>       Exit 1 threshold: error|warn|info|none (default: error)
  --disable <ids>         Comma-separated rule IDs to skip (e.g. MIG009,MIG012)
  --include-down          Also lint -- +goose Down sections
  --no-color              Disable ANSI colors

Examples:
  miglock check --demo
  miglock check ./migrations --dialect postgres
  miglock diff origin/main --format sarif > miglock.sarif
  miglock check ./migrations --html report.html
`, miglock.Version)
}
