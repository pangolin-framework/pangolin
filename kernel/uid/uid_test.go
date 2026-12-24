package uid

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
)

func TestParseFormatAndCodecs(t *testing.T) {
	const upper = "01945A6B-7C8D-7E9F-8A1B-2C3D4E5F6071"
	const lower = "01945a6b-7c8d-7e9f-8a1b-2c3d4e5f6071"

	u, err := Parse(upper)
	if err != nil {
		t.Fatalf("Parse valid uppercase: %v", err)
	}
	if u.String() != lower {
		t.Fatalf("String() = %q, want %q", u.String(), lower)
	}
	if u.IsZero() {
		t.Fatal("expected non-zero UUID")
	}
	if !Nil.IsZero() {
		t.Fatal("expected Nil.IsZero() == true")
	}
	if u.Version() != 7 || u.Variant() != 2 {
		t.Fatalf("unexpected version=%d variant=%d", u.Version(), u.Variant())
	}
	if MustParse(lower) != u {
		t.Fatal("MustParse mismatch")
	}

	// Variant branches
	for _, tc := range []struct {
		octet byte
		want  uint8
	}{
		{0x00, 0},
		{0x80, 2},
		{0xc0, 6},
		{0xe0, 7},
	} {
		var v UUID
		v[8] = tc.octet
		if got := v.Variant(); got != tc.want {
			t.Fatalf("octet %02x variant = %d, want %d", tc.octet, got, tc.want)
		}
	}

	for _, bad := range []string{
		"",
		"not-a-uuid",
		"01945a6b7c8d7e9f8a1b2c3d4e5f6071",
		"01945a6b-7c8d-7e9f-8a1b-2c3d4e5f607",
		"01945a6b_7c8d-7e9f-8a1b-2c3d4e5f6071",
		"zzzz5a6b-7c8d-7e9f-8a1b-2c3d4e5f6071",
	} {
		if _, err := Parse(bad); !errors.Is(err, ErrInvalidUUID) {
			t.Fatalf("Parse(%q) expected ErrInvalidUUID, got %v", bad, err)
		}
	}

	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected MustParse panic on invalid UUID")
			}
		}()
		_ = MustParse("bad")
	}()

	// Text codec
	txt, err := u.MarshalText()
	if err != nil || string(txt) != lower {
		t.Fatalf("MarshalText = %q, %v", txt, err)
	}
	var fromText UUID
	if err := fromText.UnmarshalText(txt); err != nil || fromText != u {
		t.Fatalf("UnmarshalText = %v, %v", fromText, err)
	}
	if err := fromText.UnmarshalText([]byte("invalid")); !errors.Is(err, ErrInvalidUUID) {
		t.Fatalf("UnmarshalText invalid expected ErrInvalidUUID, got %v", err)
	}

	// JSON codec
	rawJSON, err := json.Marshal(u)
	if err != nil || string(rawJSON) != `"`+lower+`"` {
		t.Fatalf("MarshalJSON = %s, %v", rawJSON, err)
	}
	var fromJSON UUID
	if err := json.Unmarshal(rawJSON, &fromJSON); err != nil || fromJSON != u {
		t.Fatalf("UnmarshalJSON = %v, %v", fromJSON, err)
	}
	if err := fromJSON.UnmarshalJSON([]byte("null")); err != nil || !fromJSON.IsZero() {
		t.Fatalf("UnmarshalJSON null = %v, %v", fromJSON, err)
	}
	if err := fromJSON.UnmarshalJSON([]byte("123")); !errors.Is(err, ErrInvalidUUID) {
		t.Fatalf("UnmarshalJSON number expected ErrInvalidUUID, got %v", err)
	}
	if err := fromJSON.UnmarshalJSON([]byte(`"bad"`)); !errors.Is(err, ErrInvalidUUID) {
		t.Fatalf("UnmarshalJSON bad string expected ErrInvalidUUID, got %v", err)
	}

	// SQL driver.Valuer & sql.Scanner
	val, err := u.Value()
	if err != nil || val != lower {
		t.Fatalf("Value = %v, %v", val, err)
	}
	var scanned UUID
	if err := scanned.Scan(lower); err != nil || scanned != u {
		t.Fatalf("Scan string = %v, %v", scanned, err)
	}
	if err := scanned.Scan(u[:]); err != nil || scanned != u {
		t.Fatalf("Scan 16 bytes = %v, %v", scanned, err)
	}
	if err := scanned.Scan([]byte(lower)); err != nil || scanned != u {
		t.Fatalf("Scan 36 bytes = %v, %v", scanned, err)
	}
	if err := scanned.Scan(nil); err != nil || !scanned.IsZero() {
		t.Fatalf("Scan nil = %v, %v", scanned, err)
	}
	for _, bad := range []any{"bad", []byte("bad"), []byte{1, 2, 3}, 42} {
		if err := scanned.Scan(bad); !errors.Is(err, ErrInvalidUUID) {
			t.Fatalf("Scan(%T) expected ErrInvalidUUID, got %v", bad, err)
		}
	}
}

func TestV7MonotonicityRolloverAndClockBackwards(t *testing.T) {
	fakeClk := clock.NewFake(time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC))
	gen := NewV7(fakeClk)

	const total = 5000 // forces > 4096 same-ms sequence rollover
	prev := Nil
	for i := 0; i < total; i++ {
		u, err := gen.NewUUID()
		if err != nil {
			t.Fatalf("NewUUID[%d]: %v", i, err)
		}
		if u.Version() != 7 || u.Variant() != 2 {
			t.Fatalf("uuid %s invalid v7/variant", u)
		}
		if i > 0 && bytes.Compare(prev[:], u[:]) >= 0 {
			t.Fatalf("uuid not strictly monotonic at %d: prev=%s cur=%s", i, prev, u)
		}
		prev = u
	}

	// Backward clock jump must still produce strictly greater UUID.
	fakeClk.Set(time.Date(1960, 1, 1, 0, 0, 0, 0, time.UTC))
	afterBack, err := gen.NewUUID()
	if err != nil {
		t.Fatalf("NewUUID after backward clock: %v", err)
	}
	if bytes.Compare(prev[:], afterBack[:]) >= 0 {
		t.Fatalf("expected monotonicity after clock regression: prev=%s cur=%s", prev, afterBack)
	}

	// Pre-epoch clock clamps timestamp to 0 cleanly.
	preEpoch := NewV7(clock.NewFake(time.Date(1969, 1, 1, 0, 0, 0, 0, time.UTC)))
	u0, err := preEpoch.NewUUID()
	if err != nil || u0.Version() != 7 {
		t.Fatalf("pre-epoch NewUUID = %s, %v", u0, err)
	}
	for i := 0; i < 6; i++ {
		if u0[i] != 0 {
			t.Fatalf("expected clamped zero timestamp byte %d, got %02x", i, u0[i])
		}
	}
}

func TestV4HelpersAndConcurrency(t *testing.T) {
	v4 := NewV4()
	u, err := v4.NewUUID()
	if err != nil {
		t.Fatalf("v4 NewUUID: %v", err)
	}
	if u.Version() != 4 || u.Variant() != 2 {
		t.Fatalf("invalid v4 %s", u)
	}

	var nilFunc Func
	if fnU, err := nilFunc.NewUUID(); err != nil || fnU.Version() != 7 {
		t.Fatalf("nil Func fallback = %s, %v", fnU, err)
	}
	fn := Func(func() (UUID, error) { return u, nil })
	if got, err := fn.NewUUID(); err != nil || got != u {
		t.Fatalf("Func = %s, %v", got, err)
	}

	var typedNil *Fake
	if IsNilGenerator(nil) != true || IsNilGenerator(typedNil) != true || IsNilGenerator(v4) != false {
		t.Fatal("IsNilGenerator mismatch")
	}
	if got, err := Effective(typedNil, nil).NewUUID(); err != nil || got.Version() != 7 {
		t.Fatalf("Effective typedNil fallback = %s, %v", got, err)
	}
	if got, err := Effective(fn, nil).NewUUID(); err != nil || got != u {
		t.Fatalf("Effective non-nil mismatch: %s, %v", got, err)
	}
	if got := MustNew(fn); got != u {
		t.Fatalf("MustNew = %s, want %s", got, u)
	}
	if got, err := NewString(fn); err != nil || got != u.String() {
		t.Fatalf("NewString = %q, %v", got, err)
	}

	errBoom := errors.New("boom")
	badGen := Func(func() (UUID, error) { return Nil, errBoom })
	if _, err := NewString(badGen); !errors.Is(err, errBoom) {
		t.Fatalf("NewString error = %v, want %v", err, errBoom)
	}

	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected MustNew panic")
			}
		}()
		_ = MustNew(badGen)
	}()

	// Concurrent V7 uniqueness & race check across 16 goroutines.
	clk := clock.NewSentinelFake()
	shared := NewV7(clk)
	const workers = 16
	const perWorker = 100
	var wg sync.WaitGroup
	results := make(chan UUID, workers*perWorker)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				id, err := shared.NewUUID()
				if err != nil {
					t.Errorf("concurrent NewUUID: %v", err)
					return
				}
				results <- id
			}
		}()
	}
	wg.Wait()
	close(results)
	seen := make(map[UUID]struct{}, workers*perWorker)
	for id := range results {
		if _, dup := seen[id]; dup {
			t.Fatalf("duplicate UUID generated concurrently: %s", id)
		}
		seen[id] = struct{}{}
	}
	if len(seen) != workers*perWorker {
		t.Fatalf("got %d unique UUIDs, want %d", len(seen), workers*perWorker)
	}
}

func TestEntropyErrors(t *testing.T) {
	orig := randReader
	t.Cleanup(func() { randReader = orig })
	boom := errors.New("entropy unavailable")
	randReader = iotest.ErrReader(boom)

	if _, err := NewV4().NewUUID(); !errors.Is(err, boom) {
		t.Fatalf("v4 entropy err = %v, want %v", err, boom)
	}
	clk := clock.NewSentinelFake()
	g := NewV7(clk)
	if _, err := g.NewUUID(); !errors.Is(err, boom) {
		t.Fatalf("v7 initial entropy err = %v, want %v", err, boom)
	}

	// Succeed once, then fail on the same-ms branch.
	randReader = orig
	if _, err := g.NewUUID(); err != nil {
		t.Fatalf("v7 seed call: %v", err)
	}
	randReader = iotest.ErrReader(boom)
	if _, err := g.NewUUID(); !errors.Is(err, boom) {
		t.Fatalf("v7 same-ms entropy err = %v, want %v", err, boom)
	}
	// Reset reader to keep var clean (also covered by Cleanup).
	randReader = io.LimitReader(orig, 64)
}

func TestFakeAndSequentialFake(t *testing.T) {
	seed1 := MustParse("11111111-1111-7111-8111-111111111111")
	f := NewFake(seed1)

	got1, err := f.NewUUID()
	if err != nil || got1 != seed1 {
		t.Fatalf("seed1 = %s, %v", got1, err)
	}
	got2, err := f.NewUUID()
	if err != nil || got2.String() != "00000000-0000-7000-8000-000000000001" {
		t.Fatalf("seq1 = %s, %v", got2, err)
	}
	if f.Count() != 2 || len(f.Generated()) != 2 {
		t.Fatalf("count=%d generated=%d", f.Count(), len(f.Generated()))
	}

	boom := errors.New("injected")
	f.SetError(boom)
	if _, err := f.NewUUID(); !errors.Is(err, boom) {
		t.Fatalf("expected injected error, got %v", err)
	}
	f.Reset()
	if f.Count() != 0 {
		t.Fatalf("expected count 0 after Reset, got %d", f.Count())
	}
	gotAgain, err := f.NewUUID()
	if err != nil || gotAgain != seed1 {
		t.Fatalf("after Reset = %s, %v", gotAgain, err)
	}

	sf := NewSequentialFake(0x01945a6b7c8d)
	s1, err := sf.NewUUID()
	if err != nil || !strings.HasPrefix(s1.String(), "01945a6b-7c8d-7000-8000-000000000001") {
		t.Fatalf("sequential fake s1 = %s, %v", s1, err)
	}
	s2, err := sf.NewUUID()
	if err != nil || !strings.HasPrefix(s2.String(), "01945a6b-7c8d-7000-8000-000000000002") {
		t.Fatalf("sequential fake s2 = %s, %v", s2, err)
	}
}
