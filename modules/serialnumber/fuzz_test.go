package serialnumber

import (
	"context"
	"strings"
	"testing"
	"time"
)

func splitUniqueSymbols(raw string) []string {
	parts := strings.Split(raw, ",")
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || len(p) > 8 {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
		if len(out) >= 4 {
			break
		}
	}
	return out
}

// FuzzCompileRenderAndStartRoundTrip verifies the static injectivity theorem
// and bottom-up DP Start parsing under arbitrary fuzzed custom symbol sets.
func FuzzCompileRenderAndStartRoundTrip(f *testing.F) {
	f.Add("A,AB", "BC,C", "ABC")
	f.Add("A,AB", "B,C", "ABB")
	f.Add("0,1,2", "A,B", "1B")
	f.Add("X,XX", "Y,YY", "XXYY")
	f.Add("α,αβ", "β,γ", "αβγ")
	f.Add("1,12", "23,3", "123")

	f.Fuzz(func(t *testing.T, s1, s2, start string) {
		d1 := splitUniqueSymbols(s1)
		d2 := splitUniqueSymbols(s2)
		if len(d1) < 2 || len(d2) < 2 {
			return
		}
		def := Definition{
			Name: "fuzz_sn",
			Segments: []Segment{
				DiskSegment(DiskCustom, d1...),
				DiskSegment(DiskCustom, d2...),
			},
			Start: start,
		}
		ct, rep := Compile(def, nil)
		if !rep.Valid || ct == nil {
			return
		}
		// Property 1: If Compile accepted the template, every sequence number
		// within capacity MUST render to a strictly unique serial string.
		limit := ct.EffectiveCapacity()
		if limit > 64 {
			limit = 64
		}
		seen := make(map[string]int64, limit)
		now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
		for offset := int64(0); offset < limit; offset++ {
			code, _, err := ct.Render(offset, now, nil)
			if err != nil {
				t.Fatalf("Render(%d) failed for compiled template: %v", offset, err)
			}
			if prev, dup := seen[code]; dup {
				t.Fatalf("injectivity violation: d1=%q d2=%q start=%q offset %d and %d both rendered %q", d1, d2, start, prev, offset, code)
			}
			seen[code] = offset
			// Property 2: If Start was provided, offset 0 MUST equal Start.
			if offset == 0 && start != "" && code != start {
				t.Fatalf("Start round-trip mismatch: start=%q rendered offset 0=%q (d1=%q d2=%q)", start, code, d1, d2)
			}
		}
	})
}

// FuzzCounterKeyDistinct verifies length-prefixed CounterKey hashing prevents
// delimiter-injection collisions across distinct key-value maps.
func FuzzCounterKeyDistinct(f *testing.F) {
	f.Add("a=b", "c", "a", "b\x1fc")
	f.Add("x", "y|z", "x|y", "z")
	f.Add("", "val", "val", "")
	f.Add("k1\x00", "v1", "k1", "\x00v1")

	src := NewValueSourceRegistry()
	_ = src.RegisterContextValue("f1", "F1", ContextValueFunc(func(_ context.Context, in map[string]string) (Value, error) {
		return Value{Key: in["f1"], Text: in["f1"]}, nil
	}))
	_ = src.RegisterContextValue("f2", "F2", ContextValueFunc(func(_ context.Context, in map[string]string) (Value, error) {
		return Value{Key: in["f2"], Text: in["f2"]}, nil
	}))

	ct, rep := Compile(Definition{
		Name: "fuzz_key",
		Segments: []Segment{
			FieldSegment("f1", true),
			FieldSegment("f2", true),
			DiskSegment(DiskDigit),
		},
	}, src)
	if !rep.Valid {
		f.Fatalf("unexpected compile failure: %+v", rep)
	}

	f.Fuzz(func(t *testing.T, a1, a2, b1, b2 string) {
		if a1 == b1 && a2 == b2 {
			return
		}
		kA := ct.CounterKey(map[string]string{"f1": a1, "f2": a2})
		kB := ct.CounterKey(map[string]string{"f1": b1, "f2": b2})
		if len(kA) > 128 || len(kB) > 128 {
			t.Fatalf("CounterKey exceeded 128 chars: %d / %d", len(kA), len(kB))
		}
		if kA == kB {
			t.Fatalf("CounterKey collision for (%q,%q) vs (%q,%q): %q", a1, a2, b1, b2, kA)
		}
	})
}
