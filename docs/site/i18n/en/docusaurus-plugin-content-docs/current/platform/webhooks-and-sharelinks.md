---
title: Webhooks & Share Links
description: Tenant outbound webhooks with Standard Webhooks dual-secret rotation and SSRF protection, plus hash-only scoped resource share links.
---

:::tip[New in v0.4.0]
`v0.4.0` adds `modules/webhook` (migration `4700006_webhook.sql`) and `modules/sharelink` (migration `4700007_sharelink.sql`) across PostgreSQL (`FORCE RLS`), MySQL 8.4, and SQLite.
:::

## Outbound Webhooks (`modules/webhook`)

- **Declarative Event Catalog & OpenAPI 3.1**: declare outbound events and JSON Schemas via `webhook.EventRegistry` and export them with `OpenAPIWebhooks()`.
- **Standard Webhooks Signing & Dual-Secret Rotation**: emits `webhook-id`, `webhook-timestamp`, and `webhook-signature` (`v1,<base64>`). Calling `RotateSecret(ctx, subID, gracePeriod)` emits both primary and secondary signatures during the overlap window, encrypts secrets at rest with `security/keyring`, and ships receiver helper `webhook.VerifySignature`.
- **Dial-Time SSRF Defense & Single-Transaction Lease Circuit Breaker**: `NewSSRFProtectedClient` validates resolved IPs at TCP dial time (blocking loopback, RFC1918, CGNAT, link-local/metadata IPs, and redirects), retries with exponential backoff, and since `v0.8.0` atomically verifies `lease_until > now` while updating delivery state and consecutive-failure circuit breaking inside `Store.FinalizeDelivery` (using short `READ COMMITTED` scans on MySQL), plus `PruneExpiredDeliveries` retention pruning.

```go
package example

import (
	"context"
	"encoding/json"
	"time"

	"github.com/pangolin-framework/pangolin/modules/webhook"
)

func publishOrder(ctx context.Context, svc *webhook.Service) error {
	if _, err := svc.Publish(ctx, "order.created", json.RawMessage(`{"order_id":"ord-1"}`)); err != nil {
		return err
	}
	_, err := svc.DeliverDue(ctx, 50)
	return err
}

func rotate(ctx context.Context, svc *webhook.Service, subID string) (string, error) {
	_, newSecret, err := svc.RotateSecret(ctx, subID, 24*time.Hour)
	return newSecret, err
}
```

## Scoped Share Links (`modules/sharelink`)

Owners issue restricted links bound to `(TenantID, ScopeKind, ScopeID, ResourceType, ResourceID, AllowedActions)`:

- **Hash-Only Persistence**: only SHA-256 `TokenHash` is stored; the raw token is returned once at issuance.
- **Strict Controls**: configurable `AllowAnonymous`, `TTL`, atomic database `MaxUses` cap (`used_count < max_uses`), instant `Revoke`, and `AuditSink` logging.

```go
package example

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/modules/sharelink"
)

func issueLink(ctx context.Context, svc *sharelink.Service) (string, error) {
	_, rawToken, err := svc.Create(ctx, sharelink.CreateRequest{
		ResourceType:   "invoice",
		ResourceID:     "inv-42",
		AllowedActions: []string{"read", "download"},
		AllowAnonymous: true,
		MaxUses:        5,
		TTL:            48 * time.Hour,
	})
	return rawToken, err
}
```
