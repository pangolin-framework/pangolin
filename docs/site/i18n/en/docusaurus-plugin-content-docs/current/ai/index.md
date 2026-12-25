---
title: AI, Tools & MCP Overview
sidebar_label: AI, Tools & MCP Overview
description: "A scenario-first map of panGOlin v0.10.0's four-tier opt-in AI stack: structured decisions, Operation-First tool governance, single-install multi-org MCP, Agent Runtime, and Workspace policy ceilings."
---

> **Where you are**　Existing panGOlin monolith → **`modules/ai` / `modules/aitools` / `modules/mcp` / `modules/aiagent` / `modules/aiworkspace`** (all opt-in; enable only what you need)
>
> **Prerequisites**　[Unit of Work](../data/unit-of-work.md) · [Authorization](../security/authorization.mdx) · [Organizations](../security/organizations.md) · [OIDC Server](../security/auth-modules/oidcserver.md)

:::tip[New in v0.9.0]
Everything in this section is an opt-in addition in `v0.9.0`. The root `go.mod` adds **zero new third-party packages** (`filippo.io/edwards25519 v1.2.0` was promoted from indirect to direct) and leaves `transport/http/endpoints.go` untouched. `modules/ai/openai` and `modules/mcp` are optional nested Go sub-modules installable via `go get github.com/pangolin-framework/pangolin/modules/ai/openai@v0.10.0` and `go get github.com/pangolin-framework/pangolin/modules/mcp@v0.10.0`.
:::

Suppose you already run a multi-tenant panGOlin application and now need AI features: **How do you guarantee typed LLM output without silent failures? How do you expose business operations to an AI assistant or IDE without bypassing permissions? And if one employee belongs to Org A and Org B with different roles, surely they should not have to install two separate MCP servers?**

panGOlin splits these concerns into four independent, opt-in layers so unused SDKs, tables, and runtime services never enter your binary.

## What Problem Are You Solving?

| Your Goal | Modules to Add | Start Here |
|---|---|---|
| Run **classification, summarization, or risk scoring** inside business logic with strict typed structs and explicit errors | `modules/ai` (optional `modules/ai/openai`) | [Decisions & Tool Governance](overview-and-tools.md) |
| Define each Query/Command **once** and expose it to HTTP API, AI Agents, and MCP with **human approval gates** | `modules/aitools` (`toolhttp`, `database`) | [Decisions & Tool Governance](overview-and-tools.md) |
| Let users **install one MCP server and sign in once** across 1 to N organizations with live heterogeneous permissions | `modules/mcp` + `modules/oidcserver` | [Multi-Org MCP Server & Client](mcp.md) |
| Embed a **multi-turn streaming assistant** that pauses for approval and **never holds a DB transaction** during LLM calls | `modules/aiagent` (`database`, `http`) | [AI Agent Runtime & SSE](agent-runtime.md) |
| Provide platform kill-switches, locked approval rules, **scoped assistant templates**, and **reference-only external MCP links** | `modules/aiworkspace` (`database`) | [AI Workspaces & Policies](workspaces-and-policies.md) |

## Big Picture: One Governance Pipeline for Every Entrypoint

Whether a request arrives over HTTP, from an in-app Agent, or from Cursor/Claude over MCP, every business operation flows through the same sealed `Catalog` and fail-closed `Executor`:

```text
  HTTP API            IDE / Claude / Cursor          In-App Assistant (SSE)
 (toolhttp)               (modules/mcp)              (modules/aiagent)
      │                         │                            │
      │             OIDC JWT + grant_id                      │ (zero active UOW
      │             TokenBridge + ScopeSelector              │  during LLM I/O)
      │             (Header / _meta / _pangolin_scope)       │
      ▼                         ▼                            ▼
 ┌──────────────────────────────────────────────────────────────────────┐
 │              modules/aitools  (sealed Catalog + Executor)             │
 │   Strict Schema Check · Live Scope/Permission · Policy Ceilings       │
 │   Approval State Machine (4950001) · IdempotencyOp · UOW & Audit      │
 └──────────────────────────────────────────────────────────────────────┘
                                 │
                                 ▼
              Your business Query / Command handlers & database
```

## Quick Setup Matrix: Root vs Nested Sub-Modules & Migrations

| Layer | Package Path | Go Module | Migration (Optional) |
|---|---|---|---|
| Schema core | `internal/jsonschema` | Root (zero external deps) | None |
| Model abstraction | `modules/ai` | Root (zero external deps) | None |
| OpenAI adapter | `modules/ai/openai` | **Nested sub-module** | None |
| Tools & approvals | `modules/aitools` (`schema`, `toolhttp`, `database`) | Root | `4950001_aitools_approvals.sql` |
| Multi-org MCP | `modules/mcp` | **Nested sub-module** | None (uses `oidcserver` `grant_id`) |
| Agent runtime | `modules/aiagent` (`database`, `http`) | Root | `4950002_aiagent.sql` (5 `ScopeAware` tables) |
| Workspaces & policy | `modules/aiworkspace` (`database`) | Root | `4950003_aiworkspace.sql` (3 `ScopeAware` tables) |

During local development, add only the nested sub-modules you actually use to your app's `go.work`:

```sh
go work init . ../pangolin ../pangolin/modules/ai/openai ../pangolin/modules/mcp
```

Unidirectional module boundaries are enforced automatically by `AI_MODULE_ISOLATION` in `tools/archguard` (see [ArchGuard & Anti-Patterns](../reference/archguard-and-anti-patterns.md)).

## Choose Your Next Guide

- **[Structured Decisions & Tool Governance (ai / aitools)](overview-and-tools.md)**: Start with typed LLM decisions, then project one Query/Command onto HTTP and a sealed tool catalog with durable approvals.
- **[Multi-Org Single-Install MCP Server & Client (modules/mcp)](mcp.md)**: Walk through Alice's real-world setup (Admin in Org A, Viewer in Org B) with one MCP install, one OIDC login, wire JSON examples, and SSRF hardening.
- **[AI Agent Runtime & SSE Streaming (modules/aiagent)](agent-runtime.md)**: Wire a zero-active-UOW assistant, trace real `POST /agent/stream` SSE frames, pause for approval, and resume cleanly.
- **[AI Workspaces, Policy Resolution & Governance (modules/aiworkspace)](workspaces-and-policies.md)**: See exact precedence conflicts, permission boundaries, and reference-only secret management.
