package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/viper"
)

const modelsTestCatalog = `[
	{"provider":"openai","model":"gpt-4.1","status":"deprecated","sunset_date":"2027-01-14"},
	{"provider":"azure_openai","model":"gpt-4.1","status":"deprecated","sunset_date":"2027-06-30"},
	{"provider":"azure_openai","model":"gpt-4.1","status":"deprecated","sunset_date":"2027-04-14"},
	{"provider":"openai","model":"gpt-new","status":"active","sunset_date":null}]`

const modelsTestPrompts = `
	{"id":3,"name":"current","llm_config":{"provider":"openai","model":"gpt-new"},"agent_count":1}
	{"id":2,"name":"azure","llm_config":{"provider":"azure_openai","model":"gpt-4.1"},"agent_count":0}
	{"id":1,"name":"front desk","llm_config":{"provider":"openai","model":"gpt-4.1"},"agent_count":2}
	{"id":4,"name":"ancient","llm_config":{"provider":"openai","model":"gpt-3"},"agent_count":null}`

const modelsTestTools = `
	{"id":9,"name":"summary","tool_arguments":{"prompt":"x","llm_config":{"provider":"openai","model":"gpt-4.1"}}}
	{"id":10,"name":"keyword","tool_arguments":{"words":["a"]}}`

const modelsTestWorkflows = `
	{"id":21,"name":"nightly","status":"ACTIVE","insight_tool_ids":[9,10,9]}
	{"id":22,"name":"old","status":"INACTIVE","insight_tool_ids":[9]}`

// fakeModelsAPI answers the requests `models usage` makes. overrides replaces the
// answer for a path.
type fakeModelsAPI struct {
	mu        sync.Mutex
	lookedUp  []string
	overrides map[string]func(w http.ResponseWriter)
}

func (f *fakeModelsAPI) serve(t *testing.T) *httptest.Server {
	rows := func(text string) []string { return strings.Split(strings.TrimSpace(text), "\n") }
	return setupTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("a report must only read, sent %s %s", r.Method, r.URL)
		}
		if override := f.overrides[r.URL.Path]; override != nil {
			override(w)
			return
		}
		var items []string
		switch r.URL.Path {
		case "/api/v1/prompts/llms/supported":
			fmt.Fprint(w, modelsTestCatalog)
			return
		case "/api/v1/prompts/":
			items = rows(modelsTestPrompts)
		case "/api/v1/insights/tool-configurations":
			items = rows(modelsTestTools)
		case "/api/v1/insights/workflows/":
			items = rows(modelsTestWorkflows)
		case "/api/v1/agents/":
			promptID := r.URL.Query().Get("search_field_values")
			f.mu.Lock()
			f.lookedUp = append(f.lookedUp, promptID)
			f.mu.Unlock()
			// The last one stands for a loose match the command must ignore.
			items = []string{
				fmt.Sprintf(`{"id":%s1,"name":"agent %s1","prompt_id":%s}`, promptID, promptID, promptID),
				fmt.Sprintf(`{"id":%s2,"name":"agent %s2","prompt_id":%s}`, promptID, promptID, promptID),
				fmt.Sprintf(`{"id":99,"name":"unrelated","prompt_id":%s7}`, promptID),
			}
		default:
			t.Errorf("unexpected request: %s", r.URL)
		}
		if len(r.URL.Query()["fields"]) == 0 {
			t.Errorf("should ask only for the fields it needs: %s", r.URL)
		}
		fmt.Fprintf(w, `{"items":[%s],"total_count":%d}`, strings.Join(items, ","), len(items))
	})
}

func runModelsUsage(t *testing.T, format string, args ...string) (string, error) {
	t.Helper()
	old := viper.GetString("output")
	t.Cleanup(func() { viper.Set("output", old) })
	viper.Set("output", format)
	cmd := modelsCmd()
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	cmd.SetArgs(append([]string{"usage"}, args...))
	var err error
	out := captureStdout(func() { err = cmd.Execute() })
	return out, err
}

// modelsSummary turns the JSON output into one short line per item.
func modelsSummary(t *testing.T, out string) []string {
	t.Helper()
	var list struct {
		Items      []modelUse `json:"items"`
		TotalCount int        `json:"total_count"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if list.TotalCount != len(list.Items) {
		t.Errorf("total_count is %d for %d items", list.TotalCount, len(list.Items))
	}
	lines := []string{}
	for _, item := range list.Items {
		date := "-"
		if item.SunsetDate != nil {
			date = *item.SunsetDate
		}
		users := []string{}
		for _, user := range item.UsedBy {
			users = append(users, user.Type+user.ID.String()+user.Status)
		}
		lines = append(lines, fmt.Sprintf("%s/%s %s %s %s%s [%s]", item.Provider, item.Model, item.Status, date, item.Type, item.ID, strings.Join(users, " ")))
	}
	return lines
}

func TestModelsUsage(t *testing.T) {
	const (
		ancient = "openai/gpt-3 unlisted - prompt4 [agent41 agent42]"
		prompt  = "openai/gpt-4.1 deprecated 2027-01-14 prompt1 [agent11 agent12]"
		tool    = "openai/gpt-4.1 deprecated 2027-01-14 insight_tool9 [workflow21ACTIVE workflow22INACTIVE]"
		azure   = "azure_openai/gpt-4.1 deprecated 2027-04-14 prompt2 []"
		current = "openai/gpt-new active - prompt3 [agent31 agent32]"
	)
	cases := []struct {
		name     string
		args     []string
		want     []string
		lookedUp []string
	}{
		{"everything, most urgent first", nil, []string{ancient, prompt, tool, azure, current}, []string{"1", "3", "4"}},
		{"retiring", []string{"--retiring"}, []string{ancient, prompt, tool, azure}, []string{"1", "4"}},
		{"one model at every provider", []string{"--model", "GPT-4.1"}, []string{prompt, tool, azure}, []string{"1"}},
		{"one provider", []string{"--model", "azure_openai/gpt-4.1"}, []string{azure}, nil},
		{"a pattern", []string{"--model", "gpt-n*,gpt-3"}, []string{ancient, current}, []string{"3", "4"}},
		{"both filters", []string{"--model", "gpt-n*", "--retiring"}, []string{}, nil},
		{"no match", []string{"--model", "gpt-4"}, []string{}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeModelsAPI{}
			server := f.serve(t)
			defer server.Close()
			out, err := runModelsUsage(t, "json", tc.args...)
			if err != nil {
				t.Fatal(err)
			}
			if got := modelsSummary(t, out); !slices.Equal(got, tc.want) {
				t.Errorf("got:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(tc.want, "\n  "))
			}
			slices.Sort(f.lookedUp)
			if !slices.Equal(f.lookedUp, tc.lookedUp) {
				t.Errorf("looked up agents on prompts %v, want %v", f.lookedUp, tc.lookedUp)
			}
		})
	}
}

func TestModelsUsageTable(t *testing.T) {
	f := &fakeModelsAPI{}
	server := f.serve(t)
	defer server.Close()
	out, err := runModelsUsage(t, "table")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"no longer offered", "2027-01-14", "agent 11 agent 11", "workflow 21 nightly (active)",
		"workflow 22 old (inactive)", "nothing",
		"Prompts: 4 (agents: 6). Insight tools: 1 (active workflows: 1).",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the table should mention %q:\n%s", want, out)
		}
	}
}

// A report that couldn't read everything must fail, not look complete.
func TestModelsUsageFailsWhenAnythingIsUnreadable(t *testing.T) {
	for _, path := range []string{
		"/api/v1/prompts/llms/supported", "/api/v1/prompts/", "/api/v1/agents/",
		"/api/v1/insights/tool-configurations", "/api/v1/insights/workflows/",
	} {
		for _, status := range []int{http.StatusForbidden, http.StatusNotFound} {
			f := &fakeModelsAPI{overrides: map[string]func(http.ResponseWriter){
				path: func(w http.ResponseWriter) { w.WriteHeader(status) },
			}}
			server := f.serve(t)
			out, err := runModelsUsage(t, "json")
			server.Close()
			if err == nil || out != "" {
				t.Errorf("%s answered %d, but the report came out: %v\n%s", path, status, err, out)
			}
		}
	}
}

func TestModelsUsageWarnsWhenAgentsAreMissing(t *testing.T) {
	f := &fakeModelsAPI{overrides: map[string]func(http.ResponseWriter){
		"/api/v1/agents/": func(w http.ResponseWriter) {
			fmt.Fprint(w, `{"items":[{"id":11,"name":"a","prompt_id":1}],"total_count":1}`)
		},
	}}
	server := f.serve(t)
	defer server.Close()
	var err error
	printed := captureStderr(func() { _, err = runModelsUsage(t, "json", "--model", "gpt-4.1") })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(printed, "counts 2 agents on prompt 1, but only 1 turned up") {
		t.Errorf("the report leaves out an agent and doesn't say so: %q", printed)
	}
}

func TestModelsUsageStopsAskingAfterAFailure(t *testing.T) {
	prompts := make([]string, 25)
	for i := range prompts {
		prompts[i] = fmt.Sprintf(`{"id":%d,"name":"p","llm_config":{"provider":"openai","model":"gpt-4.1"},"agent_count":1}`, i+1)
	}
	var mu sync.Mutex
	asked := 0
	f := &fakeModelsAPI{overrides: map[string]func(http.ResponseWriter){
		"/api/v1/prompts/": func(w http.ResponseWriter) {
			fmt.Fprintf(w, `{"items":[%s],"total_count":25}`, strings.Join(prompts, ","))
		},
		"/api/v1/agents/": func(w http.ResponseWriter) {
			mu.Lock()
			asked++
			mu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
		},
	}}
	server := f.serve(t)
	defer server.Close()
	if _, err := runModelsUsage(t, "json"); err == nil {
		t.Error("the report should fail when agents can't be read")
	}
	if asked > 2*agentLookups {
		t.Errorf("sent %d requests to a failing API", asked)
	}
}

func TestModelsUsageWithoutInsightTools(t *testing.T) {
	f := &fakeModelsAPI{overrides: map[string]func(http.ResponseWriter){
		"/api/v1/insights/tool-configurations": func(w http.ResponseWriter) { fmt.Fprint(w, `{"items":[],"total_count":0}`) },
	}}
	server := f.serve(t)
	defer server.Close()
	out, err := runModelsUsage(t, "json", "--retiring")
	if err != nil {
		t.Fatal(err)
	}
	if got := modelsSummary(t, out); len(got) != 3 {
		t.Errorf("want the three prompts, got %v", got)
	}
}

func TestModelsUsageReadsLongLists(t *testing.T) {
	const total = 140
	server := setupTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		switch r.URL.Path {
		case "/api/v1/prompts/llms/supported":
			fmt.Fprint(w, modelsTestCatalog)
		case "/api/v1/prompts/":
			var rows []string
			for i := page * limit; i < min((page+1)*limit, total); i++ {
				rows = append(rows, fmt.Sprintf(`{"id":%d,"name":"p","llm_config":{"provider":"openai","model":"gpt-4.1"},"agent_count":0}`, i+1))
			}
			fmt.Fprintf(w, `{"items":[%s],"total_count":%d}`, strings.Join(rows, ","), total)
		default:
			fmt.Fprint(w, `{"items":[],"total_count":0}`)
		}
	})
	defer server.Close()
	out, err := runModelsUsage(t, "json")
	if err != nil {
		t.Fatal(err)
	}
	if got := modelsSummary(t, out); len(got) != total {
		t.Errorf("found %d of %d prompts", len(got), total)
	}
}

func TestModelsUsageRefusesABadPattern(t *testing.T) {
	f := &fakeModelsAPI{}
	server := f.serve(t)
	defer server.Close()
	for _, pattern := range []string{"gpt-[4", ""} {
		if _, err := runModelsUsage(t, "json", "--model="+pattern+","); err == nil {
			t.Errorf("--model %q should be refused", pattern)
		}
	}
}
