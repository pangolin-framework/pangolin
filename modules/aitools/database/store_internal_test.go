package database

import (
	"database/sql"
	"testing"
	"time"
)

func TestInternalTimestampAndJoinHelpers(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	if got := joinComma(nil); got != "" {
		t.Fatalf("expected empty, got %q", got)
	}
	if got := joinComma([]string{"a", "b"}); got != "a, b" {
		t.Fatalf("expected a, b got %q", got)
	}
	for _, empty := range []any{
		nil,
		"",
		[]byte{},
		sql.NullString{Valid: false},
		sql.NullString{Valid: true, String: ""},
		sql.NullTime{Valid: false},
	} {
		if _, ok, err := parseOptionalTimestamp(empty); err != nil || ok {
			t.Fatalf("expected empty timestamp for %#v, got ok=%v err=%v", empty, ok, err)
		}
	}
	if ts, ok, err := parseOptionalTimestamp(sql.NullString{Valid: true, String: "2026-12-22T12:00:00Z"}); err != nil || !ok || !ts.Equal(now) {
		t.Fatalf("NullString parse failed: %v %v %v", ts, ok, err)
	}
	if ts, ok, err := parseOptionalTimestamp(sql.NullTime{Valid: true, Time: now}); err != nil || !ok || !ts.Equal(now) {
		t.Fatalf("NullTime parse failed: %v %v %v", ts, ok, err)
	}
	if _, _, err := parseOptionalTimestamp("not-a-timestamp"); err == nil {
		t.Fatal("expected parse error for invalid timestamp")
	}
}
