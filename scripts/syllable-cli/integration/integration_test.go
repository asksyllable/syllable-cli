//go:build integration

// Package integration_test runs black-box CRUD tests against a live Syllable
// instance by invoking the CLI binary as a subprocess.
//
// Auth — set one of:
//
//	SYLLABLE_API_KEY   — API key used directly (non-interactive / CI)
//	SYLLABLE_ORG       — org whose key is read from ~/.syllable/config.yaml (local dev)
//
// Optional env vars:
//
//	SYLLABLE_ENV              — named environment (default: prod)
//	SYLLABLE_CLI_BINARY       — path to CLI binary (default: ../syllable)
//	SYLLABLE_TOOL_SERVICE_ID  — integer service ID; enables TestToolsCRUD
//	SYLLABLE_TEST_CALLER_ID   — phone number; enables TestOutboundCampaignsCRUD
package integration_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// TestMain — build binary, run tests, always clean up
// ---------------------------------------------------------------------------

func TestMain(m *testing.M) {
	initConfig()

	// Require an auth source: SYLLABLE_API_KEY (direct) or SYLLABLE_ORG (config).
	if org == "" && os.Getenv("SYLLABLE_API_KEY") == "" {
		fmt.Fprintln(os.Stderr, "Set SYLLABLE_API_KEY or SYLLABLE_ORG to run integration tests")
		os.Exit(0)
	}

	// Run cleanup even on Ctrl+C / kill, so an aborted run doesn't leak the
	// resources it created into the test org (#139).
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		fmt.Fprintln(os.Stderr, "interrupted — cleaning up created test resources")
		runCleanup()
		os.Exit(1)
	}()

	code := m.Run()
	runCleanup()
	os.Exit(code)
}

// ---------------------------------------------------------------------------
// Language Groups
// ---------------------------------------------------------------------------

func TestLanguageGroupsCRUD(t *testing.T) {
	name := testName("LangGroup")

	// Create
	out := mustRunCLI(t, "language-groups", "create", "--name", name)
	id := mustExtractField(t, out, "id")
	t.Logf("created language group id=%s", id)

	registerDelete("language-groups", "delete", id)

	// Get
	out = mustRunCLI(t, "language-groups", "get", id)
	assertContains(t, string(out), name)

	// List
	out = mustRunCLI(t, "language-groups", "list", "--search", "[TEST-INTEG]")
	assertContains(t, string(out), name)

	// Update
	updName := name + " Updated"
	updateBody := map[string]interface{}{
		"id":                               id,
		"name":                             updName,
		"language_configs":                 []interface{}{},
		"skip_current_language_in_message": false,
	}
	f := writeTempJSON(t, updateBody)
	out = mustRunCLIUpdate(t, "language-groups", "update", id, "--file", f)
	assertContains(t, string(out), updName)

	// Delete
	mustRunCLI(t, "language-groups", "delete", id)
}

// ---------------------------------------------------------------------------
// Custom Messages (Greetings)
// ---------------------------------------------------------------------------

func TestCustomMessagesCRUD(t *testing.T) {
	name := testName("Greeting")

	// Create
	out := mustRunCLI(t, "custom-messages", "create",
		"--name", name,
		"--text", "Hello, this is a test greeting.",
	)
	id := mustExtractField(t, out, "id")
	t.Logf("created custom message id=%s", id)

	registerDelete("custom-messages", "delete", id)

	// Get
	out = mustRunCLI(t, "custom-messages", "get", id)
	assertContains(t, string(out), name)

	// List
	out = mustRunCLI(t, "custom-messages", "list", "--search", "[TEST-INTEG]")
	assertContains(t, string(out), name)

	// Update
	updName := name + " Updated"
	updateBody := map[string]interface{}{
		"id":       id,
		"name":     updName,
		"text":     "Hello, this is an updated test greeting.",
		"type":     "greeting",
		"label":    "",
		"rules":    []interface{}{},
		"preamble": nil,
		"subject":  nil,
	}
	f := writeTempJSON(t, updateBody)
	out = mustRunCLIUpdate(t, "custom-messages", "update", id, "--file", f)
	assertContains(t, string(out), updName)

	// Delete
	mustRunCLI(t, "custom-messages", "delete", id)
}

// ---------------------------------------------------------------------------
// Prompts
// ---------------------------------------------------------------------------

func TestPromptsCRUD(t *testing.T) {
	name := testName("Prompt")

	createBody := map[string]interface{}{
		"name":        name,
		"description": "Integration test prompt",
		"type":        "prompt_v1",
		"context":     "You are a test assistant.",
		"tools":       []interface{}{},
		"llm_config": map[string]interface{}{
			"provider": "openai",
			"model":    "gpt-4.1",
			"version":  "2025-04-14",
		},
		"session_end_enabled": false,
	}
	f := writeTempJSON(t, createBody)

	// Create
	out := mustRunCLI(t, "prompts", "create", "--file", f)
	id := mustExtractField(t, out, "id")
	t.Logf("created prompt id=%s", id)

	registerDelete("prompts", "delete", id)

	// Get
	out = mustRunCLI(t, "prompts", "get", id)
	assertContains(t, string(out), name)

	// List
	out = mustRunCLI(t, "prompts", "list", "--search", "[TEST-INTEG]")
	assertContains(t, string(out), name)

	// Update
	updName := name + " Updated"
	updateBody := map[string]interface{}{
		"id":          id,
		"name":        updName,
		"description": "Updated integration test prompt",
		"type":        "prompt_v1",
		"context":     "You are an updated test assistant.",
		"tools":       []interface{}{},
		"llm_config": map[string]interface{}{
			"provider": "openai",
			"model":    "gpt-4.1",
			"version":  "2025-04-14",
		},
		"session_end_enabled": false,
	}
	uf := writeTempJSON(t, updateBody)
	out = mustRunCLIUpdate(t, "prompts", "update", id, "--file", uf)
	assertContains(t, string(out), updName)

	// Delete
	mustRunCLI(t, "prompts", "delete", id)
}

// ---------------------------------------------------------------------------
// Agents
// ---------------------------------------------------------------------------

func TestAgentsCRUD(t *testing.T) {
	// First create a prompt and greeting to attach to the agent
	greetingBody := map[string]interface{}{
		"name": testName("Agent Greeting"),
		"text": "Test agent greeting.",
		"type": "greeting",
	}
	gf := writeTempJSON(t, greetingBody)
	gOut := mustRunCLI(t, "custom-messages", "create", "--file", gf)
	greetingID := mustExtractField(t, gOut, "id")
	registerDelete("custom-messages", "delete", greetingID)

	promptBody := map[string]interface{}{
		"name":    testName("Agent Prompt"),
		"type":    "prompt_v1",
		"context": "You are a test agent assistant.",
		"tools":   []interface{}{},
		"llm_config": map[string]interface{}{
			"provider": "openai",
			"model":    "gpt-4.1",
			"version":  "2025-04-14",
		},
		"session_end_enabled": false,
	}
	pf := writeTempJSON(t, promptBody)
	pOut := mustRunCLI(t, "prompts", "create", "--file", pf)
	promptID := mustExtractField(t, pOut, "id")
	registerDelete("prompts", "delete", promptID)

	name := testName("Agent")
	createBody := map[string]interface{}{
		"name":                 name,
		"description":          "Integration test agent",
		"type":                 "ca_v1",
		"prompt_id":            promptID,
		"custom_message_id":    greetingID,
		"language_group_id":    nil,
		"timezone":             "America/New_York",
		"stt_provider":         "Deepgram Nova 3",
		"wait_sound":           "Keyboard 1",
		"agent_initiated":      false,
		"variables":            map[string]interface{}{},
		"tool_headers":         map[string]interface{}{},
		"prompt_tool_defaults": []interface{}{},
		"labels":               []interface{}{},
	}
	af := writeTempJSON(t, createBody)

	// Create
	out := mustRunCLI(t, "agents", "create", "--file", af)
	id := mustExtractField(t, out, "id")
	t.Logf("created agent id=%s", id)

	registerDelete("agents", "delete", id)

	// Get
	out = mustRunCLI(t, "agents", "get", id)
	assertContains(t, string(out), name)

	// List
	out = mustRunCLI(t, "agents", "list", "--search", "[TEST-INTEG]")
	assertContains(t, string(out), name)

	// Update
	updName := name + " Updated"
	updateBody := map[string]interface{}{
		"id":                   id,
		"name":                 updName,
		"description":          "Updated integration test agent",
		"type":                 "ca_v1",
		"prompt_id":            promptID,
		"custom_message_id":    greetingID,
		"language_group_id":    nil,
		"timezone":             "America/New_York",
		"stt_provider":         "Deepgram Nova 3",
		"wait_sound":           "Keyboard 1",
		"agent_initiated":      false,
		"variables":            map[string]interface{}{},
		"tool_headers":         map[string]interface{}{},
		"prompt_tool_defaults": []interface{}{},
		"labels":               []interface{}{},
	}
	uf := writeTempJSON(t, updateBody)
	out = mustRunCLIUpdate(t, "agents", "update", id, "--file", uf)
	assertContains(t, string(out), updName)

	// Delete
	mustRunCLI(t, "agents", "delete", id)
}

// ---------------------------------------------------------------------------
// Directory Members
// ---------------------------------------------------------------------------

func TestDirectoryCRUD(t *testing.T) {
	name := testName("DirMember")

	// Create
	out := mustRunCLI(t, "directory", "create",
		"--name", name,
		"--type", "individual",
	)
	id := mustExtractField(t, out, "id")
	t.Logf("created directory member id=%s", id)

	registerDelete("directory", "delete", id)

	// Get
	out = mustRunCLI(t, "directory", "get", id)
	assertContains(t, string(out), name)

	// List
	out = mustRunCLI(t, "directory", "list", "--search", "[TEST-INTEG]")
	assertContains(t, string(out), name)

	// Update — directory update PUTs to /{id} but the API also requires id in body
	updName := name + " Updated"
	updateBody := map[string]interface{}{
		"id":       id,
		"name":     updName,
		"type":     "individual",
		"comments": "updated by integration test",
	}
	f := writeTempJSON(t, updateBody)
	out = mustRunCLIUpdate(t, "directory", "update", id, "--file", f)
	assertContains(t, string(out), updName)

	// Delete
	mustRunCLI(t, "directory", "delete", id)
}

// ---------------------------------------------------------------------------
// Tools (gated on SYLLABLE_TOOL_SERVICE_ID)
// ---------------------------------------------------------------------------

func TestToolsCRUD(t *testing.T) {
	serviceID := os.Getenv("SYLLABLE_TOOL_SERVICE_ID")
	if serviceID == "" {
		t.Skip("SYLLABLE_TOOL_SERVICE_ID not set; skipping tool tests")
	}

	toolName := "test-integ-tool-" + runID

	f := writeTempJSON(t, integrationToolBody(t, toolName, serviceID, "Integration test tool"))

	// Create
	out := mustRunCLI(t, "tools", "create", "--file", f)
	// tools use name as identifier, not numeric ID
	name := mustExtractField(t, out, "name")
	toolID := mustExtractField(t, out, "id")
	t.Logf("created tool name=%s id=%s", name, toolID)

	registerDelete("tools", "delete", name)

	// Get (uses name, not ID)
	out = mustRunCLI(t, "tools", "get", name)
	assertContains(t, string(out), name)

	// List
	out = mustRunCLI(t, "tools", "list", "--search", "test-integ-tool")
	assertContains(t, string(out), name)

	// Update
	// PUT is a full replacement keyed by the numeric id (get -> edit -> put).
	updateBody := integrationToolBody(t, name, serviceID, "Updated integration test tool")
	id, err := strconv.Atoi(toolID)
	if err != nil {
		t.Fatalf("tool id %q is not an integer: %v", toolID, err)
	}
	updateBody["id"] = id
	uf := writeTempJSON(t, updateBody)
	out = mustRunCLIUpdate(t, "tools", "update", name, "--file", uf)
	assertContains(t, string(out), name)

	// Delete
	mustRunCLI(t, "tools", "delete", name)
}

// integrationToolBody builds a minimal endpoint tool in the current API shape:
// definition.type is "endpoint" and the OpenAI-style schema sits under
// tool.function (see .claude/skills/syllable-cli/references/payload-examples.md).
func integrationToolBody(t *testing.T, name, serviceID, description string) map[string]interface{} {
	t.Helper()
	id, err := strconv.Atoi(serviceID)
	if err != nil {
		t.Fatalf("SYLLABLE_TOOL_SERVICE_ID must be an integer: %v", err)
	}
	return map[string]interface{}{
		"name":       name,
		"service_id": id,
		"definition": map[string]interface{}{
			"type": "endpoint",
			"endpoint": map[string]interface{}{
				"url":               "https://httpbin.org/get",
				"method":            "get",
				"argument_location": "query",
			},
			"tool": map[string]interface{}{
				"type": "function",
				"function": map[string]interface{}{
					"name":        name,
					"description": description,
					"parameters": map[string]interface{}{
						"type":       "object",
						"properties": map[string]interface{}{},
						"required":   []interface{}{},
					},
				},
			},
			"static_parameters": []interface{}{},
		},
	}
}

// ---------------------------------------------------------------------------
// Outbound Campaigns (gated on SYLLABLE_TEST_CALLER_ID)
// ---------------------------------------------------------------------------

func TestOutboundCampaignsCRUD(t *testing.T) {
	callerID := os.Getenv("SYLLABLE_TEST_CALLER_ID")
	if callerID == "" {
		t.Skip("SYLLABLE_TEST_CALLER_ID not set; skipping outbound campaign tests")
	}

	name := testName("Campaign")

	// Create
	out := mustRunCLI(t, "outbound", "campaigns", "create",
		"--name", name,
		"--caller-id", callerID,
	)
	id := mustExtractField(t, out, "id")
	t.Logf("created outbound campaign id=%s", id)

	registerDelete("outbound", "campaigns", "delete", id)

	// Get
	out = mustRunCLI(t, "outbound", "campaigns", "get", id)
	assertContains(t, string(out), name)

	// List
	out = mustRunCLI(t, "outbound", "campaigns", "list")
	assertContains(t, string(out), name)

	// Update — outbound campaigns PUT to /{id}
	updName := name + " Updated"
	updateBody := map[string]interface{}{
		"campaign_name":      updName,
		"caller_id":          callerID,
		"description":        "Updated by integration test",
		"campaign_variables": map[string]interface{}{},
		"active_days":        []interface{}{},
	}
	uf := writeTempJSON(t, updateBody)
	out = mustRunCLIUpdate(t, "outbound", "campaigns", "update", id, "--file", uf)
	assertContains(t, string(out), updName)

	// Delete
	mustRunCLI(t, "outbound", "campaigns", "delete", id)
}

// ---------------------------------------------------------------------------
// Agent Labels (read-only) — spec-sync v0.0.3
// ---------------------------------------------------------------------------

func TestAgentsLabels(t *testing.T) {
	// Read-only listing; the org may have zero labels. mustRunCLI fails the test
	// on a non-zero exit, so a clean call proves the command, path, and auth all
	// work against the live API.
	mustRunCLI(t, "agents", "labels")
}

// ---------------------------------------------------------------------------
// Session Timeline (read-only) — spec-sync
// ---------------------------------------------------------------------------

func TestSessionsTimeline(t *testing.T) {
	// List sessions, then fetch the timeline for the first one. A fresh CI org
	// may have no sessions, so skip rather than fail when the list is empty.
	// --include-test so a throwaway CI org (whose sessions are likely test
	// sessions) still has a session to exercise the timeline endpoint against.
	out := mustRunCLI(t, "sessions", "list", "--limit", "1", "--include-test")
	var listed struct {
		Items []struct {
			SessionID string `json:"session_id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(out, &listed); err != nil {
		t.Fatalf("parse sessions list: %v (raw: %s)", err, string(out))
	}
	if len(listed.Items) == 0 || listed.Items[0].SessionID == "" {
		t.Skip("no sessions in this org; skipping timeline test")
	}

	// A clean exit proves the path, auth, and response parsing all work.
	timeline := mustRunCLI(t, "sessions", "timeline", listed.Items[0].SessionID)
	if !json.Valid(timeline) {
		t.Fatalf("timeline output is not valid JSON: %s", string(timeline))
	}
}

// ---------------------------------------------------------------------------
// Organization SIP IP Ranges — spec-sync v0.0.3
// ---------------------------------------------------------------------------

func TestOrganizationsSipIPRangesCRUD(t *testing.T) {
	// TEST-NET-3 (RFC 5737) — reserved for documentation, safe to create/delete.
	// A per-run /28 block, so an overlapping run can't collide on the same range.
	block := time.Now().UnixNano() % 16 * 16
	cidr := fmt.Sprintf("203.0.113.%d/28", block)

	// Create
	out := mustRunCLI(t, "organizations", "sip-ip-ranges", "create", "--type", "signaling", "--ip-range", cidr)
	id := mustExtractField(t, out, "id")
	t.Logf("created sip-ip-range id=%s", id)
	registerDelete("organizations", "sip-ip-ranges", "delete", id)

	// List — should include the range we created
	out = mustRunCLI(t, "organizations", "sip-ip-ranges", "list")
	assertContains(t, string(out), cidr)

	// Update the CIDR, then confirm via list
	updated := fmt.Sprintf("203.0.113.%d/29", block)
	mustRunCLIUpdate(t, "organizations", "sip-ip-ranges", "update", id, "--ip-range", updated)
	out = mustRunCLI(t, "organizations", "sip-ip-ranges", "list")
	assertContains(t, string(out), updated)

	// Delete
	mustRunCLI(t, "organizations", "sip-ip-ranges", "delete", id)
}

// ---------------------------------------------------------------------------
// Tool History (gated on SYLLABLE_TEST_TOOL_ID — needs an existing tool)
// ---------------------------------------------------------------------------

func TestToolsHistory(t *testing.T) {
	toolID := os.Getenv("SYLLABLE_TEST_TOOL_ID")
	if toolID == "" {
		t.Skip("SYLLABLE_TEST_TOOL_ID not set; skipping tool history test")
	}
	out := mustRunCLI(t, "tools", "history", toolID)
	assertContains(t, string(out), "items")
}

// ---------------------------------------------------------------------------
// Custom message history, prompt labels, directory tag keys — spec-sync 2026-10
// ---------------------------------------------------------------------------

func TestCustomMessagesHistory(t *testing.T) {
	name := testName("GreetingHistory")
	out := mustRunCLI(t, "custom-messages", "create",
		"--name", name,
		"--text", "Hello, this is a test greeting.",
	)
	id := mustExtractField(t, out, "id")
	registerDelete("custom-messages", "delete", id)

	out = runCLIUnlessUndeployed(t, "history", "custom-messages", "history", id)
	var history struct {
		Items []struct {
			VersionNumber json.Number `json:"version_number"`
		} `json:"items"`
	}
	if err := json.Unmarshal(out, &history); err != nil {
		t.Fatalf("parse history: %v (raw: %s)", err, string(out))
	}
	if len(history.Items) == 0 {
		t.Fatalf("expected at least one version for a new custom message, got: %s", string(out))
	}

	version := history.Items[0].VersionNumber.String()
	out = mustRunCLI(t, "custom-messages", "get-version", id, version)
	assertContains(t, string(out), name)
}

func TestPromptsListActiveLabels(t *testing.T) {
	// Read-only listing; the org may have zero prompt labels.
	runCLIUnlessUndeployed(t, "labels", "prompts", "list-active-labels")
}

func TestDirectoryTagKeyExists(t *testing.T) {
	// Read-only lookup of a key no member should carry.
	runCLIUnlessUndeployed(t, "tag-key-exists", "directory", "tag-key-exists", "--key", "test-integ-unused-key")
}

// ---------------------------------------------------------------------------
// Twilio A2P compliance check (gated — needs a Twilio channel + number)
// ---------------------------------------------------------------------------

func TestChannelsTwilioVerifyA2p(t *testing.T) {
	channelID := os.Getenv("SYLLABLE_TEST_CHANNEL_ID")
	phone := os.Getenv("SYLLABLE_TEST_PHONE")
	if channelID == "" || phone == "" {
		t.Skip("SYLLABLE_TEST_CHANNEL_ID / SYLLABLE_TEST_PHONE not set; skipping A2P compliance test")
	}
	out := mustRunCLI(t, "channels", "twilio", "numbers-verify-a2p-compliance", channelID, "--phone", phone)
	assertContains(t, string(out), "a2p_approved")
}

func TestChannelsTwilioSmsSetupOptions(t *testing.T) {
	// Read-only. Its sibling `numbers sms-setup` changes a number's SMS setup
	// and can purchase a number, so it has no live test.
	channelID := os.Getenv("SYLLABLE_TEST_CHANNEL_ID")
	if channelID == "" {
		t.Skip("SYLLABLE_TEST_CHANNEL_ID not set; skipping SMS setup options")
	}
	out := runCLIUnlessUndeployed(t, "sms-setup", "channels", "twilio", "numbers", "sms-setup-options", channelID)
	assertContains(t, string(out), "services")
}

// ---------------------------------------------------------------------------
// Bridge Phrases — spec-sync v0.0.3
// ---------------------------------------------------------------------------

func TestBridgePhrasesCRUD(t *testing.T) {
	name := testName("BridgePhrases")

	// Create. is_default is left false — at most one non-deleted config per
	// suborg may be the default, so claiming it would fight the org's real one.
	out := mustRunCLI(t, "bridge-phrases", "create", "--name", name, "--description", "integration test config")
	id := mustExtractField(t, out, "id")
	t.Logf("created bridge phrases config id=%s", id)

	registerDelete("bridge-phrases", "delete", id)

	// Get
	out = mustRunCLI(t, "bridge-phrases", "get", id)
	assertContains(t, string(out), name)

	// List
	out = mustRunCLI(t, "bridge-phrases", "list", "--search", "[TEST-INTEG]")
	assertContains(t, string(out), name)

	// Update — exercises the nested config payload the inline create can't send:
	// a default phrase set, a per-language override, and a per-tool override.
	updName := name + " Updated"
	// `id` is deliberately omitted so the positional argument is injected by
	// ensureBodyIdentifier as a JSON *integer*. mustExtractField returns a
	// string, and a body id that's already present is passed through untouched —
	// so spelling it here would send "id":"7" and pass only while the backend
	// coerces it (#116). Omitting it exercises both the correct wire type and the
	// path real users hit.
	updateBody := map[string]interface{}{
		"name":        updName,
		"description": "integration test config",
		"config": map[string]interface{}{
			"phrases": map[string]interface{}{
				"messages": []string{"One moment, please.", "Let me check on that."},
				"localized": map[string]interface{}{
					"es-US": map[string]interface{}{"messages": []string{"Un momento, por favor."}},
				},
			},
			"tools": []interface{}{
				map[string]interface{}{
					"tool_name": "integration_probe_tool",
					"phrases":   map[string]interface{}{"messages": []string{"Checking now."}},
				},
			},
			"smart_turn_timeout_seconds": 1.5,
			"randomize_bridge_phrases":   true,
		},
		"edit_comments": "updated by integration test",
	}
	f := writeTempJSON(t, updateBody)
	out = mustRunCLIUpdate(t, "bridge-phrases", "update", id, "--file", f)
	assertContains(t, string(out), updName)

	// Read back and assert on *typed* values. Every field written above is
	// checked, because the failure mode here is a silent drop: the API answers
	// 200 whether or not it stored a nested field, so anything not asserted is
	// not actually covered.
	//
	// Parsed rather than substring-matched: PrintJSON runs the server's bytes
	// through json.Indent, which preserves its colon spacing, so `"k": v` vs
	// `"k":v` is not ours to depend on.
	out = mustRunCLI(t, "bridge-phrases", "get", id, "--output", "json")
	var got struct {
		Config struct {
			Phrases struct {
				Messages  []string `json:"messages"`
				Localized map[string]struct {
					Messages []string `json:"messages"`
				} `json:"localized"`
			} `json:"phrases"`
			Tools []struct {
				ToolName string `json:"tool_name"`
				Phrases  struct {
					Messages []string `json:"messages"`
				} `json:"phrases"`
			} `json:"tools"`
			SmartTurnTimeoutSeconds *float64 `json:"smart_turn_timeout_seconds"`
			RandomizeBridgePhrases  bool     `json:"randomize_bridge_phrases"`
		} `json:"config"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("read-back is not valid JSON: %v (raw: %s)", err, out)
	}

	if len(got.Config.Phrases.Messages) != 2 || got.Config.Phrases.Messages[0] != "One moment, please." {
		t.Errorf("default phrases did not round-trip: %#v", got.Config.Phrases.Messages)
	}
	es, ok := got.Config.Phrases.Localized["es-US"]
	if !ok || len(es.Messages) != 1 || es.Messages[0] != "Un momento, por favor." {
		t.Errorf("es-US localization did not round-trip: %#v", got.Config.Phrases.Localized)
	}
	if len(got.Config.Tools) != 1 || got.Config.Tools[0].ToolName != "integration_probe_tool" {
		t.Errorf("per-tool override did not round-trip: %#v", got.Config.Tools)
	} else if msgs := got.Config.Tools[0].Phrases.Messages; len(msgs) != 1 || msgs[0] != "Checking now." {
		t.Errorf("per-tool phrases did not round-trip: %#v", msgs)
	}
	if got.Config.SmartTurnTimeoutSeconds == nil || *got.Config.SmartTurnTimeoutSeconds != 1.5 {
		t.Errorf("smart_turn_timeout_seconds did not persist: %v", got.Config.SmartTurnTimeoutSeconds)
	}
	if !got.Config.RandomizeBridgePhrases {
		t.Error("randomize_bridge_phrases did not persist (sent true, read back false)")
	}

	// Delete
	mustRunCLI(t, "bridge-phrases", "delete", id)
}
