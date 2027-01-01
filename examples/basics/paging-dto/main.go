package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

type bookRow struct {
	ID        string
	Title     string
	CreatedAt time.Time
}

type bookDTO struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type bookCursor struct {
	CreatedAt time.Time `json:"t"`
	ID        string    `json:"i"`
}

type listBooksQuery struct {
	paging.PageRequest
	OrgID  string `path:"org_id,required"`
	Prefix string `query:"prefix"`
}

func (q listBooksQuery) Validate() error {
	if len(q.Prefix) > 64 {
		return errors.New("prefix too long")
	}
	return nil
}

var bookMeta = database.MustEntityMeta[bookRow](database.EntityConfig{
	Table:        "books",
	OwnerMode:    database.OwnerModeScopeAware,
	AllowedSorts: map[string]string{"created_at": "created_at", "id": "id"},
	MaxLimit:     101,
	MaxOffset:    database.DefaultMaxOffset,
})

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	base := time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)
	rows := []bookRow{
		{ID: "b1", Title: "Go Patterns", CreatedAt: base.Add(2 * time.Minute)},
		{ID: "b2", Title: "Go Systems", CreatedAt: base.Add(1 * time.Minute)},
		{ID: "b3", Title: "Go Testing", CreatedAt: base.Add(1 * time.Minute)},
	}

	cfg := paging.Config{
		DefaultLimit: 2,
		MaxLimit:     10,
		MaxOffset:    paging.DefaultMaxOffset,
		AllowedSorts: []string{"created_at", "id"},
	}
	norm1, err := cfg.Normalize(paging.PageRequest{Limit: 2})
	if err != nil {
		return err
	}
	t1Binding := paging.NewBinding().Add("tenant", "t1").Add("module", "books").Digest()
	t2Binding := paging.NewBinding().Add("tenant", "t2").Add("module", "books").Digest()
	encode := func(last bookRow) (string, error) {
		return paging.EncodeCursor(bookCursor{CreatedAt: last.CreatedAt.UTC(), ID: last.ID}, t1Binding, nil)
	}
	p1, err := paging.BuildPage(rows[:3], int64(len(rows)), norm1, encode)
	if err != nil {
		return err
	}
	dto1 := paging.MapPage(p1, func(r bookRow) bookDTO {
		return bookDTO{ID: r.ID, Title: r.Title}
	})

	norm2, err := cfg.Normalize(paging.PageRequest{Limit: 2, Cursor: dto1.NextCursor})
	if err != nil {
		return err
	}
	after, err := paging.DecodeCursor[bookCursor](norm2.Cursor, t1Binding, nil, paging.DefaultMaxCursorLength)
	if err != nil {
		return err
	}
	_, replayErr := paging.DecodeCursor[bookCursor](norm2.Cursor, t2Binding, nil, paging.DefaultMaxCursorLength)
	replayRejected := errors.Is(replayErr, paging.ErrCursorMismatch)

	p2, err := paging.BuildPage(rows[2:], int64(len(rows)), norm2, encode)
	if err != nil {
		return err
	}

	// Build dialect-neutral keyset SQL without importing application/paging in persistence/database.
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}
	sreg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		return err
	}
	ctx, err := sreg.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		return err
	}
	sqlText, args, err := bookMeta.
		Select("id", "title", "created_at").
		OrderBy("created_at", true).
		OrderBy("id", false).
		After(
			database.KeysetBound{Field: "created_at", Desc: true, Value: after.CreatedAt},
			database.KeysetBound{Field: "id", Desc: false, Value: after.ID},
		).
		Page(3, 0).
		Build(ctx, database.PostgresDialect)
	if err != nil {
		return err
	}
	keysetOK := strings.Contains(sqlText, `"created_at" < $`) &&
		strings.Contains(sqlText, `"id" > $`) &&
		len(args) == 7

	// Decode a typed query DTO and verify automatic OpenAPI 3.1 schema generation.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/orgs/acme/books?prefix=Go&limit=2", nil)
	req.SetPathValue("org_id", "acme")
	decoded, err := transport.DecodeQuery[listBooksQuery](req)
	if err != nil {
		return err
	}
	router := transport.NewVersionedRouter()
	v1, err := router.Group(transport.APIVersion{Name: "v1"})
	if err != nil {
		return err
	}
	if err := v1.Handle(http.MethodGet, "/orgs/{org_id}/books", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), transport.RouteMeta{
		OperationID:  "listBooks",
		QueryParams:  listBooksQuery{},
		ResponseBody: paging.PageResult[bookDTO]{},
	}); err != nil {
		return err
	}
	docs := router.OpenAPIDocuments(transport.OpenAPIInfo{Title: "Books API"})
	op := docs["v1"].Paths["/api/v1/orgs/{org_id}/books"]["get"].(map[string]any)
	params := op["parameters"].([]map[string]any)
	seen := map[string]bool{}
	for _, p := range params {
		seen[p["name"].(string)] = true
	}
	res200 := op["responses"].(map[string]any)["200"].(map[string]any)
	openapiOK := seen["org_id"] && seen["prefix"] && seen["limit"] && seen["offset"] && seen["cursor"] && seen["sort"] && res200["content"] != nil

	fmt.Printf("page1=%d has_more=%v page2=%d replay_rejected=%v\n", len(dto1.Items), dto1.HasMore, len(p2.Items), replayRejected)
	fmt.Printf("keyset_sql_ok=%v\n", keysetOK)
	fmt.Printf("decoded_org=%s decoded_limit=%d openapi_params_ok=%v\n", decoded.OrgID, decoded.Limit, openapiOK)
	return nil
}
