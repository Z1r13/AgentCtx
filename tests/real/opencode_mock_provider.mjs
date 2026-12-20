// Real OpenCode verification with an ISOLATED MOCK MODEL PROVIDER.
// The LLM is imitated by a local OpenAI-compatible HTTP server; OpenCode
// itself, its plugin loader, tool execution, and the AgentCtx core are real.
// No external network, API key, or paid quota is used.
import { spawn, execFileSync } from "node:child_process";
import { createServer } from "node:http";
import { cp, mkdtemp, mkdir, readFile, writeFile, readdir } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

const OPENCODE = process.env.OPENCODE_BIN || "C:/Users/rashi/AppData/Roaming/npm/node_modules/opencode-ai/bin/opencode.exe";
const REPO = process.env.AGENTCTX_REPO || "C:/Users/rashi/Desktop/Dev/AgentCtx";
const BIN = process.env.AGENTCTX_CORE_BIN || join(REPO, "bin", process.platform === "win32" ? "agentctx.exe" : "agentctx");

const requests = [];
const toolResults = [];
let mockPort = 0;

function sse(res, chunks) {
  res.writeHead(200, {
    "content-type": "text/event-stream",
    "cache-control": "no-cache",
    connection: "keep-alive",
  });
  for (const c of chunks) res.write(`data: ${JSON.stringify(c)}\n\n`);
  res.write("data: [DONE]\n\n");
  res.end();
}

const server = createServer(async (req, res) => {
  if (req.method === "GET" && req.url.endsWith("/models")) {
    res.writeHead(200, { "content-type": "application/json" });
    res.end(JSON.stringify({ object: "list", data: [{ id: "mock-model", object: "model", owned_by: "mock" }] }));
    return;
  }
  if (req.method !== "POST" || !req.url.includes("/chat/completions")) {
    res.writeHead(404, { "content-type": "application/json" });
    res.end(JSON.stringify({ error: { message: "not found " + req.url } }));
    return;
  }
  let body = "";
  for await (const chunk of req) body += chunk;
  let json = {};
  try {
    json = JSON.parse(body);
  } catch {}
  requests.push(json);
  const toolMsg = (json.messages || []).find((m) => m.role === "tool" || m.role === "function");
  const now = Math.floor(Date.now() / 1000);
  if (!toolMsg) {
    // First model turn: ask OpenCode to call the AgentCtx checkpoint tool.
    const args = {
      input: {
        op: "create",
        request_id: "opencode-real-create-1",
        goal: "Предпросмотр импорта CSV",
        constraints: ["До подтверждения не записывать товары в БД"],
        acceptance: [
          { id: "C1", text: "Ошибочные строки имеют номера" },
          { id: "C2", text: "Предпросмотр не создаёт записей" },
        ],
        scope: ["src/import", "tests/import"],
        refs: ["src/import/csv.mjs#validateRow", "tests/import/import.test.mjs"],
        next: "Проверить validateRow и тесты",
      },
    };
    const call = {
      id: "call_agentctx_1",
      object: "chat.completion.chunk",
      created: now,
      model: "mock-model",
      choices: [
        {
          index: 0,
          delta: {
            role: "assistant",
            tool_calls: [
              {
                index: 0,
                id: "call_agentctx_1",
                type: "function",
                function: { name: "agentctx_checkpoint", arguments: JSON.stringify(args) },
              },
            ],
          },
          finish_reason: null,
        },
      ],
    };
    const done = {
      id: "call_agentctx_1",
      object: "chat.completion.chunk",
      created: now,
      model: "mock-model",
      choices: [{ index: 0, delta: {}, finish_reason: "tool_calls" }],
      usage: { prompt_tokens: 100, completion_tokens: 20, total_tokens: 120 },
    };
    sse(res, [call, done]);
    return;
  }
  toolResults.push(toolMsg.content);
  const text = "OPENCODE_TOOL_RESULT_RECEIVED";
  const c1 = { id: "final_1", object: "chat.completion.chunk", created: now, model: "mock-model", choices: [{ index: 0, delta: { role: "assistant", content: text }, finish_reason: null }] };
  const c2 = { id: "final_1", object: "chat.completion.chunk", created: now, model: "mock-model", choices: [{ index: 0, delta: {}, finish_reason: "stop" }], usage: { prompt_tokens: 150, completion_tokens: 10, total_tokens: 160 } };
  sse(res, [c1, c2]);
});

await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
mockPort = server.address().port;

const project = await mkdtemp(join(tmpdir(), "agentctx-oc-e2e-"));
await cp(join(REPO, "fixtures", "shop"), project, { recursive: true });
execFileSync(BIN, ["install", "--client", "opencode", "--profile", join(project, ".opencode"), "--json"], {
  env: { ...process.env, AGENTCTX_ADAPTERS_DIR: join(REPO, "adapters"), AGENTCTX_CORE_BIN: BIN },
  encoding: "utf8",
});
await mkdir(join(project, ".opencode"), { recursive: true });
// Isolated probe instrumentation: record which plugin entrypoint/hook the real host calls.
const markerFile = join(project, "oc-markers.log");
const pluginPath = join(project, ".opencode", "plugins", "agentctx.js");
let pluginSrc = await readFile(pluginPath, "utf8");
pluginSrc = 'import { appendFileSync as __agentctxMark } from "node:fs";\nconst __mark = (x) => __agentctxMark(process.env.OC_MARKER, x + "\\n");\n__mark("loaded");\n' + pluginSrc
  .replace("async setup(ctx) {", 'async setup(ctx) {\n    __mark("setup");')
  .replace("async server(input, options) {", 'async server(input, options) {\n    __mark("server");')
  .replace('"experimental.chat.system.transform": async (_input, output) => {', '"experimental.chat.system.transform": async (_input, output) => {\n        __mark("v1-system-hook " + JSON.stringify({ keys: output && Object.keys(output), sysArr: Array.isArray(output && output.system), sysLen: output && output.system && output.system.length }));')
  .replace('await ctx.session.hook("context", (event) => {', 'await ctx.session.hook("context", (event) => {\n        __mark("v2-context-hook");');
await writeFile(pluginPath, pluginSrc);
const config = {
  $schema: "https://opencode.ai/config.json",
  provider: {
    mock: {
      npm: "@ai-sdk/openai-compatible",
      name: "Mock Provider",
      options: { baseURL: `http://127.0.0.1:${mockPort}/v1`, apiKey: "mock-key" },
      models: {
        "mock-model": {
          name: "Mock Model",
          tool_call: true,
          limit: { context: 64000, output: 4096 },
        },
      },
    },
  },
  permission: { edit: "allow", bash: "allow", read: "allow", glob: "allow", grep: "allow" },
};
await writeFile(join(project, ".opencode", "opencode.json"), JSON.stringify(config, null, 2));

const run = spawn(OPENCODE, ["run", "--auto", "--format", "json", "-m", "mock/mock-model", "Создай задачу предпросмотра импорта CSV"], {
  cwd: project,
  env: { ...process.env, OPENCODE_DISABLE_EXTERNAL_SKILLS: "0", OC_MARKER: markerFile },
  stdio: ["ignore", "pipe", "pipe"],
  windowsHide: true,
});
let stdout = "";
let stderr = "";
run.stdout.on("data", (d) => (stdout += d));
run.stderr.on("data", (d) => (stderr += d));
const timeout = setTimeout(() => run.kill(), 150000);
const code = await new Promise((resolve) => run.on("close", (c) => resolve(c)));
clearTimeout(timeout);
server.close();

let cards = [];
try {
  cards = (await readdir(join(project, ".ai", "tasks"))).filter((f) => f.endsWith(".md"));
} catch {}
const toolsSeen = requests
  .flatMap((r) => (r.tools || []).map((t) => t.function?.name || t.name).filter(Boolean))
  .filter((v, i, a) => a.indexOf(v) === i);
const toolsInRequestShapes = requests.map((r) => ({ keys: Object.keys(r), tools: Array.isArray(r.tools) ? r.tools.length : typeof r.tools }));
let markers = [];
try { markers = (await readFile(markerFile, "utf8")).trim().split("\n").filter(Boolean); } catch {}
const instructionInjected = requests.some((r) => JSON.stringify(r).includes("AgentCtx project memory is available in the agentctx tool namespace"));
const skillMentioned = requests.some((r) => JSON.stringify(r).includes("Project memory and task continuity. Use when continuing interrupted work"));
const systemTexts = requests.map((r) => (r.messages || []).filter((m) => m && m.role === "system").map((m) => (typeof m.content === "string" ? m.content : JSON.stringify(m.content))).join("\n"));
const systemSample = systemTexts.map((t) => t.slice(0, 300));
const systemHasInstruction = systemTexts.some((t) => t.includes("AgentCtx project memory"));
const result = {
  kind: "real OpenCode 1.19.6 + isolated mock model provider (no real LLM, no paid quota)",
  project,
  exit_code: code,
  plugin_entrypoint_markers: markers,
  system_has_instruction: systemHasInstruction,
  system_sample: systemSample,
  model_requests: requests.length,
  tools_seen_in_request: toolsSeen,
  agentctx_tools_seen: toolsSeen.filter((n) => n.startsWith("agentctx_")),
  request_shapes: toolsInRequestShapes,
  tool_result_received: toolResults.length > 0,
  instruction_injected: instructionInjected,
  skill_discoverable_in_prompt: skillMentioned,
  tool_result_excerpt: (toolResults[0] || "").slice(0, 400),
  task_cards_created: cards,
  stdout_excerpt: stdout.slice(0, 600),
  stderr_excerpt: stderr.slice(0, 600),
  ok: code === 0 && toolResults.length > 0 && cards.length === 1 && toolsSeen.filter((n) => n.startsWith("agentctx_")).length === 4,
};
console.log(JSON.stringify(result, null, 2));
if (!result.ok) process.exitCode = 1;
