---
title: SignalR Real-Time Notifications (Realtime)
sidebar_label: SignalR Realtime
description: Use the optional SignalR module and NATS JetStream so authorized users receive securely isolated real-time push notifications after business transactions commit.
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

> **Where you are in the architecture**: `Business Write Command (writes Outbox in the same transaction) →` **`[ Standalone Outbox Worker → NATS JetStream → Per-node SignalR Receiver → /hub WebSocket Client ]`**
>
> **Recommended prerequisites**: Read [Assembling Reliable Event Delivery](../events/reliable-delivery.md) and [Resource Scopes](../security/resource-scopes.md) first.

## Why Should SignalR Push Notifications Also Use "Same-Transaction Outbox + JetStream"?

If you write to the DB inside an HTTP Handler and immediately push a message straight to a WebSocket:
1. **Cross-node misses**: A user is connected to API node A, while the write request hits API node B—in-memory push on a single instance never reaches them.
2. **Phantom notifications**: The DB transaction later rolls back, yet the frontend UI has already popped up an "Order created" notification.
3. **Revocation leaks**: After a user is suspended or removed from an organization, an old WebSocket connection without re-validation and isolation continues eavesdropping on that organization's broadcasts.

panGOlin's optional `modules/realtime` module securely attaches real-time communication onto the existing UOW, Scope, and Outbox pipeline, supporting both `tenant-only` and `organization-enabled` deployment profiles (subscriptions across multiple Enterprises and Organizations under the same Tenant remain strictly isolated from one another).

---

## 1. Enable the SignalR Module Quickly via the CLI

Pass the `--realtime` flag when creating a new project to scaffold the full setup (including the `/hub` endpoint and a dedicated `REALTIME.md` guide; see [Create a Project: `pangolin new`](../reference/cli-new.md) for CLI installation):

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# Tenant-only mode + SignalR real-time notifications
pangolin new bookstore --template modular-monolith --realtime

# Organization-enabled mode + SignalR real-time notifications
pangolin new scopedstore --template modular-monolith --with organization --realtime
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# Tenant-only mode + SignalR real-time notifications
pangolin new bookstore --template modular-monolith --realtime

# Organization-enabled mode + SignalR real-time notifications
pangolin new scopedstore --template modular-monolith --with organization --realtime
```

</TabItem>
</Tabs>

Once generated, follow `REALTIME.md` in the project root to configure JetStream, token introspection, and TLS.

---

## 2. Frontend Connection and Subscription Example (Official `@microsoft/signalr`)

The API endpoint is exposed at `/hub`. Clients must use the **SignalR JSON Protocol + WebSockets** and supply a currently valid access token via `accessTokenFactory`:

```javascript title="Frontend: Connect, fetch current Scope, and subscribe to a channel"
import { HubConnectionBuilder, HttpTransportType } from "@microsoft/signalr";

// Step 1: Build a WebSockets-only SignalR connection; the app supplies the latest valid token.
const connection = new HubConnectionBuilder()
  .withUrl("/hub", {
    transport: HttpTransportType.WebSockets,
    accessTokenFactory: getAccessToken,
  })
  .withAutomaticReconnect()
  .build();

// Step 2: Register an event listener (clients should deduplicate using the stable id).
connection.on("BookNotification", ({ id, data }) => renderNotification(id, data));

// Step 3: Start the connection, query the currently authorized Scope, and explicitly subscribe.
await connection.start();
const owner = await connection.invoke("CurrentScope");
await connection.invoke("Subscribe", {
  tenant: owner.TenantID,
  kind: owner.Kind,
  id: owner.ID,
  channel: "books",
});
```

### Practical Client Notes
- `getAccessToken` and `renderNotification` are implemented by your frontend application.
- **Re-subscribe after reconnect**: After automatic reconnection (`onreconnected`), call `Subscribe` again so the server re-verifies the user's current tenant and organization eligibility.
- To unsubscribe, call `connection.invoke("Unsubscribe", ...)` with the same arguments.

---

## 3. How Does the Backend Publish Real-Time Notifications?

1. Declare a direct dependency on the realtime module in your business module's `DependsOn()`, and inject `realtime.Publisher` via its constructor.
2. Inside an authorized write Command (within a UOW transaction), write your business data under the **same owner Scope** and call `realtime.Publisher` to publish the notification event (written to the Outbox in the same transaction).
3. **Delivered only to online, authorized sessions**: Real-time push is a best-effort UI update meant to refresh views promptly. Clients can deduplicate by the stable event ID, while **authoritative confirmation of a business write** must always come from the Command API response or query endpoints.

---

## 4. Critical Deployment Reminder: Start a Standalone Outbox Worker!

> **⚠️ Most common deployment pitfall for newcomers**:
> An API process generated with `--realtime` automatically starts each node's **Receiver** and connects to JetStream to listen for broadcasts, **but the API itself does not include an Outbox Worker**!
>
> You must run a standalone Outbox dispatch process in your deployment (injecting `jetstream.Route` into `outbox.NewWorker`) so events are actually dispatched from the database Outbox table to JetStream. Otherwise, notifications stay stuck in the database and the frontend receives nothing! (The generated project's `REALTIME.md` also documents this wiring step.)

### Local Dual-Node Test Example
In the framework source repository, `examples/realtime/README.md` provides a local loopback demo **requiring no external IdP**, using PostgreSQL, JetStream, and the official SignalR client so you can verify cross-node broadcast, Scope isolation, and revocation disconnection across two separate service processes.

## Next Steps

Move on to the platform capabilities section: read **[Layered Settings and Features](settings.mdx)** to learn how to handle multi-tenant/user dynamic preferences, product quotas, and cache isolation.
