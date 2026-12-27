// Package demo supplies sample data and deliberate faults for the local HTTP tutorial.
package demo

import (
	"context"
	"database/sql"

	"example.com/pangolin-basics/checkout/application"
	"example.com/pangolin-basics/checkout/domain"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func Prepare(ctx context.Context, pool *sql.DB) error {
	const owner = "tenant_id TEXT NOT NULL, scope_kind TEXT NOT NULL, scope_id TEXT NOT NULL, "
	const key = "PRIMARY KEY (tenant_id,scope_kind,scope_id,"
	exec := func(q string, args ...any) error {
		_, err := pool.ExecContext(ctx, q, args...)
		return err
	}
	if err := exec("CREATE TABLE orders (" + owner +
		"id TEXT, customer TEXT, status TEXT, discount INTEGER, due INTEGER, version INTEGER, " + key + "id))"); err != nil {
		return err
	}
	if err := exec("CREATE TABLE lines (" + owner +
		"order_id TEXT, id TEXT, price INTEGER, units INTEGER, version INTEGER, " + key + "order_id,id))"); err != nil {
		return err
	}
	if err := exec("CREATE TABLE receipts (" + owner +
		"order_id TEXT, version INTEGER, due INTEGER, " + key + "order_id))"); err != nil {
		return err
	}
	for _, id := range []string{"O-7", "O-8"} {
		if err := exec("INSERT INTO orders VALUES ('shop','tenant','shop',?,'C-1','draft',0,0,1)", id); err != nil {
			return err
		}
		if err := exec("INSERT INTO lines VALUES ('shop','tenant','shop',?,'L-1',350,2,1)", id); err != nil {
			return err
		}
		if err := exec("INSERT INTO lines VALUES ('shop','tenant','shop',?,'L-2',300,1,1)", id); err != nil {
			return err
		}
	}
	return nil
}

// Authorize uses public demo tokens only on the local loopback server.
func Authorize(ctx context.Context, token string, write bool) (context.Context, error) {
	var actor string
	switch token {
	case "demo-clerk":
		actor = "clerk"
	case "demo-reader":
		if write {
			return nil, scope.ErrDenied
		}
		actor = "reader"
	default:
		return nil, identity.ErrUnauthenticated
	}

	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: actor, Kind: "user"}, "shop", true
	})
	return resolver.Bind(ctx, scope.ScopeRef{TenantID: "shop", Kind: "tenant", ID: "shop"})
}

func Member(ctx context.Context, customer string) (domain.Membership, error) {
	binding, ok := scope.Current(ctx)
	if !ok || binding.Ref != (scope.ScopeRef{TenantID: "shop", Kind: "tenant", ID: "shop"}) || customer != "C-1" {
		return domain.Membership{}, scope.ErrDenied
	}
	return domain.Membership{Customer: customer, Active: true}, nil
}

// CheckReceipt runs after the receipt insert, before the root commits.
func CheckReceipt(_ context.Context, value any) error {
	if value.(domain.OrderConfirmed).OrderID == "O-8" {
		return application.ErrReceiptCheck
	}
	return nil
}
