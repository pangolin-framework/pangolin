---
title: "Object Collaboration: Metadata, Checkout Locks & Share Links v2"
sidebar_label: Object Collaboration
description: Attach non-invasive metadata, checkout edit locks, and enhanced share links to polymorphic business objects.
---

# Object Collaboration: Metadata, Checkout Locks & Share Links v2

v0.11.0 extends polymorphic object collaboration (`object_type` + `object_id`) with three optional modules that leave target aggregate tables and optimistic versions untouched.

## 1. External Metadata (`modules/objectmetadata`, migration `4960004`)

- Register namespaces and typed keys (`KindString`, `KindInt`, `KindBool`, `KindRFC3339`, `KindEnum`) in `objectmetadata.NewRegistry()` and call `Seal()` at startup.
- Avoids foreign keys and never bumps target aggregate versions or `updated_at`; provides `BatchLookup`, `GetUsage`, and `PurgeOrphans`.

```go
package example

import (
	"github.com/pangolin-framework/pangolin/modules/objectmetadata"
)

func buildRegistry() (*objectmetadata.Registry, error) {
	reg := objectmetadata.NewRegistry()
	if err := reg.Register(objectmetadata.NamespaceDefinition{
		Namespace: "erp.doc",
		AppliesTo: []string{"invoice"},
		Keys: map[string]objectmetadata.KeyDefinition{
			"cost_center": {Kind: objectmetadata.KindString, MaxLength: 64},
		},
	}); err != nil {
		return nil, err
	}
	return reg, reg.Seal()
}
```

## 2. Checkout Edit Locks (`modules/objectlocking`, migration `4960005`)

- Persists only the SHA-256 hash of each one-time `lkt_`-prefixed `LockToken`.
- Passes tokens per request via `objectlocking.WithToken(ctx, token)` and automatically strips them on `uow.Detach(ctx)`.
- Pairs with `domain/lockable.go` and `modules/objectversioning/objectlocking`, with audited `ForceBreak`.

## 3. Share Links v2 (`modules/sharelink`, migration `4960006`)

- Adds short-code hash lookups (`SetShortCodeHash` / `GetByShortCodeHash`), organization bridging (`modules/sharelink/organization`), and verified share-claim propagation in `transport/http/propagation`.
