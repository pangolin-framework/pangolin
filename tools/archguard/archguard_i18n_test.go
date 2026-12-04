package archguard

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckMissingI18nKeys(t *testing.T) {
	dir := t.TempDir()
	src := `package demo

import "context"

type localizer interface {
	T(ctx context.Context, res, key string) string
	Localize(ctx context.Context, res, key string) (string, bool)
}

func use(l localizer, ctx context.Context) {
	_ = l.T(ctx, "orders", "title")
	_ = l.T(ctx, "orders", "missing.key")
	//archguard:allow-dynamic-i18n reason=runtime-computed
	_, _ = l.Localize(ctx, "orders", "suppressed.key")
}
`
	if err := os.WriteFile(filepath.Join(dir, "demo.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	violations, err := Check(Config{
		RootDir:         dir,
		DefinedI18nKeys: []string{"orders:title"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) != 1 || violations[0].Rule != "I18N_KEY_MISSING" {
		t.Fatalf("expected exactly 1 I18N_KEY_MISSING violation, got %+v", violations)
	}
}
