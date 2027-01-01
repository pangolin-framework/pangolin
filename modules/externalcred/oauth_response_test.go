package externalcred

import (
	"errors"
	"testing"
	"time"
)

func TestTokenResponseJSONWhitespaceAndZeroLifetime(t *testing.T) {
	now := time.Unix(10000, 0)
	for _, tc := range []struct {
		ct, body string
		seconds  int
	}{
		{"application/json", `{"access_token":"dummy","expires_in":60}`, 60},
		{"application/json; charset=utf-8", "\n " + `{"access_token":"dummy","expires_in":60}`, 60},
		{"application/json", `{"access_token":"dummy"}`, 0},
		{"application/json", `{"access_token":"dummy","expires_in":0}`, -1},
		{"application/json", `{"access_token":"dummy","expires_in":null}`, -1},
		{"application/json", `{"access_token":"dummy","expires_in":9223372036854775807}`, -1},
		{"application/x-www-form-urlencoded", "access_token=dummy&expires_in=60", 60},
		{"application/x-www-form-urlencoded", "access_token=dummy&expires_in=-1", -1},
		{"application/x-www-form-urlencoded", "access_token=dummy&expires_in=0", -1},
		{"application/x-www-form-urlencoded", "access_token=dummy&expires_in=oops", -1},
	} {
		x, err := parseTokenResponse(tc.ct, []byte(tc.body), now)
		if tc.seconds < 0 {
			if !errors.Is(err, ErrRefreshFail) {
				t.Errorf("invalid lifetime %q: %v", tc.body, err)
			}
			continue
		}
		if err != nil || (tc.seconds == 0) != (x.ExpiresAt == nil) || (x.ExpiresAt != nil && !x.ExpiresAt.Equal(now.Add(time.Duration(tc.seconds)*time.Second))) {
			t.Errorf("%q expiry=%v err=%v", tc.body, x.ExpiresAt, err)
		}
	}
}
