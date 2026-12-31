---
title: "Local Dev Secrets: pangolin secrets"
sidebar_label: secrets
description: "Reference for pangolin secrets subcommands, flags, --service auto-resolution, and managing local development secrets with user-secrets or oskeyring."
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

:::tip[New in 0.12.0-dev]
This page documents a **0.12.0-dev** feature arriving before the `v1.0.0` freeze (zero new external dependencies, pure Go, no CGO).
:::

> **Related Concepts**: For reorderable `config.Builder`, the reference-only `appsettings.secrets.json` map, container secret mounts, and built-in `SecretStore` implementations, read **[Reorderable Config & Multi-Source Secrets](../fundamentals/secrets.md)** first.

---

## 1. Working Directory and `--service` Auto-Resolution

`pangolin secrets` does not require running `pangolin doctor` or starting external services. You can run it from:

- Any generated project root (or subdirectory) containing `pangolin.json`.
- Any Go module root (or subdirectory) containing `go.mod`.
- Any directory, as long as you pass `--service <name>` explicitly.

When `--service` is omitted, the CLI walks upward from the current directory and resolves the service name in this order:

1. Explicit `--service <name>` flag.
2. `"name"` field in the nearest `pangolin.json`.
3. `module` path in the nearest `go.mod`.

If none of these are found, the CLI aborts immediately and asks you to pass `--service <name>`.

---

## 2. Syntax and Subcommands

```text
pangolin secrets <command> [account] [options]
```

Positional arguments (`<account>`) and flags may appear in any order (for example, both `set db.password --store oskeyring` and `set --store oskeyring db.password` are valid).

| Subcommand | Usage | Description |
|---|---|---|
| `set` | `pangolin secrets set <account>` | Save or replace a secret. Uses a hidden TTY prompt by default; pass `--stdin` for scripted pipes. **Plaintext secret values in argv are rejected** (extra positional arguments fail immediately). |
| `get` | `pangolin secrets get <account>` | Checks whether the secret is configured without printing plaintext; pass `--reveal` to print the value. |
| `remove` (alias `delete`) | `pangolin secrets remove <account>` | Deletes the named account entry and reports whether it previously existed. |
| `list` | `pangolin secrets list` | Lists sorted account names for the resolved service. With `--map <file>`, checks every entry in a JSON/JSONC mapping file and reports `configured` or `missing` without printing secret values. |
| `clear` | `pangolin secrets clear` | Deletes every secret stored for the resolved service in the selected store. |

---

## 3. Flags

| Flag | Default | Applies To | Description |
|---|---|---|---|
| `--store <kind>` | `user-secrets` | All | Selects `user-secrets` (cross-platform `0600` JSON file) or `oskeyring` (native OS credential manager). |
| `--service <name>` | Auto-resolved | All | Overrides the service name instead of reading `pangolin.json` or `go.mod`. |
| `--dir <path>` | User config dir | All (`user-secrets` only) | Overrides the base directory for `user-secrets` (default `<os.UserConfigDir>/pangolin/secrets`). Rejected when combined with `--store oskeyring`. |
| `--stdin` | `false` | `set` | Reads a single secret line from stdin (strips a single trailing `\n` or `\r\n`). |
| `--reveal` | `false` | `get` | Prints the plaintext secret value to stdout (hidden by default). |
| `--map <file>` | None | `list` | Checks each reference in a JSON/JSONC mapping file without ever printing secret values. |

---

## 4. End-to-End Walkthrough

The examples below assume you are inside a `bookstore` project root (where `pangolin.json` sets `"name": "bookstore"`, or you pass `--service bookstore`).

### Interactive Hidden Input (Recommended)

Run the command below and enter the secret at the hidden prompt so it never echoes to the terminal or enters shell history:

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
pangolin secrets set db.password
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
pangolin secrets set db.password
```

</TabItem>
</Tabs>

Expected output:

```text
Secret "db.password" saved (user-secrets, service "bookstore").
```

### Pipe via `--stdin`, Check, Inspect, and Clean Up

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# 1. Read from stdin (never pass plaintext like: pangolin secrets set db.password s3cr3t)
's3cr3t' | pangolin secrets set db.password --stdin

# 2. Check status without revealing the value
pangolin secrets get db.password

# 3. Print plaintext only when explicitly needed
pangolin secrets get db.password --reveal

# 4. List configured accounts or verify a mapping file
pangolin secrets list
pangolin secrets list --map appsettings.secrets.json

# 5. Remove one entry or clear the whole service
pangolin secrets remove db.password
pangolin secrets clear
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# 1. Read from stdin (never pass plaintext like: pangolin secrets set db.password s3cr3t)
printf '%s\n' 's3cr3t' | pangolin secrets set db.password --stdin

# 2. Check status without revealing the value
pangolin secrets get db.password

# 3. Print plaintext only when explicitly needed
pangolin secrets get db.password --reveal

# 4. List configured accounts or verify a mapping file
pangolin secrets list
pangolin secrets list --map appsettings.secrets.json

# 5. Remove one entry or clear the whole service
pangolin secrets remove db.password
pangolin secrets clear
```

</TabItem>
</Tabs>

Expected output summary:

```text
Secret "db.password" saved (user-secrets, service "bookstore").
Secret "db.password" is configured.
s3cr3t
db.password
database:password -> db.password: configured
Secret "db.password" removed.
Cleared secrets (user-secrets, service "bookstore").
```

If a reference in `appsettings.secrets.json` has not been populated yet, `list --map` reports:

```text
database:password -> db.password: missing
```

---

## 5. Choosing `--store user-secrets` vs `--store oskeyring`

| Store | Backing Storage & Security | Limits & Best Fit |
|---|---|---|
| `user-secrets` (default) | `<os.UserConfigDir>/pangolin/secrets/<service>/secrets.json` with `0600` permissions, atomic temp-file swap, refuses symlinks and corrupted JSON | Consistent across platforms, no size cap (great for certificates or multi-line JSON keys), and works in headless servers and CI containers |
| `oskeyring` | Windows: `advapi32.dll` Credential Manager<br/>macOS: `/usr/bin/security -i` (stdin batch mode with `-X <hex>`, never via argv)<br/>Linux: `secret-tool` (Freedesktop Secret Service) | Protected by the OS credential vault. Watch out: **Windows enforces a 2560-byte cap** (larger values return `ErrSecretTooLarge`), and **headless Linux without a D-Bus daemon fails closed with `ErrUnavailable`**—use `user-secrets`, mounted files, or env vars there |

To switch to the OS credential manager, add `--store oskeyring`:

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
pangolin secrets set oauth.client_secret --store oskeyring
pangolin secrets list --store oskeyring
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
pangolin secrets set oauth.client_secret --store oskeyring
pangolin secrets list --store oskeyring
```

</TabItem>
</Tabs>

---

## 6. Security Reminders

- **Never pass plaintext secrets in argv**: commands like `pangolin secrets set db.password mypass` are rejected so secrets never leak into process lists (`ps`) or shell history.
- **Avoid unnecessary `--reveal`**: during screen sharing, CI runs, or log capture, prefer `get` (without `--reveal`) or `list --map`.
- **Do not rely on local dev stores in production**: in production deployments use mounted secret directories (`DirStore` / `KeyPerFileProvider`), trusted environment variables, or a cloud Secret Manager.

## Next Steps

- Return to **[Reorderable Config & Multi-Source Secrets](../fundamentals/secrets.md)** to wire local secrets into `config.Builder` and `app.WithConfigBuilder`.
- Browse every CLI subcommand: **[pangolin CLI Reference](cli.md)**.
