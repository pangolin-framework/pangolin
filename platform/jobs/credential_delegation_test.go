package jobs

import (
	"context"
	"encoding/json"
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
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := base
			tc.alter(&j)
			if err := reg.Validate(j); err == nil {
				t.Fatalf("%s: expected ErrInvalid, got nil", tc.name)
			}
		})
	}
}
