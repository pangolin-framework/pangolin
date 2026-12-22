package database

import (
	"testing"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
)

func TestInternalBoolAndErrorHelpers(t *testing.T) {
	if got := boolParam(dbport.PostgresDialect, true); got != true {
		t.Fatalf("expected true, got %#v", got)
	}
	if b, err := scanBool(true); err != nil || !b {
		t.Fatalf("scanBool(true): %v %v", b, err)
	}
	if b, err := scanBool(int(1)); err != nil || !b {
		t.Fatalf("scanBool(1): %v %v", b, err)
	}
	if b, err := scanBool([]byte("1")); err != nil || !b {
		t.Fatalf("scanBool([]byte): %v %v", b, err)
	}
	if _, err := scanBool("invalid"); err == nil {
		t.Fatal("expected error for invalid bool string")
	}
	if _, err := scanNullBool("invalid"); err == nil {
		t.Fatal("expected error for invalid null bool string")
	}
	if isUniqueErr(nil) {
		t.Fatal("expected false for nil error")
	}
}
