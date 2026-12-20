// Real Codex CLI 0.130 verification with an ISOLATED MOCK MODEL PROVIDER.
// The LLM is imitated by a local OpenAI Responses-compatible HTTP server; Codex
// itself, its plugin/skill loading, MCP client, and the AgentCtx core are real.
// Scenario: a task exists (created via CLI in the same project), then a NEW Codex
// session resumes it through the installed plugin's MCP server and updates it.
// No external network, API key, or paid quota is used.
import { spawn, execFileSync } from "node:child_process";
import { createServer } from "node:http";
import { cp, mkdtemp, readdir, readFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

const CODEX = process.env.CODEX_BIN || "C:/Users/rashi/AppData/Local/OpenAI/Codex/bin/codex.exe";
const REPO = process.env.AGENTCTX_REPO || "C:/Users/rashi/Desktop/Dev/AgentCtx";
const BIN = process.env.AGENTCTX_CORE_BIN || join(REPO, "bin", process.platform === "win32" ? "agentctx.exe" : "agentctx");

const requests = [];
const toolResults = [];
let mockPort = 0;
let preTask = "";

const server = createServer(async (req, res) => {
  if (req.method === "GET" && req.url.includes("/models")) {
    res.writeHead(200, { "content-type": "application/json" });
    res.end(JSON.stringify({ object: "list", data: [{ id: "mock-model", object: "model", owned_by: "mock" }] }));
    return;
  }
  if (req.method !== "POST") {
    res.writeHead(404, { "content-type": "application/json" });
    res.end(JSON.stringify({ error: { message: "not found " + req.url } }));
    return;
  }
  let body = "";
  for await (const chunk of req) body += chunk;
  let json = {};
  try { json = JSON.parse(body); } catch {}
  requests.push({ url: req.url, body: json });
  const now = Math.floor(Date.now() / 1000);
  const ns = (json.tools || []).find((t) => t.type === "namespace" && /agentctx/.test(t.name || ""));
  const messages = json.input || json.messages || [];
  const toolOutputs = Array.isArray(messages) ? messages.filter((m) => m && m.type === "function_call_output") : [];

  const sendResponses = (item) => {
    const resp = {
      id: "resp_mock_" + requests.length, object: "response", created_at: now, status: "completed", model: "mock-model",
      output: [item], usage: { input_tokens: 100, output_tokens: 20, total_tokens: 120 },
    };
    if (json.stream === false) {
      res.writeHead(200, { "content-type": "application/json" });
      res.end(JSON.stringify(resp));
      return;
    }
    res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache", connection: "keep-alive" });
    const send = (type, data) => res.write(`event: ${type}\ndata: ${JSON.stringify({ type, ...data })}\n\n`);
    send("response.created", { response: { ...resp, status: "in_progress", output: [] } });
    if (item.type === "function_call") {
      send("response.output_item.added", { output_index: 0, item: { ...item, arguments: "" } });
      send("response.function_call_arguments.delta", { item_id: item.id, output_index: 0, delta: item.arguments });
      send("response.function_call_arguments.done", { item_id: item.id, output_index: 0, arguments: item.arguments });
    }
    send("response.output_item.done", { output_index: 0, item });
    send("response.completed", { response: resp });
    res.write("data: [DONE]\n\n");
    res.end();
  };

  const callTool = (name, args, callId) => {
    // Codex 0.130 exposes MCP tools through a Responses API namespace tool:
    // call item name = tool name, namespace = namespace tool name.
    sendResponses({
      type: "function_call", id: "fc_" + callId, call_id: callId,
      name, namespace: ns ? ns.name : "mcp__agentctx__",
      arguments: JSON.stringify(args), status: "completed",
    });
  };

  if (toolOutputs.length > toolResults.length) toolResults.push(typeof toolOutputs[toolOutputs.length - 1].output === "string" ? toolOutputs[toolOutputs.length - 1].output : JSON.stringify(toolOutputs[toolOutputs.length - 1]));
  if (toolOutputs.length === 0) {
    callTool("resume", { v: 1, goal: "Продолжи импорт CSV" }, "call_resume_1");
    return;
  }
  if (toolOutputs.length === 1) {
    callTool("checkpoint", {
      v: 1, op: "update", task: preTask, request_id: "codex-real-update-1", expected_rev: 1,
      next: "Проверить validateRow после изменения правил",
    }, "call_checkpoint_1");
    return;
  }
  sendResponses({ type: "message", id: "msg_1", role: "assistant", status: "completed", content: [{ type: "output_text", text: "CODEX_TOOL_RESULT_RECEIVED", annotations: [] }] });
});

await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
mockPort = server.address().port;

const home = await mkdtemp(join(tmpdir(), "agentctx-codex-e2e-home-"));
const project = await mkdtemp(join(tmpdir(), "agentctx-codex-e2e-proj-"));
await cp(join(REPO, "fixtures", "shop"), project, { recursive: true });
const installEnv = { ...process.env, AGENTCTX_ADAPTERS_DIR: join(REPO, "adapters"), AGENTCTX_CORE_BIN: BIN };
execFileSync(BIN, ["install", "--client", "codex", "--profile", home, "--json"], { env: installEnv, encoding: "utf8" });
// Pre-existing task (created through the CLI, as if by an earlier session in another client).
const createBody = JSON.stringify({
  v: 1, op: "create", request_id: "codex-pre-create-1", goal: "Предпросмотр импорта CSV",
  constraints: ["До подтверждения не записывать товары в БД"],
  acceptance: [{ id: "C1", text: "Ошибочные строки имеют номера" }, { id: "C2", text: "Предпросмотр не создаёт записей" }],
  scope: ["src/import", "tests/import"], refs: ["src/import/csv.mjs#validateRow", "tests/import/import.test.mjs"],
  next: "Найти validateRow и тесты импорта",
});
const created = JSON.parse(execFileSync(BIN, ["--root", project, "checkpoint", "--stdin", "--json"], { input: createBody, env: installEnv, encoding: "utf8" }));
preTask = created.task;

const env = { ...process.env, USERPROFILE: home, HOME: home, CODEX_HOME: join(home, ".codex"), MOCK_API_KEY: "mock-key" };
const run = spawn(CODEX, [
  "exec", "--skip-git-repo-check", "--json",
  "-m", "mock-model",
  "-c", 'model_provider="mock"',
  "-c", `model_providers.mock={name="Mock", base_url="http://127.0.0.1:${mockPort}/v1", wire_api="responses", env_key="MOCK_API_KEY"}`,
  "-c", 'model_reasoning_effort="low"',
  "-c", 'approval_policy="never"',
  "-c", 'sandbox_mode="danger-full-access"',
  "Продолжи импорт",
], { cwd: project, env, stdio: ["ignore", "pipe", "pipe"], windowsHide: true });
let stdout = "";
let stderr = "";
run.stdout.on("data", (d) => (stdout += d));
run.stderr.on("data", (d) => (stderr += d));
const timeout = setTimeout(() => run.kill(), 90000);
const code = await new Promise((resolve) => run.on("close", (c) => resolve(c)));
clearTimeout(timeout);
server.close();

let cards = [];
try { cards = (await readdir(join(project, ".ai", "tasks"))).filter((f) => f.endsWith(".md")); } catch {}
let cardText = "";
try { cardText = await readFile(join(project, ".ai", "tasks", cards[0]), "utf8"); } catch {}
const toolsSeen = requests.flatMap((r) => {
  const out = [];
  for (const t of r.body.tools || []) {
    if (t.type === "namespace") for (const x of t.tools || []) out.push((t.name || "") + (x.name || ""));
    else out.push(t.name || t.function?.name || "");
  }
  return out;
}).filter((v, i, a) => a.indexOf(v) === i);
const instructionSeen = requests.some((r) => JSON.stringify(r.body).includes("Project memory and task continuity"));
const resumeResult = toolResults[0] || "";
const updateResult = toolResults[1] || "";
const result = {
  kind: "real Codex CLI 0.130.0-alpha.5 + isolated mock model provider (no real LLM, no paid quota)",
  home,
  project,
  preexisting_task: preTask,
  exit_code: code,
  model_requests: requests.length,
  request_urls: requests.map((r) => r.url),
  tools_seen_in_request: toolsSeen,
  agentctx_tools_seen: toolsSeen.filter((n) => /agentctx/.test(n)),
  tool_results_received: toolResults.length,
  resume_saw_existing_task: resumeResult.includes(preTask) && resumeResult.includes('"rev":1'),
  update_result_excerpt: updateResult.slice(0, 500),
  skill_instruction_seen: instructionSeen,
  resume_result_excerpt: resumeResult.slice(0, 500),
  task_cards_created: cards,
  card_rev2_next_updated: /rev:\s*2/.test(cardText) && cardText.includes("Проверить validateRow после изменения правил"),
  stdout_excerpt: stdout.slice(0, 600),
  stderr_excerpt: stderr.slice(0, 600),
  ok: code === 0 && toolResults.length === 2 && cards.length === 1 && resumeResult.includes(preTask) && resumeResult.includes('"rev":1') && updateResult.includes('"rev":2') && /rev:\s*2/.test(cardText),
};
console.log(JSON.stringify(result, null, 2));
if (!result.ok) process.exitCode = 1;

