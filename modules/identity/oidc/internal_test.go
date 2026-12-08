package oidc

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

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

	// Real TLS handshake over net.Pipe() verifying per-provider CAPEM & InsecureSkipVerify without opening OS sockets.
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "idp.internal"},
		DNSNames:              []string{"idp.internal"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	srvCert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}

	runHandshake := func(tlsCfg *tls.Config) error {
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		_ = cConn.SetDeadline(time.Now().Add(2 * time.Second))
		_ = sConn.SetDeadline(time.Now().Add(2 * time.Second))
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer sConn.Close()
			s := tls.Server(sConn, &tls.Config{Certificates: []tls.Certificate{srvCert}, MaxVersion: tls.VersionTLS12})
			_ = s.Handshake()
		}()
		cfg := tlsCfg.Clone()
		cfg.ServerName = "idp.internal"
		cfg.MaxVersion = tls.VersionTLS12
		c := tls.Client(cConn, cfg)
		err := c.Handshake()
		_ = cConn.Close()
		<-done
		return err
	}

	// 1. Default TLS (no CAPEM, no skip) rejects self-signed cert.
	if err := runHandshake(&tls.Config{MinVersion: tls.VersionTLS12}); err == nil {
		t.Fatal("expected self-signed TLS handshake to fail without CAPEM")
	}
	// 2. safeHTTPClientWithOptions with CAPEM trusts the self-signed CA!
	cliCA, cleanupCA, err := safeHTTPClientWithOptions(networkPolicy{allowPrivateNetworks: true}, caPEM, false)
	if err != nil {
		t.Fatalf("safeHTTPClientWithOptions(caPEM): %v", err)
	}
	defer cleanupCA()
	if err := runHandshake(cliCA.Transport.(*http.Transport).TLSClientConfig); err != nil {
		t.Fatalf("TLS handshake with per-provider CAPEM failed: %v", err)
	}
	// 3. safeHTTPClientWithOptions with InsecureSkipVerify trusts the cert.
	cliSkip, cleanupSkip, err := safeHTTPClientWithOptions(networkPolicy{allowPrivateNetworks: true}, "", true)
	if err != nil {
		t.Fatalf("safeHTTPClientWithOptions(skip): %v", err)
	}
	defer cleanupSkip()
	if err := runHandshake(cliSkip.Transport.(*http.Transport).TLSClientConfig); err != nil {
		t.Fatalf("TLS handshake with InsecureSkipVerify failed: %v", err)
	}
	// 4. Invalid CAPEM returns ErrInvalid.
	if _, _, err := safeHTTPClientWithOptions(networkPolicy{}, "not-a-cert", false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid CAPEM = %v, want ErrInvalid", err)
	}
	// 5. Network policy matrix for AllowPrivateNetworks + AllowLoopback.
	privPol := networkPolicy{allowPrivateNetworks: true}
	if !isAllowedRemoteIPWithPolicy(netip.MustParseAddr("10.0.0.1"), privPol) {
		t.Fatal("10.0.0.1 must be allowed under allowPrivateNetworks")
	}
	if isAllowedRemoteIPWithPolicy(netip.MustParseAddr("169.254.169.254"), privPol) {
		t.Fatal("169.254.169.254 must stay blocked under allowPrivateNetworks")
	}
	if isAllowedRemoteIPWithPolicy(netip.MustParseAddr("fe80::1"), privPol) {
		t.Fatal("fe80::1 must stay blocked under allowPrivateNetworks")
	}
	if isAllowedRemoteIPWithPolicy(netip.MustParseAddr("127.0.0.1"), privPol) {
		t.Fatal("127.0.0.1 must stay blocked unless allowLoopbackHTTPS is set")
	}
	loopHTTPS := networkPolicy{allowLoopbackHTTPS: true}
	if err := validateProviderURLWithPolicy("https://127.0.0.1:8443/oidc", loopHTTPS); err != nil {
		t.Fatalf("https loopback under AllowLoopback: %v", err)
	}
	if err := validateProviderURLWithPolicy("http://127.0.0.1:8080/oidc", loopHTTPS); !errors.Is(err, ErrInvalid) {
		t.Fatalf("http loopback under AllowLoopback MUST fail: %v", err)
	}
}
