package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// pagedAgents serves n agents in pages, like the API.
func pagedAgents(n int, asked *[]string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		*asked = append(*asked, r.URL.Query().Encode())
		var rows []string
		for i := page * limit; i < min((page+1)*limit, n); i++ {
			rows = append(rows, fmt.Sprintf(`{"id":%d,"name":"agent-%d"}`, i+1, i+1))
		}
		fmt.Fprintf(w, `{"items":[%s],"page":%d,"page_size":%d,"total_count":%d}`, strings.Join(rows, ","), page, limit, n)
	}
}

func TestListAllReadsEveryPage(t *testing.T) {
	var asked []string
	server := setupTestServer(t, pagedAgents(60, &asked))
	defer server.Close()
	oldOutput := viper.GetString("output")
	t.Cleanup(func() { viper.Set("output", oldOutput) })

	run := func(format string, args ...string) (string, error) {
		viper.Set("output", format)
		root := agentsCmd()
		if err := bindSDKQueryParameters(root); err != nil {
			t.Fatal(err)
		}
		root.SilenceErrors, root.SilenceUsage = true, true
		root.SetArgs(args)
		var err error
		out := captureStdout(func() { err = root.Execute() })
		return out, err
	}

	out, err := run("table", "list", "--all", "--search", "agent")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "agent-60") || !strings.Contains(out, "Total: 60") {
		t.Errorf("the table should hold every agent:\n%s", out)
	}
	for _, query := range asked {
		if !strings.Contains(query, "search_field_values=agent") {
			t.Errorf("a page dropped the search filter: %s", query)
		}
	}

	out, err = run("json", "list", "--all")
	if err != nil {
		t.Fatal(err)
	}
	var list struct {
		Items []struct{ ID int } `json:"items"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil || len(list.Items) != 60 {
		t.Errorf("got %d agents, %v", len(list.Items), err)
	}

	for _, extra := range []string{"--limit=50", "--page=1"} {
		asked = nil
		if _, err := run("json", "list", "--all", extra); err == nil || len(asked) != 0 {
			t.Errorf("--all %s should be refused before any request, got %v", extra, err)
		}
	}

	asked = nil
	if _, err := run("json", "list"); err != nil || len(asked) != 1 {
		t.Errorf("without --all a list is still one request, sent %d (%v)", len(asked), err)
	}
}

// Every list the API serves in pages must offer --all, on hand-written and
// generated commands alike.
func TestEveryPagedListOffersAll(t *testing.T) {
	operations, err := loadSDKOperations()
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	walkCommands(rootCmd, func(c *cobra.Command) {
		operation, ok := operations[c.Annotations["syllable.sdk.operation"]]
		if !ok {
			return
		}
		if has := c.Flags().Lookup(allPagesFlag) != nil; has != sdkOperationHasPages(operation) {
			t.Errorf("%s: has --all is %v, but the API serves it in pages is %v", c.CommandPath(), has, !has)
		} else if has {
			found++
			// The spec-sync bot reads these flags as request fields, which --all isn't.
			if slices.Contains(newOperationEntry(rootCmd, c, operation).Flags, allPagesFlag) {
				t.Errorf("%s: the operation map lists --all as a request field", c.CommandPath())
			}
		}
	})
	if found < 30 {
		t.Errorf("only %d lists offer --all", found)
	}
}

func TestTimeoutHints(t *testing.T) {
	find := func(args ...string) *cobra.Command {
		c, _, err := rootCmd.Find(args)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	timeout := fmt.Errorf("executing request: %w", context.DeadlineExceeded)
	cases := []struct {
		cmd  *cobra.Command
		want string
	}{
		{find("agents", "list"), "with --all"},
		{find("agents", "get"), "--request-timeout"},
		{find("agents", "update"), "may or may not have gone through"},
		{nil, "--request-timeout"},
	}
	for _, tc := range cases {
		if hint := hintForError(tc.cmd, timeout); !strings.Contains(hint, tc.want) {
			t.Errorf("hint %q should mention %q", hint, tc.want)
		}
	}
	if hint := hintForError(find("agents", "list"), fmt.Errorf("something else")); hint != "" {
		t.Errorf("unexpected hint for another error: %q", hint)
	}
}
