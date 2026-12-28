package cmd

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestEnvVarCLIProcess is not a real test: cliProcess re-executes the test
// binary with it to run the CLI in a clean process. Other tests call
// viper.Set("env", ...), which outranks flags and environment variables for the
// rest of the process and would hide a missing binding.
func TestEnvVarCLIProcess(t *testing.T) {
	if os.Getenv("SYLLABLE_TEST_CLI_PROCESS") != "1" {
		t.Skip("helper process for the SYLLABLE_ENV tests")
	}
	for i, arg := range os.Args {
		if arg == "--" {
			rootCmd.SetArgs(os.Args[i+1:])
			Execute()
			os.Exit(0)
		}
	}
	os.Exit(2)
}

// runCLIProcess runs the CLI with SYLLABLE_ENV set to envVar, or unset when "".
func runCLIProcess(t *testing.T, envVar string, args ...string) (string, error) {
	t.Helper()
	var settings []string
	if envVar != "" {
		settings = append(settings, "SYLLABLE_ENV="+envVar)
	}
	out, err := cliProcess(settings, args...).CombinedOutput()
	return string(out), err
}

// cliProcess prepares a run of the CLI with only the given SYLLABLE_ variables.
// Its proxy setting goes nowhere, so a test that forgets to point the CLI at a
// fake server can't reach the real API.
func cliProcess(settings []string, args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestEnvVarCLIProcess$", "--"}, args...)...)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "SYLLABLE_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(append(cmd.Env, "SYLLABLE_TEST_CLI_PROCESS=1", "HTTPS_PROXY=http://127.0.0.1:1"), settings...)
	return cmd
}

// envVarTestConfig writes a config whose default_env is Prod, with a capital that
// must not matter. Each env has its own server and key, and requests are recorded
// as "<env>:<key>".
func envVarTestConfig(t *testing.T) (path string, requests chan string) {
	t.Helper()
	requests = make(chan string, 10)
	var environments, keys strings.Builder
	for _, env := range []string{"prod", "staging", "dev"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests <- env + ":" + r.Header.Get("Syllable-API-Key")
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"items":[],"page":0,"page_size":25,"total_count":0}`)
		}))
		t.Cleanup(srv.Close)
		fmt.Fprintf(&environments, "  %s:\n    base_url: %s\n", env, srv.URL)
		fmt.Fprintf(&keys, "      %s:\n        api_key: key-%s\n", env, env)
	}
	path = filepath.Join(t.TempDir(), "config.yaml")
	config := "default_org: acme\ndefault_env: Prod\nenvironments:\n" + environments.String() +
		"orgs:\n  acme:\n    envs:\n" + keys.String()
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	return path, requests
}

func TestSyllableEnvSelectsEnvironment(t *testing.T) {
	cases := []struct {
		name, envVar string
		args         []string
		want         string // "" means the command must fail without a request
	}{
		{"unset uses default_env", "", nil, "prod:key-prod"},
		{"SYLLABLE_ENV overrides default_env", "dev", nil, "dev:key-dev"},
		{"--env overrides SYLLABLE_ENV", "dev", []string{"--env", "staging"}, "staging:key-staging"},
		{"SYLLABLE_ENV ignores capitals", "Dev", nil, "dev:key-dev"},
		{"--env ignores capitals", "", []string{"--env", "STAGING"}, "staging:key-staging"},
		{"unknown SYLLABLE_ENV fails", "ghost", nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config, requests := envVarTestConfig(t)
			args := append([]string{"--config", config, "agents", "list", "-o", "json"}, tc.args...)
			out, err := runCLIProcess(t, tc.envVar, args...)
			if (err != nil) != (tc.want == "") {
				t.Fatalf("error = %v, want request %q; output:\n%s", err, tc.want, out)
			}
			got := ""
			if len(requests) > 0 {
				got = <-requests
			}
			if got != tc.want {
				t.Errorf("request = %q, want %q; output:\n%s", got, tc.want, out)
			}
		})
	}
}

func TestStatusAndEnvsReportSyllableEnv(t *testing.T) {
	config, _ := envVarTestConfig(t)
	const line = "SYLLABLE_ENV: dev (overrides the default env)"
	for _, command := range []string{"status", "envs"} {
		out, err := runCLIProcess(t, "dev", "--config", config, command)
		if err != nil || !strings.Contains(out, line) {
			t.Errorf("%s with SYLLABLE_ENV=dev: %v, want %q in:\n%s", command, err, line, out)
		}
		out, err = runCLIProcess(t, "", "--config", config, command)
		if err != nil || strings.Contains(out, "SYLLABLE_ENV") {
			t.Errorf("%s without SYLLABLE_ENV: %v, unexpected override in:\n%s", command, err, out)
		}
		out, err = runCLIProcess(t, "dev", "--config", config, "--env", "prod", command)
		if err != nil || strings.Contains(out, "SYLLABLE_ENV") {
			t.Errorf("%s with --env prod and SYLLABLE_ENV=dev: %v, unexpected override in:\n%s", command, err, out)
		}
	}
}
