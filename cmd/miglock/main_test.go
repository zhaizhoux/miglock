package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIDemoAndFormats(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := run([]string{"check", "--demo", "--no-color"}, &out, &errBuf)
	if code != 1 {
		t.Fatalf("expected exit 1 on unsafe demo migrations, got %d (stderr=%s)", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "MIG001") || !strings.Contains(out.String(), "Safety Score:") {
		t.Fatalf("unexpected CLI output:\n%s", out.String())
	}

	out.Reset()
	errBuf.Reset()
	htmlFile := filepath.Join(t.TempDir(), "report.html")
	code = run([]string{"check", "--demo", "--fail-on", "none", "--format", "sarif", "--html", htmlFile}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0 with --fail-on none, got %d (stderr=%s)", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"version": "2.1.0"`) {
		t.Fatalf("expected SARIF output")
	}
	b, err := os.ReadFile(htmlFile)
	if err != nil || !strings.Contains(string(b), "miglock") {
		t.Fatalf("expected HTML report written: err=%v", err)
	}
}

func TestCLICheckDirectoryAndRules(t *testing.T) {
	dir := t.TempDir()
	safeSQL := "SET lock_timeout = '2s';\nCREATE INDEX CONCURRENTLY idx_a ON t(a);\n"
	if err := os.WriteFile(filepath.Join(dir, "001_safe.sql"), []byte(safeSQL), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	code := run([]string{"check", dir, "--no-color"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0 on safe migration, got %d\nstdout=%s\nstderr=%s", code, out.String(), errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	code = run([]string{"rules"}, &out, &errBuf)
	if code != 0 || !strings.Contains(out.String(), "MIG012") {
		t.Fatalf("expected rules output with MIG012, got code=%d out=%s", code, out.String())
	}

	out.Reset()
	code = run([]string{"version"}, &out, &errBuf)
	if code != 0 || !strings.Contains(out.String(), "miglock v") {
		t.Fatalf("unexpected version output: code=%d out=%s", code, out.String())
	}
}
