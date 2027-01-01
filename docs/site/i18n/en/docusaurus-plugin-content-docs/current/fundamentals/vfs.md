---
title: Modular Resource Overlay (kernel/vfs)
sidebar_label: Resource Overlay (VFS)
description: Zero-dependency io/fs.FS overlay mounting embedded module assets in Module DAG order with OpenAll/ReadAll merging and os.DirFS dev overrides.
---

:::tip[New in v0.2.0]
This page documents a feature introduced in **v0.2.0** (not available in `v0.1.0`).
:::

`kernel/vfs` provides a thin, zero-dependency `io/fs.FS` overlay for modular embedded resources. Modules carry static assets via `embed.FS` (such as localization JSON files, email templates, or default configs), layered by the application in **Module DAG topological order**, with optional `os.DirFS` overrides during local development.

## Core Design

- **Standard Interface Compliance**: `*vfs.Overlay` implements `fs.FS`, `fs.ReadDirFS`, `fs.ReadFileFS`, and `fs.StatFS`, verified against `testing/fstest.TestFS`.
- **Sealed at Startup, Immutable at Runtime**: Built via `Builder` or `BuildOrdered`, then sealed for lock-free concurrent reads.
- **Top-Layer Override + `OpenAll`/`ReadAll` Merging**:
  - `Open` / `ReadFile` resolves the highest-precedence layer (app and dev overrides win over base modules).
  - `OpenAll` / `ReadAll` returns every matching file from **base module -> upper app -> dev override** for key-level merging in localization or template loaders.
- **Path Traversal Protection**: All prefixes and lookup paths strictly enforce `io/fs.ValidPath`, rejecting `..` and backslashes.

## Usage Example

```go
package app

import (
	"embed"
	"encoding/json"
	"os"

	"github.com/pangolin-framework/pangolin/kernel/vfs"
)

func buildOverlay(coreFS, appFS embed.FS, devOverrideDir string) (*vfs.Overlay, error) {
	var overrides []vfs.MountSpec
	if devOverrideDir != "" {
		overrides = append(overrides, vfs.MountSpec{
			Layer: "dev-override",
			FS:    os.DirFS(devOverrideDir),
		})
	}
	return vfs.BuildOrdered(
		[]string{"core", "bookstore"},
		map[string][]vfs.MountSpec{
			"core":      {{Prefix: "locales", FS: coreFS}},
			"bookstore": {{Prefix: "locales", FS: appFS}},
		},
		overrides...,
	)
}

func loadMergedLocale(ov *vfs.Overlay, path string) (map[string]string, error) {
	layers, err := ov.ReadAll(path)
	if err != nil {
		return nil, err
	}
	merged := map[string]string{}
	for _, layer := range layers {
		if err := json.Unmarshal(layer.Data, &merged); err != nil {
			return nil, err
		}
	}
	return merged, nil
}
```
