---
title: "Spec Export: pangolin generate openapi"
sidebar_label: generate openapi
description: Export the active profile's OpenAPI 3.1 JSON specification with pangolin generate openapi while protecting manual edits via idempotent re-entry checks.
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

This page covers `pangolin generate openapi`, which exports the OpenAPI 3.1 JSON specification for the active profile while protecting manual edits.

> **Related Command**: Safely upgrading the bundled `framework/` runtime has moved to **[Safe Upgrade: `pangolin upgrade`](cli-upgrade.md)**.
>
> **Working Directory Reminder**: Run this command from the **generated project root directory**.

---

## Syntax

```text
pangolin generate openapi
```

## Behavior and Re-entrancy Protection

- Reads `profile` (`tenant-only` or `organization-enabled`) from `pangolin.json` in the generated project root and writes the matching OpenAPI 3.1 JSON spec to **`openapi.json`** at the project root.
  - `tenant-only` includes the core Bookstore API (`POST /books`, `GET /books/{id}`, health checks).
  - `organization-enabled` additionally includes full Enterprise/Organization governance endpoints and scope header definitions.
- **Idempotent re-entry**: If `openapi.json` already exists and matches the template exactly, the command succeeds cleanly (exit code 0) without modifying the file.
- **Protects manual edits**: If `openapi.json` exists and has been manually modified, the CLI preserves the existing file and fails with:
  ```text
  openapi.json differs; existing file preserved
  ```

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# Generate openapi.json in the generated project root
pangolin generate openapi
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# Generate openapi.json in the generated project root
pangolin generate openapi
```

</TabItem>
</Tabs>

## Next Step

- Safely upgrade the bundled `framework/` runtime: go to **[Safe Upgrade: `pangolin upgrade`](cli-upgrade.md)**.
