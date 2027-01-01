package archguard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckAuthzDesignAdvisoryBehavior(t *testing.T) {
	if _, err := CheckAuthzDesign(AuthzDesignConfig{}); err == nil {
		t.Fatal("expected error for empty RootDir")
	}

	dir := t.TempDir()
	modDir := filepath.Join(dir, "modules", "gitrepo")
	if err := os.MkdirAll(modDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/demo\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	src := `package gitrepo

import (
	"context"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/external"
	"github.com/pangolin-framework/pangolin/security/scope/hierarchy"
)

type BadProvider struct{}

func (BadProvider) Authorize(ctx context.Context, b scope.ScopeBinding, perm string) error {
	return nil
}

type GoodProvider struct {
	authz policy.Authorizer
}

func (g GoodProvider) Authorize(ctx context.Context, b scope.ScopeBinding, perm string) error {
	return g.authz.Authorize(ctx, perm)
}

func wire() {
	_ = hierarchy.ProviderConfig{
		AuthorizeFunc: func(context.Context, hierarchy.Queryer, scope.ScopeBinding, string) error { return nil },
	}
	_ = hierarchy.ProviderConfig{
		AuthorizeFunc: nil,
	}
	_ = external.ProviderConfig{
		CustomAuthorizeEscapeHatch: func(context.Context, external.ExternalSnapshot, string) error { return nil },
	}
	_ = external.ProviderConfig{
		CustomAuthorizeEscapeHatch: nil,
	}
}
`
	if err := os.WriteFile(filepath.Join(modDir, "provider.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	// _test.go files are skipped.
	if err := os.WriteFile(filepath.Join(modDir, "provider_test.go"), []byte("package gitrepo\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	report, err := CheckAuthzDesign(AuthzDesignConfig{RootDir: dir})
	if err != nil {
		t.Fatalf("CheckAuthzDesign: %v", err)
	}
	if len(report.Warnings) != 3 {
		t.Fatalf("expected 3 advisory warnings (BadProvider.Authorize, hierarchy.AuthorizeFunc, external.CustomAuthorizeEscapeHatch), got %d: %+v", len(report.Warnings), report.Warnings)
	}
	for _, w := range report.Warnings {
		if w.Rule != RuleAuthzCustomScopeAuthorizeAdvisory || !strings.Contains(w.String(), "[ADVISORY]") {
			t.Fatalf("unexpected warning: %+v", w)
		}
	}
	// Ensure Check() itself does NOT block on advisory findings.
	vs, err := Check(Config{
		RootDir:                dir,
		ModulePath:             "example.com/demo",
		EnforceAppArchitecture: true,
	})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	for _, v := range vs {
		if v.Rule == RuleAuthzCustomScopeAuthorizeAdvisory {
			t.Fatalf("advisory must never enter blocking Check(): %+v", v)
		}
	}
}

func TestArchguardV012AllowsDecisionsPolicyBridge(t *testing.T) {
	dir := t.TempDir()
	bridgeDir := filepath.Join(dir, "modules", "decisions", "policy")
	if err := os.MkdirAll(bridgeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module github.com/pangolin-framework/pangolin\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	src := `package policybridge

import (
	"github.com/pangolin-framework/pangolin/modules/decisions"
	"github.com/pangolin-framework/pangolin/security/policy"
)

var (
	_ *decisions.Service
	_ policy.RuleEvaluator
)
`
	if err := os.WriteFile(filepath.Join(bridgeDir, "bridge.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	vs, err := Check(Config{RootDir: dir, ModulePath: "github.com/pangolin-framework/pangolin"})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vs {
		if v.Rule == "V012_MODULE_ISOLATION" {
			t.Fatalf("modules/decisions/policy must be allowed to bridge decisions and security/policy, got: %+v", v)
		}
	}
}
