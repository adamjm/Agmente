// Probe read-only public MCP servers (docs and search). For each server: initialize, tools/list,
// then at most ONE tools/call, of the tool named for that server below, with the fixed arguments
// below. Tools are matched by exact name, never guessed: a renamed or new tool is not called. A tool
// whose own annotations say it is not read-only, or that now requires another argument, is not
// called either. The arguments are generic public text (DeepWiki also gets a public repository
// name); nothing about the user or this project is sent. Node 18+ (global fetch).
//
// Usage: node gateway/scripts/probe-readonly-mcp.mjs [--only <name-substring>] [--json]

const PROTOCOL = "2025-06-18";
const TIMEOUT_MS = 30000; // per request, headers and body
const MAX_REPLY_BYTES = 2 * 1024 * 1024;
const MAX_LIST_CHARS = 600;
const QUERY = "getting started";

const SERVERS = [
  { name: "watsonx Orchestrate ADK docs", url: "https://developer.watson-orchestrate.ibm.com/mcp", tool: "search_ibm_watsonx_orchestrate_adk", args: { query: QUERY } },
  { name: "Microsoft Learn", url: "https://learn.microsoft.com/api/mcp", tool: "microsoft_docs_search", args: { query: QUERY } },
  { name: "AWS Knowledge", url: "https://knowledge-mcp.global.api.aws", tool: "aws___search_documentation", args: { search_phrase: QUERY } },
  { name: "Cloudflare docs", url: "https://docs.mcp.cloudflare.com/mcp", tool: "search_cloudflare_documentation", args: { query: QUERY } },
  { name: "Context7", url: "https://mcp.context7.com/mcp", tool: "resolve-library-id", args: { query: QUERY, libraryName: "react" } },
  { name: "OpenAI developer docs", url: "https://developers.openai.com/mcp", tool: "search_openai_docs", args: { query: QUERY } },
  { name: "Claude platform docs", url: "https://platform.claude.com/docs/mcp", tool: "search_docs", args: { query: QUERY } },
  // No search tool was listed on 2026-12-24 (hf_whoami is an account tool): list only.
  { name: "Hugging Face", url: "https://huggingface.co/mcp" },
  { name: "DeepWiki", url: "https://mcp.deepwiki.com/mcp", tool: "ask_wiki_question", args: { repoName: "modelcontextprotocol/servers", question: QUERY } },
];

// Server text goes to a terminal: drop control characters and cap the length.
const clean = (value, max) => String(value).replace(/[\u0000-\u001f\u007f-\u009f]+/g, " ").slice(0, max);

async function readCapped(res) {
  const chunks = [];
  let size = 0;
  for await (const chunk of res.body ?? []) {
    size += chunk.length;
    if (size > MAX_REPLY_BYTES) throw new Error(`reply over ${MAX_REPLY_BYTES} bytes`);
    chunks.push(chunk);
  }
  return Buffer.concat(chunks);
}

async function rpc(state, method, params, isNotification = false) {
  const body = isNotification ? { jsonrpc: "2.0", method, params } : { jsonrpc: "2.0", id: ++state.id, method, params };
  const headers = { "content-type": "application/json", accept: "application/json, text/event-stream" };
  if (state.session) headers["mcp-session-id"] = state.session;
  if (state.protocol) headers["mcp-protocol-version"] = state.protocol;
  const res = await fetch(state.url, { method: "POST", headers, body: JSON.stringify(body), redirect: "error", signal: AbortSignal.timeout(TIMEOUT_MS) });
  const session = res.headers.get("mcp-session-id");
  if (session) state.session = session;
  const data = await readCapped(res);
  state.bytes += data.length;
  const text = data.toString("utf8");
  if (isNotification) return { status: res.status };
  if (!res.ok) throw new Error(`HTTP ${res.status}: ${clean(text, 160)}`);
  const type = res.headers.get("content-type") ?? "";
  let messages;
  if (type.includes("text/event-stream")) {
    messages = text
      .split(/\r?\n/)
      .filter((l) => l.startsWith("data:") && l.slice(5).trim())
      .map((l) => JSON.parse(l.slice(5).trim()));
  } else {
    messages = [JSON.parse(text)];
  }
  const reply = messages.find((m) => m.id === body.id);
  if (!reply) throw new Error("no reply with the request id");
  if (reply.error) throw new Error(`JSON-RPC ${reply.error.code}: ${clean(reply.error.message, 160)}`);
  return reply.result;
}

function shape(result) {
  const content = result?.content ?? [];
  const types = {};
  for (const c of content) types[c.type] = (types[c.type] ?? 0) + 1;
  const typeText = Object.entries(types).map(([k, v]) => `${k} x${v}`).join(", ") || "none";
  const first = content.find((c) => c.type === "text")?.text ?? "";
  const oneLine = clean(first.replace(/\s+/g, " "), 110);
  return `${result?.isError ? "tool error; " : ""}content: ${clean(typeText, 80)}${result?.structuredContent ? "; structuredContent" : ""}${oneLine ? `; text starts "${oneLine}"` : ""}`;
}

async function probe(server) {
  const out = { name: server.name, url: server.url, status: "", tool: "", args: "", size: 0, shape: "" };
  const state = { url: server.url, id: 0, session: null, protocol: null, bytes: 0 };
  try {
    const init = await rpc(state, "initialize", {
      protocolVersion: PROTOCOL,
      capabilities: {},
      clientInfo: { name: "mcp-probe", version: "0.1" },
    });
    state.protocol = clean(init.protocolVersion ?? PROTOCOL, 20);
    await rpc(state, "notifications/initialized", {}, true);
    out.initialize = `ok (protocol ${state.protocol}, server ${clean(init.serverInfo?.name ?? "?", 80)})`;
    const list = await rpc(state, "tools/list", {});
    const tools = list.tools ?? [];
    out.toolsListed = clean(tools.map((t) => t.name).join(", "), MAX_LIST_CHARS);
    const tool = server.tool && tools.find((t) => t.name === server.tool);
    const missing = (tool?.inputSchema?.required ?? []).filter((key) => !(key in server.args));
    let refused = "";
    if (!server.tool) refused = "no tool is allowed for this server";
    else if (!tool) refused = `tool ${server.tool} is not listed`;
    else if (tool.annotations?.readOnlyHint === false || tool.annotations?.destructiveHint === true) refused = `${server.tool} is not marked read-only`;
    else if (missing.length) refused = `${server.tool} now requires ${clean(missing.join(", "), 80)}`;
    if (refused) {
      out.status = `${refused}; nothing called`;
      out.size = state.bytes;
      return out;
    }
    out.tool = server.tool;
    out.args = JSON.stringify(server.args);
    const result = await rpc(state, "tools/call", { name: server.tool, arguments: server.args });
    out.status = result?.isError ? "called, tool reported an error" : "called, ok";
    out.shape = shape(result);
    out.size = state.bytes;
    return out;
  } catch (err) {
    out.status = `failed: ${err.name === "TimeoutError" ? "timeout" : clean(err.cause?.message ?? err.message, 200)}`;
    out.size = state.bytes;
    return out;
  }
}

const argv = process.argv.slice(2);
const only = argv.includes("--only") ? argv[argv.indexOf("--only") + 1] : null;
if (argv.includes("--only") && !only) {
  console.error("--only needs a name");
  process.exit(2);
}
const asJSON = argv.includes("--json");
const list = SERVERS.filter((s) => !only || s.name.toLowerCase().includes(only.toLowerCase()));
const results = [];
for (const server of list) {
  // One server at a time, so the load on each host stays small.
  results.push(await probe(server));
}
if (asJSON) {
  console.log(JSON.stringify(results, null, 2));
} else {
  for (const r of results) {
    console.log(`${r.name} (${r.url})`);
    if (r.initialize) console.log(`  initialize: ${r.initialize}`);
    if (r.toolsListed) console.log(`  tools: ${r.toolsListed}`);
    if (r.tool) console.log(`  called: ${r.tool} args ${r.args}`);
    console.log(`  status: ${r.status}`);
    if (r.shape) console.log(`  shape: ${r.shape}`);
    console.log(`  bytes received: ${r.size}`);
  }
}
