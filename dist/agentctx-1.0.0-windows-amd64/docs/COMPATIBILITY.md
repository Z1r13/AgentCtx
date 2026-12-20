# Client compatibility matrix

Date of research and probes: **2026-12-20**. Status vocabulary:
`confirmed-by-test` (real client process or local test observed), `documented`
(official docs only), `unavailable` (client/tool absent), `not-checked`.

## Installed versions on this machine

| Client | Version | Surface | Availability |
|---|---|---|---|
| OpenCode | 1.19.6 (V2 runtime with V1 compatibility loader) | CLI/TUI + local server | installed, tested |
| Codex CLI | 0.130.0-alpha.5 | CLI | installed (not on PATH; `C:/Users/rashi/AppData/Local/OpenAI/Codex/bin/codex.exe`), tested |
| Antigravity | app data leftovers only; `agy` CLI absent | App/CLI | `agy` unavailable; app binary not found at `%LOCALAPPDATA%\Programs\antigravity\Antigravity.exe` |

## Capability matrix

| Property | OpenCode 1.19.6 | Codex CLI 0.130.0-alpha.5 | Antigravity |
|---|---|---|---|
| Package/registration format | Auto-discovered plugin files in `.opencode/plugins/*.js` (or package dir) and `plugins` array in `opencode.json(c)` — documented + **confirmed-by-test** (direct `.js` file required by 1.19.6 V1 loader; package dirs were not discovered in our test) | Portable Agent Plugins: root `plugin.json` + `mcp.json` + `skills/`; Codex compat `.codex-plugin/plugin.json` + `.mcp.json`; personal marketplace `~/.agents/plugins/marketplace.json`; installed cache copy under `~/.codex/plugins/cache/...` — documented + **confirmed-by-test** (`codex plugin marketplace add`, `codex mcp list`, prompt input) | Native standalone dir with `plugin.json` (`$schema` `https://antigravity.google/schemas/v1/plugin.json`), `mcp_config.json`, `skills/`, optional `hooks.json` — documented only; `agy` unavailable → validate/install **NOT_RUN** |
| Instruction/skill discovery | `.opencode/skills/<id>/SKILL.md` (also `.claude/skills`, `.agents/skills`); plugin can inject system context — **confirmed-by-test** (`opencode debug skill` lists agentctx/research; mock-provider prompt includes skill text and injected instruction) | Root `skills/<id>/SKILL.md` auto-discovered; `codex debug prompt-input "Продолжи импорт"` included both skills — **confirmed-by-test** | `skills/<name>/SKILL.md` with frontmatter name matching folder — documented |
| Local tool invocation | Native plugin tools via `ctx.tool.transform` (V2) / `tool` map (V1 `server()`) — **confirmed-by-test**: 4 `agentctx_*` tools seen in real OpenCode request; mock model tool call created `.ai/tasks/T-*.md` | MCP client from plugin `mcp.json` — **confirmed-by-test**: 4 tools `mcp__agentctx__{checkpoint,inspect,resume,verify}` seen; mock model called `checkpoint` and created `.ai/tasks/T-*.md` | MCP via `mcp_config.json` — documented; not tested |
| MCP support | Native client MCP config `mcp.servers`; plugin can register MCP via `ctx.mcp.transform`; we use native tools instead to avoid duplicate registration — documented + server contract tested | Stdio MCP servers from plugin/`.mcp.json`; `codex mcp list` showed `agentctx` enabled — **confirmed-by-test** | `mcp_config.json` with `${PLUGIN_ROOT}`/`${PLUGIN_DATA}` expansion — documented |
| Start/end events | Plugin hooks `session.hook("context"|"compaction"|...)`, `tool.hook("execute.before/after")` — documented + context/compaction hooks registered in mock test | Lifecycle hooks via `extensions.com.openai.hooks` — documented; not implemented (no verified need) | `hooks.json` `SessionStart`/`Stop`/`PreToolUse`/`PostToolUse` — documented; not shipped (avoids unverified schema risk) |
| Output handling | Tool execute returns string/object; host renders — confirmed-by-test | MCP tool result content; Codex wraps MCP output with wall time — confirmed-by-test | not-checked |
| Context compaction | `compaction` hook can return `{summary}`; plugin runs `agentctx hooks snapshot` before compaction — documented + hook registered; real compaction not forced in test | Not-checked | documented hooks exist; not implemented |
| Metrics/usage | Mock provider request counts only; real token usage available from provider responses but not relied on — **not-checked** for real provider | `turn.completed` usage present in `codex exec --json` (mock provider values) — observed, not used for cost claims | not-checked |
| Permissions | `opencode.json` `permission` config; plugin tools inherit host permissions — documented; mock config allowed all | Codex approval/sandbox policy; MCP calls executed under session policy — documented; probe used `approval_policy="never"`, `sandbox_mode="danger-full-access"` in isolated temp project | documented; not-checked |

## Key findings from real probes

- **OpenCode 1.19.6 plugin entrypoints**: a package directory with `package.json`
  under `.opencode/plugins/` was not discovered; a direct `.js` file was. The
  installer writes `<profile>/plugins/agentctx.js` exporting both a default object
  (`id`, `setup`) and `server()`. Probe markers showed OpenCode 1.19.6 invoked
  `server()` (V1) and also `setup()`; only the four `agentctx_*` tools were exposed
  (no duplicates observed). The V1 `experimental.chat.system.transform` hook fired
  and injected the short AgentCtx instruction into the system prompt
  (`instruction_injected:true`), and both skills were present in the prompt
  (`skill_discoverable_in_prompt:true`). The V2 `context` hook was registered but
  not observed firing in this host version.
- **Codex local plugin cache**: registering a marketplace entry is not enough; Codex
  0.130 loads the local plugin from `~/.codex/plugins/cache/<marketplace>/<plugin>/local/`.
  Before the installer also populated that cache directory, skills were missing from
  `codex debug prompt-input`; after populating it, both skills and the MCP server were
  present and callable. `codex mcp list` shows `Auth: Unsupported` for the local stdio
  server because it has no auth; status is `enabled`.
- **Codex MCP tool namespace**: in Responses API requests, Codex 0.130 groups MCP
  tools under a `namespace` tool (`mcp__agentctx__`) with nested names
  (`checkpoint`, `inspect`, `resume`, `verify`); tool calls use item
  `{type:"function_call", name:"checkpoint", namespace:"mcp__agentctx__"}`.
- **Mock model providers**: both real-client end-to-end probes use a local mock
  HTTP provider (OpenAI-compatible chat completions for OpenCode, Responses API for
  Codex). This is an **imitation of the LLM only**; the client processes, plugin
  loaders, skill discovery, MCP transport and AgentCtx core are real. No external
  network, API key or paid quota was used. Real-model behavior (e.g. whether a model
  naturally selects `resume` from the short skill without naming AgentCtx) is
  **NOT_RUN**.

## Official references

- OpenCode plugins: https://opencode.ai/docs/plugins/ , https://opencode.ai/docs/build/plugins/ , https://opencode.ai/docs/build/plugins/server
- OpenCode MCP: https://opencode.ai/docs/mcp-servers/
- OpenCode skills: https://opencode.ai/docs/skills/
- Codex plugins: https://developers.openai.com/plugins/build/plugins
- Antigravity plugins: https://antigravity.google/docs/plugins/ , https://antigravity.google/docs/build-plugins
- Agent Plugins schemas: https://agent-plugins.org/schemas/1.0.0/plugin.schema.json , https://agent-plugins.org/schemas/1.0.0/mcp.schema.json
- AI-Auto reference (ideas only, no code copied): https://github.com/sahland/AI-Auto
- OpenCode materials reference: https://datatalks.ru/opencode/

## Antigravity real-run scenario (not executed here)

1. Install `agy` CLI and sign in interactively.
2. `agentctx validate --client antigravity --path adapters/antigravity --json`
3. `agy plugin validate --strict adapters/antigravity`
4. `agy plugin install <path-to-installed-plugin-dir>` (or install to
   `~/.gemini/config/plugins/agentctx` via `agentctx install --client antigravity --profile ~`).
5. `agy plugin list --json` must show `agentctx`.
6. In a clean project copied from `fixtures/shop`, ask a new agent to continue CSV
   import; verify it calls resume/checkpoint/verify and that `.ai/tasks/*.md` appears.
7. Confirm `mcp_config.json` server starts with the installed binary (no shell).
