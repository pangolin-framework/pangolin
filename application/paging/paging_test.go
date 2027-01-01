package paging_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
)

type testCursor struct {
	CreatedAt string `json:"t"`
	ID        string `json:"i"`
}

func TestConfigNormalizeAndBounds(t *testing.T) {
	var zeroCfg paging.Config
	got, err := zeroCfg.Normalize(paging.PageRequest{})
	if err != nil {
		t.Fatalf("zero config default normalize: %v", err)
	}
	if got.Limit != paging.DefaultLimit || got.Offset != 0 || got.FetchLimit() != paging.DefaultLimit+1 || got.UsingCursor() {
		t.Fatalf("unexpected normalized default: %+v", got)
	}

	cfg := paging.Config{
		DefaultLimit: 10,
		MaxLimit:     25,
		MaxOffset:    100,
		AllowedSorts: []string{"created_at", "id"},
		DefaultSorts: []paging.SortField{{Field: "created_at", Desc: true}, {Field: "id"}},
		MaxSorts:     2,
	}
	n, err := cfg.Normalize(paging.PageRequest{Limit: 20, Offset: 40})
	if err != nil {
		t.Fatalf("valid offset normalize: %v", err)
	}
	if n.Limit != 20 || n.Offset != 40 || len(n.Sorts) != 2 || n.Sorts[0].Field != "created_at" || !n.Sorts[0].Desc {
		t.Fatalf("unexpected normalized offset: %+v", n)
	}
	// Mutating DefaultSorts after Normalize must not alter normalized result.
	cfg.DefaultSorts[0].Field = "mutated"
	if n.Sorts[0].Field != "created_at" {
		t.Fatal("normalized sorts aliased cfg.DefaultSorts")
	}
	cfg.DefaultSorts[0].Field = "created_at"

	nSort, err := cfg.Normalize(paging.PageRequest{Cursor: "abc", Sorts: []paging.SortField{{Field: "id", Desc: true}}})
	if err != nil || !nSort.UsingCursor() || nSort.Sorts[0].Field != "id" {
		t.Fatalf("cursor with allowed sort failed: n=%+v err=%v", nSort, err)
	}

	// Default limit clamps to MaxLimit when DefaultLimit is omitted.
	smallCfg := paging.Config{MaxLimit: 15}
	nSmall, err := smallCfg.Normalize(paging.PageRequest{})
	if err != nil || nSmall.Limit != 15 {
		t.Fatalf("expected default limit clamped to 15, got n=%+v err=%v", nSmall, err)
	}

	// FetchLimit overflow protection.
	if (paging.NormalizedRequest{Limit: int(^uint(0) >> 1)}).FetchLimit() != int(^uint(0)>>1) {
		t.Fatal("FetchLimit should saturate at MaxInt")
	}

	// Invalid configs fail closed.
	for name, badCfg := range map[string]paging.Config{
		"negative default":   {DefaultLimit: -1},
		"negative max":       {MaxLimit: -1},
		"negative offset":    {MaxOffset: -1},
		"negative cursor":    {MaxCursorLength: -1},
		"negative max sorts": {MaxSorts: -1},
		"default > max":      {DefaultLimit: 20, MaxLimit: 10},
		"bad allowed sort":   {AllowedSorts: []string{" name "}},
		"default > maxsorts": {MaxSorts: 1, DefaultSorts: []paging.SortField{{Field: "a"}, {Field: "b"}}},
		"default not in list": {
			AllowedSorts: []string{"id"},
			DefaultSorts: []paging.SortField{{Field: "other"}},
		},
		"dup default sort": {
			DefaultSorts: []paging.SortField{{Field: "id"}, {Field: "id"}},
		},
		"bad default sort field": {
			DefaultSorts: []paging.SortField{{Field: "id\n"}},
		},
	} {
		if _, err := badCfg.Normalize(paging.PageRequest{}); !errors.Is(err, paging.ErrInvalid) {
			t.Fatalf("config %s: expected ErrInvalid, got %v", name, err)
		}
	}

	// Request validation errors.
	cases := []struct {
		name string
		cfg  paging.Config
		req  paging.PageRequest
		want error
	}{
		{"negative limit", paging.Config{}, paging.PageRequest{Limit: -1}, paging.ErrLimitOutOfRange},
		{"limit > max", paging.Config{MaxLimit: 10}, paging.PageRequest{Limit: 11}, paging.ErrLimitOutOfRange},
		{"negative offset", paging.Config{}, paging.PageRequest{Offset: -1}, paging.ErrOffsetOutOfRange},
		{"offset > max", paging.Config{MaxOffset: 10}, paging.PageRequest{Offset: 11}, paging.ErrOffsetOutOfRange},
		{"offset disabled", paging.Config{DisallowOffset: true}, paging.PageRequest{Offset: 1}, paging.ErrModeConflict},
		{"cursor disabled", paging.Config{DisallowCursor: true}, paging.PageRequest{Cursor: "abc"}, paging.ErrModeConflict},
		{"offset + cursor", paging.Config{}, paging.PageRequest{Offset: 1, Cursor: "abc"}, paging.ErrModeConflict},
		{"cursor whitespace", paging.Config{}, paging.PageRequest{Cursor: " abc"}, paging.ErrCursorInvalid},
		{"cursor control", paging.Config{}, paging.PageRequest{Cursor: "ab\nc"}, paging.ErrCursorInvalid},
		{"cursor too long", paging.Config{MaxCursorLength: 4}, paging.PageRequest{Cursor: "12345"}, paging.ErrCursorInvalid},
		{"caller sort disallowed", paging.Config{}, paging.PageRequest{Sorts: []paging.SortField{{Field: "id"}}}, paging.ErrDisallowedSort},
		{"too many sorts", paging.Config{AllowedSorts: []string{"a", "b"}, MaxSorts: 1}, paging.PageRequest{Sorts: []paging.SortField{{Field: "a"}, {Field: "b"}}}, paging.ErrDisallowedSort},
		{"dup caller sort", paging.Config{AllowedSorts: []string{"a"}}, paging.PageRequest{Sorts: []paging.SortField{{Field: "a"}, {Field: "a"}}}, paging.ErrDisallowedSort},
		{"empty caller sort", paging.Config{AllowedSorts: []string{"a"}}, paging.PageRequest{Sorts: []paging.SortField{{Field: ""}}}, paging.ErrDisallowedSort},
	}
	for _, tc := range cases {
		_, err := tc.cfg.Normalize(tc.req)
		if !errors.Is(err, paging.ErrInvalid) || !errors.Is(err, tc.want) {
			t.Fatalf("case %s: want ErrInvalid+%v, got %v", tc.name, tc.want, err)
		}
	}
}

func TestParseSortExpr(t *testing.T) {
	if s, err := paging.ParseSortExpr(""); err != nil || s != nil {
		t.Fatalf("empty sort expr: got %v, %v", s, err)
	}
	got, err := paging.ParseSortExpr("-created_at, id:asc, +name, score:DESC")
	if err != nil {
		t.Fatalf("ParseSortExpr: %v", err)
	}
	want := []paging.SortField{
		{Field: "created_at", Desc: true},
		{Field: "id", Desc: false},
		{Field: "name", Desc: false},
		{Field: "score", Desc: true},
	}
	if len(got) != len(want) {
		t.Fatalf("len mismatch: %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("idx %d: got %+v want %+v", i, got[i], want[i])
		}
	}
	for _, bad := range []string{
		",id",
		"id,",
		"-",
		"+",
		"-id:asc",
		"id:up",
		"id:asc:extra",
		"id,id",
		"bad field",
		"id\x00",
		" :asc",
	} {
		if _, err := paging.ParseSortExpr(bad); !errors.Is(err, paging.ErrDisallowedSort) || !errors.Is(err, paging.ErrInvalid) {
			t.Fatalf("expected ErrDisallowedSort for %q, got %v", bad, err)
		}
	}
}

func TestPagingCursorReplayTamperAndBoundsFailClosed(t *testing.T) {
	d1 := paging.NewBinding().Add("tenant", "t1").Add("scope", "org:a").Add("filter", "active").Digest()
	d2 := paging.NewBinding().Add("filter", "active").Add("tenant", "t1").Add("scope", "org:a").Digest()
	dOther := paging.NewBinding().Add("tenant", "t2").Add("scope", "org:a").Add("filter", "active").Digest()
	if d1 != d2 {
		t.Fatalf("binding digest must be order-independent: %s vs %s", d1, d2)
	}
	if d1 == dOther {
		t.Fatal("binding digest collided across tenants")
	}
	var nilB *paging.Binding
	if nilB.Add("k", "v") != nil || nilB.Digest() == "" {
		t.Fatal("nil binding should be safe")
	}
	if paging.BindingDigest("ab", "c") == paging.BindingDigest("a", "bc") {
		t.Fatal("BindingDigest must be length-prefixed")
	}

	payload := testCursor{CreatedAt: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339Nano), ID: "item-1"}
	key := []byte("0123456789abcdef0123456789abcdef")

	// Unsigned bound cursor.
	tok, err := paging.EncodeCursor(payload, d1, nil)
	if err != nil {
		t.Fatalf("EncodeCursor unsigned: %v", err)
	}
	out, err := paging.DecodeCursor[testCursor](tok, d1, nil, 0)
	if err != nil || out != payload {
		t.Fatalf("DecodeCursor unsigned: out=%+v err=%v", out, err)
	}
	if _, err := paging.DecodeCursor[testCursor](tok, dOther, nil, 0); !errors.Is(err, paging.ErrCursorMismatch) {
		t.Fatalf("expected ErrCursorMismatch, got %v", err)
	}
	if _, err := paging.DecodeCursor[testCursor](tok, d1, key, 0); !errors.Is(err, paging.ErrCursorInvalid) {
		t.Fatalf("expected unsigned cursor rejected when key required, got %v", err)
	}

	// Signed HMAC cursor.
	signed, err := paging.EncodeCursor(payload, d1, key)
	if err != nil {
		t.Fatalf("EncodeCursor signed: %v", err)
	}
	out, err = paging.DecodeCursor[testCursor](signed, d1, key, 0)
	if err != nil || out != payload {
		t.Fatalf("DecodeCursor signed: out=%+v err=%v", out, err)
	}
	if _, err := paging.DecodeCursor[testCursor](signed, d1, nil, 0); !errors.Is(err, paging.ErrCursorInvalid) {
		t.Fatalf("expected signed cursor rejected when key empty, got %v", err)
	}
	wrongKey := []byte("fedcba9876543210fedcba9876543210")
	if _, err := paging.DecodeCursor[testCursor](signed, d1, wrongKey, 0); !errors.Is(err, paging.ErrCursorInvalid) {
		t.Fatalf("expected wrong HMAC key rejected, got %v", err)
	}
	// Tamper signature & payload.
	seg, sig, _ := strings.Cut(signed, ".")
	if _, err := paging.DecodeCursor[testCursor](seg+".bad!!!", d1, key, 0); !errors.Is(err, paging.ErrCursorInvalid) {
		t.Fatalf("expected bad sig encoding rejected, got %v", err)
	}
	if _, err := paging.DecodeCursor[testCursor](seg+"."+sig+".extra", d1, key, 0); !errors.Is(err, paging.ErrCursorInvalid) {
		t.Fatalf("expected extra dot segment rejected, got %v", err)
	}
	if _, err := paging.DecodeCursor[testCursor](signed, d1, key, 5); !errors.Is(err, paging.ErrCursorInvalid) {
		t.Fatalf("expected oversized signed cursor rejected, got %v", err)
	}
	if _, err := paging.DecodeCursor[testCursor]("", d1, key, 0); !errors.Is(err, paging.ErrCursorInvalid) {
		t.Fatalf("expected empty cursor rejected, got %v", err)
	}
	if _, err := paging.DecodeCursor[testCursor]("!!!notbase64!!!", d1, nil, 0); !errors.Is(err, paging.ErrCursorInvalid) {
		t.Fatalf("expected malformed base64 rejected, got %v", err)
	}

	// Wrong version & unknown field & trailing token.
	for _, rawJSON := range []string{
		`{"v":2,"b":"` + d1 + `","p":{"t":"x","i":"1"}}`,
		`{"v":1,"b":"` + d1 + `","p":{"t":"x","i":"1"},"extra":1}`,
		`{"v":1,"b":"` + d1 + `","p":{"t":"x","i":"1"}} {}`,
	} {
		enc := base64.RawURLEncoding.EncodeToString([]byte(rawJSON))
		if _, err := paging.DecodeCursor[testCursor](enc, d1, nil, 0); !errors.Is(err, paging.ErrCursorInvalid) {
			t.Fatalf("expected malformed envelope %s rejected, got %v", rawJSON, err)
		}
	}

	// Raw JSON cursor helpers.
	rawTok, err := paging.EncodeRawJSONCursor(payload)
	if err != nil {
		t.Fatalf("EncodeRawJSONCursor: %v", err)
	}
	rawOut, err := paging.DecodeRawJSONCursor[testCursor](rawTok, 0)
	if err != nil || rawOut != payload {
		t.Fatalf("DecodeRawJSONCursor: out=%+v err=%v", rawOut, err)
	}
	if _, err := paging.DecodeRawJSONCursor[testCursor]("", 0); !errors.Is(err, paging.ErrCursorInvalid) {
		t.Fatalf("expected empty raw cursor rejected, got %v", err)
	}
	if _, err := paging.DecodeRawJSONCursor[testCursor]("!!!", 0); !errors.Is(err, paging.ErrCursorInvalid) {
		t.Fatalf("expected bad raw base64 rejected, got %v", err)
	}
	if _, err := paging.EncodeRawJSONCursor(func() {}); !errors.Is(err, paging.ErrCursorInvalid) {
		t.Fatalf("expected unmarshalable raw cursor rejected, got %v", err)
	}
	if _, err := paging.EncodeCursor(func() {}, d1, nil); !errors.Is(err, paging.ErrCursorInvalid) {
		t.Fatalf("expected unmarshalable envelope cursor rejected, got %v", err)
	}
}

func TestBuildPageSlicePageAndMapping(t *testing.T) {
	norm := paging.NormalizedRequest{Limit: 2, Offset: 0}
	all := []int{10, 20, 30, 40, 50}

	// Invalid BuildPage bounds.
	if _, err := paging.BuildPage(all, 5, paging.NormalizedRequest{Limit: 0}, nil); !errors.Is(err, paging.ErrLimitOutOfRange) {
		t.Fatalf("expected ErrLimitOutOfRange, got %v", err)
	}
	if _, err := paging.BuildPage(all, 5, paging.NormalizedRequest{Limit: 2, Offset: -1}, nil); !errors.Is(err, paging.ErrOffsetOutOfRange) {
		t.Fatalf("expected ErrOffsetOutOfRange, got %v", err)
	}

	// Cursor error propagates.
	boom := errors.New("boom")
	if _, err := paging.BuildPage([]int{1, 2, 3}, 5, norm, func(int) (string, error) { return "", boom }); !errors.Is(err, boom) {
		t.Fatalf("expected cursor error propagated, got %v", err)
	}

	// SlicePage default, offset, cursor, and empty.
	p1, err := paging.SlicePage(all, norm, nil, func(v int) (string, error) { return paging.BindingDigest(string(rune('0' + v))), nil })
	if err != nil || !p1.HasMore || p1.Total != 5 || len(p1.Items) != 2 || p1.NextCursor == "" {
		t.Fatalf("p1 unexpected: %+v err=%v", p1, err)
	}
	p2, err := paging.SlicePage(all, paging.NormalizedRequest{Limit: 2, Offset: 4}, nil, nil)
	if err != nil || p2.HasMore || len(p2.Items) != 1 || p2.Items[0] != 50 {
		t.Fatalf("p2 unexpected: %+v err=%v", p2, err)
	}
	pEmpty, err := paging.SlicePage(all, paging.NormalizedRequest{Limit: 2, Offset: 99}, nil, nil)
	if err != nil || pEmpty.Items == nil || len(pEmpty.Items) != 0 || pEmpty.Total != 5 {
		t.Fatalf("pEmpty unexpected: %+v err=%v", pEmpty, err)
	}
	rawJSON, _ := json.Marshal(pEmpty)
	if !strings.Contains(string(rawJSON), `"items":[]`) {
		t.Fatalf("expected non-null empty items array, got %s", rawJSON)
	}
	pCur, err := paging.SlicePage(all, paging.NormalizedRequest{Limit: 2, Cursor: "c1"}, func(v int) bool { return v > 20 }, nil)
	if err != nil || !pCur.HasMore || len(pCur.Items) != 2 || pCur.Items[0] != 30 || pCur.Total != 5 {
		t.Fatalf("pCur unexpected: %+v err=%v", pCur, err)
	}
	if _, err := paging.SlicePage(all, paging.NormalizedRequest{Limit: 2, Cursor: "c1"}, nil, nil); !errors.Is(err, paging.ErrCursorInvalid) {
		t.Fatalf("expected missing predicate error, got %v", err)
	}

	// Explicit zero-reflection DTO mappings.
	mapped := paging.MapPage(p1, func(v int) int { return v * 2 })
	if mapped.Total != 5 || !mapped.HasMore || mapped.Items[0] != 20 || mapped.Items[1] != 40 {
		t.Fatalf("MapPage unexpected: %+v", mapped)
	}
	if emptyMapped := paging.MapSlice(nil, func(v int) int { return v }); emptyMapped == nil || len(emptyMapped) != 0 {
		t.Fatalf("MapSlice(nil) should return non-nil empty slice")
	}
	mappedErr, err := paging.MapPageErr(p1, func(v int) (int, error) { return v + 1, nil })
	if err != nil || mappedErr.Items[0] != 11 {
		t.Fatalf("MapPageErr ok unexpected: %+v err=%v", mappedErr, err)
	}
	if _, err := paging.MapPageErr(p1, func(v int) (int, error) {
		if v == 20 {
			return 0, boom
		}
		return v, nil
	}); !errors.Is(err, boom) {
		t.Fatalf("MapPageErr error unexpected: %v", err)
	}
}

func TestPagingConcurrentNormalizeAndCursorCodec(t *testing.T) {
	cfg := paging.Config{
		DefaultLimit: 10,
		MaxLimit:     50,
		MaxOffset:    500,
		AllowedSorts: []string{"created_at", "id"},
		DefaultSorts: []paging.SortField{{Field: "created_at", Desc: true}, {Field: "id"}},
	}
	key := []byte("0123456789abcdef0123456789abcdef")
	binding := paging.NewBinding().Add("tenant", "t1").Add("scope", "tenant:t1").Digest()

	var wg sync.WaitGroup
	for g := range 16 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 100 {
				p := testCursor{CreatedAt: "2027-01-01T00:00:00Z", ID: paging.BindingDigest(string(rune('a' + (id+i)%26)))}
				tok, err := paging.EncodeCursor(p, binding, key)
				if err != nil {
					t.Errorf("EncodeCursor: %v", err)
					return
				}
				n, err := cfg.Normalize(paging.PageRequest{Limit: 1 + i%50, Cursor: tok})
				if err != nil {
					t.Errorf("Normalize: %v", err)
					return
				}
				dec, err := paging.DecodeCursor[testCursor](n.Cursor, binding, key, cfg.MaxCursorLength)
				if err != nil || dec != p {
					t.Errorf("DecodeCursor: got=%+v want=%+v err=%v", dec, p, err)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}

func FuzzPagingCursorAndSortExpr(f *testing.F) {
	key := []byte("0123456789abcdef0123456789abcdef")
	binding := paging.NewBinding().Add("tenant", "t1").Digest()
	valid, _ := paging.EncodeCursor(testCursor{CreatedAt: "2027-01-01T00:00:00Z", ID: "id1"}, binding, key)
	f.Add(valid, "-created_at,id")
	f.Add("", "id:desc")
	f.Add("not.valid.cursor", "-id:asc")
	f.Add(strings.Repeat("a", 600), "a,b,c")
	f.Fuzz(func(t *testing.T, rawCursor, sortExpr string) {
		_, _ = paging.DecodeCursor[testCursor](rawCursor, binding, key, paging.DefaultMaxCursorLength)
		_, _ = paging.DecodeRawJSONCursor[testCursor](rawCursor, paging.DefaultMaxCursorLength)
		sorts, err := paging.ParseSortExpr(sortExpr)
		if err == nil {
			seen := map[string]bool{}
			for _, s := range sorts {
				if s.Field == "" || seen[s.Field] {
					t.Fatalf("invalid sort output %+v for %q", sorts, sortExpr)
				}
				seen[s.Field] = true
			}
		}
	})
}

func BenchmarkPagingNormalizeAndCursor(b *testing.B) {
	cfg := paging.Config{
		DefaultLimit: 50,
		MaxLimit:     100,
		MaxOffset:    10000,
		AllowedSorts: []string{"created_at", "id"},
		DefaultSorts: []paging.SortField{{Field: "created_at", Desc: true}, {Field: "id"}},
	}
	key := []byte("0123456789abcdef0123456789abcdef")
	binding := paging.NewBinding().Add("tenant", "t1").Add("scope", "tenant:t1").Digest()
	payload := testCursor{CreatedAt: "2027-01-01T00:00:00Z", ID: "ak_001"}
	b.ReportAllocs()
	for b.Loop() {
		tok, err := paging.EncodeCursor(payload, binding, key)
		if err != nil {
			b.Fatal(err)
		}
		n, err := cfg.Normalize(paging.PageRequest{Limit: 25, Cursor: tok})
		if err != nil {
			b.Fatal(err)
		}
		if _, err := paging.DecodeCursor[testCursor](n.Cursor, binding, key, 0); err != nil {
			b.Fatal(err)
		}
	}
}
