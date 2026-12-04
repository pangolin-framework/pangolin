package database

import (
	"errors"
	"testing"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
)

type fakeScanner struct {
	vals []any
	err  error
}

func (f fakeScanner) Scan(dest ...any) error {
	if f.err != nil {
		return f.err
	}
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = f.vals[i].(string)
		case *int64:
			*d = f.vals[i].(int64)
		case *any:
			*d = f.vals[i]
		}
	}
	return nil
}

func TestBoolParamAllDialects(t *testing.T) {
	pg := dbport.Dialect{Engine: dbport.EnginePostgres}
	if v := boolParam(pg, true); v != true {
		t.Fatalf("pg true = %v", v)
	}
	if v := boolParam(pg, false); v != false {
		t.Fatalf("pg false = %v", v)
	}
	my := dbport.Dialect{Engine: dbport.EngineMySQL}
	if v := boolParam(my, true); v != 1 {
		t.Fatalf("mysql true = %v", v)
	}
	if v := boolParam(my, false); v != 0 {
		t.Fatalf("mysql false = %v", v)
	}
}

func TestScanAccountParseErrors(t *testing.T) {
	now := time.Now().UTC()
	cases := []struct {
		name string
		s    fakeScanner
	}{
		{"scan err", fakeScanner{err: errors.New("boom")}},
		{"bad bool", fakeScanner{vals: []any{"id", "t1", "e", "u", "d", "p", "active", int64(1), struct{}{}, "", int64(0), now, now}}},
		{"bad created", fakeScanner{vals: []any{"id", "t1", "e", "u", "d", "p", "active", int64(1), true, "", int64(0), "not-a-time", now}}},
		{"bad updated", fakeScanner{vals: []any{"id", "t1", "e", "u", "d", "p", "active", int64(1), true, "", int64(0), now, "not-a-time"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := scanAccount(tc.s); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestScanSessionParseErrors(t *testing.T) {
	now := time.Now().UTC()
	cases := []struct {
		name string
		s    fakeScanner
	}{
		{"scan err", fakeScanner{err: errors.New("boom")}},
		{"bad bool", fakeScanner{vals: []any{"id", "a", "t1", "h", "ip", "ua", struct{}{}, now, now, now}}},
		{"bad exp", fakeScanner{vals: []any{"id", "a", "t1", "h", "ip", "ua", false, "not-a-time", now, now}}},
		{"bad created", fakeScanner{vals: []any{"id", "a", "t1", "h", "ip", "ua", false, now, "not-a-time", now}}},
		{"bad seen", fakeScanner{vals: []any{"id", "a", "t1", "h", "ip", "ua", false, now, now, "not-a-time"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := scanSession(tc.s); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}
