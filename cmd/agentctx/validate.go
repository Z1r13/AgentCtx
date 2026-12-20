package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Z1r13/AgentCtx/internal/model"
)

var kebabRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
var semverRe = regexp.MustCompile(`^\d+\.\d+\.\d+([+-][A-Za-z0-9.-]+)?$`)

type skillFM struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

func parseSkillFrontMatter(path string) (*skillFM, []string) {
	problems := []string{}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, []string{"missing skill file: " + path}
	}
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return nil, []string{"skill has no YAML front matter: " + path}
	}
	rest := text[4:]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return nil, []string{"skill front matter is not closed: " + path}
	}
	fm := &skillFM{}
	for _, line := range strings.Split(rest[:end], "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "name:") {
			fm.Name = strings.Trim(strings.TrimSpace(strings.TrimPrefix(t, "name:")), `"'`)
		}
		if strings.HasPrefix(t, "description:") {
			fm.Description = strings.Trim(strings.TrimSpace(strings.TrimPrefix(t, "description:")), `"'`)
		}
	}
	if fm.Name == "" {
		problems = append(problems, "skill front matter missing name: "+path)
	}
	if fm.Description == "" {
		problems = append(problems, "skill front matter missing description: "+path)
	}
	if len(fm.Description) > 1024 {
		problems = append(problems, "skill description is longer than 1024 chars: "+path)
	}
	return fm, problems
}

func validateClientPackage(client, dir string) (map[string]any, error) {
	res := map[string]any{"v": model.APIVersion, "client": client, "path": dir, "ok": true, "problems": []string{}, "warnings": []string{}}
	problems := []string{}
	warnings := []string{}
	add := func(s string) { problems = append(problems, s) }
	readJSON := func(rel string) (map[string]any, bool) {
		b, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			add("missing " + rel)
			return nil, false
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			add(rel + " is not valid JSON: " + err.Error())
			return nil, false
		}
		return m, true
	}
	switch client {
	case "antigravity":
		m, ok := readJSON("plugin.json")
		if ok {
			if s, _ := m["$schema"].(string); s != "https://antigravity.google/schemas/v1/plugin.json" {
				add("plugin.json $schema must be https://antigravity.google/schemas/v1/plugin.json")
			}
			name, _ := m["name"].(string)
			if !kebabRe.MatchString(name) {
				add("plugin.json name must be kebab-case")
			}
			display, _ := m["displayName"].(string)
			if display == "" {
				warnings = append(warnings, "displayName is recommended")
			} else {
				lower := strings.ToLower(display)
				if strings.HasSuffix(lower, " plugin") || strings.HasSuffix(lower, " mcp") || strings.HasPrefix(lower, "antigravity") || strings.HasPrefix(lower, "gemini") || strings.HasPrefix(lower, "claude") || strings.HasPrefix(lower, "cursor") {
					add("displayName uses a forbidden prefix/suffix")
				}
			}
			if v, _ := m["version"].(string); !semverRe.MatchString(v) {
				add("plugin.json version must be semver")
			}
			if d, _ := m["description"].(string); strings.TrimSpace(d) == "" {
				add("plugin.json description is required")
			}
			allowed := map[string]bool{"$schema": true, "name": true, "displayName": true, "version": true, "description": true, "logo": true, "suggestedPrompts": true, "author": true, "homepage": true, "repository": true, "license": true, "keywords": true}
			for k := range m {
				if !allowed[k] {
					add("plugin.json has unsupported property: " + k)
				}
			}
			if logo, _ := m["logo"].(string); logo != "" {
				if filepath.IsAbs(logo) {
					add("logo must be a relative path")
				} else if b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(logo))); err != nil {
					add("logo file missing: " + logo)
				} else if strings.HasSuffix(strings.ToLower(logo), ".svg") {
					s := string(b)
					if !strings.Contains(s, "viewBox=\"0 0 128 128\"") {
						warnings = append(warnings, "logo.svg should be a 1:1 128x128 square asset")
					}
				}
			} else {
				warnings = append(warnings, "logo is recommended")
			}
			if sp, ok := m["suggestedPrompts"].([]any); ok && len(sp) > 3 {
				add("suggestedPrompts must contain at most 3 items")
			}
		}
		if _, ok := readJSON("mcp_config.json"); ok {
			b, _ := os.ReadFile(filepath.Join(dir, "mcp_config.json"))
			var cfg struct {
				MCPServers map[string]struct {
					Command string   `json:"command"`
					Args    []string `json:"args"`
				} `json:"mcpServers"`
			}
			if json.Unmarshal(b, &cfg) == nil {
				srv, ok := cfg.MCPServers["agentctx"]
				if !ok || strings.TrimSpace(srv.Command) == "" {
					add("mcp_config.json must define mcpServers.agentctx.command")
				}
			}
		}
		skillsDir := filepath.Join(dir, "skills")
		entries, err := os.ReadDir(skillsDir)
		if err != nil || len(entries) == 0 {
			add("skills/<name>/SKILL.md is required")
		} else {
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				p := filepath.Join(skillsDir, e.Name(), "SKILL.md")
				fm, probs := parseSkillFrontMatter(p)
				problems = append(problems, probs...)
				if fm != nil && fm.Name != e.Name() {
					add(fmt.Sprintf("skill front matter name %q must match folder %q", fm.Name, e.Name()))
				}
			}
		}
		for _, foreign := range []string{"mcp.json", ".codex-plugin", ".opencode"} {
			if _, err := os.Stat(filepath.Join(dir, foreign)); err == nil {
				add("antigravity package contains foreign client file: " + foreign)
			}
		}
		// Optional real CLI validation when agy is installed.
		if agy, err := exec.LookPath("agy"); err == nil {
			out, _ := exec.Command(agy, "plugin", "validate", "--json", dir).CombinedOutput()
			res["agy_validation"] = map[string]any{"ran": true, "output": strings.TrimSpace(string(out))}
		} else {
			res["agy_validation"] = map[string]any{"ran": false, "reason": "agy CLI not found on PATH"}
		}
	case "codex":
		m, ok := readJSON("plugin.json")
		if ok {
			if s, _ := m["$schema"].(string); s != "https://agent-plugins.org/schemas/1.0.0/plugin.schema.json" {
				add("plugin.json $schema must be the Agent Plugins 1.0.0 schema")
			}
			name, _ := m["name"].(string)
			if !kebabRe.MatchString(name) {
				add("plugin.json name must be kebab-case")
			}
			if v, _ := m["version"].(string); !semverRe.MatchString(v) {
				add("plugin.json version must be semver")
			}
			if d, _ := m["description"].(string); strings.TrimSpace(d) == "" {
				add("plugin.json description is required")
			}
			if _, has := m["displayName"]; has {
				add("portable Codex plugin.json must not contain antigravity displayName")
			}
		}
		// Codex 0.130 compatibility manifest and MCP config.
		if cm, cok := readJSON(".codex-plugin/plugin.json"); cok {
			if name, _ := cm["name"].(string); !kebabRe.MatchString(name) {
				add(".codex-plugin/plugin.json name must be kebab-case")
			}
			if v, _ := cm["version"].(string); !semverRe.MatchString(v) {
				add(".codex-plugin/plugin.json version must be semver")
			}
			if skills, _ := cm["skills"].(string); skills == "" {
				add(".codex-plugin/plugin.json skills path is required")
			} else if st, err := os.Stat(filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(skills, "./")))); err != nil || !st.IsDir() {
				add(".codex-plugin/plugin.json skills path does not exist: " + skills)
			}
			if mcpPath, _ := cm["mcpServers"].(string); mcpPath == "" {
				add(".codex-plugin/plugin.json mcpServers path is required")
			} else if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(mcpPath, "./")))); err != nil {
				add(".codex-plugin/plugin.json mcpServers path does not exist: " + mcpPath)
			}
		}
		for _, rel := range []string{"mcp.json", ".mcp.json"} {
			if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
				continue
			}
			b, _ := os.ReadFile(filepath.Join(dir, rel))
			var cfg struct {
				Schema     string `json:"$schema"`
				MCPServers map[string]struct {
					Type    string   `json:"type"`
					Command string   `json:"command"`
					Args    []string `json:"args"`
				} `json:"mcpServers"`
			}
			if json.Unmarshal(b, &cfg) == nil {
				if rel == "mcp.json" && cfg.Schema != "https://agent-plugins.org/schemas/1.0.0/mcp.schema.json" {
					add("mcp.json $schema must be the Agent Plugins 1.0.0 mcp schema")
				}
				srv, ok := cfg.MCPServers["agentctx"]
				if !ok || strings.TrimSpace(srv.Command) == "" {
					add(rel + " must define mcpServers.agentctx.command")
				}
				if ok && srv.Type != "" && srv.Type != "stdio" {
					add("mcpServers.agentctx.type must be stdio")
				}
			} else {
				add(rel + " is not valid JSON")
			}
		}
		for _, id := range []string{"agentctx", "research"} {
			p := filepath.Join(dir, "skills", id, "SKILL.md")
			fm, probs := parseSkillFrontMatter(p)
			problems = append(problems, probs...)
			if fm != nil && fm.Name != id {
				add(fmt.Sprintf("skill name %q must match folder %q", fm.Name, id))
			}
		}
		if _, err := os.Stat(filepath.Join(dir, "plugin.json")); err == nil {
			if b, _ := os.ReadFile(filepath.Join(dir, "plugin.json")); strings.Contains(string(b), "antigravity.google") {
				add("codex package contains an antigravity manifest")
			}
		}
	case "opencode":
		m, ok := readJSON("package.json")
		if ok {
			if n, _ := m["name"].(string); n == "" {
				add("package.json name is required")
			}
			if v, _ := m["version"].(string); !semverRe.MatchString(v) {
				add("package.json version must be semver")
			}
			if m["type"] != "module" {
				add("package.json type must be module")
			}
			if _, ok := m["exports"]; !ok {
				add("package.json exports is required")
			}
		}
		if _, err := os.Stat(filepath.Join(dir, "src", "index.js")); err != nil {
			add("src/index.js is required")
		}
		for _, id := range []string{"agentctx", "research"} {
			p := filepath.Join(dir, "skills", id, "SKILL.md")
			if _, err := os.Stat(p); err == nil {
				fm, probs := parseSkillFrontMatter(p)
				problems = append(problems, probs...)
				if fm != nil && fm.Name != id {
					add(fmt.Sprintf("skill name %q must match folder %q", fm.Name, id))
				}
			}
		}
	default:
		return nil, model.NewError(model.ErrUnsupported, "unknown client for validate: "+client, "Use opencode, codex or antigravity.", false, nil)
	}
	res["problems"] = problems
	res["warnings"] = warnings
	res["ok"] = len(problems) == 0
	return res, nil
}

func (c *cli) cmdValidate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var client, path string
	fs.StringVar(&client, "client", "", "opencode|codex|antigravity")
	fs.StringVar(&path, "path", "", "package directory")
	if err := fs.Parse(args); err != nil {
		return ExitInvalid
	}
	client = strings.ToLower(strings.TrimSpace(client))
	if client == "" || path == "" {
		return c.fail(stdout, stderr, model.NewError(model.ErrInvalid, "validate requires --client and --path", "Use validate --client antigravity --path adapters/antigravity.", false, nil))
	}
	res, err := validateClientPackage(client, path)
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	if c.jsonOut {
		writeJSON(stdout, res)
	} else {
		if res["ok"] == true {
			fmt.Fprintf(stdout, "%s package valid: %s\n", client, path)
		} else {
			fmt.Fprintf(stdout, "%s package INVALID: %s\n", client, path)
			for _, p := range res["problems"].([]string) {
				fmt.Fprintln(stdout, "  problem: "+p)
			}
		}
		for _, w := range res["warnings"].([]string) {
			fmt.Fprintln(stdout, "  warning: "+w)
		}
	}
	if res["ok"] != true {
		return ExitInvalid
	}
	return ExitOK
}
