package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/Z1r13/AgentCtx/internal/model"
	"github.com/Z1r13/AgentCtx/internal/store"
)

type installManifest struct {
	V                   int               `json:"v"`
	Client              string            `json:"client"`
	Version             string            `json:"version"`
	Profile             string            `json:"profile"`
	OwnedFiles          map[string]string `json:"owned_files"`
	Marketplace         string            `json:"marketplace,omitempty"`
	MarketplaceCreated  bool              `json:"marketplace_created,omitempty"`
	MarketplaceHadEntry bool              `json:"marketplace_had_entry,omitempty"`
	ConfigCreated       bool              `json:"config_created,omitempty"`
	ConfigBlockAdded    bool              `json:"config_block_added,omitempty"`
	ConfigBlock         string            `json:"config_block,omitempty"`
	MarketBlockAdded    bool              `json:"market_block_added,omitempty"`
	MarketBlock         string            `json:"market_block,omitempty"`
}

func exeName() string {
	if runtime.GOOS == "windows" {
		return "agentctx.exe"
	}
	return "agentctx"
}

func findAdaptersDir(explicit string) (string, error) {
	candidates := []string{}
	if explicit != "" {
		candidates = append(candidates, explicit)
	}
	if env := os.Getenv("AGENTCTX_ADAPTERS_DIR"); env != "" {
		candidates = append(candidates, env)
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(dir, "adapters"), filepath.Join(dir, "..", "adapters"))
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(wd, "adapters"))
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			abs, _ := filepath.Abs(c)
			return abs, nil
		}
	}
	return "", model.NewError(model.ErrUnsupported, "adapter packages not found", "Pass --source <dir> or set AGENTCTX_ADAPTERS_DIR to the directory containing opencode/, codex/, antigravity/.", false, nil)
}

func shaFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), nil
}

func copyFile(src, dst string, replace map[string]string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if len(replace) > 0 {
		ext := strings.ToLower(filepath.Ext(src))
		if ext == ".json" || ext == ".md" || ext == ".js" || ext == ".mjs" || ext == ".toml" || ext == ".txt" {
			s := string(b)
			for k, v := range replace {
				s = strings.ReplaceAll(s, k, v)
			}
			b = []byte(s)
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return store.WriteFileAtomic(dst, b, 0o755)
}

func copyTree(srcDir, dstDir string, replace map[string]string, skip func(rel string) bool) error {
	return filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(srcDir, path)
		if rerr != nil {
			return rerr
		}
		if rel == "." {
			return nil
		}
		if skip != nil && skip(filepath.ToSlash(rel)) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dstDir, rel), 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		return copyFile(path, filepath.Join(dstDir, rel), replace)
	})
}

func manifestPath(profile string) string {
	return filepath.Join(profile, ".agentctx-install.json")
}

func loadInstallManifest(profile string) (*installManifest, error) {
	b, err := os.ReadFile(manifestPath(profile))
	if err != nil {
		return nil, err
	}
	var m installManifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, model.NewError(model.ErrCorrupt, "install manifest is corrupt: "+err.Error(), "Remove the manifest or reinstall; project memory is not affected.", false, nil)
	}
	return &m, nil
}

func saveInstallManifest(profile string, m *installManifest) error {
	b, _ := json.MarshalIndent(m, "", "  ")
	return store.WriteFileAtomic(manifestPath(profile), append(b, '\n'), 0o644)
}

func addOwned(m *installManifest, profile, abs string) error {
	h, err := shaFile(abs)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(profile, abs)
	if err != nil {
		return err
	}
	m.OwnedFiles[filepath.ToSlash(rel)] = h
	return nil
}

func (c *cli) cmdInstall(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var client, profile, source string
	var dryRun bool
	fs.StringVar(&client, "client", "", "opencode|codex|antigravity|mcp")
	fs.StringVar(&profile, "profile", "", "target profile/config directory")
	fs.StringVar(&source, "source", "", "adapter packages directory (default: next to binary or AGENTCTX_ADAPTERS_DIR)")
	fs.BoolVar(&dryRun, "dry-run", false, "show planned actions without writing")
	if err := fs.Parse(args); err != nil {
		return ExitInvalid
	}
	client = strings.ToLower(strings.TrimSpace(client))
	if client == "" {
		return c.fail(stdout, stderr, model.NewError(model.ErrInvalid, "install requires --client", "Use opencode, codex, antigravity or mcp.", false, nil))
	}
	if profile == "" {
		home, _ := os.UserHomeDir()
		switch client {
		case "opencode":
			profile = filepath.Join(home, ".config", "opencode")
		default:
			profile = home
		}
	}
	absProfile, err := filepath.Abs(profile)
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	profile = absProfile
	res, err := doInstall(client, profile, source, dryRun, true)
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	if c.jsonOut {
		writeJSON(stdout, res)
	} else {
		mode := "installed"
		if dryRun {
			mode = "dry-run"
		}
		fmt.Fprintf(stdout, "%s agentctx %s adapter for %s -> %s\n", mode, Version, client, profile)
		if files, ok := res["files"].([]string); ok {
			for _, f := range files {
				fmt.Fprintln(stdout, "  "+f)
			}
		}
		for _, a := range res["actions"].([]map[string]any) {
			fmt.Fprintf(stdout, "  %v %v\n", a["action"], a["path"])
		}
	}
	return ExitOK
}

func doInstall(client, profile, source string, dryRun, update bool) (map[string]any, error) {
	if client != "opencode" && client != "codex" && client != "antigravity" && client != "mcp" {
		return nil, model.NewError(model.ErrUnsupported, "unknown client: "+client, "Use opencode, codex, antigravity or mcp.", false, nil)
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if override := os.Getenv("AGENTCTX_CORE_BIN"); override != "" {
		exe = override
	}
	if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil {
		exe = resolved
	}
	adaptersRoot := ""
	if client != "mcp" {
		adaptersRoot, err = findAdaptersDir(source)
		if err != nil {
			return nil, err
		}
	}
	var m *installManifest
	if existing, lerr := loadInstallManifest(profile); lerr == nil {
		if existing.Client != client {
			return nil, model.NewError(model.ErrRevision, fmt.Sprintf("profile already has an AgentCtx install for client %s", existing.Client), "Use a separate --profile for each client or uninstall the existing adapter first.", false, map[string]any{"client": existing.Client})
		}
		m = existing
	} else {
		m = &installManifest{V: 1, Client: client, Profile: profile, OwnedFiles: map[string]string{}}
	}
	oldOwned := map[string]string{}
	for k, v := range m.OwnedFiles {
		oldOwned[k] = v
	}
	m.Version = Version
	m.OwnedFiles = map[string]string{}
	actions := []map[string]any{}
	addAction := func(action, path string) { actions = append(actions, map[string]any{"action": action, "path": path}) }
	planCopy := func(src, dstRel, dstAbs string) error {
		if _, err := os.Stat(src); err != nil {
			return model.NewError(model.ErrUnsupported, "package file missing: "+src, "Rebuild adapter packages or pass --source.", false, nil)
		}
		rel, _ := filepath.Rel(profile, dstAbs)
		rel = filepath.ToSlash(rel)
		if _, exists := os.Stat(dstAbs); exists == nil {
			addAction("update", rel)
		} else {
			addAction("create", rel)
		}
		if dryRun {
			return nil
		}
		return nil
	}
	installFile := func(src, dstAbs string, replace map[string]string) error {
		if err := planCopy(src, "", dstAbs); err != nil {
			return err
		}
		if dryRun {
			return nil
		}
		if err := copyFile(src, dstAbs, replace); err != nil {
			return err
		}
		return addOwned(m, profile, dstAbs)
	}
	installTree := func(srcDir, dstDir string, replace map[string]string, skip func(string) bool) error {
		return filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, rerr := filepath.Rel(srcDir, path)
			if rerr != nil {
				return rerr
			}
			if rel == "." {
				return nil
			}
			if skip != nil && skip(filepath.ToSlash(rel)) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			return installFile(path, filepath.Join(dstDir, rel), replace)
		})
	}
	installExe := func(dstAbs string) error {
		if _, err := os.Stat(dstAbs); err == nil {
			addAction("update", mustRel(profile, dstAbs))
		} else {
			addAction("create", mustRel(profile, dstAbs))
		}
		if dryRun {
			return nil
		}
		b, rerr := os.ReadFile(exe)
		if rerr != nil {
			return rerr
		}
		if err := os.MkdirAll(filepath.Dir(dstAbs), 0o755); err != nil {
			return err
		}
		if err := store.WriteFileAtomic(dstAbs, b, 0o755); err != nil {
			return err
		}
		return addOwned(m, profile, dstAbs)
	}
	switch client {
	case "opencode":
		src := filepath.Join(adaptersRoot, "opencode")
		// OpenCode 1.19.6 (V1 compatibility loader) discovers direct .js/.ts
		// files under plugins/; package directories are documented for V2 but
		// were not loaded by the installed host. The dual V1/V2 entrypoint is
		// installed as a single direct file, so it cannot register twice.
		pluginDir := filepath.Join(profile, "plugins")
		pluginFile := filepath.Join(pluginDir, "agentctx.js")
		binAbs := filepath.Join(profile, "bin", exeName())
		if err := installFile(filepath.Join(src, "src", "index.js"), pluginFile, nil); err != nil {
			return nil, err
		}
		if err := installExe(binAbs); err != nil {
			return nil, err
		}
		// Skills live in the OpenCode config dir skills/<id>/SKILL.md.
		for _, id := range []string{"agentctx", "research"} {
			srcSkill := filepath.Join(src, "skills", id, "SKILL.md")
			dstSkill := filepath.Join(profile, "skills", id, "SKILL.md")
			if err := installFile(srcSkill, dstSkill, nil); err != nil {
				return nil, err
			}
		}
	case "codex":
		src := filepath.Join(adaptersRoot, "codex")
		// Personal marketplace catalog (preserved and merged with foreign entries).
		mkDir := filepath.Join(profile, ".agents", "plugins")
		mkPath := filepath.Join(mkDir, "marketplace.json")
		mkExisted := fileExists(mkPath)
		m.MarketplaceCreated = !mkExisted
		var mk map[string]any
		if mkExisted {
			b, rerr := os.ReadFile(mkPath)
			if rerr != nil {
				return nil, rerr
			}
			if jerr := json.Unmarshal(b, &mk); jerr != nil || mk == nil {
				return nil, model.NewError(model.ErrCorrupt, "existing marketplace.json is not valid JSON", "Fix or move the existing file; AgentCtx will not overwrite foreign settings.", false, map[string]any{"path": mkPath})
			}
		} else {
			mk = map[string]any{"name": "agentctx-local", "interface": map[string]any{"displayName": "AgentCtx Local"}}
		}
		name, _ := mk["name"].(string)
		if name == "" {
			name = "agentctx-local"
			mk["name"] = name
		}
		m.Marketplace = name
		// Codex 0.130 loads local plugins from
		// ~/.codex/plugins/cache/<marketplace>/<plugin>/local/ and the
		// marketplace source points to ~/.codex/plugins/<plugin>.
		pluginDir := filepath.Join(profile, ".codex", "plugins", "agentctx")
		cacheDir := filepath.Join(profile, ".codex", "plugins", "cache", name, "agentctx", "local")
		binAbs := filepath.Join(cacheDir, "bin", exeName())
		replace := map[string]string{"__AGENTCTX_BIN__": filepath.ToSlash(binAbs)}
		if err := installTree(src, cacheDir, replace, nil); err != nil {
			return nil, err
		}
		if err := installExe(binAbs); err != nil {
			return nil, err
		}
		if dryRun {
			if err := installTree(src, pluginDir, replace, nil); err != nil {
				return nil, err
			}
		} else if err := installTree(cacheDir, pluginDir, nil, nil); err != nil {
			return nil, err
		}
		plugins, _ := mk["plugins"].([]any)
		had := false
		entry := map[string]any{
			"name":     "agentctx",
			"source":   map[string]any{"source": "local", "path": "./.codex/plugins/agentctx"},
			"policy":   map[string]any{"installation": "AVAILABLE", "authentication": "ON_INSTALL"},
			"category": "Productivity",
		}
		replaced := false
		for i, p := range plugins {
			if pm, ok := p.(map[string]any); ok {
				if pn, _ := pm["name"].(string); pn == "agentctx" {
					had = true
					plugins[i] = entry
					replaced = true
				}
			}
		}
		if !replaced {
			plugins = append(plugins, entry)
		}
		m.MarketplaceHadEntry = had
		mk["plugins"] = plugins
		if dryRun {
			addAction("update", mustRel(profile, mkPath))
		} else {
			if err := os.MkdirAll(mkDir, 0o755); err != nil {
				return nil, err
			}
			b, _ := json.MarshalIndent(mk, "", "  ")
			if err := store.WriteFileAtomic(mkPath, append(b, '\n'), 0o644); err != nil {
				return nil, err
			}
			addAction("update", mustRel(profile, mkPath))
		}
		// Enable plugin and register the local marketplace in config.toml,
		// preserving foreign settings and comments.
		cfgPath := filepath.Join(profile, ".codex", "config.toml")
		header := fmt.Sprintf("[plugins.\"agentctx@%s\"]", name)
		block := fmt.Sprintf("%s\nenabled = true\n", header)
		marketHeader := fmt.Sprintf("[marketplaces.%s]", name)
		marketSource := profile
		if runtime.GOOS == "windows" {
			marketSource = `\\?\` + profile
		}
		marketBlock := fmt.Sprintf("%s\nlast_updated = %q\nsource_type = \"local\"\nsource = %q\n", marketHeader, store.Now(), marketSource)
		cfgData, cfgErr := os.ReadFile(cfgPath)
		cfgExisted := cfgErr == nil
		if !cfgExisted {
			m.ConfigCreated = true
		}
		cfgText := string(cfgData)
		addition := ""
		if !regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(header) + `\s*$`).MatchString(cfgText) {
			m.ConfigBlockAdded = true
			part := ""
			if len(cfgText) > 0 && !strings.HasSuffix(cfgText, "\n") {
				part += "\n"
			}
			if len(strings.TrimSpace(cfgText)) > 0 {
				part += "\n# AgentCtx plugin (managed by agentctx install)\n"
			}
			part += block
			addition += part
			m.ConfigBlock = part
		} else if existing, lerr := loadInstallManifest(profile); lerr == nil && existing.ConfigBlockAdded {
			m.ConfigBlockAdded = true
			m.ConfigBlock = existing.ConfigBlock
		}
		if !regexp.MustCompile(`(?m)^\s*\[marketplaces\.` + regexp.QuoteMeta(name) + `\]\s*$`).MatchString(cfgText) {
			m.MarketBlockAdded = true
			m.MarketBlock = marketBlock
			if addition == "" && len(cfgText) > 0 && !strings.HasSuffix(cfgText, "\n") {
				addition += "\n"
			}
			if addition != "" && len(strings.TrimSpace(cfgText)) > 0 && !strings.HasPrefix(addition, "\n") {
				addition += "\n"
			}
			addition += marketBlock
		} else if existing, lerr := loadInstallManifest(profile); lerr == nil && existing.MarketBlockAdded {
			m.MarketBlockAdded = true
			m.MarketBlock = existing.MarketBlock
		}
		if addition != "" && !dryRun {
			if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
				return nil, err
			}
			if err := store.WriteFileAtomic(cfgPath, []byte(cfgText+addition), 0o644); err != nil {
				return nil, err
			}
			addAction("update", mustRel(profile, cfgPath))
		}
	case "antigravity":
		src := filepath.Join(adaptersRoot, "antigravity")
		pluginDir := filepath.Join(profile, ".gemini", "config", "plugins", "agentctx")
		binAbs := filepath.Join(pluginDir, "bin", exeName())
		replace := map[string]string{"__AGENTCTX_BIN__": filepath.ToSlash(binAbs)}
		if err := installTree(src, pluginDir, replace, nil); err != nil {
			return nil, err
		}
		if err := installExe(binAbs); err != nil {
			return nil, err
		}
	case "mcp":
		binAbs := filepath.Join(profile, "bin", exeName())
		if err := installExe(binAbs); err != nil {
			return nil, err
		}
		cfgPath := filepath.Join(profile, "agentctx-mcp.json")
		cfg := map[string]any{"mcpServers": map[string]any{"agentctx": map[string]any{"command": filepath.ToSlash(binAbs), "args": []string{"mcp"}}}}
		if !dryRun {
			b, _ := json.MarshalIndent(cfg, "", "  ")
			if err := store.WriteFileAtomic(cfgPath, append(b, '\n'), 0o644); err != nil {
				return nil, err
			}
			if err := addOwned(m, profile, cfgPath); err != nil {
				return nil, err
			}
		}
		addAction("update", mustRel(profile, cfgPath))
	}
	// Update: remove previously owned files that are no longer part of the
	// package (if unmodified).
	for oldRel, oldHash := range oldOwned {
		if _, still := m.OwnedFiles[oldRel]; still {
			continue
		}
		abs := filepath.Join(profile, filepath.FromSlash(oldRel))
		if cur, err := shaFile(abs); err == nil && cur == oldHash {
			if !dryRun {
				_ = os.Remove(abs)
			}
			addAction("remove", oldRel)
		}
	}
	if !dryRun {
		if err := saveInstallManifest(profile, m); err != nil {
			return nil, err
		}
	}
	files := make([]string, 0, len(m.OwnedFiles))
	for k := range m.OwnedFiles {
		files = append(files, k)
	}
	sort.Strings(files)
	res := map[string]any{"v": model.APIVersion, "ok": true, "client": client, "version": Version, "profile": profile, "dry_run": dryRun, "files": files, "actions": actions, "manifest": manifestPath(profile)}
	if client == "codex" {
		res["marketplace"] = m.Marketplace
		res["config_enabled"] = fmt.Sprintf("agentctx@%s", m.Marketplace)
	}
	if client == "antigravity" {
		res["plugin_dir"] = filepath.Join(profile, ".gemini", "config", "plugins", "agentctx")
	}
	if client == "opencode" {
		res["plugin_file"] = filepath.Join(profile, "plugins", "agentctx.js")
	}
	return res, nil
}

func mustRel(base, abs string) string {
	rel, err := filepath.Rel(base, abs)
	if err != nil {
		return abs
	}
	return filepath.ToSlash(rel)
}

func (c *cli) cmdUninstall(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var client, profile string
	var dryRun bool
	fs.StringVar(&client, "client", "", "opencode|codex|antigravity|mcp")
	fs.StringVar(&profile, "profile", "", "target profile/config directory")
	fs.BoolVar(&dryRun, "dry-run", false, "show planned actions without removing")
	if err := fs.Parse(args); err != nil {
		return ExitInvalid
	}
	client = strings.ToLower(strings.TrimSpace(client))
	if profile == "" {
		home, _ := os.UserHomeDir()
		if client == "opencode" {
			profile = filepath.Join(home, ".config", "opencode")
		} else {
			profile = home
		}
	}
	absProfile, err := filepath.Abs(profile)
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	profile = absProfile
	m, err := loadInstallManifest(profile)
	if err != nil {
		if os.IsNotExist(err) {
			return c.fail(stdout, stderr, model.NewError(model.ErrNotFound, "no AgentCtx install manifest found in "+profile, "Check --profile/--client or reinstall.", false, nil))
		}
		return c.fail(stdout, stderr, err)
	}
	if client != "" && m.Client != client {
		return c.fail(stdout, stderr, model.NewError(model.ErrInvalid, fmt.Sprintf("profile is installed for %s, not %s", m.Client, client), "Use the matching --client or profile.", false, nil))
	}
	client = m.Client
	removed := []string{}
	kept := []string{}
	actions := []map[string]any{}
	for rel, hash := range m.OwnedFiles {
		abs := filepath.Join(profile, filepath.FromSlash(rel))
		cur, herr := shaFile(abs)
		if os.IsNotExist(herr) {
			continue
		}
		if herr == nil && cur == hash {
			if !dryRun {
				if rerr := os.Remove(abs); rerr != nil {
					return c.fail(stdout, stderr, rerr)
				}
			}
			removed = append(removed, rel)
			actions = append(actions, map[string]any{"action": "remove", "path": rel})
		} else {
			kept = append(kept, rel)
			actions = append(actions, map[string]any{"action": "keep-modified", "path": rel})
		}
	}
	if client == "codex" {
		// Remove marketplace plugin entry and config block only if we added them.
		mkPath := filepath.Join(profile, ".agents", "plugins", "marketplace.json")
		if m.Marketplace != "" && fileExists(mkPath) {
			if b, rerr := os.ReadFile(mkPath); rerr == nil {
				var mk map[string]any
				if json.Unmarshal(b, &mk) == nil {
					plugins, _ := mk["plugins"].([]any)
					var keptPlugins []any
					for _, p := range plugins {
						if pm, ok := p.(map[string]any); ok {
							if pn, _ := pm["name"].(string); pn == "agentctx" {
								continue
							}
						}
						keptPlugins = append(keptPlugins, p)
					}
					mk["plugins"] = keptPlugins
					if m.MarketplaceCreated && len(keptPlugins) == 0 {
						if !dryRun {
							_ = os.Remove(mkPath)
						}
						removed = append(removed, mustRel(profile, mkPath))
						actions = append(actions, map[string]any{"action": "remove", "path": mustRel(profile, mkPath)})
					} else {
						if !dryRun {
							nb, _ := json.MarshalIndent(mk, "", "  ")
							_ = store.WriteFileAtomic(mkPath, append(nb, '\n'), 0o644)
						}
						actions = append(actions, map[string]any{"action": "update", "path": mustRel(profile, mkPath)})
					}
				}
			}
		}
		cfgPath := filepath.Join(profile, ".codex", "config.toml")
		if fileExists(cfgPath) {
			if b, rerr := os.ReadFile(cfgPath); rerr == nil {
				text := string(b)
				removedAny := false
				for _, block := range []string{m.ConfigBlock, m.MarketBlock} {
					if block == "" {
						continue
					}
					if idx := strings.Index(text, block); idx >= 0 {
						text = text[:idx] + text[idx+len(block):]
						removedAny = true
					}
				}
				if removedAny {
					text = strings.TrimRight(text, "\n")
					if text != "" {
						text += "\n"
					}
				}
				if strings.TrimSpace(text) == "" && m.ConfigCreated {
					if !dryRun {
						_ = os.Remove(cfgPath)
					}
					removed = append(removed, mustRel(profile, cfgPath))
					actions = append(actions, map[string]any{"action": "remove", "path": mustRel(profile, cfgPath)})
				} else if removedAny {
					if !dryRun {
						_ = store.WriteFileAtomic(cfgPath, []byte(text), 0o644)
					}
					actions = append(actions, map[string]any{"action": "update", "path": mustRel(profile, cfgPath)})
				}
			}
		}
	}
	// Remove empty directories left behind (deepest first), never the profile.
	dirs := map[string]bool{}
	for rel := range m.OwnedFiles {
		dir := filepath.Dir(filepath.Join(profile, filepath.FromSlash(rel)))
		for dir != profile && strings.HasPrefix(dir, profile) {
			dirs[dir] = true
			dir = filepath.Dir(dir)
		}
	}
	var dirList []string
	for d := range dirs {
		dirList = append(dirList, d)
	}
	sort.Slice(dirList, func(i, j int) bool { return len(dirList[i]) > len(dirList[j]) })
	if !dryRun {
		for _, d := range dirList {
			if entries, err := os.ReadDir(d); err == nil && len(entries) == 0 {
				_ = os.Remove(d)
			}
		}
		_ = os.Remove(manifestPath(profile))
	}
	sort.Strings(removed)
	sort.Strings(kept)
	res := map[string]any{"v": model.APIVersion, "ok": true, "client": client, "profile": profile, "dry_run": dryRun, "removed": removed, "kept_modified": kept, "actions": actions, "project_memory": "untouched"}
	if c.jsonOut {
		writeJSON(stdout, res)
	} else {
		fmt.Fprintf(stdout, "uninstalled %s adapter from %s (dry_run=%v)\n", client, profile, dryRun)
		for _, r := range removed {
			fmt.Fprintln(stdout, "  removed "+r)
		}
		for _, k := range kept {
			fmt.Fprintln(stdout, "  kept modified file "+k)
		}
		fmt.Fprintln(stdout, "project .ai memory was not touched")
	}
	return ExitOK
}
