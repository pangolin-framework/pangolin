package database

import (
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/config"
)

type mapReader map[string]string

func (m mapReader) Lookup(key string) (string, bool) {
	v, ok := m[key]
	return v, ok
}
func (m mapReader) String(key string) string { return m[key] }

func TestRLSModeAndDialectFromConfig(t *testing.T) {
	if got := RLSMode("").Effective(); got != RLSEnforced {
		t.Fatalf("empty Effective = %q, want enforced", got)
	}
	if RLSMode("").Valid() || RLSMode("bogus").Valid() {
		t.Fatal("invalid modes must not report Valid")
	}
	if !RLSEnforced.Valid() || !RLSAppOnly.Valid() {
		t.Fatal("canonical modes must report Valid")
	}
	for _, tc := range []struct {
		raw  string
		want RLSMode
		ok   bool
	}{
		{"enforced", RLSEnforced, true},
		{"  APP_ONLY ", RLSAppOnly, true},
		{"", "", false},
		{"off", "", false},
	} {
		got, err := ParseRLSMode(tc.raw)
		if tc.ok && (err != nil || got != tc.want) {
			t.Fatalf("ParseRLSMode(%q) = %q, %v; want %q", tc.raw, got, err, tc.want)
		}
		if !tc.ok && !errors.Is(err, ErrInvalidRLSMode) {
			t.Fatalf("ParseRLSMode(%q) expected ErrInvalidRLSMode, got %v", tc.raw, err)
		}
	}

	if _, err := RLSModeFromConfig(nil, ""); !errors.Is(err, ErrInvalidRLSMode) {
		t.Fatalf("nil reader expected ErrInvalidRLSMode, got %v", err)
	}
	if got, err := RLSModeFromConfig(mapReader{}, ""); err != nil || got != RLSEnforced {
		t.Fatalf("missing key = %q, %v; want enforced", got, err)
	}
	if got, err := RLSModeFromConfig(mapReader{"database.postgres.rls_mode": "app_only"}, ""); err != nil || got != RLSAppOnly {
		t.Fatalf("app_only key = %q, %v", got, err)
	}
	if _, err := RLSModeFromConfig(mapReader{"custom.rls": "nope"}, "custom.rls"); !errors.Is(err, ErrInvalidRLSMode) {
		t.Fatalf("invalid custom key expected ErrInvalidRLSMode, got %v", err)
	}

	// Dialect.WithRLSMode & Effective preservation
	d := PostgresDialect.WithRLSMode(RLSAppOnly)
	if d.EffectiveRLSMode() != RLSAppOnly || d.Effective().EffectiveRLSMode() != RLSAppOnly {
		t.Fatalf("expected PostgresDialect to preserve app_only: %+v", d)
	}
	if got := (Dialect{Engine: EnginePostgres, PostgresRLSMode: RLSAppOnly}).Effective().EffectiveRLSMode(); got != RLSAppOnly {
		t.Fatalf("partial Postgres dialect lost PostgresRLSMode: %q", got)
	}
	if MySQLDialect.EffectiveRLSMode() != RLSEnforced || MySQLDialect.WithRLSMode(RLSAppOnly).EffectiveRLSMode() != RLSEnforced {
		t.Fatal("non-postgres dialects should remain default/unchanged")
	}

	// DialectFromConfig picks up database.postgres.rls_mode
	cfgReader, err := config.NewLoader(nil).Load([]config.Source{{
		Name: "defaults",
		Values: map[string]string{
			"database.driver":            "postgres",
			"database.postgres.rls_mode": "app_only",
		},
	}})
	if err != nil {
		t.Fatalf("config Load: %v", err)
	}
	resolved, err := DialectFromConfig(cfgReader, "")
	if err != nil || resolved.Engine != EnginePostgres || resolved.EffectiveRLSMode() != RLSAppOnly {
		t.Fatalf("DialectFromConfig = %+v, %v", resolved, err)
	}

	badReader, err := config.NewLoader(nil).Load([]config.Source{{
		Name: "defaults",
		Values: map[string]string{
			"database.driver":            "postgres",
			"database.postgres.rls_mode": "disabled",
		},
	}})
	if err != nil {
		t.Fatalf("config Load bad: %v", err)
	}
	if _, err := DialectFromConfig(badReader, ""); !errors.Is(err, ErrInvalidRLSMode) {
		t.Fatalf("DialectFromConfig invalid rls_mode expected ErrInvalidRLSMode, got %v", err)
	}
}
