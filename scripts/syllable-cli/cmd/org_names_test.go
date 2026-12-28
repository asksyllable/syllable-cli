package cmd

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOrgOtherNames(t *testing.T) {
	keys := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys <- r.Header.Get("Syllable-API-Key")
		fmt.Fprint(w, `{"id":1,"items":[],"total_count":0}`)
	}))
	t.Cleanup(server.Close)
	dir := t.TempDir()
	config, log := filepath.Join(dir, "config.yaml"), filepath.Join(dir, "writes.log")
	if err := os.WriteFile(config, []byte(`
default_org: AH
default_env: prod
environments:
  prod:
    base_url: `+server.URL+`
orgs:
  acme:
    aliases: [AH, both, globex, 42]
    api_key: key-acme
  Globex:
    aliases: [both]
    envs:
      prod:
        api_key: key-globex
`), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, string, error) {
		out, err := cliProcess([]string{"SYLLABLE_WRITE_LOG=" + log}, append([]string{"--config", config}, args...)...).CombinedOutput()
		select {
		case key := <-keys:
			return string(out), key, err
		default:
			return string(out), "", err
		}
	}

	for _, tc := range []struct{ org, key, problem string }{
		{"acme", "key-acme", ""},
		{"ah", "key-acme", ""},
		{"Ah", "key-acme", ""},
		{"42", "key-acme", ""},
		{"", "key-acme", ""},         // default_org can be another name too
		{"globex", "key-globex", ""}, // an org's own name wins over another org's extra name
		{"both", "", `"both" is another name for more than one org (acme, globex)`},
		{"initech", "", `org "initech" not found`},
	} {
		args := []string{"agents", "list"}
		if tc.org != "" {
			args = append(args, "--org", tc.org)
		}
		out, key, err := run(args...)
		if key != tc.key || (err != nil) != (tc.problem != "") || !strings.Contains(out, tc.problem) {
			t.Errorf("--org %q used key %q (%v), want %q with %q in:\n%s", tc.org, key, err, tc.key, tc.problem, out)
		}
	}

	// Anything that names the org uses its real name, so a nickname can't hide
	// which org a change went to.
	if out, _, err := run("agents", "delete", "7", "--yes", "--org", "ah"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readWriteLog(t, log); len(got) != 1 || !strings.HasPrefix(got[0], "acme/prod ") {
		t.Errorf("the write log should name acme: %v", got)
	}
	out, _, err := run("status")
	if err != nil || !strings.Contains(out, "org: acme  also called: AH, both, globex, 42") || !strings.Contains(out, "envs: prod  also called: both") {
		t.Errorf("status should list the other names: %v\n%s", err, out)
	}
}
