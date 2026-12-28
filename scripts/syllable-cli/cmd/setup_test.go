package cmd

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// setupTestConfig writes a config into a throwaway home folder and returns its path.
func setupTestConfig(t *testing.T, content string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	path := filepath.Join(home, ".syllable", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// setupPagePayload is what the page posts when the user saves without changing
// anything: the config it was given, without prod's address, which it can't
// change.
func setupPagePayload(t *testing.T, s *setupSession) *setupConfig {
	t.Helper()
	data, err := json.Marshal(s.masked())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "FAKE") {
		t.Fatalf("a key or a hidden setting was sent to the browser: %s", data)
	}
	payload := &setupConfig{}
	if err := json.Unmarshal(data, payload); err != nil {
		t.Fatal(err)
	}
	delete(payload.Environments, "prod")
	return payload
}

func setupReadYAML(t *testing.T, path string) map[string]interface{} {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]interface{}{}
	if err := yaml.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// A config setup can't read must stop it. It used to open as an empty page, and
// saving that page erased every key.
func TestSetupStopsOnUnreadableConfig(t *testing.T) {
	cases := map[string]struct{ content, want string }{
		"bad indentation":        {"orgs:\n  acme:\n    api_key: FAKE-key-1\n   globex:\n    api_key: FAKE-key-2\n", "line "},
		"tab indentation":        {"orgs:\n\tacme:\n\t\tapi_key: FAKE-key-1\n", "line "},
		"key in place of an org": {"orgs:\n  acme: FAKE-key-1\n", "line 2 isn't in the layout"},
		"orgs as a list":         {"orgs:\n  - acme\n", "line 2 isn't in the layout"},
		"key also in capitals":   {"orgs:\n  acme:\n    api_key: FAKE-key-1\n    API_KEY: FAKE-key-2\n", `line 4: "api_key" already defined at line 3`},
		"same org twice":         {"orgs:\n  acme:\n    api_key: FAKE-key-1\n  acme:\n    api_key: FAKE-key-2\n", `"acme" already defined at line 2`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			path := setupTestConfig(t, tc.content)
			cmd := setupCmd()
			result := make(chan error, 1)
			go func() { result <- cmd.RunE(cmd, nil) }()

			var err error
			select {
			case err = <-result:
			case <-time.After(5 * time.Second):
				t.Fatal("setup opened its page for a config it couldn't read")
			}
			if err == nil {
				t.Fatal("setup accepted a config it couldn't read")
			}
			if !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error should name the file and %q, got: %v", tc.want, err)
			}
			if strings.Contains(err.Error(), "FAKE") {
				t.Errorf("error repeats part of an API key: %v", err)
			}
			if after, _ := os.ReadFile(path); string(after) != tc.content {
				t.Errorf("the config changed:\n%s", after)
			}
		})
	}

	t.Run("no permission", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("file permissions don't apply")
		}
		path := setupTestConfig(t, "orgs: {}\n")
		if err := os.Chmod(path, 0000); err != nil {
			t.Fatal(err)
		}
		if _, err := openSetupSession(path); err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("want a permission error, got: %v", err)
		}
	})
}

// Opening the page and saving it unchanged must give back everything that was
// in the file, including what the page doesn't show.
func TestSetupSaveKeepsEveryKeyAndSetting(t *testing.T) {
	path := setupTestConfig(t, `
default_org: acme
default_env: prod
output: json
orgs:
  acme:
    aliases: [ac, acme-health]
    api_key: FAKE-shared-key
    note: FAKE-org-note
    envs:
      staging:
        api_key: FAKE-staging-key
        note: FAKE-env-note
  only-shared:
    api_key: FAKE-only-key
  Globex:
    envs:
      prod:
        api_key: FAKE-globex-key
environments:
  prod:
    base_url: https://api.eu.example.com
  staging:
    base_url: https://staging.example.com
    note: FAKE-url-note
  no-address:
    api_key: FAKE-misplaced-key
misplaced:
  envs:
    prod:
      api_key: FAKE-misplaced-key
`)
	want := setupReadYAML(t, path)
	orgs := want["orgs"].(map[string]interface{})
	orgs["globex"] = orgs["Globex"]
	delete(orgs, "Globex")

	session, err := openSetupSession(path)
	if err != nil {
		t.Fatal(err)
	}
	// Twice, because "Save & Continue" leaves the page open.
	for i := 1; i <= 2; i++ {
		if _, err := session.save(setupPagePayload(t, session)); err != nil {
			t.Fatalf("save %d: %v", i, err)
		}
		if got := setupReadYAML(t, path); !reflect.DeepEqual(got, want) {
			t.Fatalf("save %d changed the config\n got: %v\nwant: %v", i, got, want)
		}
	}
}

func TestSetupSaveAppliesEdits(t *testing.T) {
	path := setupTestConfig(t, `
orgs:
  acme:
    api_key: FAKE-shared-key
    envs:
      prod: {api_key: FAKE-prod-key}
  globex:
    api_key: FAKE-globex-key
`)
	session, err := openSetupSession(path)
	if err != nil {
		t.Fatal(err)
	}
	payload := setupPagePayload(t, session)
	acme := payload.Orgs["acme"]
	acme.APIKey = "" // the user removed the shared key
	acme.Envs["prod"] = setupOrgEnv{APIKey: "FAKE-new-key"}
	payload.Orgs["acme"] = acme
	delete(payload.Orgs, "globex")
	if _, err := session.save(payload); err != nil {
		t.Fatal(err)
	}
	want := map[string]interface{}{"orgs": map[string]interface{}{
		"acme": map[string]interface{}{"envs": map[string]interface{}{
			"prod": map[string]interface{}{"api_key": "FAKE-new-key"},
		}},
	}}
	if got := setupReadYAML(t, path); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// Two orgs that differ only by case become one name when saved, so one key
// would be lost. Refuse instead of guessing which one to keep.
func TestSetupSaveRefusesOrgsThatDifferOnlyByCase(t *testing.T) {
	for _, other := range []string{"ACME", "acme"} {
		content := "orgs:\n  Acme: {api_key: FAKE-key-1}\n  " + other + ": {api_key: FAKE-key-2}\n"
		path := setupTestConfig(t, content)
		session, err := openSetupSession(path)
		if err != nil {
			t.Fatal(err)
		}
		if status, err := session.save(setupPagePayload(t, session)); err == nil || status != http.StatusBadRequest {
			t.Errorf("Acme and %s: want a refusal, got status %d, err %v", other, status, err)
		}
		if after, _ := os.ReadFile(path); string(after) != content {
			t.Errorf("Acme and %s: the config changed:\n%s", other, after)
		}
	}
}

// Taking over a name that is in use would erase the other entry and its keys.
func TestSetupPageRefusesNamesInUse(t *testing.T) {
	if got := strings.Count(setupHTMLPage, "= renameKey("); got != 3 {
		t.Errorf("%d of the page's 3 name fields check for a name in use", got)
	}
}

func TestSetupSaveRefusesWhenTheFileChanged(t *testing.T) {
	path := setupTestConfig(t, "orgs:\n  acme: {api_key: FAKE-key-1}\n")
	first, err := openSetupSession(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := openSetupSession(path)
	if err != nil {
		t.Fatal(err)
	}

	payload := setupPagePayload(t, second)
	payload.Orgs["globex"] = setupOrg{APIKey: "FAKE-key-2"}
	if _, err := second.save(payload); err != nil {
		t.Fatal(err)
	}
	saved := setupReadYAML(t, path)

	status, err := first.save(setupPagePayload(t, first))
	if err == nil || status != http.StatusConflict {
		t.Fatalf("saving over another window's change should be refused, got status %d, err %v", status, err)
	}
	if got := setupReadYAML(t, path); !reflect.DeepEqual(got, saved) {
		t.Errorf("the other window's change was lost: %v", got)
	}
}

func TestSetupFirstRunCreatesAPrivateConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".syllable", "config.yaml")
	session, err := openSetupSession(path)
	if err != nil {
		t.Fatalf("a missing config is a normal first run: %v", err)
	}
	payload := setupPagePayload(t, session)
	payload.Orgs["acme"] = setupOrg{APIKey: "FAKE-key"}
	if _, err := session.save(payload); err != nil {
		t.Fatal(err)
	}
	if got := setupReadYAML(t, path)["orgs"]; got == nil {
		t.Error("the org wasn't saved")
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("setup left extra files next to the config: %v", entries)
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(path); info.Mode().Perm() != 0600 {
			t.Errorf("config permissions are %v, want 0600", info.Mode().Perm())
		}
	}
}

func TestSetupSaveKeepsASymlinkedConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need extra rights on Windows")
	}
	link := setupTestConfig(t, "")
	target := filepath.Join(t.TempDir(), "dotfiles.yaml")
	if err := os.WriteFile(target, []byte("orgs:\n  acme: {api_key: FAKE-key}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	session, err := openSetupSession(link)
	if err != nil {
		t.Fatal(err)
	}
	payload := setupPagePayload(t, session)
	payload.Email = "me@example.com"
	if _, err := session.save(payload); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Lstat(link); info.Mode()&os.ModeSymlink == 0 {
		t.Error("the symlink was replaced by a file")
	}
	if got := setupReadYAML(t, target)["email"]; got != "me@example.com" {
		t.Errorf("the linked file wasn't updated: %v", got)
	}
}

// Renaming an entry on the page must keep its key and the settings the page
// doesn't show, even when it takes a name another entry just gave up.
func TestSetupSaveKeepsKeysOfRenamedEntries(t *testing.T) {
	path := setupTestConfig(t, `
orgs:
  acme:
    api_key: FAKE-acme-key
    note: FAKE-acme-note
  globex:
    envs:
      prod: {api_key: FAKE-globex-key, note: FAKE-env-note}
      old: {api_key: FAKE-old-key}
  initech:
    api_key: FAKE-initech-key
environments:
  staging: {base_url: https://staging.example.com, note: FAKE-url-note}
`)
	session, err := openSetupSession(path)
	if err != nil {
		t.Fatal(err)
	}
	payload := setupPagePayload(t, session)
	acme, globex := payload.Orgs["acme"], payload.Orgs["globex"]
	globex.Envs = map[string]setupOrgEnv{"old": globex.Envs["prod"]} // "old" was removed first
	payload.Orgs = map[string]setupOrg{"initech": acme, "acme": globex, "globex": {APIKey: "FAKE-new-key"}}
	payload.Environments = map[string]setupEnv{"eu": payload.Environments["staging"]}
	if _, err := session.save(payload); err != nil {
		t.Fatal(err)
	}
	want := map[string]interface{}{
		"orgs": map[string]interface{}{
			"initech": map[string]interface{}{"api_key": "FAKE-acme-key", "note": "FAKE-acme-note"},
			"acme": map[string]interface{}{"envs": map[string]interface{}{
				"old": map[string]interface{}{"api_key": "FAKE-globex-key", "note": "FAKE-env-note"},
			}},
			"globex": map[string]interface{}{"api_key": "FAKE-new-key"},
		},
		"environments": map[string]interface{}{
			"eu": map[string]interface{}{"base_url": "https://staging.example.com", "note": "FAKE-url-note"},
		},
	}
	if got := setupReadYAML(t, path); !reflect.DeepEqual(got, want) {
		t.Errorf("\n got %v\nwant %v", got, want)
	}
	// The page then shows the saved config, so saving again must change nothing.
	if _, err := session.save(setupPagePayload(t, session)); err != nil {
		t.Errorf("saving again after a rename: %v", err)
	}
	if got := setupReadYAML(t, path); !reflect.DeepEqual(got, want) {
		t.Errorf("saving again changed the config:\n got %v\nwant %v", got, want)
	}
}

// A second tab or a second click can save a page that loaded before the last
// save. That would undo the save, or give a renamed org another org's key.
func TestSetupSaveRefusesAnOutdatedPage(t *testing.T) {
	path := setupTestConfig(t, "orgs:\n  acme: {api_key: FAKE-old-key}\n")
	session, err := openSetupSession(path)
	if err != nil {
		t.Fatal(err)
	}
	edited := func() *setupConfig {
		payload := setupPagePayload(t, session)
		payload.Orgs = map[string]setupOrg{"acme-old": payload.Orgs["acme"], "acme": {APIKey: "FAKE-new-key"}}
		return payload
	}
	click, secondClick, otherTab := edited(), edited(), setupPagePayload(t, session)
	if _, err := session.save(click); err != nil {
		t.Fatal(err)
	}
	want := map[string]interface{}{"orgs": map[string]interface{}{
		"acme-old": map[string]interface{}{"api_key": "FAKE-old-key"},
		"acme":     map[string]interface{}{"api_key": "FAKE-new-key"},
	}}
	for name, payload := range map[string]*setupConfig{"second click": secondClick, "other tab": otherTab} {
		if status, err := session.save(payload); err == nil || status != http.StatusConflict {
			t.Errorf("%s: want a refusal, got status %d, err %v", name, status, err)
		}
		if got := setupReadYAML(t, path); !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %v\nwant %v", name, got, want)
		}
	}
}

// The CLI ignores capitals in the names of its settings, so the page must too.
// It used to show such a key as missing and save the new one beside it.
func TestSetupReadsSettingsInCapitals(t *testing.T) {
	path := setupTestConfig(t, `
Default_Org: acme
Orgs:
  acme:
    Aliases: [ac]
    API_KEY: FAKE-shared-key
    Envs:
      staging: {Api_Key: FAKE-staging-key}
ENVIRONMENTS:
  staging: {Base_URL: https://staging.example.com}
otherTool: {someSetting: FAKE-setting}
`)
	session, err := openSetupSession(path)
	if err != nil {
		t.Fatal(err)
	}
	payload := setupPagePayload(t, session)
	acme := payload.Orgs["acme"]
	if payload.DefaultOrg != "acme" || len(acme.Aliases) != 1 || acme.APIKey != setupKeyPlaceholder || acme.Envs["staging"].APIKey != setupKeyPlaceholder {
		t.Errorf("the page doesn't show what the CLI uses: %+v", payload)
	}
	acme.APIKey = "FAKE-new-key"
	payload.Orgs["acme"] = acme
	if _, err := session.save(payload); err != nil {
		t.Fatal(err)
	}
	want := map[string]interface{}{
		"default_org": "acme",
		"orgs": map[string]interface{}{"acme": map[string]interface{}{
			"aliases": []interface{}{"ac"},
			"api_key": "FAKE-new-key",
			"envs":    map[string]interface{}{"staging": map[string]interface{}{"api_key": "FAKE-staging-key"}},
		}},
		"environments": map[string]interface{}{"staging": map[string]interface{}{"base_url": "https://staging.example.com"}},
		"otherTool":    map[string]interface{}{"someSetting": "FAKE-setting"},
	}
	if got := setupReadYAML(t, path); !reflect.DeepEqual(got, want) {
		t.Errorf("\n got %v\nwant %v", got, want)
	}
}

// The page builds what it saves, so it has to include everything the server
// needs: an org's shared key and other names, what each entry was called, and
// which save the page was loaded from.
func TestSetupPageSendsWhatItWasGiven(t *testing.T) {
	for _, want := range []string{
		"{from: org.from || '', aliases: org.aliases || [], api_key: org.api_key || '', envs: org.envs || {}}",
		"version: state.version,",
		"if (k !== 'prod' && (env.base_url || env.from)) envsClean[k] = env;",
		"saving = document.body.inert = on;", // or it would lose what's typed during a save
	} {
		if !strings.Contains(setupHTMLPage, want) {
			t.Errorf("the page no longer has %q", want)
		}
	}
}

func TestSetupTidyNames(t *testing.T) {
	cfg := &setupConfig{DefaultOrg: "Acme", Orgs: map[string]setupOrg{
		"Acme":   {Aliases: []string{" AH ", "", "ah", "acme", "Acme Health"}},
		"globex": {Aliases: []string{""}},
	}}
	if err := setupTidyNames(cfg); err != nil {
		t.Fatal(err)
	}
	if want := []string{"ah", "acme health"}; cfg.DefaultOrg != "acme" || !reflect.DeepEqual(cfg.Orgs["acme"].Aliases, want) || cfg.Orgs["globex"].Aliases != nil {
		t.Errorf("got default %q, orgs %+v", cfg.DefaultOrg, cfg.Orgs)
	}
	for name, orgs := range map[string]map[string]setupOrg{
		"another org's name":       {"acme": {Aliases: []string{"Globex"}}, "globex": {}},
		"another org's other name": {"acme": {Aliases: []string{"x"}}, "globex": {Aliases: []string{"X"}}},
	} {
		if err := setupTidyNames(&setupConfig{Orgs: orgs}); err == nil || !strings.Contains(err.Error(), "already uses it") {
			t.Errorf("%s: --org couldn't tell the orgs apart, got %v", name, err)
		}
	}
}
