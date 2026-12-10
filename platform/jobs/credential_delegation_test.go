package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestJobCredentialDelegationValidation(t *testing.T) {
	reg, err := NewRegistry(512, Definition{
		Type:     "site.deploy",
		Version:  1,
		Validate: func(json.RawMessage) error { return nil },
		Handle:   func(context.Context, Job) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	base := Job{
		ID:           "job-deploy-1",
		Type:         "site.deploy",
		Version:      1,
		Owner:        scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"},
		Actor:        scope.PrincipalRef{Kind: "service", ID: "apikey:ak_123"},
		Delegated:    true,
		CredentialID: "ak_123",
		Payload:      json.RawMessage(`{"site":"s1"}`),
		DueAt:        now,
		Deadline:     now.Add(time.Minute),
	}

	// Valid API-key credential-delegated job passes validation.
	if err := reg.Validate(base); err != nil {
		t.Fatalf("valid credential-delegated job rejected: %v", err)
	}

	// Negative cases:
	for _, tc := range []struct {
		name  string
		alter func(*Job)
	}{
		{"service-delegated-without-credential-id", func(j *Job) { j.CredentialID = "" }},
		{"space-and-bearer-rejected", func(j *Job) { j.CredentialID = "Bearer eyJhbGciOi" }},
		{"whitespace-credential-id", func(j *Job) { j.CredentialID = "ak_123 bad" }},
		{"slash-punctuation-rejected", func(j *Job) { j.CredentialID = "ak_123/evil" }},
		{"control-char-rejected", func(j *Job) { j.CredentialID = "ak_123\n" }},
		{"oversized-credential-id", func(j *Job) { j.CredentialID = strings.Repeat("a", 161) }},
		{"untrimmed-actor-id", func(j *Job) { j.Actor.ID = " apikey:ak_123" }},
		{"user-actor-with-credential-id", func(j *Job) { j.Actor = scope.PrincipalRef{Kind: "user", ID: "alice"}; j.Delegated = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := base
			tc.alter(&j)
			if err := reg.Validate(j); err == nil {
				t.Fatalf("%s: expected ErrInvalid, got nil", tc.name)
			}
		})
	}

	// P1 #2: ValidateEnqueueBinding must fail closed on zero or invalid bindings/principals.
	for _, tc := range []struct {
		name string
		b    scope.ScopeBinding
		j    Job
	}{
		{"zero-binding-and-job", scope.ScopeBinding{}, Job{}},
		{"invalid-owner-ref", scope.ScopeBinding{
			Ref:       scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "wrong"},
			Principal: scope.PrincipalRef{Kind: "user", ID: "alice"},
		}, Job{
			Owner: scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "wrong"},
			Actor: scope.PrincipalRef{Kind: "user", ID: "alice"},
		}},
		{"invalid-principal-kind", scope.ScopeBinding{
			Ref:       base.Owner,
			Principal: scope.PrincipalRef{Kind: "bot", ID: "b1"},
		}, Job{
			Owner: base.Owner,
			Actor: scope.PrincipalRef{Kind: "bot", ID: "b1"},
		}},
		{"whitespace-principal-id", scope.ScopeBinding{
			Ref:       base.Owner,
			Principal: scope.PrincipalRef{Kind: "user", ID: " alice "},
		}, Job{
			Owner: base.Owner,
			Actor: scope.PrincipalRef{Kind: "user", ID: " alice "},
		}},
		{"user-with-credential-id", scope.ScopeBinding{
			Ref:       base.Owner,
			Principal: scope.PrincipalRef{Kind: "user", ID: "alice"},
		}, Job{
			Owner:        base.Owner,
			Actor:        scope.PrincipalRef{Kind: "user", ID: "alice"},
			CredentialID: "ak_123",
		}},
		{"spoofed-apikey-credential-id", scope.ScopeBinding{
			Ref:       base.Owner,
			Principal: scope.PrincipalRef{Kind: "service", ID: "apikey:ak_123"},
		}, Job{
			Owner:        base.Owner,
			Actor:        scope.PrincipalRef{Kind: "service", ID: "apikey:ak_123"},
			CredentialID: "ak_other",
		}},
		{"invalid-credential-id-chars", scope.ScopeBinding{
			Ref:       base.Owner,
			Principal: scope.PrincipalRef{Kind: "service", ID: "worker-1"},
		}, Job{
			Owner:        base.Owner,
			Actor:        scope.PrincipalRef{Kind: "service", ID: "worker-1"},
			CredentialID: "bad cred/id",
		}},
	} {
		t.Run("ValidateEnqueueBinding/"+tc.name, func(t *testing.T) {
			if err := ValidateEnqueueBinding(tc.b, tc.j); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("%s: got %v, want scope.ErrDenied", tc.name, err)
			}
		})
	}
	if err := ValidateEnqueueBinding(scope.ScopeBinding{
		Ref:       base.Owner,
		Principal: base.Actor,
	}, base); err != nil {
		t.Fatalf("valid ValidateEnqueueBinding failed: %v", err)
	}
}
