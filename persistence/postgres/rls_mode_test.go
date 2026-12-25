package postgres

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

func TestResourceAppOnlySkipsSetConfigAndReportsTruthfulCapabilities(t *testing.T) {
	var mu sync.Mutex
	var queries []string
	pool, _ := newFakePGPool(t, func(sqlStr string) fakePGResult {
		mu.Lock()
		queries = append(queries, sqlStr)
		mu.Unlock()
		switch {
		case strings.HasPrefix(strings.ToUpper(strings.TrimSpace(sqlStr)), "BEGIN"),
			strings.HasPrefix(strings.ToUpper(strings.TrimSpace(sqlStr)), "COMMIT"),
			strings.HasPrefix(strings.ToUpper(strings.TrimSpace(sqlStr)), "ROLLBACK"):
			return fakePGResult{tag: "OK"}
		case strings.Contains(sqlStr, "set_config"):
			return fakePGResult{cols: []string{"s"}, colOIDs: []uint32{25}, rows: [][]string{{"ok"}}, tag: "SELECT 1"}
		default:
			return fakePGResult{cols: []string{"n"}, colOIDs: []uint32{23}, rows: [][]string{{"1"}}, tag: "SELECT 1"}
		}
	})

	appOnly := &Resource{Pool: pool, Key: "pg-app-only", RLSMode: RLSAppOnly}
	if caps := appOnly.Capabilities(); caps.RowLevelSecurity {
		t.Fatal("app_only must report Capabilities().RowLevelSecurity == false")
	}
	if err := database.Admit(appOnly.Capabilities(), database.Requirements{RowLevelSecurity: true}); !errors.Is(err, database.ErrCapabilityRequired) {
		t.Fatalf("expected ErrCapabilityRequired for RLS requirement in app_only, got %v", err)
	}
	if appOnly.Dialect().EffectiveRLSMode() != RLSAppOnly {
		t.Fatalf("expected Dialect RLSMode app_only, got %q", appOnly.Dialect().EffectiveRLSMode())
	}

	// Verify enforced default still reports RowLevelSecurity == true.
	enforced := &Resource{Pool: pool, Key: "pg-enforced"}
	if !enforced.Capabilities().RowLevelSecurity || enforced.EffectiveRLSMode() != RLSEnforced {
		t.Fatal("default Resource must report RLSEnforced and RowLevelSecurity == true")
	}

	// Invalid RLSMode fails closed on Begin.
	invalid := &Resource{Pool: pool, Key: "pg-bad", RLSMode: RLSMode("maybe")}
	ctx := trustedContext(t)
	if _, _, err := invalid.Begin(ctx, uow.EffectiveOptions{Transactional: true, Mode: uow.ReadOnly, Isolation: uow.ReadCommitted, DatabaseKey: "pg-bad"}); !errors.Is(err, database.ErrInvalidRLSMode) {
		t.Fatalf("invalid RLSMode expected ErrInvalidRLSMode, got %v", err)
	}

	// app_only Begin issues strictly zero set_config statements.
	workCtx, tx, err := appOnly.Begin(ctx, uow.EffectiveOptions{Transactional: true, Mode: uow.ReadOnly, Isolation: uow.ReadCommitted, DatabaseKey: "pg-app-only"})
	if err != nil {
		t.Fatalf("appOnly.Begin: %v", err)
	}
	if workCtx == nil || tx == nil {
		t.Fatal("expected non-nil workCtx and tx")
	}
	if err := tx.Rollback(context.Background()); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	mu.Lock()
	for _, q := range queries {
		if strings.Contains(q, "set_config") {
			mu.Unlock()
			t.Fatalf("app_only Begin must NOT execute set_config, saw %q", q)
		}
	}
	mu.Unlock()
}

func TestValidateAppRoleAppOnly(t *testing.T) {
	ctx := context.Background()

	ownerHandler := func(sqlStr string) fakePGResult {
		switch {
		case strings.Contains(sqlStr, "pg_has_role(current_user, oid, 'MEMBER')"):
			return fakePGResult{cols: []string{"rolname", "rolsuper", "rolbypassrls"}, colOIDs: []uint32{25, 16, 16}, tag: "SELECT 0"}
		case strings.Contains(sqlStr, "FROM pg_roles"):
			return fakePGResult{cols: []string{"rolname", "rolsuper", "rolbypassrls"}, colOIDs: []uint32{25, 16, 16}, rows: [][]string{{"app_owner", "f", "f"}}, tag: "SELECT 1"}
		case strings.Contains(sqlStr, "FROM unnest("):
			return fakePGResult{cols: []string{"s"}, colOIDs: []uint32{25}, tag: "SELECT 0"}
		case strings.Contains(sqlStr, "relforcerowsecurity"):
			// Role owns the table and FORCE RLS is disabled — allowed in app_only!
			return fakePGResult{cols: []string{"owns", "relrowsecurity", "relforcerowsecurity"}, colOIDs: []uint32{16, 16, 16}, rows: [][]string{{"t", "f", "f"}}, tag: "SELECT 1"}
		default:
			return fakePGResult{cols: []string{"nspname", "relname"}, colOIDs: []uint32{25, 25}, tag: "SELECT 0"}
		}
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	pool, _ := newFakePGPool(t, ownerHandler)
	res := &Resource{Pool: pool, RLSMode: RLSAppOnly}
	if err := res.ValidateAppRole(ctx,
		WithLogger(logger),
		WithOwnedSchemas("pangolin"),
		WithForceRLSTables(TableRef{Schema: "pangolin", Table: "resource_scopes"}),
	); err != nil {
		t.Fatalf("app_only should permit non-superuser owner role: %v", err)
	}
	if !strings.Contains(logBuf.String(), "postgres_rls_mode=app_only") {
		t.Fatalf("expected warning log mentioning postgres_rls_mode=app_only, got %q", logBuf.String())
	}

	// Superuser still rejected in app_only unless WithAllowSuperuser(true).
	superPool, _ := newFakePGPool(t, func(sqlStr string) fakePGResult {
		return fakePGResult{cols: []string{"rolname", "rolsuper", "rolbypassrls"}, colOIDs: []uint32{25, 16, 16}, rows: [][]string{{"postgres", "t", "f"}}, tag: "SELECT 1"}
	})
	if err := ValidateAppRole(ctx, superPool, WithRLSMode(RLSAppOnly)); !errors.Is(err, ErrUnsafeRole) {
		t.Fatalf("expected SUPERUSER rejected in app_only without override, got %v", err)
	}
	if err := ValidateAppRole(ctx, superPool, WithRLSMode(RLSAppOnly), WithAllowSuperuser(true), WithLogger(logger)); err != nil {
		t.Fatalf("expected SUPERUSER allowed with WithAllowSuperuser(true): %v", err)
	}

	// Invalid mode rejected.
	if err := ValidateAppRole(ctx, pool, WithRLSMode(RLSMode("invalid"))); !errors.Is(err, ErrUnsafeRole) {
		t.Fatalf("expected invalid RLS mode ErrUnsafeRole, got %v", err)
	}

	// Missing table still fails closed in app_only.
	missingPool, _ := newFakePGPool(t, func(sqlStr string) fakePGResult {
		if strings.Contains(sqlStr, "FROM pg_roles") && !strings.Contains(sqlStr, "MEMBER") {
			return fakePGResult{cols: []string{"rolname", "rolsuper", "rolbypassrls"}, colOIDs: []uint32{25, 16, 16}, rows: [][]string{{"app_owner", "f", "f"}}, tag: "SELECT 1"}
		}
		if strings.Contains(sqlStr, "relforcerowsecurity") {
			return fakePGResult{cols: []string{"owns", "relrowsecurity", "relforcerowsecurity"}, colOIDs: []uint32{16, 16, 16}, tag: "SELECT 0"}
		}
		return fakePGResult{cols: []string{"rolname", "rolsuper", "rolbypassrls"}, colOIDs: []uint32{25, 16, 16}, tag: "SELECT 0"}
	})
	if err := ValidateAppRole(ctx, missingPool, WithRLSMode(RLSAppOnly), WithForceRLSTables(TableRef{Schema: "pangolin", Table: "missing"})); !errors.Is(err, ErrUnsafeRole) {
		t.Fatalf("expected missing table ErrUnsafeRole in app_only, got %v", err)
	}
}
