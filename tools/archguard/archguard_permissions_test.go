package archguard

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckUndefinedPermissions(t *testing.T) {
	dir := t.TempDir()
	src := `package orders

import (
	"context"
	"github.com/pangolin-framework/pangolin/security/policy"
)

const permGoodConst = "orders.read"
const permBadConst = "orders.typo"

func Run(ctx context.Context, a policy.Authorizer) error {
	_ = policy.Require(ctx, a, "orders.read", nil)
	_ = policy.Require(ctx, a, permGoodConst, nil)
	_ = policy.Require(ctx, a, "orders.ghost", nil)
	_ = a.Authorize(ctx, permBadConst)
	//archguard:allow-dynamic-permission reason=plugin permission resolved at runtime
	_ = a.Authorize(ctx, "orders.escaped")
	return nil
}
`
	if err := os.WriteFile(filepath.Join(dir, "orders.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	violations, err := Check(Config{
		RootDir:            dir,
		ModulePath:         "github.com/pangolin-framework/pangolin",
		DefinedPermissions: []string{"orders.read", "orders.write"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) != 2 {
		t.Fatalf("got %d violations (%v), want 2", len(violations), violations)
	}
	for _, v := range violations {
		if v.Rule != "PERMISSION_UNDEFINED" {
			t.Fatalf("unexpected rule %q: %v", v.Rule, v)
		}
	}
}
