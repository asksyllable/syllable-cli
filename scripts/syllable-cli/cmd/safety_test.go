package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/asksyllable/syllable-cli/internal/client"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func TestOperationAccess(t *testing.T) {
	entries, err := operationEntries(rootCmd)
	if err != nil {
		t.Fatal(err)
	}
	postReads, otherDeletes := []string{}, []string{}
	for _, entry := range entries {
		switch {
		case entry.Method == "GET":
			if entry.Access != accessRead {
				t.Errorf("%s is a GET but counts as a %s", entry.Command, entry.Access)
			}
		case entry.Method == "DELETE":
			if entry.Access != accessDelete {
				t.Errorf("%s uses DELETE but counts as a %s", entry.Command, entry.Access)
			}
		case entry.Access == accessRead:
			postReads = append(postReads, entry.Command)
		case entry.Access == accessDelete:
			otherDeletes = append(otherDeletes, entry.Command)
		}
	}
	slices.Sort(postReads)
	if want := []string{
		"agents card-click", "agents send-test-message", "channels twilio numbers-verify-a2p-compliance",
		"dashboards fetch-info", "dashboards list", "dashboards session-events", "dashboards session-summary",
		"dashboards session-transfers", "dashboards sessions", "language-groups sample",
		"outbound campaigns excluded-dates", "sessions recording", "voice-groups sample",
	}; !slices.Equal(postReads, want) {
		t.Errorf("commands read-only mode allows besides GETs:\n got %v\nwant %v", postReads, want)
	}
	if !slices.Contains(otherDeletes, "outbound batches remove-requests") {
		t.Errorf("remove-requests deletes contacts, so it must count as a delete: %v", otherDeletes)
	}

	// The docs list the same commands, so nobody is surprised by what gets through.
	for _, doc := range []string{"../../../README.md", "../../../AGENTS.md"} {
		text, err := os.ReadFile(doc)
		if err != nil {
			t.Fatal(err)
		}
		_, section, _ := strings.Cut(string(text), "\n## Safety Switches\n")
		section, _, _ = strings.Cut(section, "\n## ")
		_, list, _ := strings.Cut(section, "Read-only mode allows every ")
		list, _, _ = strings.Cut(list, "\n")
		var documented []string
		for i, part := range strings.Split(list, "`") {
			if i%2 == 1 {
				documented = append(documented, part)
			}
		}
		slices.Sort(documented)
		if !slices.Equal(documented, postReads) {
			t.Errorf("%s lists the commands read-only mode allows as %v, want %v", doc, documented, postReads)
		}
	}

	// An operation nobody has looked at yet must count as a change.
	for _, tc := range []struct{ id, method, path, want string }{
		{"new_thing_list", "GET", "/api/v1/new_things/", accessRead},
		{"new_thing_search", "POST", "/api/v1/new_things/search", accessWrite},
		{"new_thing_bulk_delete", "POST", "/api/v1/new_things/bulk", accessDelete},
		{"new_thing_clear", "POST", "/api/v1/new_things/purge", accessDelete},
		{"removed_thing_restore", "POST", "/api/v1/undelete", accessWrite},
	} {
		if got := operationAccess(sdkOperation{ID: tc.id, Method: tc.method, Path: tc.path}); got != tc.want {
			t.Errorf("%s %s counts as a %s, want %s", tc.method, tc.path, got, tc.want)
		}
	}
	if got := requestAccess("POST", "/api/v9/unknown"); got != accessWrite {
		t.Errorf("an unknown POST counts as a %s", got)
	}
}

// safetyAPI is a fake API that records what reaches it.
type safetyAPI struct {
	config string
	mu     sync.Mutex
	got    []string
}

func newSafetyAPI(t *testing.T, answer http.HandlerFunc) *safetyAPI {
	t.Helper()
	api := &safetyAPI{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		api.mu.Lock()
		api.got = append(api.got, r.Method+" "+r.URL.Path)
		api.mu.Unlock()
		if answer != nil {
			answer(w, r)
			return
		}
		fmt.Fprint(w, `{"id":77,"items":[],"total_count":0}`)
	}))
	t.Cleanup(server.Close)
	api.config = filepath.Join(t.TempDir(), "config.yaml")
	text := "default_org: Acme\ndefault_env: dev\nenvironments:\n  dev:\n    base_url: " + server.URL + "/base\norgs:\n  acme:\n    api_key: k\n"
	if err := os.WriteFile(api.config, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return api
}

func (api *safetyAPI) run(t *testing.T, settings []string, args ...string) (out string, sent []string, err error) {
	t.Helper()
	api.mu.Lock()
	api.got = nil
	api.mu.Unlock()
	raw, err := cliProcess(settings, append([]string{"--config", api.config}, args...)...).CombinedOutput()
	api.mu.Lock()
	defer api.mu.Unlock()
	return string(raw), api.got, err
}

func writeTestFile(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "body.json")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSafetySwitches(t *testing.T) {
	body := writeTestFile(t, `{"name":"x"}`)
	ids := writeTestFile(t, `["a"]`)
	const readOnly, noDelete = "SYLLABLE_READONLY=true", "SYLLABLE_ALLOW_DELETE=false"

	update := []string{"agents", "update", "42", "--file", body}
	remove := []string{"agents", "delete", "42", "--yes"}
	removeRequests := []string{"outbound", "batches", "remove-requests", "b1", "--file", ids}
	upload := []string{"outbound", "batches", "upload", "b1", "--file", body}
	list := []string{"agents", "list"}
	test := []string{"agents", "send-test-message", "42", "--test-id", "t", "--text", "hi"}

	for _, tc := range []struct {
		name     string
		settings []string
		args     []string
		refusal  string // "" means the command must go through
	}{
		{"no switches: change", nil, update, ""},
		{"no switches: delete", nil, remove, ""},
		{"no switches: remove-requests", nil, removeRequests, ""},
		{"read-only: list", []string{readOnly}, list, ""},
		{"read-only: test message", []string{readOnly}, test, ""},
		{"read-only: check a file", []string{readOnly, noDelete}, append(slices.Clone(upload), "--validate-only"), ""},
		{"read-only: insight tool test", []string{readOnly}, []string{"insights", "tools-test", "--file", body}, "`insights tools-test` makes a change"},
		{"read-only: upload a file", []string{readOnly}, upload, "`outbound batches upload` makes a change"},
		{"read-only: change", []string{readOnly}, update, "Read-only mode is on (SYLLABLE_READONLY), and `agents update` makes a change"},
		{"read-only: delete", []string{readOnly}, remove, "Read-only mode is on"},
		{"read-only: generated command", []string{readOnly}, []string{"experiments", "pause", "5", "--yes"}, "`experiments pause` makes a change"},
		{"read-only beats an approved delete", []string{readOnly, "SYLLABLE_ALLOW_DELETE=true"}, remove, "Read-only mode is on"},
		{"read-only off", []string{"SYLLABLE_READONLY=false"}, update, ""},
		{"other ways to say yes", []string{"SYLLABLE_READONLY= On "}, update, "Read-only mode is on"},
		{"refused before the confirmation question", []string{readOnly}, []string{"agents", "delete", "42"}, "Read-only mode is on"},
		{"refused before the file is read", []string{readOnly}, []string{"agents", "update", "42", "--file", "/no/such/file"}, "Read-only mode is on"},
		{"deletes off: change", []string{noDelete}, update, ""},
		{"deletes off: delete with --yes", []string{noDelete}, remove, "Deletes are off (SYLLABLE_ALLOW_DELETE=false), and `agents delete` deletes"},
		{"deletes off: remove-requests", []string{noDelete}, removeRequests, "`outbound batches remove-requests` deletes"},
		{"deletes on", []string{"SYLLABLE_ALLOW_DELETE=true"}, remove, ""},
		{"a typo stops even a read", []string{"SYLLABLE_READONLY=ture"}, list, `SYLLABLE_READONLY must be true or false, not "ture"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, sent, err := newSafetyAPI(t, nil).run(t, tc.settings, tc.args...)
			if tc.refusal == "" {
				if err != nil || len(sent) != 1 {
					t.Errorf("should go through: %v, sent %v\n%s", err, sent, out)
				}
				return
			}
			if err == nil || len(sent) != 0 || !strings.Contains(out, tc.refusal) {
				t.Errorf("should be refused with %q: %v, sent %v\n%s", tc.refusal, err, sent, out)
			}
			if strings.Contains(out, "executing request") {
				t.Errorf("the refusal suggests something was sent:\n%s", out)
			}
		})
	}

	t.Run("a dry run still shows the request", func(t *testing.T) {
		t.Parallel()
		out, sent, err := newSafetyAPI(t, nil).run(t, []string{readOnly, noDelete}, "agents", "delete", "42", "--dry-run")
		if err != nil || len(sent) != 0 || !strings.Contains(out, `"dry_run": true`) {
			t.Errorf("got %v, sent %v\n%s", err, sent, out)
		}
	})
	t.Run("status shows the switches", func(t *testing.T) {
		t.Parallel()
		api := newSafetyAPI(t, nil)
		out, _, err := api.run(t, []string{readOnly, noDelete, "SYLLABLE_WRITE_LOG=/tmp/w.log"}, "status")
		for _, want := range []string{"Read-only:   on", "Deletes:     refused", "Write log:   /tmp/w.log"} {
			if err != nil || !strings.Contains(out, want) {
				t.Errorf("status should show %q: %v\n%s", want, err, out)
			}
		}
		if out, _, _ := api.run(t, nil, "status"); strings.Contains(out, "Read-only") || strings.Contains(out, "Deletes") || strings.Contains(out, "log") {
			t.Errorf("status should stay as it was with no switches set:\n%s", out)
		}
	})
}

// The check on the command's own operation isn't enough: a command can send more
// than one request, or map to no operation at all.
func TestSafetySwitchesCheckEachRequest(t *testing.T) {
	reached := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = append(reached, r.Method)
		fmt.Fprint(w, `{}`)
	}))
	defer server.Close()
	root, cmd := &cobra.Command{Use: "syllable"}, &cobra.Command{Use: "helper"}
	root.AddCommand(cmd)
	guarded := func(name, value string) *client.Client {
		t.Setenv(name, value)
		c := client.New(server.URL, "k")
		if err := applySafetySettings(c, cmd, nil); err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := guarded(allowDeleteVar, "false")
	_, _, deleteErr := c.Delete("/api/v1/agents/42")
	_, _, updateErr := c.Put("/api/v1/agents/", nil)
	if deleteErr == nil || updateErr != nil {
		t.Errorf("deletes off: delete returned %v, update returned %v", deleteErr, updateErr)
	}
	c = guarded(readOnlyVar, "true")
	_, _, updateErr = c.Put("/api/v1/agents/", nil)
	_, _, listErr := c.Get("/api/v1/agents/")
	if updateErr == nil || !strings.Contains(updateErr.Error(), "`helper` makes a change") || listErr != nil {
		t.Errorf("read-only: update returned %v, list returned %v", updateErr, listErr)
	}
	if want := []string{"PUT", "GET"}; !slices.Equal(reached, want) {
		t.Errorf("reached the API: %v, want %v", reached, want)
	}
}

// Logging reads the answer first, and the command still needs all of it.
func TestAnsweredIDLeavesTheAnswerReadable(t *testing.T) {
	broken := errors.New("connection lost")
	for _, end := range []error{nil, broken} {
		resp := &http.Response{Body: io.NopCloser(io.MultiReader(strings.NewReader(`{"id":7} `), failingReader{end}))}
		id := answeredID(resp)
		data, err := io.ReadAll(resp.Body)
		if id != "7" || string(data) != `{"id":7} ` || err != end {
			t.Errorf("got ID %q, answer %q, error %v; want error %v", id, data, err, end)
		}
	}
}

// readWriteLog parses the log and returns each line without its time.
func readWriteLog(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, text := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var line writeLogLine
		if err := json.Unmarshal([]byte(text), &line); err != nil {
			t.Fatalf("%v in %q", err, text)
		}
		if at, err := time.Parse(time.RFC3339, line.Time); err != nil || time.Since(at) > time.Minute {
			t.Errorf("bad time %q", line.Time)
		}
		lines = append(lines, fmt.Sprintf("%s/%s %s [%s] created[%s] %s %d", line.Org, line.Env, line.Command, line.Resource, line.Created, line.Result, line.Status))
	}
	return lines
}

func TestWriteLog(t *testing.T) {
	api := newSafetyAPI(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/99"):
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"detail":"secret-in-the-answer"}`)
		case strings.HasSuffix(r.URL.Path, "/pause"):
			fmt.Fprint(w, `{"id":5}`)
		case strings.Contains(r.URL.Path, "/batches"):
			fmt.Fprint(w, `{"batch_id":"b7","campaign_id":3}`)
		default:
			fmt.Fprint(w, `{"id":12345678901234567890,"items":[],"note":"secret-in-the-answer"}`)
		}
	})
	path := filepath.Join(t.TempDir(), "writes.log")
	setting := []string{"SYLLABLE_WRITE_LOG=" + path}
	body := writeTestFile(t, `{"name":"secret-in-the-body","contact":"pat@example.com"}`)

	for _, args := range [][]string{
		{"agents", "list"}, // a read
		{"agents", "update", "42", "--file", body, "--dry-run"},                    // never sent
		{"outbound", "batches", "upload", "b7", "--file", body, "--validate-only"}, // only a check
		{"agents", "create", "--file", body},
		{"agents", "update", "42", "--file", body},
		{"agents", "delete", "99", "--yes"},
		{"channels", "targets", "create", "8", "--file", body},
		{"outbound", "batches", "create", "--file", body},
		{"users", "delete", "pat.lee@example.com", "--yes"},
		{"experiments", "pause", "5", "--yes"},
		{"organizations", "update", "--display-name", "Acme"},
	} {
		out, _, _ := api.run(t, setting, append(args, "-o", "json")...)
		if strings.Contains(out, "panic") || strings.Contains(out, "warning") {
			t.Errorf("%v:\n%s", args, out)
		}
		if args[0] == "agents" && args[1] == "create" && !strings.Contains(out, "secret-in-the-answer") {
			t.Errorf("logging must not take the answer away from the command:\n%s", out)
		}
	}
	want := []string{
		"acme/dev agents create [] created[12345678901234567890] ok 200",
		"acme/dev agents update [42] created[] ok 200",
		"acme/dev agents delete [99] created[] failed 404",
		"acme/dev channels targets create [8] created[12345678901234567890] ok 200",
		"acme/dev outbound batches create [] created[b7] ok 200",
		"acme/dev users delete [p***@example.com] created[] ok 200",
		"acme/dev experiments pause [5] created[] ok 200",
		"acme/dev organizations update [12345678901234567890] created[] ok 200",
	}
	if got := readWriteLog(t, path); !slices.Equal(got, want) {
		t.Errorf("got:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	raw, _ := os.ReadFile(path)
	for _, private := range []string{"secret", "pat@", "pat.lee", `"k"`} {
		if strings.Contains(string(raw), private) {
			t.Errorf("the log holds %q:\n%s", private, raw)
		}
	}
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("only the user should be able to read the log: %v, %v", info.Mode(), err)
	}
}

func TestWriteLogMustBeWritable(t *testing.T) {
	api := newSafetyAPI(t, nil)
	body := writeTestFile(t, `{}`)
	missing := filepath.Join(t.TempDir(), "no-such-folder", "writes.log")
	out, sent, err := api.run(t, []string{"SYLLABLE_WRITE_LOG=" + missing}, "agents", "update", "42", "--file", body)
	if err == nil || len(sent) != 0 || !strings.Contains(out, "nothing was sent. The write log (SYLLABLE_WRITE_LOG) can't be opened") {
		t.Errorf("a change that can't be logged must not be sent: %v, sent %v\n%s", err, sent, out)
	}
	if out, sent, err = api.run(t, []string{"SYLLABLE_WRITE_LOG=" + missing}, "agents", "list"); err != nil || len(sent) != 1 {
		t.Errorf("a read needs no log: %v\n%s", err, out)
	}
	if out, _, err = api.run(t, []string{"SYLLABLE_WRITE_LOG=writes.log"}, "agents", "list"); err == nil || !strings.Contains(out, "must be a full path") {
		t.Errorf("a relative path should be refused: %v\n%s", err, out)
	}
}

// A change whose answer never came may still have gone through.
func TestWriteLogUnknownResults(t *testing.T) {
	arrived := make(chan struct{}, 4)
	var tries atomic.Int32
	api := newSafetyAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/504") {
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/twice") { // the first try worked, but its answer got lost
			w.WriteHeader([]int{http.StatusBadGateway, http.StatusNotFound}[tries.Add(1)-1])
			return
		}
		arrived <- struct{}{}
		<-r.Context().Done()
	})
	path := filepath.Join(t.TempDir(), "writes.log")
	setting := []string{"SYLLABLE_WRITE_LOG=" + path}
	want := []string{
		"acme/dev agents delete [504] created[] unknown 504",
		"acme/dev agents delete [twice] created[] unknown 404",
		"acme/dev agents delete [1] created[] unknown 0",
	}
	if _, _, err := api.run(t, setting, "agents", "delete", "504", "--yes"); err == nil {
		t.Error("a 504 should fail")
	}
	if _, sent, err := api.run(t, setting, "agents", "delete", "twice", "--yes", "--retries", "1", "--retry-writes", "--retry-delay", "1ms"); err == nil || len(sent) != 2 {
		t.Errorf("want one retry and a failure, got %v after %v", err, sent)
	}
	if _, _, err := api.run(t, setting, "agents", "delete", "1", "--yes", "--request-timeout", "200ms"); err == nil {
		t.Error("a timeout should fail")
	}
	<-arrived

	if runtime.GOOS != "windows" { // it can't send Ctrl-C to another process
		process := cliProcess(setting, "--config", api.config, "agents", "delete", "2", "--yes")
		if err := process.Start(); err != nil {
			t.Fatal(err)
		}
		<-arrived
		if err := process.Process.Signal(os.Interrupt); err != nil {
			t.Fatal(err)
		}
		if err := process.Wait(); err == nil || process.ProcessState.ExitCode() != 130 {
			t.Errorf("Ctrl-C should stop the command with exit 130, got %v", err)
		}
		want = append(want, "acme/dev agents delete [2] created[] unknown 0")
	}
	if got := readWriteLog(t, path); !slices.Equal(got, want) {
		t.Errorf("got:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}

	unreachable := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(unreachable, []byte("environments:\n  prod:\n    base_url: http://127.0.0.1:1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	offline := filepath.Join(t.TempDir(), "offline.log")
	_ = cliProcess([]string{"SYLLABLE_WRITE_LOG=" + offline, "SYLLABLE_API_KEY=k", "SYLLABLE_ENV=prod"}, "--config", unreachable, "agents", "delete", "3", "--yes").Run()
	if got, want := readWriteLog(t, offline), []string{"(from SYLLABLE_API_KEY)/prod agents delete [3] created[] failed 0"}; !slices.Equal(got, want) {
		t.Errorf("a change that never left should be marked failed: %v", got)
	}
}

func TestMaskPersonal(t *testing.T) {
	for text, want := range map[string]string{
		"42 99":                     "42 99",
		"pat.lee@example.com":       "p***@example.com",
		"7 élan@example.com":        "7 é***@example.com",
		"+15551234567":              "+***4567",
		"batch-1734890000 tool-a+b": "batch-1734890000 tool-a+b",
	} {
		if got := maskPersonal(text); got != want {
			t.Errorf("maskPersonal(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestWriteLogPathInHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("SYLLABLE_WRITE_LOG", "~/writes.log")
	if s, err := readSafetySettings(); err != nil || s.writeLog != filepath.Join(home, "writes.log") {
		t.Errorf("got %q, %v", s.writeLog, err)
	}
}

func TestRefusalInJSONOutput(t *testing.T) {
	old := viper.GetString("output")
	t.Cleanup(func() { viper.Set("output", old) })
	viper.Set("output", "json")
	refusal := safetySettings{readOnly: true}.check(accessWrite, "agents update")
	out := captureStderr(func() { printError(nil, fmt.Errorf("executing request: %w", refusal)) })
	var parsed struct {
		Error struct{ Message, Hint string }
	}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if !strings.HasPrefix(parsed.Error.Message, "nothing was sent.") || !strings.Contains(parsed.Error.Hint, "--dry-run") {
		t.Errorf("got %+v", parsed.Error)
	}
}
