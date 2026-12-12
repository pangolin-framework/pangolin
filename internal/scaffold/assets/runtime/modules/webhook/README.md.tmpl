# modules/webhook

Outbound tenant webhooks module:
- Declarative event catalog with OpenAPI 3.1 `webhooks` JSON Schema export.
- Standard Webhooks (`webhook-id`, `webhook-timestamp`, `webhook-signature` `v1,<base64>`) signing & receiver `VerifySignature` helper.
- Zero-downtime dual-secret overlapping rotation (optional `keyring.EnvelopeEncryptor` encryption at rest).
- Dial-time SSRF protection (blocking loopback, RFC1918, CGNAT, link-local/metadata IPs, and HTTP redirects).
- Exponential backoff retries, circuit breaker auto-disable, and delivery retention pruning.

Database roles: subscription management and `Publish` run on the application role inside the request UOW. `DeliverDue` and `PruneExpiredDeliveries` claim and finalize deliveries of every tenant, so the dispatcher's `Service` must use a store on the worker role (`webhook_*_worker` policies).
