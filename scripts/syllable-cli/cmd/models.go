package cmd

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/asksyllable/syllable-cli/internal/output"
	"github.com/spf13/cobra"
)

func modelsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "models",
		Short: "See what uses each AI model, and which models are shutting off",
		Example: `  # Everything on a model that is shutting off, soonest first
  syllable models usage --retiring

  # Everything on one model, or on a family of them
  syllable models usage --model gpt-4.1
  syllable models usage --model "openai/gpt-4*"`,
	}
	cmd.AddCommand(modelsUsageCmd())
	return cmd
}

func modelsUsageCmd() *cobra.Command {
	var filter modelFilter

	cmd := &cobra.Command{
		Use:   "usage",
		Short: "List the prompts and insight tools on each model, and what uses them",
		Long: `List the prompts and insight tools on each model, with the agents on each prompt
and the workflows on each insight tool. The table has one row per agent or workflow.

SHUTS_OFF is the date the platform's model catalog gives. The same model can have
different dates at different providers. "no longer offered" means the catalog
doesn't list the model anymore.

Use --retiring for what needs moving, soonest first.`,
		Example: `  syllable models usage --retiring
  syllable models usage --model gpt-4.1 --model gpt-4o
  syllable models usage --model "openai/gpt-4*" -o json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := filter.check(); err != nil {
				return err
			}
			defer statusLine("")
			uses, err := readModelUses(filter)
			if err != nil {
				return err
			}
			statusLine("")
			if getOutputFmt() == "json" {
				data, err := json.Marshal(map[string]interface{}{"items": uses, "total_count": len(uses)})
				if err != nil {
					return err
				}
				output.PrintJSON(data)
				return nil
			}
			printModelUses(uses)
			return nil
		},
	}

	cmd.Flags().BoolVar(&filter.retiring, "retiring", false, "Only models with a shutoff date, or that are no longer offered")
	cmd.Flags().StringSliceVar(&filter.names, "model", nil, `Only this model (e.g. gpt-4.1, openai/gpt-4.1, "gpt-4*"; comma-separated or repeated)`)
	return cmd
}

// modelUse is one prompt or insight tool, the model it runs on, and what uses it.
type modelUse struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	// Status is the catalog's active, deprecated, or retired, or "unlisted" for a
	// model the catalog doesn't have.
	Status     string      `json:"status"`
	SunsetDate *string     `json:"sunset_date"`
	Type       string      `json:"type"` // "prompt" or "insight_tool"
	ID         json.Number `json:"id"`
	Name       string      `json:"name"`
	UsedBy     []modelUser `json:"used_by"`
}

// modelUser is an agent on a prompt, or a workflow that runs an insight tool.
type modelUser struct {
	Type   string      `json:"type"` // "agent" or "workflow"
	ID     json.Number `json:"id"`
	Name   string      `json:"name"`
	Status string      `json:"status,omitempty"` // workflows only
}

const modelUnlisted = "unlisted"

type modelFilter struct {
	names    []string
	retiring bool
}

// check rejects a --model pattern that can never match, such as an unclosed "[".
func (f modelFilter) check() error {
	for _, name := range f.names {
		if _, err := path.Match(name, ""); err != nil || name == "" {
			return fmt.Errorf("--model %q isn't a valid model name or pattern", name)
		}
	}
	return nil
}

func (f modelFilter) matches(use modelUse) bool {
	if f.retiring && use.SunsetDate == nil && use.Status == "active" {
		return false
	}
	if len(f.names) == 0 {
		return true
	}
	model := strings.ToLower(use.Model)
	for _, name := range f.names {
		name = strings.ToLower(strings.TrimSpace(name))
		candidate := model
		if strings.Contains(name, "/") {
			candidate = strings.ToLower(use.Provider) + "/" + model
		}
		if ok, _ := path.Match(name, candidate); ok {
			return true
		}
	}
	return false
}

type modelConfig struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

// readModelUses finds every prompt and insight tool on a matching model, then
// what uses each one. Insight tools that run no model are left out.
func readModelUses(filter modelFilter) ([]modelUse, error) {
	statusLine("Reading the model catalog...")
	catalog, err := readModelCatalog()
	if err != nil {
		return nil, err
	}
	uses := []modelUse{}
	add := func(kind string, id json.Number, name string, config modelConfig) bool {
		use := modelUse{Provider: config.Provider, Model: config.Model, Status: modelUnlisted, Type: kind, ID: id, Name: name, UsedBy: []modelUser{}}
		if listed, ok := catalog[config]; ok {
			use.Status, use.SunsetDate = listed.Status, listed.SunsetDate
		}
		if !filter.matches(use) {
			return false
		}
		uses = append(uses, use)
		return true
	}

	statusLine("Reading prompts...")
	prompts, err := readWholeList[struct {
		ID         json.Number `json:"id"`
		Name       string      `json:"name"`
		LLMConfig  modelConfig `json:"llm_config"`
		AgentCount *int        `json:"agent_count"`
	}]("/api/v1/prompts/?fields=id&fields=name&fields=llm_config&fields=agent_count")
	if err != nil {
		return nil, err
	}
	var promptIDs []string
	counted := map[string]int{}
	for _, p := range prompts {
		if add("prompt", p.ID, p.Name, p.LLMConfig) && (p.AgentCount == nil || *p.AgentCount > 0) {
			promptIDs = append(promptIDs, p.ID.String())
			if p.AgentCount != nil {
				counted[p.ID.String()] = *p.AgentCount
			}
		}
	}
	agents, err := agentsOnPrompts(promptIDs)
	if err != nil {
		return nil, err
	}
	for _, id := range promptIDs {
		if n := len(agents[id]); n < counted[id] {
			fmt.Fprintf(os.Stderr, "warning: the API counts %d agents on prompt %s, but only %d turned up. Run this again to check.\n", counted[id], id, n)
		}
	}

	statusLine("Reading insight tools...")
	tools, err := readWholeList[struct {
		ID        json.Number `json:"id"`
		Name      string      `json:"name"`
		Arguments struct {
			LLMConfig *modelConfig `json:"llm_config"`
		} `json:"tool_arguments"`
	}]("/api/v1/insights/tool-configurations?fields=id&fields=name&fields=tool_arguments")
	if err != nil {
		return nil, err
	}
	anyTools := false
	for _, t := range tools {
		if t.Arguments.LLMConfig != nil && add("insight_tool", t.ID, t.Name, *t.Arguments.LLMConfig) {
			anyTools = true
		}
	}
	workflows := map[string][]modelUser{}
	if anyTools {
		if workflows, err = workflowsOnInsightTools(); err != nil {
			return nil, err
		}
	}

	for i := range uses {
		users := agents
		if uses[i].Type == "insight_tool" {
			users = workflows
		}
		uses[i].UsedBy = append(uses[i].UsedBy, users[uses[i].ID.String()]...)
	}
	slices.SortStableFunc(uses, compareModelUses)
	return uses, nil
}

type listedModel struct {
	Status     string
	SunsetDate *string
}

// readModelCatalog returns the platform's model catalog. It can list a model
// once per version. Prompts no longer choose a version, so the earliest shutoff
// date is the one to plan for.
func readModelCatalog() (map[modelConfig]listedModel, error) {
	data, _, err := apiClient.Get("/api/v1/prompts/llms/supported")
	if err != nil {
		return nil, err
	}
	var models []struct {
		modelConfig
		Status     string  `json:"status"`
		SunsetDate *string `json:"sunset_date"`
	}
	if err := json.Unmarshal(data, &models); err != nil {
		return nil, fmt.Errorf("parsing the model catalog: %w", err)
	}
	catalog := make(map[modelConfig]listedModel, len(models))
	for _, m := range models {
		listed, ok := catalog[m.modelConfig]
		if !ok || m.SunsetDate != nil && (listed.SunsetDate == nil || *m.SunsetDate < *listed.SunsetDate) {
			catalog[m.modelConfig] = listedModel{Status: m.Status, SunsetDate: m.SunsetDate}
		}
	}
	return catalog, nil
}

// agentLookups is how many prompts are looked up at once: enough to finish a
// big org in reasonable time without crowding the API.
const agentLookups = 4

// agentsOnPrompts finds the agents on each prompt. It asks prompt by prompt,
// because the API answers a filtered agent list much faster than a full one.
func agentsOnPrompts(promptIDs []string) (map[string][]modelUser, error) {
	var (
		mu     sync.Mutex
		wg     sync.WaitGroup
		failed error
		done   int
		found  = map[string][]modelUser{}
		slots  = make(chan struct{}, agentLookups)
	)
	for _, promptID := range promptIDs {
		slots <- struct{}{}
		mu.Lock()
		stop := failed != nil
		mu.Unlock()
		if stop {
			break // don't keep asking an API that is failing
		}
		wg.Add(1)
		go func(promptID string) {
			defer func() { <-slots; wg.Done() }()
			agents, err := readWholeList[struct {
				ID       json.Number `json:"id"`
				Name     string      `json:"name"`
				PromptID json.Number `json:"prompt_id"`
			}]("/api/v1/agents/?fields=id&fields=name&fields=prompt_id&search_fields=prompt_id&search_field_values=" + url.QueryEscape(promptID))
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed = cmp.Or(failed, err)
				return
			}
			for _, a := range agents {
				if a.PromptID.String() == promptID {
					found[promptID] = append(found[promptID], modelUser{Type: "agent", ID: a.ID, Name: a.Name})
				}
			}
			done++
			statusLine(fmt.Sprintf("Finding agents: %d of %d prompts...", done, len(promptIDs)))
		}(promptID)
	}
	wg.Wait()
	return found, failed
}

// workflowsOnInsightTools maps each insight tool to the workflows that run it.
func workflowsOnInsightTools() (map[string][]modelUser, error) {
	statusLine("Reading workflows...")
	workflows, err := readWholeList[struct {
		ID      json.Number   `json:"id"`
		Name    string        `json:"name"`
		Status  string        `json:"status"`
		ToolIDs []json.Number `json:"insight_tool_ids"`
	}]("/api/v1/insights/workflows/?fields=id&fields=name&fields=status&fields=insight_tool_ids")
	if err != nil {
		return nil, err
	}
	found := map[string][]modelUser{}
	for _, w := range workflows {
		slices.Sort(w.ToolIDs) // a workflow can run the same tool twice
		for _, toolID := range slices.Compact(w.ToolIDs) {
			found[toolID.String()] = append(found[toolID.String()], modelUser{Type: "workflow", ID: w.ID, Name: w.Name, Status: w.Status})
		}
	}
	return found, nil
}

// readWholeList reads every page of a list that a command needs in full.
func readWholeList[T any](path string) ([]T, error) {
	reader := *apiClient
	reader.AllPages = func(string, string) (string, bool) { return "id", true }
	data, _, err := reader.Get(path)
	if err != nil {
		return nil, err
	}
	var list struct {
		Items []T `json:"items"`
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("parsing the answer from %s: %w", strings.SplitN(path, "?", 2)[0], err)
	}
	return list.Items, nil
}

// compareModelUses puts what needs attention first: models already gone, then
// the soonest shutoff date, then the rest by name.
func compareModelUses(a, b modelUse) int {
	urgency := func(u modelUse) string {
		switch {
		case u.Status == modelUnlisted || u.Status == "retired":
			return "0"
		case u.SunsetDate != nil:
			return "1" + *u.SunsetDate
		}
		return "2"
	}
	number := func(n json.Number) int64 { v, _ := n.Int64(); return v }
	return cmp.Or(
		cmp.Compare(urgency(a), urgency(b)),
		cmp.Compare(a.Provider+"/"+a.Model, b.Provider+"/"+b.Model),
		-cmp.Compare(a.Type, b.Type), // prompts before insight tools
		cmp.Compare(number(a.ID), number(b.ID)),
	)
}

func printModelUses(uses []modelUse) {
	var rows [][]string
	prompts, tools, agents, activeWorkflows := 0, 0, map[json.Number]bool{}, map[json.Number]bool{}
	for _, use := range uses {
		kind := "prompt"
		if use.Type == "insight_tool" {
			kind = "insight tool"
			tools++
		} else {
			prompts++
		}
		shutsOff := ""
		switch {
		case use.Status == modelUnlisted:
			shutsOff = "no longer offered"
		case use.Status == "retired":
			shutsOff = "already off"
		case use.SunsetDate != nil:
			shutsOff = *use.SunsetDate
		}
		row := func(usedBy string) {
			rows = append(rows, []string{use.Provider + "/" + use.Model, shutsOff, kind, use.ID.String(), use.Name, usedBy})
		}
		if len(use.UsedBy) == 0 {
			row("nothing")
		}
		for _, user := range use.UsedBy {
			label := fmt.Sprintf("%s %s %s", user.Type, user.ID, user.Name)
			if user.Type == "agent" {
				agents[user.ID] = true
			} else {
				label += " (" + strings.ToLower(user.Status) + ")"
				if strings.EqualFold(user.Status, "active") {
					activeWorkflows[user.ID] = true
				}
			}
			row(label)
		}
	}
	printTable([]string{"MODEL", "SHUTS_OFF", "TYPE", "ID", "NAME", "USED_BY"}, rows)
	fmt.Printf("\nPrompts: %d (agents: %d). Insight tools: %d (active workflows: %d).\n", prompts, len(agents), tools, len(activeWorkflows))
}
