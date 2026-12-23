package oidcserver

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	d "github.com/pangolin-framework/pangolin/domain"
)

func must[T any](v T, e error) T {
	if e != nil {
		panic(e)
	}
	return v
}

func ok(e error) {
	if e != nil {
		panic(e)
	}
}

func scopes(t ...string) ScopeSet {
	a := []tokenName{}
	for _, v := range t {
		a = append(a, tokenName{raw: v})
	}
	return ScopeSet{keys: must(d.NewSet(a...))}
}

func aud(t ...string) AudienceSet {
	a := []audience{}
	for _, v := range t {
		a = append(a, audience{raw: v})
	}
	return AudienceSet{keys: must(d.NewSet(a...))}
}

func TestValues(t *testing.T) {
	iss := Issuer{raw: "https://login.test/t/A"}
	id := ClientID{raw: "ClientA"}
	uri := RedirectURI{raw: "https://rp.test/cb?x=%2F"}
	s := scopes("openid", "api.read", "openid")
	a := aud("B", "A", "B")
	for _, x := range []d.Value{iss, id, uri, s, a} {
		ok(d.Certify(reflect.TypeOf(x)))
		ok(d.Check(x))
	}
	for _, x := range []d.Value{Issuer{raw: "https://login.test?a=1"}, Issuer{raw: "https://login.test/#"}, ClientID{}, RedirectURI{raw: "https://rp.test/cb#frag"}, RedirectURI{raw: "http://rp.test/cb"}, tokenName{raw: "bad name"}, tokenName{raw: "\""}, tokenName{raw: "\\"}, ScopeSet{}, AudienceSet{}} {
		if !errors.Is(d.Check(x), d.Invalid) {
			t.Fatal("invalid accepted")
		}
	}
	for _, p := range [][2]d.Value{{iss, Issuer{raw: "https://login.test/t/a"}}, {id, ClientID{raw: "clienta"}}, {uri, RedirectURI{raw: "https://rp.test/cb?x=%2f"}}, {uri, RedirectURI{raw: "https://rp.test/cb?x=/"}}, {s, scopes("openid", "API.read")}, {a, aud("b", "A")}, {s, a}} {
		if d.Equal(p[0], p[1]) {
			t.Fatal("unexpected equality")
		}
	}
	if s.keys.Len() != 2 || a.keys.Len() != 2 || !d.Equal(s, scopes("api.read", "openid")) || !d.Equal(a, aud("A", "B")) || must(d.Hash(s)) != must(d.Hash(scopes("api.read", "openid"))) {
		t.Fatal("set")
	}
	if string(must(json.Marshal(iss))) != "{}" {
		t.Fatal("implicit wire")
	}
	type projection struct {
		Issuer, ClientID, RedirectURI string
		Scopes, Audiences             []string
	}
	unique := func(input ...string) []string { slices.Sort(input); return slices.Compact(input) }
	wire := projection{iss.raw, id.raw, uri.raw, unique("openid", "api.read", "openid"), unique("B", "A", "B")}
	var got projection
	ok(json.Unmarshal(must(json.Marshal(wire)), &got))
	if strings.Join(got.Scopes, " ") != "api.read openid" || strings.Join(got.Audiences, ",") != "A,B" || !d.Equal(iss, Issuer{raw: got.Issuer}) || !d.Equal(id, ClientID{raw: got.ClientID}) || !d.Equal(uri, RedirectURI{raw: got.RedirectURI}) || !d.Equal(a, aud(got.Audiences...)) || !d.Equal(s, scopes(got.Scopes...)) {
		t.Fatal("wire values")
	}
}
