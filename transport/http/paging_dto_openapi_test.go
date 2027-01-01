package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type testTextCode string

func (c *testTextCode) UnmarshalText(b []byte) error {
	s := string(b)
	if !strings.HasPrefix(s, "c_") {
		return errors.New("code must start with c_")
	}
	*c = testTextCode(s)
	return nil
}

type embeddedQueryBase struct {
	TenantHint string `query:"hint"`
}

type sampleListQuery struct {
	embeddedQueryBase
	paging.PageRequest
	OrgID   string       `path:"org_id,required" jsonschema:"description=Organization ID"`
	Prefix  string       `query:"prefix" jsonschema:"description=Name prefix"`
	Active  *bool        `query:"active"`
	MinAge  int          `query:"min_age"`
	MaxHits uint16       `query:"max_hits"`
	Ratio   float64      `query:"ratio"`
	Since   time.Time    `query:"since"`
	Tags    []string     `query:"tags,csv"`
	Code    testTextCode `query:"code"`
	Skip    string       `query:"-"`
}

func (q sampleListQuery) Validate() error {
	if q.Prefix == "forbidden" {
		return errors.New("prefix forbidden")
	}
	return nil
}

type samplePageRes struct {
	Items []string `json:"items"`
	Total int64    `json:"total"`
}

func TestParsePageRequestAndWriteError(t *testing.T) {
	cfg := paging.Config{
		DefaultLimit: 10,
		MaxLimit:     20,
		MaxOffset:    50,
		AllowedSorts: []string{"created_at", "id"},
	}
	req := httptest.NewRequest(http.MethodGet, "/items?limit=15&offset=10&sort=-created_at&sort=id", nil)
	n, err := ParsePageRequest(req, cfg)
	if err != nil {
		t.Fatalf("ParsePageRequest: %v", err)
	}
	if n.Limit != 15 || n.Offset != 10 || len(n.Sorts) != 2 || !n.Sorts[0].Desc || n.Sorts[1].Field != "id" {
		t.Fatalf("unexpected normalized: %+v", n)
	}

	// Nil request yields defaults.
	if nNil, err := ParsePageRequest(nil, cfg); err != nil || nNil.Limit != 10 {
		t.Fatalf("nil req: n=%+v err=%v", nNil, err)
	}

	// Cursor + empty sort.
	reqCur := httptest.NewRequest(http.MethodGet, "/items?cursor=abc123&sort=", nil)
	nCur, err := ParsePageRequest(reqCur, cfg)
	if err != nil || nCur.Cursor != "abc123" {
		t.Fatalf("cursor req: n=%+v err=%v", nCur, err)
	}

	// WriteError maps paging sentinels to HTTP 400 with specific codes.
	for _, tc := range []struct {
		err  error
		code string
	}{
		{paging.ErrLimitOutOfRange, "PAGING_LIMIT_OUT_OF_RANGE"},
		{paging.ErrOffsetOutOfRange, "PAGING_OFFSET_OUT_OF_RANGE"},
		{paging.ErrModeConflict, "PAGING_MODE_CONFLICT"},
		{paging.ErrCursorInvalid, "PAGING_CURSOR_INVALID"},
		{paging.ErrCursorMismatch, "PAGING_CURSOR_MISMATCH"},
		{paging.ErrDisallowedSort, "PAGING_DISALLOWED_SORT"},
	} {
		rr := httptest.NewRecorder()
		WriteError(rr, httptest.NewRequest(http.MethodGet, "/items", nil), tc.err)
		var prob Problem
		_ = json.Unmarshal(rr.Body.Bytes(), &prob)
		if rr.Code != http.StatusBadRequest || prob.Code != tc.code {
			t.Fatalf("WriteError(%v): code=%d prob=%+v", tc.err, rr.Code, prob)
		}
	}
}

func TestQueryDTOAndPagingAdversarialFailClosed(t *testing.T) {
	// Malformed paging query parameters fail closed with 400.
	for _, url := range []string{
		"/items?limit=0",
		"/items?limit=-5",
		"/items?limit=abc",
		"/items?limit=1&limit=2",
		"/items?offset=-1",
		"/items?offset=abc",
		"/items?offset=1&offset=2",
		"/items?cursor=a&cursor=b",
		"/items?cursor=%20a",
		"/items?sort=-id:asc",
		"/items?sort=id&sort=id",
		"/items?offset=1&cursor=abc",
		"/items?limit=999",
		"/items?sort=unknown",
	} {
		_, err := ParsePageRequest(httptest.NewRequest(http.MethodGet, url, nil), paging.Config{MaxLimit: 50, AllowedSorts: []string{"id"}})
		var pe *ProblemError
		if !errors.As(err, &pe) || pe.HTTPStatus() != http.StatusBadRequest || !errors.Is(err, ErrValidation) {
			t.Fatalf("url %s: want 400 ErrValidation, got %v", url, err)
		}
	}

	// Valid DecodeQuery covering every supported field kind.
	r := httptest.NewRequest(http.MethodGet, "/orgs/o1?prefix=ab&active=true&min_age=18&max_hits=500&ratio=1.5&since=2027-01-01T00:00:00Z&tags=a,b,&code=c_ok&limit=5&sort=-id&hint=h1&api-version=v1", nil)
	r.SetPathValue("org_id", "o1")
	dto, err := DecodeQuery[sampleListQuery](r, IgnoreQueryParams("api-version"))
	if err != nil {
		t.Fatalf("DecodeQuery valid: %v", err)
	}
	if dto.OrgID != "o1" || dto.Prefix != "ab" || dto.Active == nil || !*dto.Active ||
		dto.MinAge != 18 || dto.MaxHits != 500 || dto.Ratio != 1.5 || len(dto.Tags) != 2 ||
		dto.Code != "c_ok" || dto.Limit != 5 || dto.TenantHint != "h1" || dto.Since.Year() != 2027 {
		t.Fatalf("unexpected decoded dto: %+v", dto)
	}

	// Unknown query parameter rejected unless AllowUnknownQueryParams.
	rUnk := httptest.NewRequest(http.MethodGet, "/orgs/o1?evil=1", nil)
	rUnk.SetPathValue("org_id", "o1")
	if _, err := DecodeQuery[sampleListQuery](rUnk); err == nil {
		t.Fatal("expected unknown query param rejected")
	}
	if _, err := DecodeQuery[sampleListQuery](rUnk, AllowUnknownQueryParams()); err != nil {
		t.Fatalf("AllowUnknownQueryParams failed: %v", err)
	}

	// Validate() error returns 422 VALIDATION_FAILED.
	rVal := httptest.NewRequest(http.MethodGet, "/orgs/o1?prefix=forbidden", nil)
	rVal.SetPathValue("org_id", "o1")
	_, err = DecodeQuery[sampleListQuery](rVal)
	var pe *ProblemError
	if !errors.As(err, &pe) || pe.HTTPStatus() != http.StatusUnprocessableEntity || pe.Code() != "VALIDATION_FAILED" {
		t.Fatalf("expected 422 VALIDATION_FAILED, got %v", err)
	}

	// Missing required path/query param, duplicate scalar, bad types, oversized slice.
	for _, tc := range []struct {
		url     string
		pathOrg string
		opts    []QueryDecodeOption
	}{
		{"/orgs", "", nil},
		{"/orgs/o1?prefix=a&prefix=b", "o1", nil},
		{"/orgs/o1?active=yes", "o1", nil},
		{"/orgs/o1?min_age=bad", "o1", nil},
		{"/orgs/o1?max_hits=-1", "o1", nil},
		{"/orgs/o1?ratio=NaN", "o1", nil},
		{"/orgs/o1?ratio=Inf", "o1", nil},
		{"/orgs/o1?since=not-a-date", "o1", nil},
		{"/orgs/o1?code=bad", "o1", nil},
		{"/orgs/o1?tags=a,b,c", "o1", []QueryDecodeOption{WithMaxQuerySliceLen(2)}},
		{"/orgs/o1?hint=1", "o1", []QueryDecodeOption{IgnoreQueryParams(" ")}},
		{"/orgs/o1?hint=1", "o1", []QueryDecodeOption{WithMaxQuerySliceLen(0)}},
		{"/orgs/o1?hint=1", "o1", []QueryDecodeOption{nil}},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.url, nil)
		if tc.pathOrg != "" {
			req.SetPathValue("org_id", tc.pathOrg)
		}
		if _, err := DecodeQuery[sampleListQuery](req, tc.opts...); err == nil {
			t.Fatalf("expected error for %s", tc.url)
		}
	}

	// Invalid DTO struct tags fail closed at startup / decode.
	type badDual struct {
		X string `query:"x" path:"x"`
	}
	type badSliceCSV struct {
		X string `query:"x,csv"`
	}
	type badType struct {
		M map[string]string `query:"m"`
	}
	ep := testEndpointFactory(t, true, nil, nil)
	if _, err := TypedQueryEndpoint[badDual, samplePageRes](ep, func(context.Context, TypedQueryInput[badDual]) (samplePageRes, error) {
		return samplePageRes{}, nil
	}, WithPermission("items.read")); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("expected ErrOptionsInvalid for dual tag, got %v", err)
	}
	if _, err := TypedQueryEndpoint[badSliceCSV, samplePageRes](ep, func(context.Context, TypedQueryInput[badSliceCSV]) (samplePageRes, error) {
		return samplePageRes{}, nil
	}, WithPermission("items.read")); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("expected ErrOptionsInvalid for csv non-slice, got %v", err)
	}
	if _, err := TypedQueryEndpoint[badType, samplePageRes](ep, func(context.Context, TypedQueryInput[badType]) (samplePageRes, error) {
		return samplePageRes{}, nil
	}, WithPermission("items.read")); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("expected ErrOptionsInvalid for map field, got %v", err)
	}
}

func TestTypedQueryEndpointAndOpenAPIConcurrent(t *testing.T) {
	ep := testEndpointFactory(t, true, nil, nil)

	createH, err := CommandEndpoint(ep, func(_ context.Context, in Input[testCreateReq]) (samplePageRes, error) {
		return samplePageRes{Items: []string{in.Body.ID}, Total: 1}, nil
	}, WithPermission("items.create"), WithStatus(http.StatusCreated))
	if err != nil {
		t.Fatalf("CommandEndpoint: %v", err)
	}

	listH, err := TypedQueryEndpoint(ep, func(_ context.Context, in TypedQueryInput[sampleListQuery]) (samplePageRes, error) {
		return samplePageRes{Items: []string{in.Query.OrgID, in.Query.Prefix}, Total: 2}, nil
	},
		WithPermission("items.read"),
		WithResourcePolicy(func(_ context.Context, q sampleListQuery) error {
			if q.OrgID == "denied" {
				return scope.ErrDenied
			}
			return nil
		}),
	)
	if err != nil {
		t.Fatalf("TypedQueryEndpoint: %v", err)
	}

	// OpenAPI 3.1 automatically compiles RequestBody, QueryParams, and ResponseBody.
	router := NewVersionedRouter()
	v1, err := router.Group(APIVersion{Name: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := v1.Handle(http.MethodPost, "/items", createH, RouteMeta{OperationID: "createItem"}); err != nil {
		t.Fatalf("v1.Handle POST: %v", err)
	}
	if err := v1.Handle(http.MethodGet, "/orgs/{org_id}/items", listH, RouteMeta{OperationID: "listItems"}); err != nil {
		t.Fatalf("v1.Handle GET: %v", err)
	}
	// Bad explicit schema fails closed at registration.
	if err := v1.Handle(http.MethodPost, "/bad", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), RouteMeta{
		RequestBody: struct{ C chan int }{},
	}); !errors.Is(err, ErrInvalidVersion) {
		t.Fatalf("expected ErrInvalidVersion for bad RequestBody, got %v", err)
	}

	docs := router.OpenAPIDocuments(OpenAPIInfo{Title: "DTO API"})
	postOp := docs["v1"].Paths["/api/v1/items"]["post"].(map[string]any)
	if postOp["requestBody"] == nil {
		t.Fatalf("missing requestBody schema: %+v", postOp)
	}
	postRes := postOp["responses"].(map[string]any)["201"].(map[string]any)
	if postRes["content"] == nil {
		t.Fatalf("missing 201 content schema: %+v", postRes)
	}
	getOp := docs["v1"].Paths["/api/v1/orgs/{org_id}/items"]["get"].(map[string]any)
	getParams := getOp["parameters"].([]map[string]any)
	paramNames := map[string]bool{}
	for _, p := range getParams {
		paramNames[p["name"].(string)] = true
	}
	for _, want := range []string{"org_id", "limit", "offset", "cursor", "sort", "prefix", "tags", "active", "since"} {
		if !paramNames[want] {
			t.Fatalf("OpenAPI parameters missing %q: %+v", want, getParams)
		}
	}

	// Reject non-empty body on TypedQueryEndpoint.
	bodyReq := httptest.NewRequest(http.MethodGet, "/api/v1/orgs/o1/items", strings.NewReader(`{"x":1}`))
	bodyReq.Header.Set("Authorization", "Bearer good")
	bodyRR := httptest.NewRecorder()
	router.ServeHTTP(bodyRR, bodyReq)
	if bodyRR.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on body for GET, got %d", bodyRR.Code)
	}

	// ResourcePolicy runs inside ReadOnly UOW.
	denyReq := httptest.NewRequest(http.MethodGet, "/api/v1/orgs/denied/items", nil)
	denyReq.Header.Set("Authorization", "Bearer good")
	denyRR := httptest.NewRecorder()
	router.ServeHTTP(denyRR, denyReq)
	if denyRR.Code != http.StatusForbidden {
		t.Fatalf("expected 403 from ResourcePolicy, got %d", denyRR.Code)
	}

	// Concurrent requests stay isolated across goroutines.
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			org := "o" + string(rune('a'+id%10))
			req := httptest.NewRequest(http.MethodGet, "/api/v1/orgs/"+org+"/items?prefix="+org+"&limit=5", nil)
			req.Header.Set("Authorization", "Bearer good")
			rr := httptest.NewRecorder()
			router.ServeHTTP(rr, req)
			if rr.Code != http.StatusOK {
				t.Errorf("concurrent GET %s: code=%d body=%s", org, rr.Code, rr.Body.String())
				return
			}
			var res samplePageRes
			if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil || len(res.Items) != 2 || res.Items[0] != org || res.Items[1] != org {
				t.Errorf("concurrent GET %s mismatch: %+v err=%v", org, res, err)
			}
		}(i)
	}
	wg.Wait()
}

func FuzzDecodeQueryAndParsePageRequest(f *testing.F) {
	f.Add("limit=10&offset=0&sort=-id")
	f.Add("prefix=abc&active=true&tags=a,b")
	f.Add("limit=-1&cursor=x")
	f.Add("unknown=1&ratio=NaN")
	cfg := paging.Config{MaxLimit: 50, MaxOffset: 100, AllowedSorts: []string{"id", "created_at"}}
	f.Fuzz(func(t *testing.T, rawQuery string) {
		if strings.ContainsAny(rawQuery, " \r\n#") {
			return
		}
		req, err := http.NewRequest(http.MethodGet, "/orgs/o1?"+rawQuery, nil)
		if err != nil {
			return
		}
		req.SetPathValue("org_id", "o1")
		_, _ = ParsePageRequest(req, cfg)
		_, _ = DecodeQuery[sampleListQuery](req)
	})
}

func TestStrictQueryRejectsPartialParse(t *testing.T) {
	for _, q := range []string{"limit=%zz", "limit=2&limit=%zz", "limit=1;offset=1", "unknown=%xy"} {
		req := httptest.NewRequest("GET", "/demo?"+q, nil)
		if _, err := ParsePageRequestRaw(req); !errors.Is(err, ErrValidation) {
			t.Errorf("page accepted %s: %v", q, err)
		}
		if _, err := DecodeQuery[struct{ paging.PageRequest }](req, AllowUnknownQueryParams()); !errors.Is(err, ErrValidation) {
			t.Errorf("query accepted %s: %v", q, err)
		}
	}
}

func TestSchemaErrorDoesNotPublishRoute(t *testing.T) {
	for _, locations := range [][]VersionLocation{{VersionLocationPath}, {VersionLocationQuery}, {VersionLocationPath, VersionLocationHeader}} {
		cfg := defaultVersionRouterConfig()
		cfg.Locations = locations
		cfg.PrimaryLocation = locations[0]
		r, err := NewVersionedRouterWithConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
		g, err := r.Group(APIVersion{Name: "v1"})
		if err != nil {
			t.Fatal(err)
		}
		h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(201) })
		type recursive *recursive
		for _, hint := range []any{make(chan int), recursive(nil)} {
			if err := g.Handle("GET", "/demo", h, RouteMeta{ResponseBody: hint}); !errors.Is(err, ErrInvalidVersion) {
				t.Fatalf("schema %T: %v", hint, err)
			}
		}
		for _, path := range []string{g.Version().Prefix + "/demo", r.basePath("/demo") + "?" + cfg.QueryParam + "=v1"} {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest("GET", path, nil)
			req.Header.Set(cfg.HeaderName, "v1")
			r.ServeHTTP(rec, req)
			if rec.Code == 201 || len(r.Routes("v1")) != 0 {
				t.Errorf("registered rejected route %s", path)
			}
		}
		if err := g.Handle("GET", "/demo", h); err != nil {
			t.Errorf("retry failed: %v", err)
		}
	}
}

func TestOpenAPIByteResponseMatchesWire(t *testing.T) {
	r := NewVersionedRouter()
	g, err := r.Group(APIVersion{Name: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	sample := []byte{1, 2, 3}
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if err := json.NewEncoder(w).Encode(sample); err != nil {
			t.Error(err)
		}
	})
	if err := g.Handle("GET", "/binary", h, RouteMeta{ResponseBody: sample}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", g.Version().Prefix+"/binary", nil))
	doc, err := json.Marshal(r.OpenAPIDocuments(OpenAPIInfo{})["v1"])
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(w.Body.String()) != `"AQID"` || !strings.Contains(string(doc), `"contentEncoding":"base64"`) || strings.Contains(string(doc), `"type":"array"`) {
		t.Errorf("wire=%s schema=%s", w.Body.String(), doc)
	}
}
