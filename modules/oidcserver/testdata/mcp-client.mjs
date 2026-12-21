import { pathToFileURL } from "node:url"
import { join } from "node:path"
import { readFileSync } from "node:fs"

const [, , sdk, endpoint] = process.argv
const load = file => import(pathToFileURL(join(sdk, "dist", "esm", "client", file)))
const { Client } = await load("index.js")
const { StreamableHTTPClientTransport } = await load("streamableHttp.js")
const client = new Client({ name: "external-client", version: "1" })
const token = readFileSync(0, "utf8")
const transport = new StreamableHTTPClientTransport(new URL(endpoint), {
  requestInit: { headers: { Authorization: `Bearer ${token}` } }
})
try {
  await client.connect(transport)
  const result = await client.callTool({ name: "whoami", arguments: {} })
  if (result.isError || !result.structuredContent?.user) throw new Error("Missing MCP identity")
  process.stdout.write("verified")
} finally {
  await client.close()
}
