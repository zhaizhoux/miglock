package miglock

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"strings"
)

// RenderText formats a Report for terminal display (ANSI optional).
func RenderText(rep Report, color bool) string {
	var b strings.Builder

	cReset, cBold, cDim, cRed, cYellow, cCyan, cGreen := "", "", "", "", "", "", ""
	if color {
		cReset = "\x1b[0m"
		cBold = "\x1b[1m"
		cDim = "\x1b[2m"
		cRed = "\x1b[31m"
		cYellow = "\x1b[33m"
		cCyan = "\x1b[36m"
		cGreen = "\x1b[32m"
	}

	gradeColor := cGreen
	if rep.Summary.Errors > 0 {
		gradeColor = cRed
	} else if rep.Summary.Warnings > 0 {
		gradeColor = cYellow
	}

	fmt.Fprintf(&b, "%smiglock v%s%s  %s(%s: %s)%s\n", cBold, rep.Version, cReset, cDim, rep.Mode, rep.Target, cReset)
	fmt.Fprintf(&b, "Safety Score: %s%d/100 (%s)%s  |  Files: %d  |  Statements: %d  |  Issues: %s%d error%s, %s%d warn%s, %s%d info%s",
		gradeColor+cBold, rep.Summary.Score, rep.Summary.Grade, cReset,
		rep.Summary.FilesScanned, rep.Summary.Statements,
		cRed, rep.Summary.Errors, cReset,
		cYellow, rep.Summary.Warnings, cReset,
		cCyan, rep.Summary.Infos, cReset,
	)
	if rep.Summary.Suppressed > 0 {
		fmt.Fprintf(&b, "  |  Suppressed: %d", rep.Summary.Suppressed)
	}
	b.WriteString("\n\n")

	if len(rep.Files) == 0 {
		b.WriteString("No SQL migration files found.\n")
		return b.String()
	}

	// File summary table
	fmt.Fprintf(&b, "%sFILES%s\n", cBold, cReset)
	for _, f := range rep.Files {
		status := cGreen + "PASS" + cReset
		if f.Errors > 0 {
			status = cRed + "FAIL" + cReset
		} else if f.Warnings > 0 {
			status = cYellow + "WARN" + cReset
		}
		lockTag := ""
		if f.HighestLock != "" {
			lockTag = fmt.Sprintf("  [%s]", f.HighestLock)
		}
		fmt.Fprintf(&b, "  %s  %-42s  %s/%s  (%d stmts, %d err, %d warn, %d info)%s\n",
			status, f.Path, f.Dialect, f.Framework, f.Statements, f.Errors, f.Warnings, f.Infos, lockTag)
	}

	if len(rep.Findings) == 0 {
		fmt.Fprintf(&b, "\n%s✓ All migrations passed zero-downtime lock safety checks.%s\n", cGreen+cBold, cReset)
		return b.String()
	}

	fmt.Fprintf(&b, "\n%sFINDINGS (%d)%s\n", cBold, len(rep.Findings), cReset)
	for _, f := range rep.Findings {
		sevColor := cCyan
		sevLabel := "INFO "
		switch f.Severity {
		case SeverityError:
			sevColor = cRed
			sevLabel = "ERROR"
		case SeverityWarn:
			sevColor = cYellow
			sevLabel = "WARN "
		}
		fmt.Fprintf(&b, "\n  %s%s%s %s%s%s [%s] %s:%d\n",
			sevColor+cBold, sevLabel, cReset,
			cBold, f.RuleID, cReset,
			f.LockLevel, f.File, f.Line)
		fmt.Fprintf(&b, "    %s\n", f.Message)
		fmt.Fprintf(&b, "    %sSQL:%s %s\n", cDim, cReset, f.Statement)
		fmt.Fprintf(&b, "    %sFix:%s %s\n", cGreen, cReset, f.Suggestion)
	}

	return b.String()
}

// RenderJSON renders the report as pretty-printed JSON.
func RenderJSON(rep Report) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(rep); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// RenderMarkdown renders a GitHub PR comment-ready Markdown summary.
func RenderMarkdown(rep Report) string {
	var b strings.Builder
	badge := "PASS"
	if rep.Summary.Errors > 0 {
		badge = "FAIL"
	} else if rep.Summary.Warnings > 0 {
		badge = "WARN"
	}
	fmt.Fprintf(&b, "## miglock Migration Safety Report — %s (%d/100, Grade %s)\n\n", badge, rep.Summary.Score, rep.Summary.Grade)
	fmt.Fprintf(&b, "- **Target**: `%s` (`%s`)\n", rep.Target, rep.Mode)
	fmt.Fprintf(&b, "- **Scanned**: %d files, %d statements\n", rep.Summary.FilesScanned, rep.Summary.Statements)
	fmt.Fprintf(&b, "- **Issues**: %d error, %d warning, %d info (%d suppressed)\n\n",
		rep.Summary.Errors, rep.Summary.Warnings, rep.Summary.Infos, rep.Summary.Suppressed)

	if len(rep.Findings) == 0 {
		b.WriteString("All migrations passed zero-downtime safety checks.\n")
		return b.String()
	}

	b.WriteString("| Severity | Rule | Lock / Impact | Location | Message |\n")
	b.WriteString("| --- | --- | --- | --- | --- |\n")
	for _, f := range rep.Findings {
		fmt.Fprintf(&b, "| `%s` | `%s` | `%s` | `%s:%d` | %s |\n",
			strings.ToUpper(string(f.Severity)), f.RuleID, f.LockLevel, f.File, f.Line,
			strings.ReplaceAll(f.Message, "|", "\\|"))
	}
	return b.String()
}

// RenderSARIF renders a SARIF 2.1.0 document for GitHub Code Scanning.
func RenderSARIF(rep Report) (string, error) {
	type sarifMsg struct {
		Text string `json:"text"`
	}
	type sarifRule struct {
		ID               string   `json:"id"`
		Name             string   `json:"name"`
		ShortDescription sarifMsg `json:"shortDescription"`
		Help             sarifMsg `json:"help"`
	}
	type sarifRegion struct {
		StartLine int `json:"startLine"`
	}
	type sarifArtifact struct {
		URI string `json:"uri"`
	}
	type sarifPhysLoc struct {
		ArtifactLocation sarifArtifact `json:"artifactLocation"`
		Region           sarifRegion   `json:"region"`
	}
	type sarifLoc struct {
		PhysicalLocation sarifPhysLoc `json:"physicalLocation"`
	}
	type sarifResult struct {
		RuleID    string     `json:"ruleId"`
		Level     string     `json:"level"`
		Message   sarifMsg   `json:"message"`
		Locations []sarifLoc `json:"locations"`
	}
	type sarifDriver struct {
		Name           string      `json:"name"`
		Version        string      `json:"version"`
		InformationURI string      `json:"informationUri"`
		Rules          []sarifRule `json:"rules"`
	}
	type sarifTool struct {
		Driver sarifDriver `json:"driver"`
	}
	type sarifRun struct {
		Tool    sarifTool     `json:"tool"`
		Results []sarifResult `json:"results"`
	}
	type sarifDoc struct {
		Schema  string     `json:"$schema"`
		Version string     `json:"version"`
		Runs    []sarifRun `json:"runs"`
	}

	allRules := AllRules()
	sRules := make([]sarifRule, 0, len(allRules))
	for _, r := range allRules {
		sRules = append(sRules, sarifRule{
			ID:               r.ID,
			Name:             r.Name,
			ShortDescription: sarifMsg{Text: r.Description},
			Help:             sarifMsg{Text: r.Suggestion},
		})
	}

	results := make([]sarifResult, 0, len(rep.Findings))
	for _, f := range rep.Findings {
		level := "note"
		if f.Severity == SeverityError {
			level = "error"
		} else if f.Severity == SeverityWarn {
			level = "warning"
		}
		line := f.Line
		if line < 1 {
			line = 1
		}
		results = append(results, sarifResult{
			RuleID:  f.RuleID,
			Level:   level,
			Message: sarifMsg{Text: fmt.Sprintf("[%s] %s Fix: %s", f.LockLevel, f.Message, f.Suggestion)},
			Locations: []sarifLoc{{
				PhysicalLocation: sarifPhysLoc{
					ArtifactLocation: sarifArtifact{URI: f.File},
					Region:           sarifRegion{StartLine: line},
				},
			}},
		})
	}

	doc := sarifDoc{
		Schema:  "https://json.schemastore.org/sarif-2.1.0.json",
		Version: "2.1.0",
		Runs: []sarifRun{{
			Tool: sarifTool{
				Driver: sarifDriver{
					Name:           "miglock",
					Version:        rep.Version,
					InformationURI: "https://github.com/zhaizhoux/miglock",
					Rules:          sRules,
				},
			},
			Results: results,
		}},
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// RenderHTML generates a self-contained offline interactive HTML dashboard.
func RenderHTML(rep Report) string {
	var rows strings.Builder
	for _, f := range rep.Findings {
		fmt.Fprintf(&rows,
			"<tr data-sev=\"%s\"><td><span class=\"badge sev-%s\">%s</span></td><td><code>%s</code></td><td><span class=\"lock\">%s</span></td><td><code>%s:%d</code></td><td><div>%s</div><pre>%s</pre><div class=\"fix\">Fix: %s</div></td></tr>\n",
			html.EscapeString(string(f.Severity)),
			html.EscapeString(string(f.Severity)),
			html.EscapeString(strings.ToUpper(string(f.Severity))),
			html.EscapeString(f.RuleID),
			html.EscapeString(string(f.LockLevel)),
			html.EscapeString(f.File),
			f.Line,
			html.EscapeString(f.Message),
			html.EscapeString(f.Statement),
			html.EscapeString(f.Suggestion),
		)
	}

	return fmt.Sprintf(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>miglock Safety Report — %s</title>
<style>
body{font-family:system-ui,-apple-system,sans-serif;background:#0f172a;color:#e2e8f0;margin:0;padding:24px;line-height:1.5}
.wrap{max-width:1100px;margin:0 auto}
.header{display:flex;justify-content:space-between;align-items:center;border-bottom:1px solid #334155;padding-bottom:16px;margin-bottom:20px}
.grade{font-size:28px;font-weight:700;padding:8px 16px;border-radius:10px;background:#1e293b}
.cards{display:grid;grid-template-columns:repeat(auto-fit,minmax(140px,1fr));gap:12px;margin-bottom:20px}
.card{background:#1e293b;padding:12px 16px;border-radius:8px;border:1px solid #334155}
.card .n{font-size:24px;font-weight:700}
.filters{margin-bottom:14px;display:flex;gap:8px}
button{background:#1e293b;color:#e2e8f0;border:1px solid #475569;border-radius:6px;padding:6px 12px;cursor:pointer}
button.active{background:#38bdf8;color:#0f172a;border-color:#38bdf8;font-weight:600}
table{width:100%%;border-collapse:collapse;background:#1e293b;border-radius:8px;overflow:hidden}
th,td{text-align:left;padding:10px 12px;border-bottom:1px solid #334155;vertical-align:top;font-size:14px}
th{background:#0b1220;color:#94a3b8;text-transform:uppercase;font-size:12px}
.badge{padding:2px 8px;border-radius:999px;font-size:11px;font-weight:700}
.sev-error{background:#7f1d1d;color:#fecaca}
.sev-warn{background:#78350f;color:#fde68a}
.sev-info{background:#164e63;color:#a5f3fc}
.lock{font-family:monospace;font-size:12px;color:#cbd5e1}
pre{background:#0b1220;padding:8px;border-radius:6px;overflow:auto;font-size:12px;margin:6px 0}
.fix{color:#86efac;font-size:13px}
</style>
</head>
<body>
<div class="wrap">
  <div class="header">
    <div><h1 style="margin:0">miglock v%s</h1><div style="color:#94a3b8">%s (%s)</div></div>
    <div class="grade">%d/100 · %s</div>
  </div>
  <div class="cards">
    <div class="card"><div>Files</div><div class="n">%d</div></div>
    <div class="card"><div>Statements</div><div class="n">%d</div></div>
    <div class="card"><div>Errors</div><div class="n" style="color:#f87171">%d</div></div>
    <div class="card"><div>Warnings</div><div class="n" style="color:#fbbf24">%d</div></div>
    <div class="card"><div>Info</div><div class="n" style="color:#38bdf8">%d</div></div>
  </div>
  <div class="filters">
    <button class="active" onclick="flt('all',this)">All (%d)</button>
    <button onclick="flt('error',this)">Errors (%d)</button>
    <button onclick="flt('warn',this)">Warnings (%d)</button>
    <button onclick="flt('info',this)">Info (%d)</button>
  </div>
  <table>
    <thead><tr><th>Severity</th><th>Rule</th><th>Lock</th><th>Location</th><th>Details & Safe Rewrite</th></tr></thead>
    <tbody id="rows">%s</tbody>
  </table>
</div>
<script>
function flt(sev,btn){
  document.querySelectorAll('.filters button').forEach(b=>b.classList.remove('active'));
  btn.classList.add('active');
  document.querySelectorAll('#rows tr').forEach(tr=>{
    tr.style.display=(sev==='all'||tr.dataset.sev===sev)?'':'none';
  });
}
</script>
</body>
</html>
`,
		html.EscapeString(rep.Target),
		html.EscapeString(rep.Version),
		html.EscapeString(rep.Target),
		html.EscapeString(rep.Mode),
		rep.Summary.Score,
		html.EscapeString(rep.Summary.Grade),
		rep.Summary.FilesScanned,
		rep.Summary.Statements,
		rep.Summary.Errors,
		rep.Summary.Warnings,
		rep.Summary.Infos,
		rep.Summary.TotalIssues,
		rep.Summary.Errors,
		rep.Summary.Warnings,
		rep.Summary.Infos,
		rows.String(),
	)
}
