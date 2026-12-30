package oidcserver

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	g "github.com/luikyv/go-oidc/pkg/goidc"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// Lifetimes uses whole seconds. The zero struct selects bounded defaults.
type Lifetimes struct {
	Interaction, Code, Access, ID, Refresh, Family, Retention int
}

func (v *Lifetimes) normalize() error {
	if *v == (Lifetimes{}) {
		*v = Lifetimes{600, 300, 900, 600, 3600, 86400, 86400}
	}
	if v.Interaction < 1 || v.Interaction > 3600 || v.Code < 1 || v.Code > 600 || v.Access < 1 || v.Access > 3600 || v.ID < 1 || v.ID > 3600 || v.Refresh < 1 || v.Refresh > v.Family || v.Family > 2592000 || v.Retention < 3600 || v.Retention > 31536000 {
		return invalid
	}
	return nil
}

type Cursor struct{ Kind, After string }
type Batch struct {
	Scanned, Deleted int
	Next             Cursor
}

var sweepKinds = []string{"interaction", "logout", "external", "upstream_state", "upstream_ticket", "mfa_challenge", "jti", "approval", "grant", "code", "refresh", "consent", "session", "sub_grant", "sub_consent", "sub_session", "operation"}

// Cleanup scans a bounded page of a single category. Callers only advance
// the cursor after a confirmed commit. No client, quota or audit row is purged.
func (s *Server) Cleanup(ctx context.Context, cursor Cursor, limit int) (Batch, error) {
	if _, ok := uow.Current(ctx); ok || limit < 1 || limit > 500 {
		return Batch{}, invalid
	}
	if cursor.Kind == "" {
		cursor.Kind = sweepKinds[0]
	}
	index := slices.Index(sweepKinds, cursor.Kind)
	if index < 0 || len(cursor.After) > 128 {
		return Batch{}, invalid
	}
	bound, err := s.bind(ctx)
	if err != nil {
		return Batch{}, err
	}
	var batch Batch
	db := s.cfg.Store
	err = s.cfg.UOW.Within(bound, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		ids, e := db.IDs(c, cursor.Kind, cursor.After, limit+1)
		if e != nil {
			return e
		}
		if len(ids) > limit {
			ids = ids[:limit]
			batch.Next = Cursor{cursor.Kind, ids[limit-1]}
		} else if index+1 < len(sweepKinds) {
			batch.Next.Kind = sweepKinds[index+1]
		}
		cutoff := s.cfg.Clock.Now().Unix() - int64(s.cfg.Lifetimes.Retention)
		for _, id := range ids {
			batch.Scanned++
			raw, rev, e := db.Read(c, cursor.Kind, id)
			if e != nil {
				return e
			}
			if rev == 0 {
				continue
			}
			expired, e := s.expired(c, cursor.Kind, id, raw, cutoff)
			if e != nil {
				return e
			}
			if expired {
				deleted, e := db.Delete(c, cursor.Kind, id, rev)
				if e != nil {
					return e
				}
				if deleted {
					batch.Deleted++
				}
			}
		}
		return nil
	})
	if err != nil {
		return Batch{}, err
	}
	return batch, nil
}

func (s *Server) expired(c context.Context, kind, id string, raw []byte, cutoff int64) (bool, error) {
	var deadline int64
	switch kind {
	case "upstream_state", "upstream_ticket", "mfa_challenge":
		var x struct {
			ExpiresAt time.Time `json:"expires_at"`
		}
		if e := json.Unmarshal(raw, &x); e != nil {
			return false, e
		}
		deadline = x.ExpiresAt.Unix()
	case "code", "refresh", "consent":
		// Keep every spent digest until the grant is gone. A rotated token
		// must continue to trigger family revocation, including after restart.
		if kind != "consent" {
			if e := json.Unmarshal(raw, &id); e != nil {
				return false, e
			}
		}
		_, rev, e := s.cfg.Store.Read(c, "grant", id)
		return e == nil && rev == 0, e
	case "grant":
		var x g.Grant
		if e := json.Unmarshal(raw, &x); e != nil {
			return false, e
		}
		if x.CreatedAt <= 0 {
			return false, nil
		}
		// Older rows have no stored family cap. Preserve the previous 24h
		// maximum plus the longest access token lifetime after final rotation.
		end := int64(x.CreatedAt) + 86400
		if ts, ok := x.Store["family_end"].(float64); ok {
			end = int64(ts)
		}
		deadline = max(end, int64(x.AuthCodeExpiresAt), int64(x.RefreshTokenExpiresAt)) + 3600
	case "jti":
		if e := json.Unmarshal(raw, &deadline); e != nil {
			return false, e
		}
		deadline += 3600
	case "sub_grant", "sub_consent", "sub_session":
		var ref subjectRef
		if e := json.Unmarshal(raw, &ref); e != nil {
			return false, e
		}
		_, rev, e := s.cfg.Store.Read(c, strings.TrimPrefix(kind, "sub_"), ref.ID)
		return e == nil && rev == 0, e
	case "external":
		var link externalState
		if e := json.Unmarshal(raw, &link); e != nil {
			return false, e
		}
		_, v, e := s.cfg.Store.Read(c, "interaction", link.Interaction)
		return e == nil && v == 0, e
	default:
		var x struct {
			ExpiresAt int64 `json:"expires_at"`
		}
		if e := json.Unmarshal(raw, &x); e != nil {
			return false, e
		}
		deadline = x.ExpiresAt
	}
	return deadline > 0 && deadline <= cutoff, nil
}

// RunCleanup is a blocking worker for the host lifecycle. A cancellation or
// failed page stops the worker. Restarting at the beginning is safe.
func (s *Server) RunCleanup(ctx context.Context, interval time.Duration, limit int) error {
	timer, ok := s.cfg.Clock.(clock.TimerClock)
	if !ok || interval <= 0 || limit < 1 || limit > 500 {
		return invalid
	}
	var cursor Cursor
	for {
		if err := timer.Sleep(ctx, interval); err != nil {
			return err
		}
		batch, err := s.Cleanup(ctx, cursor, limit)
		if err != nil {
			return err
		}
		cursor = batch.Next
	}
}
