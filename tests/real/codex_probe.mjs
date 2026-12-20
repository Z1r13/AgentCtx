// Real Codex CLI probe (isolated profile): install adapter, check marketplace,
// skill discovery in prompt input, MCP config, config enablement.
import { spawnSync, execFileSync } from "node:child_process";
import { cp, mkdtemp, readFile, readdir } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

const CODEX = process.env.CODEX_BIN || "C:/Users/rashi/AppData/Local/OpenAI/Codex/bin/codex.exe";
const REPO = "C:/Users/rashi/Desktop/Dev/AgentCtx";
const BIN = join(REPO, "bin", "agentctx.exe");
const home = await mkdtemp(join(tmpdir(), "agentctx-codex-home-"));
const project = await mkdtemp(join(tmpdir(), "agentctx-codex-proj-"));
await cp(join(REPO, "fixtures", "shop"), project, { recursive: true });
execFileSync(BIN, ["install", "--client", "codex", "--profile", home, "--json"], {
  env: { ...process.env, AGENTCTX_ADAPTERS_DIR: join(REPO, "adapters"), AGENTCTX_CORE_BIN: BIN },
  encoding: "utf8",
});
const env = { ...process.env, USERPROFILE: home, HOME: home, CODEX_HOME: join(home, ".codex") };
const clean = (s) => (s || "").replace(/WARNING: proceeding[^\n]*\n?/g, "");
function run(args, cwd) {
  const r = spawnSync(CODEX, args, { cwd, env, encoding: "utf8", timeout: 45000, windowsHide: true });
  return { code: r.status, out: r.stdout || "", err: clean(r.stderr) };
}
const version = run(["--version"], project);
const add = run(["plugin", "marketplace", "add", home], project);
const prompt = run(["debug", "prompt-input", "Продолжи импорт"], project);
const mcpList = run(["mcp", "list"], project);
const cfg = await readFile(join(home, ".codex", "config.toml"), "utf8");
const mk = await readFile(join(home, ".agents", "plugins", "marketplace.json"), "utf8");
let cards = [];
try { cards = (await readdir(join(project, ".ai", "tasks"))).filter((f) => f.endsWith(".md")); } catch {}
const result = {
  kind: "real Codex CLI 0.130.0-alpha.5 probe in isolated profile; no real model run",
  codex_version: (version.out || version.err).trim(),
  home,
  project,
  marketplace_add: { code: add.code, out: add.out.trim().slice(0, 300), err: add.err.slice(0, 300) },
  prompt_input: {
    code: prompt.code,
    out_len: prompt.out.length,
    has_agentctx_skill: /Project memory and task continuity/.test(prompt.out),
    has_agentctx_path: /plugins[\\/]agentctx[\\/]skills[\\/]agentctx/.test(prompt.out),
    has_research_skill: /Objective source research protocol/.test(prompt.out),
    err: prompt.err.slice(0, 300),
  },
  mcp_list: { code: mcpList.code, out: mcpList.out.trim().slice(0, 600) },
  config_has_enable: /\[plugins\."agentctx@/.test(cfg) && /enabled\s*=\s*true/.test(cfg),
  config_has_marketplace: /\[marketplaces\.agentctx-local\]/.test(cfg),
  marketplace_has_entry: /"agentctx"/.test(mk),
  task_cards: cards,
};
console.log(JSON.stringify(result, null, 2));
