package oidcserver

import (
	"net/url"
	"strings"

	d "github.com/pangolin-framework/pangolin/domain"
)

type Issuer struct {
	d.ValueObject
	raw string
}

type ClientID struct {
	d.ValueObject
	raw string
}

type RedirectURI struct {
	d.ValueObject
	raw string
}

type tokenName struct {
	d.ValueObject
	raw string
}

type audience struct {
	d.ValueObject
	raw string
}

type ScopeSet struct {
	d.ValueObject
	keys d.Set[tokenName]
}

type AudienceSet struct {
	d.ValueObject
	keys d.Set[audience]
}

func exact(s string, issuer bool) error {
	u, e := url.Parse(s)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(s, "# \\*\r\n\t") || issuer && strings.Contains(s, "?") {
		return d.Invalid
	}
	return nil
}

func (x Issuer) Validate() error { return exact(x.raw, true) }

func (x RedirectURI) Validate() error { return exact(x.raw, false) }

func (x ClientID) Validate() error {
	if !identifier.MatchString(x.raw) {
		return d.Invalid
	}
	return nil
}

func (x tokenName) Validate() error {
	if x.raw == "" || len(x.raw) > 128 {
		return d.Invalid
	}
	for _, c := range x.raw {
		if c < 33 || c > 126 || c == 34 || c == 92 {
			return d.Invalid
		}
	}
	return nil
}

func (x audience) Validate() error {
	if x.raw == "" {
		return d.Invalid
	}
	return nil
}

func (x ScopeSet) NestedValues() []d.Value { return []d.Value{x.keys} }

func (x AudienceSet) NestedValues() []d.Value { return []d.Value{x.keys} }

func (x ScopeSet) Validate() error {
	if x.keys.Len() < 1 {
		return d.Invalid
	}
	return nil
}

func (x AudienceSet) Validate() error {
	if x.keys.Len() < 1 {
		return d.Invalid
	}
	return nil
}

func validIssuer(iss string) bool { return d.Check(Issuer{raw: iss}) == nil }

func validRedirect(raw string) bool { return d.Check(RedirectURI{raw: raw}) == nil }

func validClientID(raw string) bool { return d.Check(ClientID{raw: raw}) == nil }

func validAudiences(user, service string) bool {
	keys, e := d.NewSet(audience{raw: user}, audience{raw: service})
	return e == nil && keys.Len() == 2 && d.Check(AudienceSet{keys: keys}) == nil
}

func validScopes(values []string) bool {
	names := make([]tokenName, len(values))
	for i, v := range values {
		names[i] = tokenName{raw: v}
	}
	keys, e := d.NewSet(names...)
	return e == nil && keys.Len() == len(values) && d.Check(ScopeSet{keys: keys}) == nil
}
