# Syllable CLI

A command-line interface for managing the [Syllable AI platform](https://syllable.ai). Built in Go using [Cobra](https://github.com/spf13/cobra).

For deeper platform reference, see [docs.syllable.ai](https://docs.syllable.ai).

The embedded API spec is synced to [Syllable SDK 1.0.68](https://github.com/asksyllable/syllable-sdk-typescript/tree/6c6fc6f906f103b763dcffa65ccc6ea2403883d4).

## Contents

- [Installation](#installation)
- [Configuration](#configuration)
- [Quick Start](#quick-start)
- [How It Works](#how-it-works)
- [Global Flags](#global-flags)
- [Safety Switches](#safety-switches)
- [Output Formats](#output-formats)
- [Scripting and Automation](#scripting-and-automation)
- [Commands](#commands)
- [Troubleshooting](#troubleshooting)
- [Claude Code Skill](#claude-code-skill)
- [Feedback](#feedback)

---

## Installation

### Homebrew (macOS and Linux — recommended)

```bash
brew tap asksyllable/syllable-cli https://github.com/asksyllable/syllable-cli
brew install --cask syllable
```

Upgrades are handled by Homebrew in the usual way:

```bash
brew upgrade --cask syllable
```

### Install script (macOS and Linux)

```bash
curl -fsSL https://github.com/asksyllable/syllable-cli/releases/latest/download/install.sh | sh
```

Installs to `/usr/local/bin/syllable`. If that directory isn't writable, falls back to `~/.local/bin/syllable`.

To install a specific version:

```bash
curl -fsSL https://github.com/asksyllable/syllable-cli/releases/latest/download/install.sh | sh -s v1.2.3
```

### Manual download

Download the archive for your platform from the [releases page](https://github.com/asksyllable/syllable-cli/releases/latest), verify the checksum, extract, and move `syllable` onto your `$PATH`.

### Build from source (requires Go 1.24+)

```bash
git clone https://github.com/asksyllable/syllable-cli
cd syllable-cli/scripts/syllable-cli
go build -o syllable .
```

### Shell Completion

Enable tab completion for your shell:

```bash
# Bash
syllable completion bash > /etc/bash_completion.d/syllable

# Zsh
syllable completion zsh > "${fpath[1]}/_syllable"

# Fish
syllable completion fish > ~/.config/fish/completions/syllable.fish
```

---

## Configuration

Run the setup command to configure orgs, API keys, and environments:

```bash
syllable setup
```

This opens a browser UI. Use it any time you need to add an org, add an environment, or rotate a key. Do not edit `~/.syllable/config.yaml` by hand.

### Config File Structure

`~/.syllable/config.yaml` supports multiple orgs and environments:

```yaml
default_org: acme

orgs:
  acme:
    aliases: [ah, acme-health]
    api_key: sk-prod-...
    envs:
      staging:
        api_key: sk-staging-...

environments:
  staging:
    base_url: https://staging.syllable.cloud
```

An org's `api_key` covers every environment that has no key of its own under `envs`.

`aliases` are other names for the org, which `syllable setup` shows as **Other names**. Each one works with `--org`, so `--org ah` means `--org acme`. Two orgs can't share a name.

Built-in environment alias (no config needed): `prod`. Other environments come from `syllable setup`.

If the file has a mistake that makes it unreadable, `syllable setup` stops, names the line, and leaves the file unchanged. Fix that line and run it again.

---

## Quick Start

```bash
# Check the version
syllable --version

# List agents
syllable agents list

# Get a specific agent
syllable agents get 42

# Use a different org or environment
syllable --org acme --env staging agents list

# Create a resource from a JSON file
syllable agents create --file agent.json

# Delete a resource
syllable agents delete 42
```

---

## How It Works

Syllable is a platform for building custom AI voice and chat agents. Resources are layered — each depends on the ones below it:

```
Data Sources → Tools + Services → Prompts → Agents → Channels/Targets → Users
```

**Data Sources** are knowledge bases (text blobs) that agents can search during a conversation. They connect to agents indirectly — you create a tool that references the data source, add that tool to a prompt, and attach the prompt to an agent. Data sources do not connect to agents directly.

**Services** are centralized credential stores. They handle authentication (Basic, Bearer, or custom headers) for tools, so you configure credentials once and reuse them across many tools.

**Tools** are APIs that agents call during live sessions — to look up data, schedule appointments, transfer calls, and more. Every tool is backed by a service for auth. Three types exist: agent tools (called during user sessions), step tools (structured multi-step workflows), and system tools (pre-built platform tools like hangup, transfer, and web_search).

**Prompts** are natural language instruction sets that define how an agent behaves. They reference the LLM to use (e.g., `gpt-4o`, `gemini-2.0-flash`), the tools available, and the tone and rules the agent follows. Prompts are automatically versioned — every edit creates a new version, and you can roll back at any time.

**Agents** are the deployable AI systems that talk to users. Each agent is configured with a prompt, an optional opening message, a timezone, speech-to-text settings, and session variables for personalization. Each agent maps one-to-one to a channel target (a specific phone number or chat ID). A test channel is auto-generated for every agent so you can test before going live.

**Channels** are the communication modes (voice, SMS, chat). A target is the specific address within a channel — a phone number like `+18002832940` or a chat ID like `chat-1-org-3` — where an agent operates.

For a visual overview of the platform, see [docs.syllable.ai](https://docs.syllable.ai).

---

## Global Flags

These flags work on every command:

| Flag | Default | Description |
|------|---------|-------------|
| `--org NAME` | `default_org` in config | Select org by its name or one of its other names (looks up API key from config) |
| `--env NAME` | `SYLLABLE_ENV`, then `default_env` in config | Select environment (`prod` is built-in; others from config) |
| `--yes` / `-y` | — | Skip the confirmation prompt on destructive commands |
| `--output` / `-o` | `table` | Output format: `table` or `json` |
| `--fields` | — | Columns to show in table output (e.g. `id,name`) |
| `--dry-run` | `false` | Show the request that would be sent, without sending it |
| `--debug` | `false` | Print full HTTP request/response to stderr |
| `--config PATH` | `~/.syllable/config.yaml` | Config file location |
| `--version` / `-v` | — | Print version and exit |

Auth comes from the `SYLLABLE_API_KEY` env var (CI/scripts) or `syllable setup` config; there is no `--api-key`/`--base-url` flag.

### List Flags

All `list` subcommands also support:

| Flag | Default | Description |
|------|---------|-------------|
| `--page N` | `0` | Page number (0-based) |
| `--limit N` | `25` | Results per page |
| `--all` | off | Read the whole list in small pages. Can't be combined with `--page` or `--limit` |
| `--search TEXT` | — | Filter results (see [Search Fields](#search-fields)) |

Use `--all` when you need every item, such as for an audit or a bulk change. One request with a high `--limit` can take longer than the 30-second timeout in a big org.

Each agent in a list comes with its whole prompt and the definition of every tool, so a big list is slow to download. If you don't need those, ask only for the fields you do need. In one org, 200 agents took 2 seconds that way instead of 15:

```bash
syllable agents list --all --api-fields id,name,prompt_id -o json
```

---

## Safety Switches

These environment variables guard against mistakes, which helps when a script or an AI agent runs the CLI. Nothing changes unless you set one.

| Variable | What it does |
|----------|--------------|
| `SYLLABLE_READONLY=true` | Refuses every command that makes a change, before anything is sent |
| `SYLLABLE_ALLOW_DELETE=false` | Refuses every delete, even with `--yes`. This includes `outbound batches remove-requests` |
| `SYLLABLE_WRITE_LOG=/full/path/writes.log` | Adds a line to that file for every change that is sent |

- **Previews:** `--dry-run` works with all of them, because it sends nothing.
- **One delete:** when deletes are off, put `SYLLABLE_ALLOW_DELETE=true` in front of a command to allow just that one.
- **What's on:** `syllable status` lists the switches that are set.
- **Version:** they need CLI 2.11.0 or newer. An older CLI ignores them without a warning, so if `syllable status` doesn't list a switch you set, update the CLI.
- **Limits:** anyone who can run the CLI can change these, so they aren't access control.

Read-only mode allows every lookup, and these commands, which send a request without changing your setup: `agents send-test-message`, `agents card-click`, `channels twilio numbers-verify-a2p-compliance`, `dashboards list`, `dashboards fetch-info`, `dashboards sessions`, `dashboards session-events`, `dashboards session-summary`, `dashboards session-transfers`, `language-groups sample`, `outbound campaigns excluded-dates`, `sessions recording`, `voice-groups sample`. A test message can still make the agent use its real tools, such as booking an appointment.
It also allows `outbound batches upload` with `--validate-only`, which only checks the file.

The write log holds the time, org, environment, command, ID, and result of each change. It never holds what was sent, and it masks email addresses and phone numbers.

```json
{"time":"2026-12-22T18:04:05Z","org":"acme","env":"prod","command":"agents update","resource":"42","result":"ok","status":200}
```

- `created` holds the ID of a new item.
- `result` is `ok`, `failed`, or `unknown`. Unknown means the change may or may not have gone through, for example after a timeout, Ctrl-C, or a retry, so check.
- If the file can't be opened, the change isn't sent.

---

## Output Formats

### Table (default)

Human-readable, aligned columns. Good for browsing:

```
ID   NAME              TYPE   UPDATED
--   ----              ----   -------
42   Support Bot       ca_v1  2024-01-15
```

### JSON

Full API response, pretty-printed. Good for scripting:

```bash
syllable agents get 42 --output json
```

### Filtering Columns

Use `--fields` to show only the columns you care about (case-insensitive):

```bash
syllable agents list --fields id,name
syllable sessions list --fields session_id,timestamp,agent,duration
```

---

## Scripting and Automation

### Pipe to jq

```bash
syllable agents list --output json | jq '.items[] | {id, name}'
```

### Read from stdin with `--file -`

Any command that takes `--file` also accepts `-` to read JSON from stdin:

```bash
# Fetch an agent, rename it, push it back
syllable agents get 42 --output json \
  | jq '.name = "Updated Name"' \
  | syllable agents update 42 --file -
```

### Dry Run

See exactly what would be sent to the API — method, URL, and full request body — without making any changes:

```bash
syllable agents create --name "Test Bot" --type voice --prompt-id 10 --timezone UTC --dry-run
```

```json
{
  "body": {"name": "Test Bot", "type": "voice", "prompt_id": "10", "timezone": "UTC", ...},
  "dry_run": true,
  "method": "POST",
  "url": "https://api.syllable.cloud/api/v1/agents/"
}
```

### Debug Mode

Print full HTTP request and response details to stderr (API key is masked):

```bash
syllable agents list --debug 2>debug.log
```

### Structured Errors for Scripts

When using `--output json`, errors are machine-readable:

```json
{
  "error": {
    "status_code": 422,
    "detail": {"detail": [{"loc": ["body", "name"], "msg": "field required"}]},
    "hint": "Validation failed on: name. Use `syllable schema list` to find the schema..."
  }
}
```

---

## Commands

### SDK parameter and request parity

Commands expose the query parameters declared by SDK 1.0.68. Use a command's `--help` for its available options, including sorting, date ranges, API projection, filters, deletion reasons, and response formats. `--fields` selects table columns; `--api-fields` selects fields requested from the API.

```bash
syllable agents list --order-by updated_at --order-by-direction desc --api-fields id,name
syllable sessions list --include-test --search-fields agent_name --search-values "Support"
syllable agents list --search-fields name --search-values "A, B" --search-fields id --search-values 17
syllable outbound batches results <id> --reference-id REF --status STATUS --insights-status STATUS
syllable roles delete <id> --new-role-id <replacement-id> --reason "Replace obsolete role"
```

Repeat `--search-fields` and `--search-values` once per paired value; commas within a value are literal. The plural options replace the convenience `--search` / `--search-field` pair. Explicit empty strings, zero, and false values are sent when supplied. API options are scoped to their operation, so a workflow activation's estimate lookup does not inherit unrelated filters.

Full JSON input is also available for `agents send-test-message`, workflow `activate`, `users delete`, directory `restore`, and Twilio `numbers-verify-a2p-compliance`. Use `--file -` for stdin. For these full-body actions, put body fields in the file rather than combining it with their inline body flags; positional identifiers must agree with the body. JSON numbers and explicit null values are preserved.

```bash
syllable agents send-test-message <id> --file test-message.json
syllable insights workflows activate <id> --file activation.json
syllable directory restore <id> --comments ""
syllable language-groups sample --file voice.json > sample.bin
```

Transport options include `--request-timeout 45s` (explicit `0` disables the timeout), `--retries 3`, `--retry-delay`, `--retry-max-delay`, `--retry-exponent`, `--retry-max-elapsed-time`, `--retry-statuses`, and `--retry-connection-errors`. Existing operation-specific timeouts remain when no override is supplied. Retries default to zero; retrying mutating requests also requires `--retry-writes`. `--user-agent`, `--upload-filename`, and `--upload-content-type` expose request and multipart metadata controls.

The [SDK differential suite](tests/sdk-parity/README.md) compares the real pinned SDK and CLI against one local mock server. It covers all 188 allowed operations and 339 query declarations; organization create/delete remain console-only. This contract coverage is separate from live workflow results, experiment routing, and card interaction tests.

### Agents

Agents are the AI systems that communicate with users. Each agent is configured with a prompt, a timezone, an optional opening message, session variables for personalization, and optional tool headers. Each channel target has one assigned agent; experiments can split its traffic across agent variants. A test channel is auto-generated for every agent for pre-production testing.

```bash
syllable agents list [--search TEXT]
syllable agents get <id>
syllable agents create --name NAME --type TYPE --prompt-id ID --timezone TZ
syllable agents create --file agent.json
syllable agents update <id> --file agent.json
syllable agents delete <id>
syllable agents labels
syllable agents voices [--selected-voice VOICE]  # repeat to include multiple saved voices
syllable agents stt-providers [--selected-provider PROVIDER]
syllable agents card-click <test-id> --action-id ID --action-type cta|action
```

Voice, STT, and LLM catalogs report lifecycle status, sunset dates, and fallbacks. Selection flags include a saved retired option in the response. The SDK removed `Deepgram Nova 3 (On-Prem)` from `AgentSttProvider`; inspect `agents stt-providers` before selecting a replacement.

### Experiments

Experiments split one channel target's traffic across agent variants. Use two or more different agents, weights of at least 1 totaling 100, and exactly one control. Only draft experiments can be updated or started; stop a running experiment before deleting it.

```bash
syllable experiments list [--search TEXT] [--search-field FIELD]
syllable experiments get <id>
syllable experiments create --file experiment.json
syllable experiments update <id> --file experiment-update.json
syllable experiments start <id>
syllable experiments results <id>
syllable experiments stop <id>
syllable experiments delete <id>
```

Example create body:

```json
{
  "name": "Shorter greeting",
  "target_id": 7,
  "variants": [
    {"name": "Control", "agent_id": 10, "weight": 50, "is_control": true},
    {"name": "Short greeting", "agent_id": 11, "weight": 50}
  ]
}
```

Updates use `ExperimentUpdateRequest`: include `name` and the complete `variants` set (required on every update, at least two). The target is set on creation. `start` returns the experiment and any warnings; `results` reports session counts per variant. Session JSON includes experiment and variant attribution.

`experiments list` supports `--page`, `--limit`, `--order-by`, `--order-by-direction`, `--start-date`, and `--end-date`. Use `--api-fields id,name,status` to select API response fields; `--fields` selects table columns. Create/update accept `--file -` for stdin.

### Channels

Channels define how users reach agents — voice, SMS, or chat. A target is the specific phone number or chat ID where an agent is active. Each target has one assigned agent; a running experiment can split its traffic across agent variants. Twilio voice channels can be fully configured via the CLI; other channel types should be configured through the SDK or platform UI.

```bash
syllable channels list [--search TEXT]
syllable channels create --file channel.json
syllable channels update <id> --file channel.json

# Targets
syllable channels targets list
syllable channels targets get <channel-id> <target-id>
syllable channels targets create <channel-id> --file target.json
syllable channels targets update <channel-id> <target-id> --file target.json
syllable channels targets delete <channel-id> <target-id>

# Twilio integration
syllable channels twilio get <channel-id>
syllable channels twilio create --file twilio.json
syllable channels twilio numbers-list <channel-id>
syllable channels twilio numbers-add <channel-id> --file number.json
syllable channels twilio numbers-verify-a2p-compliance <channel-id> --phone +18042221111
syllable channels twilio numbers sms-setup-options <channel-id>
syllable channels twilio numbers sms-setup <channel-id> --file sms-setup.json   # changes live telephony; purchase_action "buy" buys a number
```

### Conversations

Conversations are grouped views of session activity. Use date filters to scope results; dates are ISO 8601 (`2024-01-01T00:00:00Z`).

```bash
syllable conversations list [--start-date DATE] [--end-date DATE] [--search TEXT]
```

### Prompts

Prompts are natural language instruction sets that define agent behavior, backed by an LLM (Azure OpenAI, Google, or OpenAI). Key fields include the provider, model (e.g., `gpt-4o`, `gpt-4.1`, `gemini-2.0-flash`), temperature (0 = deterministic, higher = more creative), seed (deprecated upstream; avoid in new prompts), and the list of tools the agent may call. Every edit to a prompt creates a new version automatically — use `prompts history` to view past versions and restore them if needed.

```bash
syllable prompts list [--search TEXT]
syllable prompts get <id>
syllable prompts create --file prompt.json
syllable prompts update <id> --file prompt.json
syllable prompts delete <id>
syllable prompts history <id>
syllable prompts supported-llms [--selected-model MODEL]
```

### Models

See which prompts and insight tools run on each AI model, with the agents and workflows that use them. Shutoff dates come from the platform's model catalog. The same model can have different dates at different providers.

```bash
syllable models usage --retiring            # what needs moving, soonest first
syllable models usage --model gpt-4.1       # one model; also openai/gpt-4.1 or "gpt-4*"
```

### Tools

Tools are APIs that agents call during live sessions — for example, to look up records, schedule appointments, transfer calls, or search the web. Each tool is backed by a Service that handles authentication. Tools are referenced in prompts, which makes them available to agents. Three types exist: agent tools (called during user sessions), step tools (structured multi-step workflows), and system tools (pre-built platform tools ready to use, such as `hangup`, `transfer`, and `web_search`).

```bash
syllable tools list [--search TEXT]
syllable tools get <id>
syllable tools create --name NAME --service-id ID
syllable tools create --file tool.json
syllable tools update <id> --file tool.json
syllable tools delete <id>
syllable tools history <id>
```

### Sessions

Sessions are individual voice or chat conversations. Each session captures the transcript, an AI summary, all tool calls with their arguments and API responses, duration (for voice), channel, and test/live status. Use `transcript`, `timeline`, `summary`, `latency`, and `recording` subcommands to pull specific session data. The `timeline` subcommand returns a single consolidated, time-ordered stream of transcript turns, tool calls, and latency events with offsets from the session start.

```bash
syllable sessions list [--start-date DATE] [--end-date DATE]
syllable sessions get <id>
syllable sessions transcript <id>
syllable sessions timeline <id>
syllable sessions summary <id>
syllable sessions latency <id>
syllable sessions recording <id>
```

`sessions transcript` shows **Complete** when the API confirms that all expected messages and tool calls have arrived. **Unconfirmed** means records may still be arriving or the session lacks the counts needed to verify completeness.

If you poll for `"transcript_complete": true` in JSON output, use exponential backoff and set a time limit. Web chat, SMS, email, and older sessions can stay **Unconfirmed** indefinitely.

### Outbound

Outbound campaigns are planned calling efforts — they define the agent making calls, the caller ID shown to recipients, the call rate per hour, and operating hours. Batches are CSV contact lists attached to a campaign; the CSV must include `reference_id` (unique identifier) and `target` (E.164 phone number, e.g., `+14155551234`). Additional CSV columns are passed as variables to the agent prompt. A campaign can have multiple batches.

```bash
# Campaigns
syllable outbound campaigns list [--search TEXT]
syllable outbound campaigns get <id>
syllable outbound campaigns create --name NAME --caller-id PHONE
syllable outbound campaigns create --file campaign.json
syllable outbound campaigns update <id> --file campaign.json
syllable outbound campaigns delete <id>

# Batches
syllable outbound batches list [--search TEXT]
syllable outbound batches get <id>
syllable outbound batches create --file batch.json
syllable outbound batches results <id>
syllable outbound batches add-requests <id> --file requests.json
syllable outbound batches remove-requests <id> --file requests.json
```

### Users

Users are platform accounts. `users me` looks up the email configured during setup; it requires that email because the API has no key-identity endpoint.

```bash
syllable users list [--search TEXT]
syllable users get <email>
syllable users me
syllable users create --email EMAIL --role-id ID [--first-name NAME] [--last-name NAME]
syllable users create --file user.json
syllable users update <email> --file user.json
syllable users delete <email>
syllable users send-email <email> [--skip-auth]
```

The SDK supports an anonymous `users send-email` request when `--skip-auth=true` is explicit. This command can run without configured credentials; all other platform commands require an API key. It sends a real email, so use a controlled address for live testing.

### Directory

The directory is a member/contact list used for call routing and agent-initiated transfers. It stores names, numbers, and metadata that agents can look up at runtime.

```bash
syllable directory list [--search TEXT] [--include-deleted] [--status active|deleted|all] [--format normalized|raw]
syllable directory get <id>
syllable directory create --name NAME --type TYPE
syllable directory update <id> --file member.json
syllable directory delete <id>
```

`--status` overrides `--include-deleted`. The default excludes soft-deleted members and returns normalized directory values; `--format raw` returns stored values.

### Insights

Insights workflows automatically evaluate call sessions or recordings using LLMs. Three workflow types are available: Agent (analyzes the AI agent portion of a call), Transfer (includes post-transfer legs), and Folder (processes uploaded recordings). Workflows produce structured outputs (boolean, string, integer, array) that feed into dashboards.

```bash
syllable insights workflows list
syllable insights workflows get <id>
syllable insights workflows create --file workflow.json
syllable insights workflows activate <id>
syllable insights workflows inactivate <id>
syllable insights workflows executions <id> [--search STATUS]
syllable insights workflows executions-summary <id> [--start-date DATE] [--end-date DATE]
syllable insights workflows sessions <id> [--search SESSION_ID] [--search-field session_id|status]
syllable insights workflows files <id> [--search TEXT] [--search-field filename|status]

syllable insights folders list
syllable insights folders get <id>
syllable insights folders files <id>

syllable insights tool-configs list
syllable insights tool-configs get <id>

syllable insights tool-definitions
```

Workflow execution/session/file lists support pagination, sorting, and date filters. The summary counts pending, processing, completed, and failed executions, filtered on `created_at` with an inclusive start and exclusive end. Use JSON output for session/file results grouped by tool and insight key. Execution lists also accept `--api-fields`.

### New configuration and response fields

Use `--file` and the schema explorer for nested configuration fields: campaign `outreach_override_rules` (`days` and `dates` schedule overrides), custom-message rule `holidays`, directory extension `sip_transfer_mode`, tool-definition `response_display`, and voicemail `voicemail_detection_v2_pre_speech_timeout`. `sessions transcript` JSON now exposes `transcript_complete` and per-turn `stt_confidence`. Resource JSON includes lifecycle `validation_issues` where supported.

### Custom Messages

Custom messages are opening greetings that an agent plays or sends at the start of a session. They are configured per-agent.

```bash
syllable custom-messages list [--search TEXT]
syllable custom-messages get <id>
syllable custom-messages create --name NAME --text TEXT
syllable custom-messages update <id> --file message.json
syllable custom-messages delete <id>
syllable custom-messages history <id> [--order-by-direction asc|desc]
syllable custom-messages get-version <id> <version>
```

### Bridge Phrases

Bridge phrases are the hold phrases an agent speaks while a tool call is in flight ("One moment, please."). A config carries a default phrase set, optional per-tool overrides, and optional per-language variants.

```bash
syllable bridge-phrases list [--search TEXT]
syllable bridge-phrases get <id>
syllable bridge-phrases create --name NAME [--description TEXT] [--default]
syllable bridge-phrases create --file bridge-phrases.json
syllable bridge-phrases update <id> --file bridge-phrases.json
syllable bridge-phrases delete <id>
```

The inline `create` flags make a config with an empty phrase set. To set the phrases themselves, use `--file` — `syllable schema get BridgePhrasesCreateRequest` shows the full body:

```json
{
  "name": "Inbound Hold",
  "config": {
    "phrases": {
      "messages": ["One moment, please.", "Let me check on that."],
      "localized": { "es-US": { "messages": ["Un momento, por favor."] } }
    },
    "tools": [
      { "tool_name": "lookup_order", "phrases": { "messages": ["Checking your order."] } }
    ],
    "smart_turn_timeout_seconds": 1.5,
    "randomize_bridge_phrases": true
  }
}
```

Notes:

- **`update` replaces the fields you send**, so fetch first rather than sending a partial body: `syllable bridge-phrases get 1 --output json | jq '.name = "Renamed"' | syllable bridge-phrases update 1 --file -`. Omitting `is_default` preserves the current flag.
- **At most one non-deleted config per suborg may be the default.** Marking a second one is rejected with a 400 (`Another bridge phrases config is already marked as the default for this suborg`) — unset the current default first. New agents pick up the suborg default automatically when created without an explicit `bridge_phrases_id`.
- **Names are unique per suborg** among non-deleted configs — creating or renaming to a name that already exists is rejected with a 400.
- **Attach a config to an agent** by setting the agent's `bridge_phrases_id` field.
- **A config with agents attached cannot be deleted** — the API returns a 400 (`Cannot delete bridge phrases config with associated agents`). Clear or repoint each agent's `bridge_phrases_id` first; `get` shows the attached agents.
- `get` summarizes the nested config (phrase counts, languages, tool names); use `--output json` for the full phrase lists.
- **Not the same as `conversation-config bridges`**, which reads and writes a *single* config scoped to the org, an agent, or a tool. The two share vocabulary, overlap in effect, and have **separate storage**.

> **Which one should you use?** A write to the wrong surface returns 200 and changes nothing the agent uses, so it's worth confirming first. Check the Console: does the agent's config page let you set a bridge phrase config per agent?
>
> - **Yes** → use `bridge-phrases`.
> - **No** → use `conversation-config bridges-update`.
>
> `conversation-config` is slated for deprecation, so `bridge-phrases` is the forward-looking choice.

### Schema Explorer

Browse and inspect API data schemas — uses embedded OpenAPI spec, no API call needed:

```bash
# List all schemas
syllable schema list

# Filter by name
syllable schema list --filter agent

# See a schema's full definition
syllable schema get AgentCreate
syllable schema get PromptCreateRequest --output json
```

Use this when you need to know what fields a create or update body requires.

### Other Resources

| Command | Subcommands | Notes |
|---------|------------|-------|
| `data-sources` | list, get, create, update, delete | Text knowledge bases for agents. Name must have no whitespace. Connect to agents via a tool, not directly. |
| `services` | list, get, create, update, delete | Credential store for tool auth (Basic, Bearer, or custom headers). Credentials are masked and not stored by Syllable after configuration. |
| `voice-groups` | list, get, create, update, delete | Voice configuration for agents. |
| `language-groups` | list, get, create, update, delete | **Deprecated** — use `voice-groups` instead. |
| `roles` | list, get, create, update, delete | User roles with associated permissions. |
| `incidents` | list, get, create, update, delete, organizations | Platform incident tracking. |
| `pronunciations` | list, get-csv, metadata | Custom TTS pronunciation dictionary. Downloadable as CSV. |
| `session-labels` | list, get, create | Manual annotations on sessions (rating, issue category, notes). **Once a label is added to a session, it cannot be updated or deleted.** |
| `session-debug` | by-session-id, by-sid, tool-result | Low-level session diagnostics. |
| `takeouts` | create, get, download | Data export jobs — create, poll with get, then download. |
| `events` | list | Platform event log. |
| `permissions` | list | System-wide permissions (read-only). |
| `conversation-config` | bridges, bridges-update | A single bridge-phrase config scoped to the org, an agent (`--agent-id`), or a tool (`--tool-name`). **Slated for deprecation** in favor of [`bridge-phrases`](#bridge-phrases), which manages named configs you attach to agents — confirm which surface your org uses before writing either. |
| `dashboards` | list, fetch-info, ~~sessions~~, ~~session-events~~, ~~session-transfers~~, ~~session-summary~~ | The `sessions`, `session-events`, `session-transfers`, and `session-summary` endpoints are **deprecated** — use `list` and `fetch-info` instead. |
| `organizations` | get, update, sip-ip-ranges | The current org — no create or delete (high blast radius; use the console). `sip-ip-ranges` (list, create, update, delete) manages signaling/media SIP IP ranges in CIDR notation. |

---

## Search Fields

The `--search` flag filters on different fields per resource:

| Resource | Searches on |
|----------|-------------|
| agents | name |
| prompts | name |
| tools | name |
| channels | name |
| sessions | agent_name |
| conversations | agent_name |
| outbound batches | batch_id |
| outbound campaigns | campaign_name |
| users | email |
| directory | name |
| custom messages | name |
| language groups | name |
| bridge phrases | name |
| organizations | display_name |

---

## Troubleshooting

**Auth errors (401)**
Run `syllable users me` to verify your API key is working. Re-run `syllable setup` to update it.

**Permission errors (403)**
Run `syllable permissions list` to see what your key can access.

**Resource not found (404)**
Use the `list` subcommand to find valid IDs: `syllable agents list --search "name"`.

**Validation errors (422)**
The error message names the specific field(s) that failed. Use `syllable schema list` and `syllable schema get <TypeName>` to see what the request body should look like.

**Unknown fields or unexpected output**
Add `--output json` to see the full raw API response. Add `--debug` to see the full HTTP exchange.

**Rebuilding after code changes**
```bash
cd scripts/syllable-cli
go build -o syllable .
go test ./...
```

---

## Claude Code Skill

This repo ships a [Claude Code](https://claude.com/claude-code) skill that teaches Claude how to drive the CLI — the full command surface plus API gotchas, multi-step recipes, and payload templates. It lives at [`.claude/skills/syllable-cli/`](.claude/skills/syllable-cli/) and is active automatically when you run Claude Code inside this repo. To use it in your own project, copy that directory into your repo's `.claude/skills/` — see its [README](.claude/skills/syllable-cli/README.md).

---

## Feedback

Bugs, feature requests, or questions about the CLI? [Open an issue](https://github.com/asksyllable/syllable-cli/issues) on GitHub.
