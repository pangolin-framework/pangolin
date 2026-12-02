package scaffold_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/pangolin-framework/pangolin/internal/scaffold"
)

func TestGenerateVersionedOpenAPI(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	var out, errOut bytes.Buffer
	cli := scaffold.CLI{Dir: root, Out: &out, Err: &errOut}
	if code := cli.Run(ctx, []string{"new", "demo", "--template", "modular-monolith"}); code != 0 {
		t.Fatalf("new project failed: code=%d err=%s", code, errOut.String())
	}

	projCLI := scaffold.CLI{Dir: filepath.Join(root, "demo"), Out: &out, Err: &errOut}
	code := projCLI.Run(ctx, []string{
		"generate", "openapi",
		"--versions", "v1,v2",
		"--deprecated", "v1",
		"--sunset", "v1=2027-01-01T00:00:00Z",
		"--out-dir", "openapi",
	})
	if code != 0 {
		t.Fatalf("generate versioned openapi failed: code=%d err=%s", code, errOut.String())
	}

	readDoc := func(name string) map[string]any {
		raw, err := os.ReadFile(filepath.Join(root, "demo", "openapi", name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("unmarshal %s: %v", name, err)
		}
		return doc
	}

	v1 := readDoc("v1.json")
	if v1["x-sunset"] != "Fri, 01 Jan 2027 00:00:00 GMT" {
		t.Fatalf("v1 x-sunset mismatch: %v", v1["x-sunset"])
	}
	v1Paths := v1["paths"].(map[string]any)
	if _, leaked := v1Paths["/livez"]; leaked {
		t.Fatalf("built-in /livez must not appear in versioned OpenAPI")
	}
	if _, leaked := v1Paths["/api/v1/livez"]; leaked {
		t.Fatalf("built-in /livez must not be prefixed into /api/v1/livez")
	}
	v1BooksPost := v1Paths["/api/v1/books"].(map[string]any)["post"].(map[string]any)
	if v1BooksPost["deprecated"] != true {
		t.Fatalf("expected v1 POST /api/v1/books deprecated=true")
	}

	v2 := readDoc("v2.json")
	if _, hasSunset := v2["x-sunset"]; hasSunset {
		t.Fatalf("v2 should not have x-sunset")
	}
	v2Paths := v2["paths"].(map[string]any)
	v2BooksPost := v2Paths["/api/v2/books"].(map[string]any)["post"].(map[string]any)
	if _, hasDep := v2BooksPost["deprecated"]; hasDep {
		t.Fatalf("v2 should not be deprecated")
	}

	// Idempotent re-run succeeds.
	if code := projCLI.Run(ctx, []string{
		"generate", "openapi",
		"--versions", "v1,v2",
		"--deprecated", "v1",
		"--sunset", "v1=2027-01-01T00:00:00Z",
		"--out-dir", "openapi",
	}); code != 0 {
		t.Fatalf("idempotent re-run failed: code=%d err=%s", code, errOut.String())
	}
}
