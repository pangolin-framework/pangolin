package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunMiddlewareCheck(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	rootMod, err := os.ReadFile(filepath.Join(repoRoot, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	var modBuf strings.Builder
	modBuf.WriteString("module example.com/clitest\n\n")
	for _, line := range strings.Split(strings.ReplaceAll(string(rootMod), "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "module ") || strings.HasPrefix(line, "retract ") {
			continue
		}
		modBuf.WriteString(line)
		modBuf.WriteByte('\n')
	}
	modBuf.WriteString("\nrequire github.com/pangolin-framework/pangolin v0.0.0\n")
	modBuf.WriteString("replace github.com/pangolin-framework/pangolin => " + filepath.ToSlash(repoRoot) + "\n")
	files := map[string]string{
		"go.mod": modBuf.String(),
		"app/bad.go": `package app

import (
	"net/http"

	rl "github.com/pangolin-framework/pangolin/platform/ratelimit"
	pg "github.com/pangolin-framework/pangolin/transport/http"
)

func Bad(store rl.Store, resolver *pg.ClientResolver) (http.Handler, error) {
	eng, err := rl.NewEngine(store, []rl.Rule{{Name: "ip", Dimension: rl.DimensionIP, Limit: 1}})
	if err != nil {
		return nil, err
	}
	a := pg.NewApplication()
	_ = a.Use(rl.Middleware(eng))
	_ = a.Use(pg.ClientMiddleware(resolver))
	return a.BuildAround(http.NotFoundHandler())
}
`,
	}
	for rel, content := range files {
		full := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	sumData, err := os.ReadFile(filepath.Join(repoRoot, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "go.sum"), sumData, 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if code := runMiddlewareCheck([]string{"-dir", tmp}, &stdout, &stderr); code != 0 {
		t.Fatalf("warnings must exit 0, got %d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "MW_ORDER_RATELIMIT_BEFORE_CLIENT") {
		t.Fatalf("expected warning output, got %q", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := runMiddlewareCheck([]string{"extra"}, &stdout, &stderr); code != 2 {
		t.Fatalf("unexpected args must exit 2, got %d", code)
	}

	stdout.Reset()
	stderr.Reset()
	if code := runMiddlewareCheck([]string{"-dir", filepath.Join(tmp, "missing-dir")}, &stdout, &stderr); code != 1 {
		t.Fatalf("missing dir must exit 1, got %d", code)
	}
}
