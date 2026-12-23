---
title: Modular Resource Overlay (kernel/vfs)
sidebar_label: Resource Overlay (VFS)
description: Zero-dependency io/fs.FS overlay mounting embedded module assets in Module DAG order with OpenAll/ReadAll merging and os.DirFS dev overrides.
---

:::tip[New in v0.2.0]
This page documents a feature introduced in **v0.2.0** (not available in `v0.1.0`).
:::

`kernel/vfs` provides a thin, stdlib-only `io/fs.FS` overlay for modular embedded resources. Modules mount their `embed.FS` assets in **Module DAG topological order**, while development builds can layer `os.DirFS` on top without changing module code.

- Implements `fs.FS`, `fs.ReadDirFS`, `fs.ReadFileFS`, and `fs.StatFS` (verified with `testing/fstest.TestFS`).
- `Open` / `ReadFile` resolves the highest-precedence layer; `OpenAll` / `ReadAll` returns matching files from base module to top override for key-level merging (localization, templates).
- Strictly validates all prefixes and paths against `fs.ValidPath` to block path traversal.
