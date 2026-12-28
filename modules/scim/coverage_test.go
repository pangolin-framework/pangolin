package scim_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/scim"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestSCIMComprehensiveFilterPatchAndServiceCoverage(t *testing.T) {
	// RegisterPermissions
	pb := policy.NewDefinitionBuilder()
	if err := scim.RegisterPermissions(nil); !errors.Is(err, scim.ErrInvalid) {
		t.Fatal("expected ErrInvalid on nil builder")
	}
	if err := scim.RegisterPermissions(pb); err != nil {
		t.Fatal(err)
	}

	// Filter parser & CompileFilterSQL across all operators + errors.
	userCols := map[string]scim.FilterColumn{
		"userName":     {Column: "user_name", Nullable: true},
		"externalId":   {Column: "external_id", Nullable: true},
		"id":           {Column: "id"},
		"active":       {Column: "active"},
		"displayName":  {Column: "display_name", Nullable: true},
		"emails.value": {Column: "primary_email", Nullable: true},
	}
	u := scim.UserResource{
		ID: "u1", UserName: "alice", ExternalID: "ext1", DisplayName: "Alice Smith",
		Emails: []scim.EmailValue{{Value: "alice@corp.test", Type: "work"}},
	}
	for _, f := range []string{
		"",
		`userName eq "alice"`,
		`userName ne "bob"`,
		`userName ne null`,
		`userName eq null`,
		`externalId pr`,
		`displayName co "lic"`,
		`displayName sw "Ali"`,
		`displayName ew "ith"`,
		`userName gt "a"`,
		`userName ge "alice"`,
		`userName lt "z"`,
		`userName le "alice"`,
		`active eq true`,
		`active ne false`,
		`emails.value co "corp"`,
		`not (userName eq "bob")`,
		`(userName eq "alice" or externalId eq "ext2") and active eq true`,
		scim.SchemaUser + `:userName eq "alice"`,
		`userName co "100%_a\\b"`,
	} {
		expr, err := scim.ParseFilter("User", f)
		if err != nil {
			t.Fatalf("ParseFilter(%q): %v", f, err)
		}
		_ = scim.EvalUserFilter(expr, u)
		if expr != nil {
			fn, err := scim.CompileFilterSQL(expr, userCols)
			if err != nil {
				t.Fatalf("CompileFilterSQL(%q): %v", f, err)
			}
			wb := database.NewWhereBuilder(database.SQLiteDialect, "")
			fn(wb)
			if _, _, err := wb.Build(); err != nil {
				t.Fatalf("Build SQL (%q): %v", f, err)
			}
		}
	}
	// Invalid filters.
	for _, bad := range []string{
		`(userName eq "a"`,
		`userName eq "unterminated`,
		`userName eq "bad\`,
		`userName eq 12.34.56`,
		`userName badop "a"`,
		`userName eq`,
		`userName`,
		`userName @ "a"`,
		`userName eq "a" extra`,
		`unknownType eq "a"`,
		`123 eq "a"`,
	} {
		if _, err := scim.ParseFilter("User", bad); !errors.Is(err, scim.ErrInvalidFilter) {
			t.Fatalf("expected ErrInvalidFilter for %q, got %v", bad, err)
		}
	}
	// Group filter.
	gExpr, err := scim.ParseFilter("Group", scim.SchemaGroup+`:displayName sw "Eng" and externalId pr`)
	if err != nil || !scim.EvalGroupFilter(gExpr, scim.GroupResource{ID: "g1", DisplayName: "Engineering", ExternalID: "ge1"}) {
		t.Fatalf("group filter failed: %v", err)
	}
	if _, err := scim.ParseFilter("Unknown", `id eq "1"`); !errors.Is(err, scim.ErrInvalidFilter) {
		t.Fatal("expected unknown resource type rejected")
	}

	// PatchUser: every branch (add/replace/remove, name, enterprise, emails, errors).
	var pu scim.UserResource
	if err := scim.ApplyUserPatch(nil, nil); !errors.Is(err, scim.ErrInvalid) {
		t.Fatal("expected ErrInvalid nil user")
	}
	if err := scim.ApplyUserPatch(&pu, []scim.PatchOperation{
		{Op: "replace", Path: "userName", Value: "alice"},
		{Op: "replace", Path: "externalId", Value: "e1"},
		{Op: "replace", Path: "displayName", Value: "Alice"},
		{Op: "replace", Path: "name", Value: map[string]any{"formatted": "Alice S", "givenName": "Alice", "familyName": "Smith"}},
		{Op: "replace", Path: "emails", Value: []any{map[string]any{"value": "a@b.c", "type": "work", "primary": "true"}}},
		{Op: "add", Path: "emails", Value: map[string]any{"value": "a2@b.c", "type": "home", "primary": false}},
		{Op: "replace", Path: `emails[type eq "home"].type`, Value: "personal"},
		{Op: "replace", Path: `emails[type eq "personal"].primary`, Value: "true"},
		{Op: "replace", Path: `emails[primary eq true].value`, Value: "p@b.c"},
		{Op: "replace", Path: scim.SchemaEnterpriseUser, Value: map[string]any{
			"employeeNumber": "1", "costCenter": "c1", "organization": "org", "division": "div", "department": "dep",
			"manager": map[string]any{"value": "m1", "displayName": "Boss"},
		}},
		{Op: "replace", Path: scim.SchemaEnterpriseUser + ":manager.displayName", Value: "Boss2"},
		{Op: "remove", Path: scim.SchemaEnterpriseUser + ":manager.displayName"},
		{Op: "remove", Path: scim.SchemaEnterpriseUser + ":manager.value"},
		{Op: "remove", Path: scim.SchemaEnterpriseUser + ":manager"},
		{Op: "remove", Path: scim.SchemaEnterpriseUser + ":employeeNumber"},
		{Op: "remove", Path: scim.SchemaEnterpriseUser + ":costCenter"},
		{Op: "remove", Path: scim.SchemaEnterpriseUser + ":organization"},
		{Op: "remove", Path: scim.SchemaEnterpriseUser + ":division"},
		{Op: "remove", Path: scim.SchemaEnterpriseUser + ":department"},
		{Op: "remove", Path: scim.SchemaEnterpriseUser},
		{Op: "remove", Path: `emails[type eq "personal"]`},
		{Op: "remove", Path: `emails[type eq "work"].value`},
		{Op: "remove", Path: `emails[type eq "work"].type`},
		{Op: "remove", Path: `emails[type eq "work"].primary`},
		{Op: "remove", Path: "emails"},
		{Op: "remove", Path: "name.formatted"},
		{Op: "remove", Path: "name.givenName"},
		{Op: "remove", Path: "name.familyName"},
		{Op: "remove", Path: "name"},
		{Op: "remove", Path: "externalId"},
		{Op: "remove", Path: "displayName"},
		{Op: "remove", Path: "active"},
	}); err != nil {
		t.Fatalf("ApplyUserPatch full: %v", err)
	}
	for _, bad := range []scim.PatchOperation{
		{Op: "invalid"},
		{Op: "replace", Value: "not-map"},
		{Op: "remove", Path: "userName"},
		{Op: "replace", Path: "userName", Value: ""},
		{Op: "replace", Path: "active", Value: "maybe"},
		{Op: "replace", Path: "name", Value: "not-map"},
		{Op: "replace", Path: "emails", Value: "bad"},
		{Op: "replace", Path: scim.SchemaEnterpriseUser, Value: "bad"},
		{Op: "replace", Path: scim.SchemaEnterpriseUser + ":manager", Value: "bad"},
		{Op: "replace", Path: scim.SchemaEnterpriseUser + ":nope", Value: "x"},
		{Op: "replace", Path: "emails[bad]", Value: "x"},
		{Op: "replace", Path: `emails[type eq "work"].bad`, Value: "x"},
		{Op: "replace", Path: "unknown.path", Value: "x"},
	} {
		if err := scim.ApplyUserPatch(&pu, []scim.PatchOperation{bad}); err == nil {
			t.Fatalf("expected error for user patch %+v", bad)
		}
	}

	// PatchGroup branches + errors.
	var pg scim.GroupResource
	if err := scim.ApplyGroupPatch(nil, nil); !errors.Is(err, scim.ErrInvalid) {
		t.Fatal("expected ErrInvalid nil group")
	}
	if err := scim.ApplyGroupPatch(&pg, []scim.PatchOperation{
		{Op: "Replace", Value: map[string]any{"displayName": "Ops", "externalId": "eg1"}},
		{Op: "Add", Path: "members", Value: map[string]any{"value": "u1", "display": "Alice", "type": "User"}},
		{Op: "Replace", Path: "members", Value: []any{map[string]any{"value": "u1"}, map[string]any{"value": "u2"}}},
		{Op: "Remove", Path: "members", Value: []any{map[string]any{"value": "u2"}}},
		{Op: "Remove", Path: "members"},
		{Op: "Remove", Path: "externalId"},
	}); err != nil {
		t.Fatalf("ApplyGroupPatch full: %v", err)
	}
	for _, bad := range []scim.PatchOperation{
		{Op: "bad"},
		{Op: "replace", Value: 123},
		{Op: "replace", Path: "id", Value: "x"},
		{Op: "remove", Path: "displayName"},
		{Op: "replace", Path: "displayName", Value: ""},
		{Op: "replace", Path: "members", Value: "bad"},
		{Op: "replace", Path: "members", Value: []any{map[string]any{"display": "no-value"}}},
		{Op: "add", Path: `members[value eq "u1"]`, Value: "x"},
		{Op: "replace", Path: "members[bad]", Value: "x"},
		{Op: "replace", Path: "nope", Value: "x"},
	} {
		if err := scim.ApplyGroupPatch(&pg, []scim.PatchOperation{bad}); err == nil {
			t.Fatalf("expected error for group patch %+v", bad)
		}
	}

	// Service CRUD coverage: GetUser, ReplaceUser, CreateGroup, GetGroup, ListGroups, ReplaceGroup, DeleteGroup, errors.
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	if _, err := scim.NewService(scim.Config{}); !errors.Is(err, scim.ErrInvalid) {
		t.Fatal("expected ErrInvalid empty cfg")
	}
	ctx, svc, _, grants, _, _, _ := newSCIMTestEnv(t)
	_ = clk
	tScope := scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"}
	_, _ = grants.CreateRole(ctx, policy.Role{Scope: tScope, ID: "r_eng", Name: "r_eng"})

	if _, err := svc.GetUser(context.Background(), "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if _, err := svc.GetUser(ctx, "missing"); !errors.Is(err, scim.ErrNotFound) {
		t.Fatal("expected not found")
	}
	u1, err := svc.CreateUser(ctx, scim.UserResource{UserName: "cov1@corp.test"})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := svc.GetUser(ctx, u1.ID); err != nil || got.ID != u1.ID {
		t.Fatalf("GetUser = (%+v, %v)", got, err)
	}
	if _, err := svc.ReplaceUser(ctx, u1.ID, scim.UserResource{UserName: "cov1@corp.test", DisplayName: "Cov1b"}); err != nil {
		t.Fatal(err)
	}
	g, err := svc.CreateGroup(ctx, scim.GroupResource{DisplayName: "Engineering", Members: []scim.GroupMember{{Value: u1.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	if gotG, err := svc.GetGroup(ctx, g.ID); err != nil || gotG.ID != g.ID {
		t.Fatalf("GetGroup = (%+v, %v)", gotG, err)
	}
	if _, err := svc.GetGroup(ctx, "missing"); !errors.Is(err, scim.ErrNotFound) {
		t.Fatal("expected group not found")
	}
	if lr, err := svc.ListGroups(ctx, `displayName sw "Eng"`, 1, 10); err != nil || lr.TotalResults != 1 {
		t.Fatalf("ListGroups = (%+v, %v)", lr, err)
	}
	if _, err := svc.ReplaceGroup(ctx, g.ID, scim.GroupResource{DisplayName: "Engineering", Members: []scim.GroupMember{{Value: u1.ID}}}); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteGroup(ctx, g.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteGroup(ctx, "missing"); !errors.Is(err, scim.ErrNotFound) {
		t.Fatal("expected delete group not found")
	}
	// Inactive create triggers deprovision path cleanly.
	f := false
	if _, err := svc.CreateUser(ctx, scim.UserResource{UserName: "inactive@corp.test", Active: &f}); err != nil {
		t.Fatal(err)
	}
}
