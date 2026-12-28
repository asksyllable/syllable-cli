package cmd

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

// ---------------------------------------------------------------------------
// Config types (setup-local)
// ---------------------------------------------------------------------------

// Each Extra holds the settings the page doesn't show, such as a default
// output format or a misplaced block, so saving writes them back instead of
// dropping them. They are never sent to the browser or read from it.
//
// Each From is the name an entry had when the page loaded, so renaming it keeps
// its key and settings. A new entry has none. Version says which save the page
// was loaded from.

type setupConfig struct {
	DefaultOrg   string                 `yaml:"default_org,omitempty"   json:"default_org"`
	DefaultEnv   string                 `yaml:"default_env,omitempty"   json:"default_env"`
	Email        string                 `yaml:"email,omitempty"         json:"email"`
	Environments map[string]setupEnv    `yaml:"environments,omitempty"  json:"environments"`
	Orgs         map[string]setupOrg    `yaml:"orgs,omitempty"          json:"orgs"`
	Extra        map[string]interface{} `yaml:",inline"                 json:"-"`
	Version      int                    `yaml:"-"                       json:"version"`
}

type setupEnv struct {
	BaseURL string                 `yaml:"base_url,omitempty" json:"base_url"`
	Extra   map[string]interface{} `yaml:",inline"            json:"-"`
	From    string                 `yaml:"-"                  json:"from"`
}

// Aliases are other names --org accepts. APIKey is the key for every
// environment that has none of its own in Envs.
type setupOrg struct {
	Aliases []string               `yaml:"aliases,omitempty" json:"aliases"`
	APIKey  string                 `yaml:"api_key,omitempty" json:"api_key"`
	Envs    map[string]setupOrgEnv `yaml:"envs,omitempty"    json:"envs"`
	Extra   map[string]interface{} `yaml:",inline"           json:"-"`
	From    string                 `yaml:"-"                 json:"from"`
}

type setupOrgEnv struct {
	APIKey string                 `yaml:"api_key" json:"api_key"`
	Extra  map[string]interface{} `yaml:",inline" json:"-"`
	From   string                 `yaml:"-"       json:"from"`
}

const setupKeyPlaceholder = "__existing__"

// ---------------------------------------------------------------------------
// Command
// ---------------------------------------------------------------------------

func setupCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "setup",
		Short:   "Configure orgs, API keys, and environments",
		Long:    "Opens a browser-based UI to configure ~/.syllable/config.yaml.\nExisting API keys are never sent to the browser.\nIf the file can't be read, setup stops and leaves it unchanged.",
		Example: `  syllable setup`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfgPath, err := setupConfigFilePath()
			if err != nil {
				return fmt.Errorf("cannot determine config path: %w", err)
			}

			session, err := openSetupSession(cfgPath)
			if err != nil {
				return err
			}

			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				return fmt.Errorf("cannot start server: %w", err)
			}
			port := ln.Addr().(*net.TCPAddr).Port
			url := fmt.Sprintf("http://127.0.0.1:%d", port)
			expectedHost := fmt.Sprintf("127.0.0.1:%d", port)

			token, err := setupRandomToken()
			if err != nil {
				return fmt.Errorf("cannot generate session token: %w", err)
			}

			mux := http.NewServeMux()
			srv := &http.Server{Handler: mux}
			done := make(chan struct{})
			// exitOnce ensures the shutdown channel is closed at most once, even if
			// "Save & Exit" is double-clicked (#129).
			var exitOnce sync.Once

			mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
				cfgJSON, _ := json.Marshal(session.masked())
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				page := strings.ReplaceAll(setupHTMLPage, "%%INIT_CONFIG%%", string(cfgJSON))
				page = strings.ReplaceAll(page, "%%CSRF_TOKEN%%", token)
				fmt.Fprint(w, page)
			})

			mux.HandleFunc("/save", func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					http.Error(w, "method not allowed", 405)
					return
				}
				// Reject cross-origin / DNS-rebinding / token-less requests so a
				// malicious page in the user's browser can't poison the config (#123).
				if err := setupGuardRequest(r, token, expectedHost); err != nil {
					http.Error(w, err.Error(), http.StatusForbidden)
					return
				}

				var incoming setupConfig
				if err := json.NewDecoder(r.Body).Decode(&incoming); err != nil {
					http.Error(w, "bad request", 400)
					return
				}

				if status, err := session.save(&incoming); err != nil {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(status)
					json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
					return
				}

				exit := r.URL.Query().Get("exit") == "true"
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]interface{}{"path": cfgPath, "config": session.masked()})
				if exit {
					exitOnce.Do(func() {
						go func() {
							time.Sleep(500 * time.Millisecond)
							close(done)
						}()
					})
				}
			})

			fmt.Printf("Opening Syllable CLI Setup at %s\n", url)
			fmt.Println("Press Ctrl+C to cancel.")

			go setupOpenBrowser(url)
			go func() {
				if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
					fmt.Fprintf(os.Stderr, "server error: %v\n", err)
				}
			}()

			// Don't let the loopback server linger unattended if the user closes
			// the tab or walks away — bound its lifetime (#127).
			idleTimedOut := false
			idleTimer := time.AfterFunc(15*time.Minute, func() {
				exitOnce.Do(func() {
					idleTimedOut = true
					close(done)
				})
			})
			defer idleTimer.Stop()

			<-done
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			srv.Shutdown(ctx)
			if idleTimedOut {
				fmt.Fprintln(os.Stderr, "\nSetup closed after 15 minutes with no save.")
			} else {
				fmt.Printf("\nConfig saved to %s\n", cfgPath)
			}
			return nil
		},
	}
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// setupRandomToken returns a cryptographically random hex token used as a
// per-session CSRF secret for the local config server (#123).
func setupRandomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// setupGuardRequest defends the local config server's mutating endpoint against
// cross-origin abuse and DNS rebinding (#123). It requires:
//   - the per-session CSRF token (a cross-origin page can't read it, and sending
//     the custom header forces a CORS preflight the server never approves),
//   - a loopback Host header (a rebound DNS name would carry a different Host),
//   - a matching Origin when the browser supplies one.
func setupGuardRequest(r *http.Request, token, expectedHost string) error {
	if r.Host != expectedHost {
		return fmt.Errorf("unexpected Host header %q", r.Host)
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+expectedHost {
		return fmt.Errorf("cross-origin request rejected")
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Syllable-CSRF")), []byte(token)) != 1 {
		return fmt.Errorf("missing or invalid CSRF token")
	}
	return nil
}

func setupConfigFilePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".syllable", "config.yaml"), nil
}

// setupSession is one run of the setup page: the config file as it was last
// read or written, and what it contains.
type setupSession struct {
	path    string
	mu      sync.Mutex // serializes saves, so concurrent submits can't race (#129)
	onDisk  []byte
	config  *setupConfig
	version int // goes up with each save
}

// openSetupSession reads the config the page starts from. A missing file is a
// normal first run. Any other problem stops setup: the page would open without
// the orgs and keys it couldn't read, and saving it would erase them.
func openSetupSession(path string) (*setupSession, error) {
	data, err := setupReadFile(path)
	if err != nil {
		return nil, setupUnreadableError(path, err)
	}
	cfg, err := setupParseConfig(data)
	if err != nil {
		return nil, setupUnreadableError(path, err)
	}
	return &setupSession{path: path, onDisk: data, config: cfg, version: 1}, nil
}

// masked is the config as the browser may see it, without API keys.
func (s *setupSession) masked() *setupConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	masked := setupMaskKeys(s.config)
	masked.Version = s.version
	return masked
}

// save writes the page's config, with the real key back in place of each
// placeholder. On an error it leaves the file as it was and returns the HTTP
// status to answer with.
func (s *setupSession) save(incoming *setupConfig) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// The page only knows the config it loaded. After another save, from a second
	// tab or a second click, saving this one would undo that or mix up its keys.
	// Another program may have changed the file too.
	current, err := setupReadFile(s.path)
	if err != nil {
		return http.StatusInternalServerError, err
	}
	if incoming.Version != s.version || !bytes.Equal(current, s.onDisk) {
		return http.StatusConflict, errors.New("the settings changed after this page opened, so nothing was saved. Close this tab and run `syllable setup` again")
	}
	merged, err := setupMergeKeys(incoming, s.config)
	if err != nil {
		return http.StatusBadRequest, err
	}
	if err := setupTidyNames(merged); err != nil {
		return http.StatusBadRequest, err
	}
	data, err := yaml.Marshal(merged)
	if err != nil {
		return http.StatusInternalServerError, err
	}
	if err := setupWriteFile(s.path, data); err != nil {
		return http.StatusInternalServerError, err
	}
	s.onDisk, s.config = data, merged
	s.version++
	return http.StatusOK, nil
}

// setupReadFile returns nil for a file that doesn't exist.
func setupReadFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	return data, err
}

func setupParseConfig(data []byte) (*setupConfig, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	setupLowerSettings(&doc)
	cfg := &setupConfig{}
	if err := doc.Decode(cfg); err != nil {
		return nil, err
	}
	if cfg.Environments == nil {
		cfg.Environments = map[string]setupEnv{}
	}
	if cfg.Orgs == nil {
		cfg.Orgs = map[string]setupOrg{}
	}
	for name, org := range cfg.Orgs {
		if org.Envs == nil {
			org.Envs = map[string]setupOrgEnv{}
		}
		cfg.Orgs[name] = org
	}
	return cfg, nil
}

var setupSettings = []string{"default_org", "default_env", "email", "environments", "base_url", "orgs", "aliases", "envs", "api_key"}

// setupLowerSettings lowercases the names of the settings the page shows. The
// rest of the CLI ignores capitals in them, so without this the page would show
// an "API_KEY" as missing and save a second one beside it.
func setupLowerSettings(n *yaml.Node) {
	for i, child := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 0 {
			if name := strings.ToLower(child.Value); slices.Contains(setupSettings, name) {
				child.Value = name
			}
		}
		setupLowerSettings(child)
	}
}

func setupUnreadableError(path string, err error) error {
	return fmt.Errorf("couldn't read %s, so setup stopped and left it unchanged: %s. Fix the file and run `syllable setup` again, or rename it to start over", path, setupReadProblem(err))
}

// setupReadProblem says what is wrong with a config file. A type error from the
// YAML parser quotes part of the offending value, which can be an API key, so
// only its line number is kept.
func setupReadProblem(err error) string {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err.Error()
	}
	var typeErr *yaml.TypeError
	if !errors.As(err, &typeErr) {
		return strings.TrimPrefix(err.Error(), "yaml: ")
	}
	problems := make([]string, len(typeErr.Errors))
	for i, problem := range typeErr.Errors {
		problems[i] = strings.Replace(problem, "mapping key ", "", 1)
		if !strings.Contains(problem, "already defined at line") {
			line, _, _ := strings.Cut(problem, ":")
			problems[i] = line + " isn't in the layout the CLI expects"
		}
	}
	return strings.Join(problems, "; ")
}

// setupWriteFile replaces the config in one step, so a crash or a full disk
// can't leave half a file behind. Only the user can read it.
func setupWriteFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target // a symlinked config stays a symlink
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // does nothing once the file is renamed
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func setupMaskKeys(cfg *setupConfig) *setupConfig {
	out := &setupConfig{
		DefaultOrg:   cfg.DefaultOrg,
		DefaultEnv:   cfg.DefaultEnv,
		Email:        cfg.Email,
		Environments: map[string]setupEnv{},
		Orgs:         map[string]setupOrg{},
	}
	for name, env := range cfg.Environments {
		out.Environments[name] = setupEnv{BaseURL: env.BaseURL, From: name}
	}
	for name, org := range cfg.Orgs {
		masked := setupOrg{
			Aliases: org.Aliases,
			APIKey:  setupMaskKey(org.APIKey),
			Envs:    map[string]setupOrgEnv{},
			From:    name,
		}
		for env, e := range org.Envs {
			masked.Envs[env] = setupOrgEnv{APIKey: setupMaskKey(e.APIKey), From: env}
		}
		out.Orgs[name] = masked
	}
	return out
}

func setupMaskKey(k string) string {
	if k == "" {
		return ""
	}
	return setupKeyPlaceholder
}

// setupMergeKeys substitutes the real stored key for each "__existing__"
// placeholder the browser holds, by the name the entry had when the page loaded.
// If a placeholder can't be resolved, it returns an error rather than writing an
// empty key, so the real key is never silently wiped and the on-disk config is
// left untouched (#130).
//
// It also restores the settings the page doesn't show. That includes a custom
// address for prod, which the page shows but can't change.
func setupMergeKeys(incoming *setupConfig, stored *setupConfig) (*setupConfig, error) {
	incoming.Extra = stored.Extra
	for name, org := range incoming.Orgs {
		s := stored.Orgs[org.From]
		org.Extra = s.Extra
		if org.APIKey == setupKeyPlaceholder {
			if s.APIKey == "" {
				return nil, fmt.Errorf("the API key for org %q couldn't be carried over. Enter the key again before saving", name)
			}
			org.APIKey = s.APIKey
		}
		for env, e := range org.Envs {
			se := s.Envs[e.From]
			e.Extra = se.Extra
			if e.APIKey == setupKeyPlaceholder {
				if se.APIKey == "" {
					return nil, fmt.Errorf("the API key for org %q environment %q couldn't be carried over. Enter the key again before saving", name, env)
				}
				e.APIKey = se.APIKey
			}
			org.Envs[env] = e
		}
		if len(org.Envs) == 0 {
			org.Envs = nil
		}
		incoming.Orgs[name] = org
	}
	for name, env := range incoming.Environments {
		env.Extra = stored.Environments[env.From].Extra
		incoming.Environments[name] = env
	}
	if prod, ok := stored.Environments["prod"]; ok {
		if incoming.Environments == nil {
			incoming.Environments = map[string]setupEnv{}
		}
		incoming.Environments["prod"] = prod
	}
	if len(incoming.Environments) == 0 {
		incoming.Environments = nil
	}
	return incoming, nil
}

// setupTidyNames lowercases org names, because --org ignores capitals, and
// cleans up their other names. It refuses a name that could mean two orgs: one
// would replace the other, or --org couldn't tell which to use.
func setupTidyNames(cfg *setupConfig) error {
	cfg.DefaultOrg = strings.ToLower(cfg.DefaultOrg)
	orgs := make(map[string]setupOrg, len(cfg.Orgs))
	usedBy := map[string]string{}
	for name, org := range cfg.Orgs {
		name = strings.ToLower(strings.TrimSpace(name))
		if _, taken := orgs[name]; taken {
			return fmt.Errorf("two orgs are named %q (capital letters don't count). Rename one of them", name)
		}
		orgs[name], usedBy[name] = org, name
	}
	for _, name := range slices.Sorted(maps.Keys(orgs)) {
		org := orgs[name]
		var aliases []string
		for _, alias := range org.Aliases {
			alias = strings.ToLower(strings.TrimSpace(alias))
			other, used := usedBy[alias]
			if alias == "" || other == name {
				continue // blank, listed twice, or the org's own name
			}
			if used {
				return fmt.Errorf("%q can't be another name for org %q, because org %q already uses it", alias, name, other)
			}
			usedBy[alias] = name
			aliases = append(aliases, alias)
		}
		org.Aliases = aliases
		orgs[name] = org
	}
	cfg.Orgs = orgs
	return nil
}

func setupOpenBrowser(url string) {
	time.Sleep(300 * time.Millisecond)
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "linux":
		cmd = exec.Command("xdg-open", url)
	default:
		cmd = exec.Command("cmd", "/c", "start", url)
	}
	_ = cmd.Start()
}

// ---------------------------------------------------------------------------
// Embedded UI  (%%INIT_CONFIG%% is replaced with JSON-encoded masked config)
// ---------------------------------------------------------------------------

const setupHTMLPage = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>Syllable CLI Setup</title>
<style>
*, *::before, *::after { box-sizing: border-box; margin: 0; padding: 0; }
:root {
  --bg: #0f1117; --surface: #1a1d27; --surface2: #22263a; --border: #2e3350;
  --accent: #00c896; --text: #e8eaf0; --muted: #8890a8; --danger: #ff5f6d;
  --warn: #f5a623; --radius: 10px;
  --font: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
}
body { background: var(--bg); color: var(--text); font-family: var(--font); font-size: 14px; min-height: 100vh; padding: 40px 20px 100px; }
.container { max-width: 720px; margin: 0 auto; }
header { margin-bottom: 36px; }
header h1 { font-size: 22px; font-weight: 600; color: var(--accent); letter-spacing: -0.3px; }
header p { color: var(--muted); margin-top: 6px; font-size: 13px; }
section { background: var(--surface); border: 1px solid var(--border); border-radius: var(--radius); padding: 24px; margin-bottom: 20px; }
section h2 { font-size: 12px; font-weight: 600; text-transform: uppercase; letter-spacing: 0.8px; color: var(--muted); margin-bottom: 18px; }
.field { margin-bottom: 0; }
.field label { display: block; font-size: 12px; color: var(--muted); margin-bottom: 5px; }
.field input, .field select {
  width: 100%; padding: 9px 12px; background: var(--surface2);
  border: 1px solid var(--border); border-radius: 6px; color: var(--text);
  font-size: 14px; font-family: var(--font); outline: none; transition: border-color .15s;
}
.field input:focus, .field select:focus { border-color: var(--accent); }
.field select option { background: var(--surface2); }
.pw-wrap { position: relative; }
.pw-wrap input { padding-right: 40px; }
.pw-toggle { position: absolute; right: 10px; top: 50%; transform: translateY(-50%); background: none; border: none; cursor: pointer; color: var(--muted); font-size: 15px; padding: 2px; }
.pw-toggle:hover { color: var(--text); }
.key-set { font-size: 11px; color: var(--warn); margin-top: 4px; }
.row2 { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }
.btn { display: inline-flex; align-items: center; gap: 6px; padding: 8px 16px; border-radius: 6px; font-size: 13px; font-weight: 500; cursor: pointer; border: none; transition: opacity .15s; font-family: var(--font); }
.btn:hover { opacity: .85; }
.btn-primary { background: var(--accent); color: #0f1117; }
.btn-ghost { background: none; color: var(--muted); border: 1px solid var(--border); margin-top: 10px; }
.btn-rm { background: none; color: var(--danger); border: none; cursor: pointer; font-size: 18px; line-height: 1; padding: 4px 6px; align-self: flex-end; margin-bottom: 2px; }
.btn-rm:hover { color: #ff8a90; }
.org-card { background: var(--surface2); border: 1px solid var(--border); border-radius: 8px; padding: 16px; margin-bottom: 12px; }
.org-header { display: flex; align-items: flex-end; gap: 10px; margin-bottom: 14px; }
.org-header .field { margin: 0; flex: 1; }
.tabs { display: flex; gap: 4px; margin-bottom: 14px; }
.tab { padding: 5px 12px; border-radius: 5px; font-size: 12px; font-weight: 500; cursor: pointer; border: 1px solid var(--border); background: none; color: var(--muted); transition: all .15s; font-family: var(--font); }
.tab.active { background: var(--accent); color: #0f1117; border-color: var(--accent); }
.envkey-row { display: grid; grid-template-columns: 160px 1fr auto; gap: 10px; align-items: flex-end; margin-bottom: 10px; }
.badge { display: inline-block; padding: 2px 8px; border-radius: 4px; font-size: 11px; font-weight: 600; background: var(--surface2); color: var(--muted); border: 1px solid var(--border); margin-right: 4px; }
.hint { font-size: 12px; color: var(--muted); margin-top: 4px; }
.footer { position: fixed; bottom: 0; left: 0; right: 0; padding: 16px 20px; background: var(--bg); border-top: 1px solid var(--border); }
.footer-inner { max-width: 720px; margin: 0 auto; display: flex; align-items: center; justify-content: space-between; }
.btn-save { padding: 11px 28px; font-size: 15px; }
.toast { position: fixed; bottom: 80px; left: 50%; transform: translateX(-50%); background: var(--accent); color: #0f1117; padding: 12px 24px; border-radius: 8px; font-weight: 600; font-size: 14px; opacity: 0; transition: opacity .3s; pointer-events: none; white-space: nowrap; }
.toast.show { opacity: 1; }
.empty-state { color: var(--muted); font-size: 13px; margin-bottom: 12px; }
input.input-warn { border-color: var(--warn) !important; }
input.input-warn:focus { border-color: var(--warn) !important; }
</style>
</head>
<body>
<div class="container">
  <header>
    <h1>Syllable CLI Setup</h1>
    <p>Configures <code>~/.syllable/config.yaml</code> &nbsp;&middot;&nbsp; Existing keys are never sent to the browser &mdash; leave blank to keep them.</p>
  </header>

  <section>
    <h2>Environments</h2>
    <p class="hint" style="margin-bottom:16px">Production is always available. Add entries here only for alternate environments.</p>
    <div id="envs-list"></div>
    <button class="btn btn-ghost" onclick="addEnvRow()">+ Add environment</button>
  </section>

  <section>
    <h2>Organizations</h2>
    <p class="hint" style="margin-bottom:16px">Other names are optional. Each one works with <code>--org</code>, like a nickname. Separate them with commas.</p>
    <div id="orgs-list"></div>
    <button class="btn btn-ghost" onclick="addOrg()">+ Add org</button>
  </section>

  <section>
    <h2>Defaults</h2>
    <div class="row2">
      <div class="field">
        <label>Default org</label>
        <select id="default-org" onchange="state.default_org = this.value"></select>
      </div>
      <div class="field">
        <label>Default environment</label>
        <input id="default-env" type="text" placeholder="(none)" />
      </div>
    </div>
    <div style="margin-top:12px">
      <div class="field">
        <label>Your email address</label>
        <input id="user-email" type="email" placeholder="you@example.com" autocomplete="off" />
        <div class="hint" style="margin-top:4px">Used by <code>syllable users me</code> to look up your account.</div>
      </div>
    </div>
  </section>
</div>

<div class="footer">
  <div class="footer-inner" id="footer-inner">
    <span class="hint">Unsaved changes are lost if you close the tab.</span>
    <div style="display:flex;gap:10px">
      <button class="btn btn-ghost btn-save" onclick="save(false)">Save &amp; Continue</button>
      <button class="btn btn-primary btn-save" onclick="save(true)">Save &amp; Exit</button>
    </div>
  </div>
</div>
<div class="toast" id="toast"></div>

<script>
var EXISTING = '__existing__';
var CSRF = '%%CSRF_TOKEN%%';
var state;
var saving = false;

// The page then loads what was saved, so an edit made during a save would be lost.
function setSaving(on) { saving = document.body.inert = on; }

// load shows a config from the server: the saved one when the page opens, and
// what was written after each save.
function load(config) {
  state = config;
  if (!state.environments) state.environments = {};
  if (!state.environments.prod) state.environments.prod = {}; // always there, so its name is taken
  if (!state.orgs) state.orgs = {};
  if (!state.default_env) state.default_env = '';
  Object.keys(state.orgs).forEach(function(n) {
    if (!state.orgs[n].envs) state.orgs[n].envs = {};
  });
  state.default_org = findOrg(state.default_org) || '';
  render();
}

// findOrg returns the name of the org that --org would pick for a name.
function findOrg(name) {
  var is = function(n) { return n.trim().toLowerCase() === name.toLowerCase(); };
  var orgs = Object.keys(state.orgs);
  return orgs.find(is) || orgs.find(function(n) { return (state.orgs[n].aliases || []).some(is); });
}

function render() { renderEnvs(); renderOrgs(); renderDefaults(); }

function mk(tag, cls) {
  var e = document.createElement(tag);
  if (cls) e.className = cls;
  return e;
}

function inp(type, value, placeholder) {
  var i = mk('input');
  i.type = type; i.value = value || ''; i.placeholder = placeholder || '';
  i.autocomplete = 'off';
  return i;
}

function labeled(labelText, child) {
  var wrap = mk('div', 'field');
  var lbl = mk('label'); lbl.textContent = labelText;
  wrap.appendChild(lbl); wrap.appendChild(child);
  return wrap;
}

function pwField(labelText, storedValue) {
  var hasExisting = storedValue === EXISTING;
  var i = inp('password', hasExisting ? '' : (storedValue || ''), hasExisting ? 'Leave blank to keep existing key' : 'Enter API key\u2026');

  var toggle = mk('button', 'pw-toggle'); toggle.type = 'button'; toggle.textContent = '\uD83D\uDC41';
  toggle.onclick = function() {
    i.type = i.type === 'password' ? 'text' : 'password';
    toggle.textContent = i.type === 'password' ? '\uD83D\uDC41' : '\uD83D\uDE48';
  };
  var wrap = mk('div', 'pw-wrap');
  wrap.appendChild(i); wrap.appendChild(toggle);

  var field = labeled(labelText, wrap);

  if (hasExisting) {
    var note = mk('div', 'key-set');
    note.textContent = '\u2713 Key configured \u2014 leave blank to keep it';
    field.appendChild(note);
  }

  i._getValue = function() {
    var v = i.value.trim();
    if (v === '') return hasExisting ? EXISTING : '';
    return v;
  };

  return field;
}

function warnIfEmpty(input) {
  var check = function() {
    var v = input.value.trim();
    input.classList.toggle('input-warn', v === '');
  };
  check();
  input.addEventListener('input', check);
  input.addEventListener('change', check);
}

// inUse reports whether map has an entry with this name, not counting except.
function inUse(map, name, except) {
  return Object.keys(map).some(function(k) { return k !== except && k.toLowerCase() === name.toLowerCase(); });
}

// freeName numbers a new entry, skipping names in use so it can't replace one.
function freeName(map, prefix) {
  var i = 1;
  while (inUse(map, prefix + i)) i++;
  return prefix + i;
}

// renameKey gives map[old] the name typed into input and returns its name now.
// It refuses a name that is already in use, because taking it over would erase
// that entry and its API keys.
function renameKey(map, old, input) {
  var n = input.value.trim();
  if (!n || n === old) return old;
  if (inUse(map, n, old)) {
    input.value = old;
    alert('"' + n + '" is already in use, so the name was not changed.');
    return old;
  }
  map[n] = map[old]; delete map[old];
  return n;
}

function rmBtn(onclick) {
  var b = mk('button', 'btn-rm'); b.title = 'Remove'; b.textContent = '\u00D7';
  b.onclick = onclick; return b;
}

function renderEnvs() {
  var list = document.getElementById('envs-list');
  list.innerHTML = '';

  // Always show locked production row
  var prodRow = mk('div');
  prodRow.style.cssText = 'display:grid;grid-template-columns:1fr 1fr auto;gap:10px;align-items:flex-end;margin-bottom:10px;opacity:0.6';
  var prodName = inp('text', 'prod', ''); prodName.disabled = true;
  var prodURL = inp('text', state.environments.prod.base_url || 'https://api.syllable.cloud', ''); prodURL.disabled = true;
  var prodLock = mk('span'); prodLock.style.cssText = 'padding:8px 6px;color:var(--muted);font-size:14px;align-self:flex-end'; prodLock.textContent = '\uD83D\uDD12';
  prodRow.appendChild(labeled('Name', prodName));
  prodRow.appendChild(labeled('Base URL', prodURL));
  prodRow.appendChild(prodLock);
  list.appendChild(prodRow);

  var keys = Object.keys(state.environments).filter(function(k) { return k !== 'prod'; });
  if (keys.length === 0) return;
  keys.forEach(function(name) {
    var env = state.environments[name];
    var saved = {name: name};

    var row = mk('div');
    row.style.cssText = 'display:grid;grid-template-columns:1fr 1fr auto;gap:10px;align-items:flex-end;margin-bottom:10px';

    var nameInp = inp('text', name, 'name');
    nameInp.addEventListener('change', function() {
      saved.name = renameKey(state.environments, saved.name, nameInp);
    });

    var urlInp = inp('text', env.base_url, 'https://\u2026');
    urlInp.addEventListener('change', function() {
      state.environments[saved.name].base_url = urlInp.value.trim();
    });

    row.appendChild(labeled('Name', nameInp));
    row.appendChild(labeled('Base URL', urlInp));
    row.appendChild(rmBtn(function() { delete state.environments[saved.name]; renderEnvs(); }));
    list.appendChild(row);
  });
}

function addEnvRow() {
  state.environments[freeName(state.environments, 'custom-')] = {base_url: ''}; renderEnvs();
}

function renderOrgs() {
  var list = document.getElementById('orgs-list');
  list.innerHTML = '';
  var keys = Object.keys(state.orgs);
  if (keys.length === 0) {
    var e = mk('p', 'empty-state'); e.textContent = 'No orgs configured yet.';
    list.appendChild(e);
  } else {
    keys.forEach(function(name) { list.appendChild(buildOrgCard(name)); });
  }
  renderDefaultOrgSelect();
}

function buildOrgCard(orgName) {
  var saved = {name: orgName};

  var card = mk('div', 'org-card');

  var nameInp = inp('text', orgName, 'org-name');
  nameInp.addEventListener('change', function() {
    var old = saved.name;
    nameInp.value = nameInp.value.trim().toLowerCase();
    saved.name = renameKey(state.orgs, old, nameInp);
    if (state.default_org === old) state.default_org = saved.name;
    renderDefaultOrgSelect();
  });
  var otherInp = inp('text', (state.orgs[orgName].aliases || []).join(', '), 'optional');
  otherInp.addEventListener('change', function() {
    state.orgs[saved.name].aliases = otherInp.value.split(',');
  });
  var header = mk('div', 'org-header');
  header.appendChild(labeled('Org name', nameInp));
  header.appendChild(labeled('Other names', otherInp));
  header.appendChild(rmBtn(function() {
    delete state.orgs[saved.name];
    if (state.default_org === saved.name) state.default_org = '';
    renderOrgs();
  }));
  card.appendChild(header);

  var body = mk('div');
  body.id = 'org-body-' + orgName;
  buildEnvKeyRows(body, saved);
  card.appendChild(body);
  return card;
}

function buildEnvKeyRows(container, saved) {
  container.innerHTML = '';
  var org = state.orgs[saved.name];
  var envs = org.envs || {};

  // An org can have one key for every environment without a key of its own.
  // It has no name to edit, so its row shows what it covers.
  if (org.api_key) {
    var sharedRow = mk('div', 'envkey-row');
    var covers = Object.keys(envs).length ? 'all others' : 'all';
    var coversInp = inp('text', covers, ''); coversInp.disabled = true;
    var sharedField = pwField('API key', org.api_key);
    var sharedInp = sharedField.querySelector('input');
    sharedInp.addEventListener('change', function() {
      state.orgs[saved.name].api_key = sharedInp._getValue();
    });
    sharedRow.appendChild(labeled('Environment', coversInp));
    sharedRow.appendChild(sharedField);
    sharedRow.appendChild(rmBtn(function() { state.orgs[saved.name].api_key = ''; renderOrgs(); }));
    container.appendChild(sharedRow);
  }

  Object.keys(envs).forEach(function(envName) {
    var envSaved = {name: envName};
    var row = mk('div', 'envkey-row');

    var envInp = inp('text', envName, 'environment name');
    warnIfEmpty(envInp);
    envInp.addEventListener('change', function() {
      envSaved.name = renameKey(state.orgs[saved.name].envs, envSaved.name, envInp);
    });

    var kf = pwField('API key', envs[envName].api_key || '');
    var ki = kf.querySelector('input');
    if (envs[envName].api_key !== EXISTING) warnIfEmpty(ki);

    row.appendChild(labeled('Environment', envInp));
    row.appendChild(kf);
    row.appendChild(rmBtn(function() {
      delete state.orgs[saved.name].envs[envSaved.name]; renderOrgs();
    }));
    container.appendChild(row);

    ki.addEventListener('change', function() {
      var v = ki._getValue ? ki._getValue() : ki.value.trim();
      if (!state.orgs[saved.name].envs[envSaved.name]) state.orgs[saved.name].envs[envSaved.name] = {};
      state.orgs[saved.name].envs[envSaved.name].api_key = v;
    });
  });

  var addBtn = mk('button', 'btn btn-ghost');
  addBtn.style.marginTop = '6px'; addBtn.textContent = '+ Add environment';
  addBtn.onclick = function() { addOrgEnv(saved.name); };
  container.appendChild(addBtn);
}

function addOrg() {
  state.orgs[freeName(state.orgs, 'new-org-')] = {envs: {'prod': {api_key: ''}}}; renderOrgs();
}

function addOrgEnv(orgName) {
  var envs = state.orgs[orgName].envs;
  envs[freeName(envs, 'env-')] = {api_key: ''}; renderOrgs();
}

function renderDefaultOrgSelect() {
  var sel = document.getElementById('default-org');
  sel.innerHTML = '<option value="">-- none --</option>';
  Object.keys(state.orgs).forEach(function(n) {
    var opt = document.createElement('option');
    opt.value = n; opt.textContent = n;
    sel.appendChild(opt);
  });
  sel.value = state.default_org;
}

function renderDefaults() {
  renderDefaultOrgSelect();
  document.getElementById('default-env').value = state.default_env || '';
  document.getElementById('user-email').value = state.email || '';
}

function collectState() {
  // Env key inputs update state.orgs via their own change listeners;
  // nothing extra to collect here now that single-key mode is gone.
}

function validate() {
  var errors = [];
  Object.keys(state.orgs).forEach(function(orgName) {
    if (!orgName.trim()) { errors.push('An org is missing a name.'); return; }
    var envs = state.orgs[orgName].envs || {};
    Object.keys(envs).forEach(function(envName) {
      if (!envName.trim()) errors.push('Org "' + orgName + '": an environment is missing a name.');
      var key = envs[envName].api_key;
      if (!key || key.trim() === '') errors.push('Org "' + orgName + '", env "' + envName + '": API key is required.');
    });
  });
  return errors;
}

function save(exit) {
  if (saving) return; // a double-click must not save twice
  collectState();
  state.default_org = document.getElementById('default-org').value;
  state.default_env = document.getElementById('default-env').value;
  state.email = document.getElementById('user-email').value.trim();

  var errors = validate();
  if (errors.length > 0) { alert('Please fix the following before saving:\n\n' + errors.join('\n')); return; }

  // A new row left without an address is dropped. One from the file is kept,
  // because it can hold settings the page doesn't show.
  var envsClean = {};
  Object.keys(state.environments).forEach(function(k) {
    var env = state.environments[k];
    if (k !== 'prod' && (env.base_url || env.from)) envsClean[k] = env;
  });

  var orgsClean = {};
  Object.keys(state.orgs).forEach(function(n) {
    var org = state.orgs[n];
    orgsClean[n] = {from: org.from || '', aliases: org.aliases || [], api_key: org.api_key || '', envs: org.envs || {}};
  });

  var payload = {
    version: state.version,
    default_org: state.default_org,
    default_env: state.default_env,
    email: state.email || '',
    environments: envsClean,
    orgs: orgsClean
  };

  setSaving(true);
  fetch('/save?exit=' + (exit ? 'true' : 'false'), {
    method: 'POST',
    headers: {'Content-Type': 'application/json', 'X-Syllable-CSRF': CSRF},
    body: JSON.stringify(payload)
  })
  .then(function(r) { return r.json(); })
  .then(function(data) {
    if (data.error) { setSaving(false); alert('Error: ' + data.error); return; }
    if (exit) {
      // Setup is over. Not every browser lets a page close its own tab.
      document.getElementById('footer-inner').textContent = 'Saved. You can close this tab.';
      setTimeout(function() { window.close(); }, 1200);
      return;
    }
    setSaving(false);
    load(data.config);
    showToast('Saved to ' + data.path);
  })
  .catch(function(e) { setSaving(false); alert('Save failed: ' + e); });
}

function showToast(msg) {
  var t = document.getElementById('toast');
  t.textContent = msg; t.classList.add('show');
  setTimeout(function() { t.classList.remove('show'); }, 3000);
}

load(%%INIT_CONFIG%%);
</script>
</body>
</html>`
