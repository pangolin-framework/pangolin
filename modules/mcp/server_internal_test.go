package mcp

import (
	"testing"

	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestServerInternalHelpersCoverage(t *testing.T) {
	// cloneSchemaMap: nil, unmarshalable channel fallback, and normal nested map/slice.
	if got := cloneSchemaMap(nil); got["type"] != "object" {
		t.Fatalf("cloneSchemaMap(nil) = %#v", got)
	}
	bad := map[string]any{"bad": make(chan int)}
	if got := cloneSchemaMap(bad); got["bad"] == nil {
		t.Fatalf("cloneSchemaMap fallback failed: %#v", got)
	}
	okMap := map[string]any{"type": "object", "items": []any{"a"}, "nested": map[string]any{"k": "v"}}
	if got := cloneSchemaMap(okMap); got["type"] != "object" {
		t.Fatalf("cloneSchemaMap normal failed: %#v", got)
	}

	// injectEnvelopeSchema: missing properties map, existing field no-op.
	schemaNoProps := map[string]any{"type": "object"}
	injectEnvelopeSchema(schemaNoProps, "_scope")
	props, ok := schemaNoProps["properties"].(map[string]any)
	if !ok || props["_scope"] == nil {
		t.Fatalf("injectEnvelopeSchema did not inject _scope: %#v", schemaNoProps)
	}
	sentinel := map[string]any{"type": "string"}
	props["_scope"] = sentinel
	injectEnvelopeSchema(schemaNoProps, "_scope")
	if _, isStr := props["_scope"].(map[string]any)["type"]; !isStr || props["_scope"].(map[string]any)["type"] != "string" {
		t.Fatalf("injectEnvelopeSchema overwrote existing property: %#v", props["_scope"])
	}

	// mapCallError branches across sentinel errors.
	cases := []struct {
		err  error
		want string
	}{
		{&aitools.ApprovalRequiredError{ApprovalID: "ap-1"}, "APPROVAL_REQUIRED"},
		{scope.ErrRequired, "SCOPE_REQUIRED"},
		{scope.ErrHintConflict, "SCOPE_HINT_CONFLICT"},
		{scope.ErrDenied, "PERMISSION_DENIED"},
		{scope.ErrKindUnsupported, "SCOPE_KIND_UNSUPPORTED"},
		{aitools.ErrPolicyDenied, "POLICY_DENIED"},
		{aitools.ErrApprovalInvalidated, "APPROVAL_INVALIDATED"},
		{aitools.ErrApprovalExpired, "APPROVAL_EXPIRED"},
		{aitools.ErrApprovalClaimConflict, "APPROVAL_CONFLICT"},
		{identity.ErrUnauthenticated, "UNAUTHENTICATED"},
		{aitools.ErrInvalid, "TOOL_ERROR"},
	}
	for _, tc := range cases {
		res := mapCallError(tc.err)
		if !res.IsError {
			t.Fatalf("expected IsError for %v", tc.err)
		}
		sc, ok := res.StructuredContent.(map[string]any)
		if !ok || sc["code"] != tc.want {
			t.Fatalf("mapCallError(%v) code=%v want=%s", tc.err, sc["code"], tc.want)
		}
	}
}
