package audit

import (
	"errors"
	"testing"
	"time"
)

func TestDiffBuilderRecordsOnlyChangedAndGuardsSensitiveKeys(t *testing.T) {
	var rec Record
	err := NewDiff().
		String("title", "old", "new").
		String("unchanged", "same", "same").
		Int64("amount", 100, 250).
		Bool("active", false, true).
		Masked("bank_account", "****1234", "****5678").
		Apply(&rec)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	v, ok := rec.Extra.Get("changes")
	if !ok {
		t.Fatal("expected changes in Record.Extra")
	}
	items, ok := v.([]any)
	if !ok || len(items) != 4 {
		t.Fatalf("changes len = %T %v, want 4", v, v)
	}
	// Ensure hash chain commits to changes via v3 encoding.
	sr := StoredRecord{
		ID:            "r1",
		TenantID:      "t1",
		ScopeKind:     "tenant",
		ScopeID:       "t1",
		PrincipalKind: "user",
		PrincipalID:   "alice",
		Action:        "order.update",
		Resource:      "order:1",
		Result:        "ok",
		Trace:         "tr1",
		At:            time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC),
		Extra:         rec.Extra,
	}
	h1 := ComputeEntryHash(1, GenesisHash, sr)
	sr.Extra = sr.Extra.Clone()
	sr.Extra.Set("changes", []any{map[string]any{"field": "title", "old": "old", "new": "tampered"}})
	h2 := ComputeEntryHash(1, GenesisHash, sr)
	if h1 == h2 {
		t.Fatal("hash chain did not commit to diff changes")
	}

	// Unmasked sensitive key fails closed.
	err = NewDiff().String("password", "a", "b").Apply(&rec)
	if !errors.Is(err, ErrSensitiveExtraKey) {
		t.Fatalf("unmasked password diff = %v, want ErrSensitiveExtraKey", err)
	}
	// Masked bearer value fails closed.
	err = NewDiff().Masked("api_token", "Bearer secret", "****").Apply(&rec)
	if !errors.Is(err, ErrSensitiveExtraKey) {
		t.Fatalf("masked bearer diff = %v, want ErrSensitiveExtraKey", err)
	}
}
