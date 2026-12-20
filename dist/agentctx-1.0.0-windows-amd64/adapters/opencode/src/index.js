// AgentCtx OpenCode adapter (native V2 server plugin).
// Registers the four AgentCtx operations as native tools in namespace
// "agentctx" and injects a short workflow instruction into the agent context.
// No MCP server is registered here, so the four operations are not duplicated.
import { execFile } from "node:child_process";
import { existsSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const HERE = dirname(fileURLToPath(import.meta.url));
const EXE = process.platform === "win32" ? "agentctx.exe" : "agentctx";

const INSTRUCTION = [
  "AgentCtx project memory is available in the agentctx tool namespace (resume, inspect, checkpoint, verify).",
  "For continuation or nontrivial tasks call resume with the goal; check constraints and changed_since_checkpoint.",
  "Use inspect only for missing code or knowledge. Save meaningful progress with checkpoint, record criterion evidence with verify,",
  "and close only when every criterion has fresh passing evidence. If interrupted, leave a concrete next step.",
  "For a simple local reversible edit without continuation needs, use the shortest safe path.",
].join(" ");

const SCHEMAS = {
  resume: {
    description: "Restore task context: goal, constraints, confirmed progress, drift since checkpoint, unverified criteria, next step and refs. Read-only; returns state=new when no task matches.",
    input: {
      type: "object",
      properties: {
        goal: { type: "string", description: "Goal or continuation phrase" },
        task: { type: "string", description: "Task ID" },
        budget: { type: "integer", minimum: 1, description: "Response budget estimate (bytes/4)" },
      },
      additionalProperties: false,
    },
  },
  inspect: {
    description: "Read-only lookup of code, symbols, knowledge, decisions and tests with provenance, hashes and line ranges. Use query, path, symbol, ref (path#symbol or path:start-end) or cursor.",
    input: {
      type: "object",
      properties: {
        query: { type: "string" },
        path: { type: "string" },
        symbol: { type: "string" },
        ref: { type: "string" },
        cursor: { type: "string" },
        limit: { type: "integer", minimum: 1, maximum: 50 },
        max_lines: { type: "integer", minimum: 1, maximum: 400 },
        offset: { type: "integer", minimum: 0 },
        full: { type: "boolean" },
        budget: { type: "integer", minimum: 1 },
        kind: { type: "string", enum: ["code", "knowledge", "decision", "all"] },
      },
      additionalProperties: false,
    },
  },
  checkpoint: {
    description: "Create or update task state idempotently (request_id). Pass expected_rev and if_match for updates; omitted fields stay unchanged. Close only with fresh verified criteria.",
    input: {
      type: "object",
      properties: {
        op: { type: "string", enum: ["create", "update", "close", "reopen", "cancel"] },
        request_id: { type: "string" },
        task: { type: "string" },
        expected_rev: { type: "integer", minimum: 1 },
        if_match: { type: "string" },
        goal: { type: "string" },
        constraints: { type: "array", items: { type: "string" } },
        acceptance: {
          type: "array",
          items: {
            type: "object",
            properties: { id: { type: "string" }, text: { type: "string" }, done: { type: "boolean" } },
            required: ["text"],
            additionalProperties: false,
          },
        },
        scope: { type: "array", items: { type: "string" } },
        depends_on: { type: "array", items: { type: "string" } },
        refs: { type: "array", items: { type: "string" } },
        next: { type: "string" },
        state: { type: "string" },
        status: { type: "string", enum: ["backlog", "ready", "active", "blocked", "paused", "verification", "done", "cancelled"] },
      },
      required: ["op"],
      additionalProperties: false,
    },
  },
  verify: {
    description: "Run a configured check profile (no arbitrary shell) or record manual/agent-reported evidence; bind evidence to the current code state and report criterion freshness.",
    input: {
      type: "object",
      properties: {
        task: { type: "string" },
        request_id: { type: "string" },
        profile: { type: "string" },
        criteria: { type: "array", items: { type: "string" } },
        checks: {
          type: "array",
          items: {
            type: "object",
            properties: {
              id: { type: "string" },
              profile: { type: "string" },
              criteria: { type: "array", items: { type: "string" } },
              kind: { type: "string", enum: ["profile", "manual", "result"] },
              status: { type: "string", enum: ["passed", "failed", "not_run", "unavailable"] },
              method: { type: "string" },
              source: { type: "string" },
              limitations: { type: "string" },
              evidence: { type: "string" },
            },
            additionalProperties: false,
          },
        },
        confirm_mutating: { type: "boolean" },
        force_retry: { type: "boolean" },
        allow_flaky: { type: "boolean" },
      },
      required: ["task"],
      additionalProperties: false,
    },
  },
};

function resolveBinary(options) {
  if (options && typeof options.binary === "string" && options.binary.trim() !== "") return options.binary;
  if (process.env.AGENTCTX_BIN) return process.env.AGENTCTX_BIN;
  const bundled = join(HERE, "..", "bin", EXE);
  if (existsSync(bundled)) return bundled;
  return EXE;
}

function runCore(binary, root, args, stdin) {
  return new Promise((resolve) => {
    const child = execFile(
      binary,
      ["--root", root, ...args],
      { timeout: 90000, maxBuffer: 8 * 1024 * 1024, windowsHide: true, env: { ...process.env, AGENTCTX_ROOT: root } },
      (error, stdout, stderr) => {
        resolve({ error, stdout: String(stdout ?? ""), stderr: String(stderr ?? "") });
      },
    );
    if (stdin !== undefined) {
      child.stdin.end(JSON.stringify(stdin));
    } else {
      child.stdin.end();
    }
  });
}

function toToolContent(run) {
  const { error, stdout, stderr } = run;
  if (!error) return { content: stdout.trim() || "ok" };
  // verify exits 5 when checks failed but still prints a complete result.
  if (error.code === 5 && stdout.trim() !== "") {
    return { content: stdout.trim() + "\n(exit 5: one or more checks failed)" };
  }
  const msg = (stderr.trim() || stdout.trim() || error.message || "agentctx failed").slice(0, 4000);
  return { content: msg };
}

function buildArgs(op, input) {
  const i = input || {};
  if (op === "resume") {
    const a = ["resume"];
    if (i.goal) a.push("--goal", String(i.goal));
    if (i.task) a.push("--task", String(i.task));
    if (i.budget) a.push("--budget", String(i.budget));
    return a;
  }
  if (op === "inspect") {
    const a = ["inspect"];
    for (const k of ["query", "path", "symbol", "ref", "cursor", "kind"]) {
      if (i[k] !== undefined && i[k] !== "") a.push("--" + k, String(i[k]));
    }
    if (i.limit) a.push("--limit", String(i.limit));
    if (i.max_lines) a.push("--max-lines", String(i.max_lines));
    if (i.offset) a.push("--offset", String(i.offset));
    if (i.full) a.push("--full");
    if (i.budget) a.push("--budget", String(i.budget));
    return a;
  }
  return [op, "--stdin"];
}

export default {
  id: "agentctx",
  async setup(ctx) {
    const options = ctx.options || {};
    const binary = resolveBinary(options);
    const root = (ctx.location && ctx.location.directory) || process.cwd();

    for (const op of ["resume", "inspect", "checkpoint", "verify"]) {
      const schema = SCHEMAS[op];
      await ctx.tool.transform((editor) => {
        editor.namespace({ name: "agentctx", description: "Project memory and task continuity tools" });
        editor.add({
          name: op,
          description: schema.description,
          input: schema.input,
          options: { namespace: "agentctx", codemode: true },
          execute: async (input) => {
            const text = await executeCore(binary, root, op, input || {});
            return { content: text };
          },
        });
      });
    }

    // Stable instruction only: no timestamps, task IDs or random values in the
    // repeated system part. State is fetched through resume when relevant.
    try {
      await ctx.session.hook("context", (event) => {
        if (event && Array.isArray(event.system)) {
          event.system.push({ type: "text", text: INSTRUCTION });
        }
      });
    } catch {
      // Older OpenCode versions may not expose the context hook; tools remain.
    }

    // Before compaction, record a local technical snapshot if task state
    // exists. The semantic summary stays the agent's responsibility.
    try {
      await ctx.session.hook("compaction", async () => {
        try {
          await runCore(binary, root, ["hooks", "snapshot"], undefined);
        } catch {
          // Never block compaction on a snapshot failure.
        }
      });
    } catch {
      // Optional hook.
    }
  },

  // V1 compatibility entrypoint for OpenCode 1.x hosts that load plugins with
  // the server() contract (verified with OpenCode 1.19.6). V2 hosts call
  // setup() and ignore this function, so tools are never registered twice.
  async server(input, options) {
    const binary = resolveBinary(options);
    const root = (input && input.directory) || process.cwd();
    const tools = {};
    for (const op of ["resume", "inspect", "checkpoint", "verify"]) {
      const schema = SCHEMAS[op];
      tools["agentctx_" + op] = {
        description: schema.description,
        args: { input: schema.input },
        execute: async (args, context) => {
          const dir = (context && context.directory) || root;
          const payload = args && typeof args === "object" && args.input && typeof args.input === "object" ? args.input : {};
          return executeCore(binary, dir, op, payload);
        },
      };
    }
    return {
      tool: tools,
      "experimental.chat.system.transform": async (_input, output) => {
        if (output && Array.isArray(output.system)) output.system.push(INSTRUCTION);
      },
      "experimental.session.compacting": async () => {
        try {
          await runCore(binary, root, ["hooks", "snapshot"], undefined);
        } catch {
          // Never block compaction on a snapshot failure.
        }
      },
    };
  },
};

async function executeCore(binary, root, op, input) {
  const args = buildArgs(op, input);
  const stdin = op === "checkpoint" || op === "verify" ? { ...input, v: 1 } : undefined;
  const run = await runCore(binary, root, args, stdin);
  return toToolContent(run).content;
}
