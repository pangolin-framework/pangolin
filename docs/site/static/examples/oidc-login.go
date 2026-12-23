//go:build ignore

// Local walkthrough only. In an application the OP handles the user's
// credentials in a separate browser session. The RP receives only the code.
package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const origin = "https://127.0.0.1:18443"
const issuer = origin + "/t/acme"
const callback = "https://reports.example.org/callback"
const registration = `{"id":"reports","name":"Reports","kind":"public","redirectUris":["https://reports.example.org/callback"],"scopes":["openid","reports.read"]}`

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
func client(cert string) *http.Client {
	pem, err := os.ReadFile(cert)
	check(err)
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		log.Fatal("invalid local certificate")
	}
	return &http.Client{
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}},
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

var input = bufio.NewScanner(os.Stdin)

func ask(prompt string) string {
	fmt.Print(prompt + " > ")
	if !input.Scan() {
		log.Fatal("expected input")
	}
	return strings.TrimSpace(input.Text())
}

func register(c *http.Client) {
	req, err := http.NewRequest("POST", issuer+"/api/v1/oidc-admin/clients", strings.NewReader(registration))
	check(err)
	req.Header.Set("Authorization", "Bearer "+ask("Admin session"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	res, err := c.Do(req)
	check(err)
	defer res.Body.Close()
	fmt.Println(res.Status)
	if res.StatusCode != 201 {
		os.Exit(1)
	}
}

// Simulate just the browser's side of the OP interaction on loopback.
func interact(browser *http.Client, authURL string) *url.URL {
	jar, err := cookiejar.New(nil)
	check(err)
	browser.Jar = jar
	req, err := http.NewRequest("GET", authURL, nil)
	check(err)
	for i := 0; i < 5; i++ {
		if req.URL.Scheme != "https" || req.URL.Host != "127.0.0.1:18443" || !strings.HasPrefix(req.URL.Path, "/t/acme/authorize") {
			log.Fatal("unexpected OP URL")
		}
		req.Header.Set("Accept", "application/json")
		res, err := browser.Do(req)
		check(err)
		if res.StatusCode == 303 || res.StatusCode == 302 {
			res.Body.Close()
			u, err := res.Location()
			check(err)
			return u
		}
		if res.StatusCode != 200 {
			res.Body.Close()
			log.Fatal(res.Status)
		}
		var view struct{ Step, Action, CSRF, Client, Scopes string }
		err = json.NewDecoder(res.Body).Decode(&view)
		res.Body.Close()
		check(err)
		fields := url.Values{"csrf": {view.CSRF}}
		switch view.Step {
		case "login":
			fields.Set("username", "alice")
			fields.Set("password", ask("alice password"))
		case "mfa":
			fields.Set("code", ask("Verification code"))
		case "consent":
			fmt.Println(view.Client, view.Scopes)
			decision := ask("allow / deny")
			if decision != "allow" {
				decision = "deny"
			}
			fields.Set("decision", decision)
		default:
			log.Fatal("unrecognized interaction")
		}
		if !strings.HasPrefix(view.Action, "/t/acme/authorize/") {
			log.Fatal("unexpected form action")
		}
		req, err = http.NewRequest("POST", origin+view.Action, strings.NewReader(fields.Encode()))
		check(err)
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	log.Fatal("too many interactions")
	return nil
}

func main() {
	if len(os.Args) != 3 {
		log.Fatal("expected cert.pem and register or login")
	}
	c := client(os.Args[1])
	switch os.Args[2] {
	case "register":
		register(c)
		return
	case "login":
	default:
		log.Fatal("expected register or login")
	}
	ctx := oidc.ClientContext(context.Background(), c)
	provider, err := oidc.NewProvider(ctx, issuer)
	check(err)
	rp := oauth2.Config{ClientID: "reports", Endpoint: provider.Endpoint(), RedirectURL: callback, Scopes: []string{"openid", "reports.read"}}
	rp.Endpoint.AuthStyle = oauth2.AuthStyleInParams
	state, nonce, verifier := oauth2.GenerateVerifier(), oauth2.GenerateVerifier(), oauth2.GenerateVerifier()
	target := rp.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier))
	redirect := interact(client(os.Args[1]), target)
	q := redirect.Query()
	redirect.RawQuery = ""
	if redirect.String() != callback || q.Get("state") != state || (q.Has("iss") && q.Get("iss") != issuer) {
		log.Fatal("unexpected callback")
	}
	if q.Get("error") == "access_denied" {
		fmt.Println("access_denied")
		return
	}
	if q.Get("code") == "" {
		log.Fatal("no authorization code")
	}
	tokens, err := rp.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(verifier))
	check(err)
	raw, ok := tokens.Extra("id_token").(string)
	if !ok {
		log.Fatal("missing ID token")
	}
	id, err := provider.Verifier(&oidc.Config{ClientID: rp.ClientID}).Verify(ctx, raw)
	check(err)
	if id.Nonce != nonce || id.Subject == "" {
		log.Fatal("unexpected identity")
	}
	user, err := provider.UserInfo(ctx, oauth2.StaticTokenSource(tokens))
	check(err)
	if user.Subject != id.Subject {
		log.Fatal("subject mismatch")
	}
	fmt.Println("Issuer", id.Issuer)
	fmt.Println("Client", rp.ClientID)
	fmt.Println("ID Token verified, UserInfo sub matches")
}
