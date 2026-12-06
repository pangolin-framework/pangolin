package oidc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
)

func TestInternalSSRFClientDialectSQLAndHelpers(t *testing.T) {
	// isAllowedRemoteIP matrix.
	if isAllowedRemoteIP(netip.Addr{}, false) {
		t.Fatal("invalid IP must be blocked")
	}
	if isAllowedRemoteIP(netip.MustParseAddr("127.0.0.1"), false) {
		t.Fatal("loopback must be blocked when allowLoopback=false")
	}
	if !isAllowedRemoteIP(netip.MustParseAddr("127.0.0.1"), true) {
		t.Fatal("loopback must be allowed when allowLoopback=true")
	}
	if !isAllowedRemoteIP(netip.MustParseAddr("93.184.216.34"), false) {
		t.Fatal("public IP must be allowed")
	}
	for _, blocked := range []string{"169.254.169.254", "10.1.2.3", "172.16.0.1", "192.168.0.1", "100.64.1.1", "0.0.0.0", "224.0.0.1", "::ffff:127.0.0.1"} {
		if isAllowedRemoteIP(netip.MustParseAddr(blocked), false) {
			t.Fatalf("IP %s must be blocked", blocked)
		}
	}

	// validateProviderURL with allowLoopback=true permits http://127.0.0.1 but still blocks 169.254.169.254 and javascript:.
	if err := validateProviderURL("http://127.0.0.1:8080/oidc", true); err != nil {
		t.Fatalf("loopback http with allowLoopback=true failed: %v", err)
	}
	if err := validateProviderURL("http://169.254.169.254/latest", true); !errors.Is(err, ErrInvalid) {
		t.Fatalf("metadata http with allowLoopback=true = %v, want ErrInvalid", err)
	}
	if err := validateProviderURL("javascript:alert(1)", true); !errors.Is(err, ErrInvalid) {
		t.Fatalf("javascript with allowLoopback=true = %v, want ErrInvalid", err)
	}

	// safeHTTPClient CheckRedirect blocks redirects to private/metadata/http and >5 hops.
	cli := safeHTTPClient(false)
	uBad, _ := url.Parse("http://169.254.169.254/meta")
	if err := cli.CheckRedirect(&http.Request{URL: uBad}, []*http.Request{{}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CheckRedirect metadata = %v, want ErrInvalid", err)
	}
	uOK, _ := url.Parse("https://idp.example.com/next")
	if err := cli.CheckRedirect(&http.Request{URL: uOK}, []*http.Request{{}}); err != nil {
		t.Fatalf("CheckRedirect valid https = %v", err)
	}
	if err := cli.CheckRedirect(&http.Request{URL: uOK}, make([]*http.Request, 5)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CheckRedirect too many hops = %v, want ErrInvalid", err)
	}

	// safeHTTPClient DialContext rejects invalid address and blocked loopback/private IP literals before dialing.
	tr := cli.Transport.(*http.Transport)
	if _, err := tr.DialContext(context.Background(), "tcp", "no-port"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("DialContext invalid addr = %v, want ErrInvalid", err)
	}
	if _, err := tr.DialContext(context.Background(), "tcp", "127.0.0.1:443"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("DialContext loopback = %v, want ErrInvalid", err)
	}
	if _, err := tr.DialContext(context.Background(), "tcp", "169.254.169.254:80"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("DialContext metadata = %v, want ErrInvalid", err)
	}

	// Dialect SQL builders & boolParam across PG, MySQL, SQLite.
	stMySQL := &DBStore{Dialect: dbport.Dialect{Engine: dbport.EngineMySQL}}
	if q := stMySQL.upsertProviderSQL(stMySQL.Dialect.Effective()); !strings.Contains(q, "ON DUPLICATE KEY UPDATE") {
		t.Fatalf("mysql upsert SQL = %s", q)
	}
	stPG := &DBStore{Dialect: dbport.Dialect{Engine: dbport.EnginePostgres}}
	if q := stPG.upsertProviderSQL(stPG.Dialect.Effective()); !strings.Contains(q, "ON CONFLICT (tenant_id, provider_id) DO UPDATE") {
		t.Fatalf("pg upsert SQL = %s", q)
	}
	if boolParam(dbport.Dialect{Engine: dbport.EnginePostgres}, true) != true || boolParam(dbport.Dialect{Engine: dbport.EngineMySQL}, false) != 0 {
		t.Fatal("boolParam mismatch")
	}

	// Claim extraction helpers edge cases.
	claims := map[string]json.RawMessage{
		"str":     json.RawMessage(`"hello"`),
		"badbool": json.RawMessage(`"true"`),
		"badlist": json.RawMessage(`123`),
	}
	if extractBoolClaim(claims, "missing") || extractBoolClaim(claims, "badbool") {
		t.Fatal("extractBoolClaim must return false on missing/non-bool")
	}
	if extractStringClaim(claims, "missing") != "" || extractStringClaim(claims, "str") != "hello" {
		t.Fatal("extractStringClaim unexpected")
	}
	if extractStringSliceClaim(claims, "") != nil || extractStringSliceClaim(claims, "missing") != nil || extractStringSliceClaim(claims, "badlist") != nil {
		t.Fatal("extractStringSliceClaim unexpected")
	}
	if err := validateProviderURL("", false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty url = %v", err)
	}
	if err := validateProviderURL("https://:443/path", false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty host = %v", err)
	}
}
