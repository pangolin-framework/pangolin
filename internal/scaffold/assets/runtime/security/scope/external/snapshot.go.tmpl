package external

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type signedSnapshot struct {
	Ref             scope.ScopeRef             `json:"ref"`
	Principal       scope.PrincipalRef         `json:"principal"`
	State           string                     `json:"state"`
	Visibility      string                     `json:"visibility"`
	Roles           []string                   `json:"roles,omitempty"`
	Decisions       map[string]policy.Decision `json:"decisions,omitempty"`
	ExternalVersion string                     `json:"ext_ver,omitempty"`
	Parents         []scope.ParentLink         `json:"parents,omitempty"`
	Metadata        map[string]string          `json:"meta,omitempty"`
	FetchedAtUnix   int64                      `json:"fetched_ns"`
	ExpiresAtUnix   int64                      `json:"expires_ns"`
	Anon            bool                       `json:"anon,omitempty"`
}

func (s signedSnapshot) fetchedAt() time.Time {
	return time.Unix(0, s.FetchedAtUnix).UTC()
}

func (s signedSnapshot) expiresAt() time.Time {
	return time.Unix(0, s.ExpiresAtUnix).UTC()
}

func (s signedSnapshot) toExternal() ExternalSnapshot {
	return ExternalSnapshot{
		Ref:             s.Ref,
		State:           s.State,
		Visibility:      s.Visibility,
		Roles:           slices.Clone(s.Roles),
		Decisions:       maps.Clone(s.Decisions),
		ExternalVersion: s.ExternalVersion,
		Parents:         slices.Clone(s.Parents),
		FetchedAt:       s.fetchedAt(),
		Metadata:        maps.Clone(s.Metadata),
	}
}

func normalizeRoles(roles []string) []string {
	if len(roles) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(roles))
	out := make([]string, 0, len(roles))
	for _, r := range roles {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		if _, dup := seen[r]; !dup {
			seen[r] = struct{}{}
			out = append(out, r)
		}
	}
	sort.Strings(out)
	return out
}

func signSnapshot(key [32]byte, s signedSnapshot) (string, error) {
	raw, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	if len(raw) > maxSignedPayloadBytes {
		return "", scope.ErrAuthorityUnavailable
	}
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write(raw)
	return base64.RawURLEncoding.EncodeToString(raw) + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func verifyBinding(key [32]byte, clk clock.Clock, b scope.ScopeBinding) (signedSnapshot, error) {
	parts := strings.Split(b.AuthorityRevision, ".")
	if len(parts) != 2 {
		return signedSnapshot{}, scope.ErrDenied
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || len(raw) == 0 || len(raw) > maxSignedPayloadBytes {
		return signedSnapshot{}, scope.ErrDenied
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return signedSnapshot{}, scope.ErrDenied
	}
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write(raw)
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return signedSnapshot{}, scope.ErrDenied
	}
	var snap signedSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return signedSnapshot{}, scope.ErrDenied
	}
	if snap.Ref != b.Ref || snap.Principal != b.Principal {
		return signedSnapshot{}, scope.ErrDenied
	}
	if snap.ExpiresAtUnix <= 0 || !clock.Effective(clk).Now().UTC().Before(snap.expiresAt()) {
		return signedSnapshot{}, scope.ErrDenied
	}
	return snap, nil
}

func defaultAllowAnonymousPerm(permission string) bool {
	lower := strings.ToLower(permission)
	for _, mut := range []string{".write", ".create", ".update", ".delete", ".manage", ".admin", ".push", ".revoke", ".rotate", ".trigger", ".deploy"} {
		if strings.Contains(lower, mut) {
			return false
		}
	}
	return strings.HasSuffix(lower, ".read") || strings.HasSuffix(lower, ".pull") || strings.HasSuffix(lower, ".view") || strings.HasSuffix(lower, ".get") || strings.HasSuffix(lower, ".list")
}
