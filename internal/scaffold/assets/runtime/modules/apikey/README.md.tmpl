# `modules/apikey`

Optional system-to-system API Key authentication and lifecycle module (100% Go stdlib).

- **Standard `<prefix><random>` Base62 Wire Format**: Generates keys as `<prefix><random>` (default prefix `"pgak_"`, unbiased Base62 `[0-9A-Za-z]` random body of 32 chars; `APIKey.Prefix` stores `<prefix><random[:8]>` as a non-secret display hint). Prefix length `1..32` (`^[A-Za-z0-9][A-Za-z0-9_-]*$`) and secret body length `30..128` (guaranteeing >= 128 bits of unexposed entropy after the 8-char display hint) fit existing schemas without DB migrations and remain backward-compatible with previously issued keys.
- **Static & `platform/settings` Multi-Tenant Configuration**: Configure defaults directly on `apikey.Config` (`DefaultPrefix`, `DefaultSecretLength`) or wire `Config.Settings` to `*settings.Service` with `apikey.SettingDefinitions(...)` and `apikey.SettingConverters()` (`apikeys.prefix`, `apikeys.secret_length`). Both definitions inherit across `Locked Config > Organization > Enterprise > Tenant > Global > Config > Default`, disallow `LayerUser` overrides, and fail closed on settings outages.
- **Permission Ceiling**: Created and rotated keys can never exceed the caller's permissions (`ErrPermissionEscalation`).
- **Zero-Downtime Rotation**: Keeps the prior secret hash valid during the configured grace period while adopting the current prefix and secret length policy for the newly issued secret.
- **Instant Revocation**: Rejects future verification immediately and invokes `OnRevoked` (for example to disconnect active `modules/realtime` sessions).
- **Expiration Reminders**: `NotifyExpiring` flags expiring unnotified keys once per window via `OnExpiring`.
