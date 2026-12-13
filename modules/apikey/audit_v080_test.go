package apikey_test

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// D-16: NewWorkerRevalidateRequest constructs a hardened, auditable
// RevalidateRequest with LockRow=true enforced and rejects missing target,
// keyID, or permission.
func TestAuditD16WorkerRevalidateRequestBuilder(t *testing.T) {
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}

	if _, err := apikey.NewWorkerRevalidateRequest(scope.ScopeRef{}, "k1", "orders.write", nil, nil); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("invalid scope = %v, want ErrInvalid", err)
	}
	if _, err := apikey.NewWorkerRevalidateRequest(t1, "", "orders.write", nil, nil); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("empty keyID = %v, want ErrInvalid", err)
	}
	if _, err := apikey.NewWorkerRevalidateRequest(t1, " k1 ", "orders.write", nil, nil); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("whitespace keyID = %v, want ErrInvalid", err)
	}
	if _, err := apikey.NewWorkerRevalidateRequest(t1, "k1", "", nil, nil); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("empty permission = %v, want ErrInvalid", err)
	}
	req, err := apikey.NewWorkerRevalidateRequest(t1, "k1", "orders.write", nil, nil)
	if err != nil {
		t.Fatalf("NewWorkerRevalidateRequest valid = %v", err)
	}
	if !req.LockRow || req.Target != t1 || req.KeyID != "k1" || req.Permission != "orders.write" {
		t.Fatalf("unexpected RevalidateRequest: %+v", req)
	}
	_ = context.Background()
}
