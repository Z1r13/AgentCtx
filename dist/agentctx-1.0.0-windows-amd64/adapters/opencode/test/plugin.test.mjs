// Contract test for the OpenCode adapter.
// The OpenCode host context below is an ISOLATED IMITATION (mock ctx) used to
// test registration and real core execution without a model. Real OpenCode
// discovery/load is checked separately by scripts/verify_clients.
import test from "node:test";
import assert from "node:assert/strict";
import { cp, mkdtemp, readdir, stat } from "node:fs/promises";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import plugin from "../src/index.js";

const HERE = dirname(fileURLToPath(import.meta.url));
const REPO = resolve(HERE, "..", "..", "..");
const BIN = process.env.AGENTCTX_BIN || join(REPO, "bin", process.platform === "win32" ? "agentctx.exe" : "agentctx");
const FIXTURE = join(REPO, "fixtures", "shop");

async function exists(p) {
  try {
    await stat(p);
    return true;
  } catch {
    return false;
  }
}

function mockContext(directory, options) {
  const state = { namespace: null, tools: [], hooks: {}, hookOptions: {} };
  const ctx = {
    app: { version: "1.19.6-mock" },
    location: { directory },
    options: options || {},
    tool: {
      transform: async (cb) => {
        cb({
          namespace: (ns) => {
            state.namespace = ns;
          },
          add: (tool) => {
            state.tools.push(tool);
          },
          list: () => state.tools,
          get: (id) => state.tools.find((t) => t.name === id),
          update: () => {},
          remove: () => {},
        });
        return { dispose: async () => {} };
      },
    },
    session: {
      hook: async (name, cb) => {
        state.hooks[name] = cb;
        return { dispose: async () => {} };
      },
    },
  };
  return { ctx, state };
}

async function prepareProject() {
  const dir = await mkdtemp(join(tmpdir(), "agentctx-oc-plugin-"));
  await cp(FIXTURE, dir, { recursive: true });
  return dir;
}

test("plugin registers four namespaced tools and hooks without MCP duplication", async () => {
  assert.equal(plugin.id, "agentctx");
  assert.equal(typeof plugin.setup, "function");
  const dir = await prepareProject();
  const { ctx, state } = mockContext(dir, { binary: BIN });
  await plugin.setup(ctx);
  assert.deepEqual(state.namespace, { name: "agentctx", description: "Project memory and task continuity tools" });
  assert.deepEqual(state.tools.map((t) => t.name).sort(), ["checkpoint", "inspect", "resume", "verify"]);
  for (const tool of state.tools) {
    assert.equal(tool.options.namespace, "agentctx");
    assert.equal(tool.input.type, "object");
    assert.equal(typeof tool.execute, "function");
  }
  assert.equal(typeof state.hooks.context, "function");
  assert.equal(typeof state.hooks.compaction, "function");
  // Stable instruction, no timestamps/random ids.
  const e1 = { system: [] };
  const e2 = { system: [] };
  await state.hooks.context(e1);
  await state.hooks.context(e2);
  assert.equal(e1.system.length, 1);
  assert.equal(e1.system[0].type, "text");
  assert.equal(e1.system[0].text, e2.system[0].text);
  assert.match(e1.system[0].text, /resume/);
  assert.doesNotMatch(e1.system[0].text, /\d{4}-\d{2}-\d{2}/);
});

test("V1 server() entrypoint registers tools and hooks for OpenCode 1.x hosts", async (t) => {
  if (!(await exists(BIN))) {
    t.skip(`core binary not built at ${BIN}`);
    return;
  }
  const dir = await prepareProject();
  assert.equal(typeof plugin.server, "function");
  const hooks = await plugin.server({ directory: dir }, { binary: BIN });
  assert.deepEqual(Object.keys(hooks.tool).sort(), ["agentctx_checkpoint", "agentctx_inspect", "agentctx_resume", "agentctx_verify"]);
  for (const tool of Object.values(hooks.tool)) {
    assert.equal(typeof tool.description, "string");
    assert.equal(typeof tool.execute, "function");
    assert.equal(tool.args.input.type, "object");
  }
  const sys = { system: [] };
  await hooks["experimental.chat.system.transform"]({}, sys);
  assert.equal(sys.system.length, 1);
  assert.match(sys.system[0], /resume/);

  const out = await hooks.tool.agentctx_resume.execute({ input: { goal: "Продолжи импорт CSV" } }, { directory: dir });
  assert.equal(typeof out, "string");
  assert.match(out, /^new:/);
  const created = await hooks.tool.agentctx_checkpoint.execute(
    { input: { op: "create", request_id: "oc-v1-create", goal: "V1 задача", acceptance: [{ id: "C1", text: "ok" }] } },
    { directory: dir },
  );
  assert.match(created, /rev=1 \[active\]/);
  await hooks["experimental.session.compacting"]({ sessionID: "s" }, { context: [] });
  const snaps = await readdir(join(dir, ".ai", "local", "snapshots"));
  assert.ok(snaps.some((n) => n.startsWith("precompact-")), "V1 precompact snapshot missing");
});

test("tool calls execute the real core binary end to end", async (t) => {
  if (!(await exists(BIN))) {
    t.skip(`core binary not built at ${BIN}; run scripts/build or go build -o bin/agentctx`);
    return;
  }
  const dir = await prepareProject();
  const { ctx, state } = mockContext(dir, { binary: BIN });
  await plugin.setup(ctx);
  const tool = (name) => state.tools.find((x) => x.name === name);

  const r0 = await tool("resume").execute({ goal: "Продолжи импорт CSV" });
  assert.match(r0.content, /^new:/);

  const created = await tool("checkpoint").execute({
    op: "create",
    request_id: "oc-plugin-create-1",
    goal: "Предпросмотр импорта CSV",
    constraints: ["До подтверждения не записывать товары в БД"],
    acceptance: [
      { id: "C1", text: "Ошибочные строки имеют номера" },
      { id: "C2", text: "Предпросмотр не создаёт записей" },
    ],
    scope: ["src/import", "tests/import"],
    refs: ["src/import/csv.mjs#validateRow", "tests/import/import.test.mjs"],
    next: "Проверить validateRow",
  });
  assert.match(created.content, /rev=1 \[active\]/);
  const task = created.content.match(/T-[0-9A-F]+/)[0];

  // Replay of the same request_id is idempotent.
  const replay = await tool("checkpoint").execute({
    op: "create",
    request_id: "oc-plugin-create-1",
    goal: "Предпросмотр импорта CSV",
    constraints: ["До подтверждения не записывать товары в БД"],
    acceptance: [
      { id: "C1", text: "Ошибочные строки имеют номера" },
      { id: "C2", text: "Предпросмотр не создаёт записей" },
    ],
    scope: ["src/import", "tests/import"],
    refs: ["src/import/csv.mjs#validateRow", "tests/import/import.test.mjs"],
    next: "Проверить validateRow",
  });
  assert.match(replay.content, /idempotent_replay=true/);

  const resumed = await tool("resume").execute({ goal: "Продолжи импорт CSV" });
  assert.match(resumed.content, new RegExp(task));
  assert.match(resumed.content, /До подтверждения не записывать товары в БД/);

  const inspected = await tool("inspect").execute({ symbol: "validateRow", limit: 1 });
  assert.match(inspected.content, /src\/import\/csv\.mjs#validateRow/);
  assert.match(inspected.content, /export function validateRow/);

  const verified = await tool("verify").execute({ task, profile: "tests", criteria: ["C1", "C2"], request_id: "oc-plugin-verify-1" });
  assert.match(verified.content, /ready_to_close=true/);
  assert.match(verified.content, /core_verified=true/);

  const rev = Number(verified.content.match(/rev=(\d+)/)[1]);
  // Extract hash from JSON? Text verify doesn't show hash; use resume hash via core or pass if_match via resume text? Use checkpoint with expected_rev only + if_match omitted would trigger manual-edit snapshot check only if snapshot mismatch (no). So expected_rev is enough.
  const closed = await tool("checkpoint").execute({ op: "close", task, request_id: "oc-plugin-close-1", expected_rev: rev });
  assert.match(closed.content, /\[done\]/);

  // Error path returns readable core error, not a crash.
  const bad = await tool("verify").execute({ task, profile: "no-such-profile" });
  assert.match(bad.content, /UNSUPPORTED/);

  // Compaction hook writes a local technical snapshot without touching task rev.
  await state.hooks.compaction({});
  const snaps = await readdir(join(dir, ".ai", "local", "snapshots"));
  assert.ok(snaps.some((n) => n.startsWith("precompact-")), "precompact snapshot missing");
});
