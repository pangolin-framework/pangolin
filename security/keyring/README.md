# security/keyring

Zero-dependency cryptographic key management and AES-256-GCM envelope encryption for panGOlin Framework.

- Manages versioned keys by purpose (`jwt.signing`, `settings.encryption`, `oidc.secret`, `request.signing`) across `AES-256-GCM`, `HS256`, `EdDSA` (Ed25519), `ES256` (P-256), and `RS256` (RSA-2048).
- `SecretBytes` and `Key` redact raw key material in `fmt`, `encoding/json`, `encoding.TextMarshaler`, and `log/slog` so secrets never leak into API responses, logs, or audit records.
- Supports key rotation (`active` -> `retiring` -> `revoked`), idempotent auto-initialization (`EnsureActive` / `WithAutoInit`), static environment/config loading (`LoadStaticStoreFromConfig`), and optional database persistence (`security/keyring/database`).
- `EnvelopeEncryptor` defines a neutral encryption port with a default stdlib `AESGCMEncryptor` backed by `KeyRing`.
