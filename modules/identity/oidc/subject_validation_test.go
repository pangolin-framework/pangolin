package oidc_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	"github.com/pangolin-framework/pangolin/persistence/database"
)

func TestValidateSubjectRules(t *testing.T) {
	for _, ok := range []string{
		"subject-a",
		"108539163428914562134",
		"auth0|5f7c8ec7c33c6c004bbafe82",
		"user name with interior spaces",
		"使用者-01",
		strings.Repeat("s", oidc.MaxSubjectLength),
	} {
		if err := oidc.ValidateSubject(ok); err != nil {
			t.Fatalf("ValidateSubject(%q) = %v", ok, err)
		}
	}
	for name, bad := range map[string]string{
		"empty":         "",
		"leading-space": " subject-a",
		"trailing-tab":  "subject-a\t",
		"trailing-lf":   "subject-a\n",
		"interior-nul":  "subject\x00a",
		"interior-cr":   "subject\ra",
		"interior-del":  "subject\x7fa",
		"c1-control":    "subject\u0085a",
		"nbsp-padding":  "\u00a0subject-a",
		"invalid-utf8":  "subject-\xff",
		"too-long":      strings.Repeat("s", oidc.MaxSubjectLength+1),
	} {
		if err := oidc.ValidateSubject(bad); !errors.Is(err, oidc.ErrInvalid) {
			t.Fatalf("ValidateSubject(%s) = %v, want ErrInvalid", name, err)
		}
	}
}

func FuzzValidateSubject(f *testing.F) {
	for _, seed := range []string{"subject-a", " subject-a", "subject-a\n", "", "sub\x00", "使用者", "a b"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, subject string) {
		if oidc.ValidateSubject(subject) != nil {
			return
		}
		if subject == "" || len(subject) > oidc.MaxSubjectLength || strings.TrimSpace(subject) != subject || !utf8.ValidString(subject) {
			t.Fatalf("accepted malformed subject %q", subject)
		}
		for _, r := range subject {
			if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
				t.Fatalf("accepted control character in %q", subject)
			}
		}
	})
}

// A malformed subject is rejected at every entry point and never silently
// trimmed onto an existing link, on every engine.
func TestOIDCSubjectIsExactAndNeverTrimmed(t *testing.T) {
	for _, engine := range []database.Engine{database.EngineSQLite, database.EnginePostgres, database.EngineMySQL} {
		t.Run(string(engine), func(t *testing.T) {
			s := newReviewStack(t, engine, true)
			ctx := context.Background()
			originA := s.linkA.RoleOrigin()
			before := s.origins(t)
			variants := []string{" subject-a", "subject-a ", "subject-a\n", "\tsubject-a", "subject-a\x00", ""}
			for _, bad := range variants {
				if err := s.svc.UnbindAccountLink(ctx, "t1", s.account.ID, "p", bad); !errors.Is(err, oidc.ErrInvalid) {
					t.Fatalf("UnbindAccountLink(%q) = %v", bad, err)
				}
				if err := s.svc.UnbindAccountLinkForGeneration(ctx, "t1", s.account.ID, "p", 1, bad); !errors.Is(err, oidc.ErrInvalid) {
					t.Fatalf("UnbindAccountLinkForGeneration(%q) = %v", bad, err)
				}
				if _, err := s.store.GetLink(ctx, "t1", "p", 1, bad); !errors.Is(err, oidc.ErrInvalid) {
					t.Fatalf("GetLink(%q) = %v", bad, err)
				}
				forged := s.linkA
				forged.ExternalSubject = bad
				if err := s.store.DeleteLink(ctx, forged); !errors.Is(err, oidc.ErrInvalid) {
					t.Fatalf("DeleteLink(%q) = %v", bad, err)
				}
				if err := s.store.VerifyLink(ctx, forged); !errors.Is(err, oidc.ErrInvalid) {
					t.Fatalf("VerifyLink(%q) = %v", bad, err)
				}
				if err := s.store.UpdateLinkSyncedRoles(ctx, forged, nil); !errors.Is(err, oidc.ErrInvalid) {
					t.Fatalf("UpdateLinkSyncedRoles(%q) = %v", bad, err)
				}
				forged.LinkID = ""
				if err := s.store.CreateLink(ctx, forged); !errors.Is(err, oidc.ErrInvalid) {
					t.Fatalf("CreateLink(%q) = %v", bad, err)
				}
			}
			// The exact link and its role lineage are untouched.
			link, err := s.store.GetLink(ctx, "t1", "p", 1, "subject-a")
			if err != nil || link.LinkID != s.linkA.LinkID {
				t.Fatalf("exact link after rejected variants = %+v, %v", link, err)
			}
			if after := s.origins(t); after[originA] != before[originA] {
				t.Fatalf("role lineage changed: %v -> %v", before, after)
			}

			// An IdP answering with a padded subject is rejected before any
			// lookup, so it can never log in as the exact subject.
			start := s.beginLogin(t, s.svc, "p", " subject-a")
			res, err := s.svc.HandleCallback(ctx, "t1", "p", start.State, "code", "127.0.0.1", "ua")
			if !errors.Is(err, oidc.ErrInvalid) || res.Tokens != nil || res.LinkTicket != "" {
				t.Fatalf("padded IdP subject callback = %+v, %v", res, err)
			}
			// The exact subject still logs in.
			start = s.beginLogin(t, s.svc, "p", "subject-a")
			res, err = s.svc.HandleCallback(ctx, "t1", "p", start.State, "code", "127.0.0.1", "ua")
			if err != nil || res.Status != oidc.CallbackAuthenticated {
				t.Fatalf("exact subject callback = %+v, %v", res, err)
			}
		})
	}
}
