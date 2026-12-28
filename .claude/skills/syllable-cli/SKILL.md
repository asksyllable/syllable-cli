---
name: syllable-cli
description: |
  **Syllable CLI**: Go CLI for the Syllable platform — full CRUD on every resource plus API schema exploration. Load on ANY Syllable resource operation so its references (gotchas, common-patterns, payload-examples, telephony, variables, sessions, insights, outbound) load before issuing commands.
  - MANDATORY TRIGGERS: syllable cli, syllable status, syllable setup, syllable schema, syllable api, list agents, get agent, list prompts, get prompt, list sessions, fetch transcript, list channels, create agent, update agent, copy agent, clone agent, copy prompt, copy message, clone greeting, copy tool, copy channel, copy campaign, clone campaign, bulk update, across all agents, in all orgs, change greeting, change message, update open hours, update holiday hours, update transfer number, add directory member, transfer contact, configure api key, add new org, what fields does, AgentCreate, PromptCreate, explore api schema
---

# Syllable CLI

A Go CLI for managing the Syllable AI platform. Source and releases: **https://github.com/asksyllable/syllable-cli**

> **Docs synced to CLI v2.9.1** — bump this marker whenever these docs are updated for a new release.
>
> v2.9.1 (patch) highlights: field-only spec sync. Upstream spec refresh; no user-visible changes.
>
> v2.8.0 (minor) highlights: spec sync with new generated commands. New `channels twilio numbers sms-setup-options <channel-id>` lists a Twilio channel's messaging services, SMS-capable numbers, and any pending number purchase. New `channels twilio numbers sms-setup <channel-id> --file body.json` sets up SMS on an existing number (`source: existing`) or a new one (`source: new`; `purchase_action` is `check` by default, or `buy`); it changes live telephony and `buy` purchases a number, so preview with `--dry-run`. `channels available-targets` gains `--target-mode` (voice, chat, sms, email, whatsapp) to exclude only assignments in that mode. `sessions get` can now get a 202 while a session's details are still processing: the table view says so and how long to wait, and `-o json` prints the API's body (`code: SESSION_NOT_YET_AVAILABLE`, `retry_after_seconds`). Pronunciation CSV uploads return a new `warnings` list. New voices: ElevenLabs v4 voices (Flint, Jarnathan, Jessica, Lauren, Wyatt) with voice model `eleven_v4_turbo`, and Google Vindemiatrix in Cantonese and Swahili.
>
> v2.7.2 (patch) highlights: field-only spec sync. `prompts create`: `PromptCreateRequest.name` now has `maxLength: 255` (enforced by the API). `prompts update`: `PromptUpdateRequest.name` now has `maxLength: 255` (enforced by the API).

## Installation

**Homebrew (recommended for macOS/Linux):**
```bash
brew tap asksyllable/syllable-cli https://github.com/asksyllable/syllable-cli
brew install --cask syllable
```

**Install script:**
```bash
curl -fsSL https://github.com/asksyllable/syllable-cli/releases/latest/download/install.sh | sh
```

## Setup — First Time and Any Config Changes

Any time the user needs to configure the CLI — whether it's the first time, adding a new org, adding a new environment, or updating an API key — run:

```bash
syllable setup
```

This opens a browser UI where the user can safely manage all orgs, API keys, and environments. Always use this command for config changes — never edit `~/.syllable/config.yaml` directly or ask the user to paste API keys into the terminal.

**Trigger `syllable setup` whenever the user says things like:**
- "I need to add a new org"
- "Add a new environment"
- "Update my API key"
- "Set up credentials for [org]"
- "Call [org] something shorter" (setup has an **Other names** field, and `--org` accepts those names too)
- "I'm getting auth errors" (may need a key update)
- First use — if `~/.syllable/config.yaml` doesn't exist or has no orgs configured

**Check if setup is needed:**
```bash
test -f ~/.syllable/config.yaml && echo "configured" || echo "not configured"
```

**IMPORTANT — Never read or display config files.** The config at `~/.syllable/config.yaml` contains API keys. Never `cat`, `read`, `head`, or otherwise output its contents. Use `syllable setup` for any config changes and the `test -f` check above to verify it exists.

If setup says it couldn't read the config file, it stopped without changing anything. Tell the user which line the error names and ask them to fix it. Don't open the file yourself.

## Org & Environment Confirmation

**Before executing any command that reads or modifies platform resources, always confirm the target org and environment with the user.** Run `syllable status` first to see all configured orgs and environments:

```bash
syllable status
```

This shows each configured org, its environment(s), and whether an API key is present. Use it to:
- **Resolve vague user references** — e.g., "acme" → find the matching configured org name like `acme-health` or `acme`. An org's other names are listed after "also called", and `--org` accepts them
- **Discover org naming conventions** — see the exact short names configured
- **Confirm the target before executing** — especially for create, update, or delete operations
- **Verify environment** — ensure you're targeting prod vs. staging vs. dev

**Always tell the user which org and environment you're about to run against and get confirmation before proceeding**, particularly for write operations.

## Bridge Phrases — Confirm Which Config Surface First

Two commands write bridge phrases, with **separate storage**. Writing the wrong one appears to succeed and changes nothing the agent actually uses.

| Command | What it writes |
|---|---|
| `bridge-phrases` | Named, reusable configs, attached per agent via the agent's `bridge_phrases_id` |
| `conversation-config bridges-update` | A single config in place, scoped to the org / an agent (`--agent-id`) / a tool (`--tool-name`) |

**Before any bridge-phrase write, ask the user which of the two they mean. Do not guess, and do not default to one.**

**If the user doesn't know**, ask them to check the Console: **does the agent's config page let them set a bridge phrase config per agent?**

- **Yes** → use `bridge-phrases`.
- **No** → use `conversation-config bridges-update`.

`conversation-config` is **slated for deprecation**; `bridge-phrases` is the forward-looking surface. Until that lands, both are live and the question above is the only reliable way to tell which one an org is on — the API answers a write to either with a 200 regardless.

Reads skip only the which-surface question — the org & environment confirmation above still applies to them. When diagnosing, reading **both** is often the fastest way to find where an org's phrases actually live:

```bash
syllable bridge-phrases list
syllable conversation-config bridges
syllable conversation-config bridges --agent-id <id>
```

Full field shapes and gotchas: [`references/commands.md`](references/commands.md) § *Bridge Phrases*, [`references/gotchas.md`](references/gotchas.md) § *Bridge Phrases — two separate surfaces*.

## Quick Start

```bash
syllable --help
```

Select an org per command:
```bash
syllable --org acme agents list
syllable --org globex sessions list
```

If `default_org` is set in `~/.syllable/config.yaml`, it's used when `--org` is omitted.

## Global Flags

| Flag | Env Var | Default | Description |
|------|---------|---------|-------------|
| `--org` | -- | `default_org` in config | Org name to look up API key (e.g. `acme`, `globex`) |
| `--env` | `SYLLABLE_ENV` | `default_env` or `prod` | Named environment — selects its configured base URL and per-org credentials |
| `--output` / `-o` | -- | `table` | Output format: `table` or `json` |
| `--fields` | -- | -- | Comma-separated columns to show in table output (e.g. `id,name,type`) |
| `--config` | -- | `~/.syllable/config.yaml` | Config file path |
| `--dry-run` | -- | `false` | Preview API requests without executing them |
| `--debug` | -- | `false` | Print HTTP request/response details to stderr |

**Safety switches:** the user can set these environment variables. If one refuses a command, tell them and let them decide. Never turn a switch off yourself. `--dry-run` always works, and `syllable status` lists the switches that are set.

- `SYLLABLE_READONLY=true` refuses every change. Lookups, test messages, and voice samples still work.
- `SYLLABLE_ALLOW_DELETE=false` refuses every delete, even with `--yes`. When the user approves one exact delete, put `SYLLABLE_ALLOW_DELETE=true` in front of that command.
- `SYLLABLE_WRITE_LOG=/full/path/writes.log` records every change that is sent (time, org, env, command, ID, result), without its contents. A result of `unknown` means no answer came, so check whether the change went through.

## Common List Flags

For SDK 1.0.68 parameter parity, inspect each command's `--help`: sorting, date filters, API projection (`--api-fields`, separate from table `--fields`), repeated paired `--search-fields` / `--search-values`, and operation-specific filters are exposed wherever declared by the SDK. Repeat each plural search option per value; commas within values are literal. Explicit empty, zero, and false values are preserved.

Use full `--file` / stdin JSON on specialized body actions too: agent test messages, workflow activation, user deletion, directory restore, and Twilio A2P checks. Put all body fields in the file; don't combine it with their inline body flags. Numeric precision and explicit null are preserved. Legacy `language-groups sample` remains available alongside `voice-groups sample`.

Global HTTP controls include `--request-timeout`, opt-in `--retries` / `--retry-writes`, backoff/status/connection-error options, `--user-agent`, and multipart `--upload-filename` / `--upload-content-type`. Defaults retain existing timeouts and perform no retries. See `references/commands.md` for examples. Organization creation/deletion remain console-only.

All list commands support these flags:

| Flag | Default | Description |
|------|---------|-------------|
| `--page` | `0` | Page number (0-based) |
| `--limit` | `25` | Max items to return |
| `--all` | off | Read the whole list in small pages. Can't be combined with `--page` or `--limit` |
| `--search` | — | Search filter (field varies by resource — see table below) |
| `--search-field` | per-resource default below | Override which field `--search` filters on (free-form, passed to the API as `search_fields`) |

For sessions, the valid `--search-field` values are the `SessionProperties` enum — `syllable schema get SessionProperties` lists them (`agent_name`, `source`, `target`, `channel_manager_sid`, `prompt_name`, `is_outbound`, …). **String fields filter server-side; filter boolean fields (`is_test`, `is_outbound`) client-side with `jq`** — see `references/gotchas.md`.

**Default search field by resource:**

| Resource | `--search` filters on |
|----------|----------------------|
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
| insights workflows | name |
| insights folders | name |
| custom messages | name |
| language groups | name |
| organizations | display_name |

## Resources & Verbs (summary)

Every command takes the form `syllable [--org X] [--env Y] <resource> <verb> [args]`.

**Resources:** `agents`, `experiments`, `prompts`, `tools`, `services`, `channels` (+ `channels targets`, `channels twilio`, `channels available-targets`), `sessions`, `conversations`, `outbound batches`, `outbound campaigns`, `users`, `directory`, `insights workflows`, `insights folders`, `insights tool-configs`, `insights tool-definitions`, `custom-messages`, `language-groups` (deprecated → use `voice-groups`), `voice-groups`, `data-sources`, `roles`, `incidents`, `pronunciations`, `session-labels`, `session-debug`, `takeouts`, `events`, `permissions`, `bridge-phrases`, `conversation-config` (slated for deprecation → prefer `bridge-phrases`), `dashboards`, `organizations` (current-org get/update + sip-ip-ranges; no create/delete), `schema`, `status`.

**Standard verbs** (most resources):
```bash
syllable <resource> list [--page N] [--limit N] [--search TEXT]
syllable <resource> get <id>
syllable <resource> create --file body.json     # or inline flags (see references/commands.md)
syllable <resource> update <id> --file body.json # PUT, full replacement — see warning below
syllable <resource> delete <id> --yes            # destructive — see note below
```

> **Destructive commands confirm first.** `delete` prompts for a y/N confirmation.
> Running non-interactively (scripts, CI, **an agent driving the CLI**) you **must** pass
> `--yes`/`-y` or the command refuses with an error and does nothing. `--dry-run` previews
> the request without deleting. (`users delete-account` and the pronunciation-CSV commands
> keep their own `--confirm` flag.)

**Resource-specific verbs worth knowing inline:**

| Resource | Verbs |
|---|---|
| `prompts` | `history <id>`, `supported-llms [--selected-model MODEL]` |
| `models` | `usage [--retiring] [--model NAME]`: the prompts and insight tools on each AI model, with their agents and workflows. Use `--retiring` for models that are shutting off, soonest first. Dates differ by provider |
| `tools` | `history <tool-id>` (v1.7, version history); `get` accepts name **or** numeric ID (v1.7 — IDs resolved via the list endpoint) |
| `sessions` | `transcript <id>`, `timeline <id>`, `summary <id>`, `latency <id>`, `recording <id>`, `recording-stream --token <token>` |
| `outbound batches` | `results <id>`, `add-requests <id> --file …`, `remove-requests <id> --file …` |
| `channels` | `get <id>` (v1.7, resolved client-side via list), `targets list/get/create/update/delete`, `available-targets`, `twilio get/create/update/numbers-list/numbers-add/numbers-update/numbers-verify-a2p-compliance` (last is v1.7). **No top-level `channels delete`** — the API has no delete-channel op; remove a target with `channels targets delete <channel-id> <target-id>` (v1.8) |
| `agents` | `send-test-message <id> --test-id <id> [--session-start] --text "<msg>"`, `labels`, `voices [--selected-voice VOICE]`, `stt-providers [--selected-provider PROVIDER]`, `card-click <test-id> --action-id ID --action-type cta\|action` |
| `experiments` | standard CRUD plus `start <id>`, `stop <id>`, `results <id>`; create/update use `--file` and complete variant sets |
| `insights workflows` | `activate <id>`, `inactivate <id>`, `executions <id>`, `executions-summary <id>`, `sessions <id>`, `files <id>` |
| `insights folders` | `files <id>` |
| `users` | `me` (requires your email in config — fails loudly otherwise, v1.7), `send-email <email>` |
| `directory` | `history <id>`, `restore <id>`, `test <id> [--timestamp …]`, `download`, `upload --file …` |
| `organizations` | `get` (current org incl. Console SLUG), `update`, `sip-ip-ranges list/create/update/delete` (v1.7) — no org create/delete (intentionally not exposed) |
| `pronunciations` | `list`, `get-csv`, `metadata` |
| `session-debug` | `by-session-id <id>`, `by-sid <id> <sid>`, `tool-result <id> <tool-result-id>` |
| `takeouts` | `create --file …`, `get <id>`, `download <id> <file>` |
| `incidents` | `organizations` |
| `bridge-phrases` | standard CRUD (v2.1) — **named, reusable** hold-phrase configs attached to an agent via the agent's `bridge_phrases_id`. `update` is a PUT on the collection keyed by the body `id`. At most one non-deleted config per suborg may be `is_default`. **Confirm the surface before writing** — see § *Bridge Phrases — Confirm Which Config Surface First* |
| `conversation-config` | `bridges`, `bridges-update --file …` — both take optional `--agent-id`/`--tool-name` to scope the config to an agent or tool (v2.1); omit for the org default. Reads/writes a **single** config, not named resources. **Slated for deprecation** in favor of `bridge-phrases`; **confirm the surface before writing** — see § *Bridge Phrases — Confirm Which Config Surface First* |
| `dashboards` | `list`, `sessions`, `session-events`, `session-transfers`, `session-summary`, `fetch-info --name <name>` |
| `schema` | `list [--filter X]`, `get <SchemaName>` (local OpenAPI lookup, no API call; `-o json` is pure JSON since v1.7 — pipe straight to `jq`) |
| `status` | no verb — prints all configured orgs/envs (read-only, local config) |

**`<id>` for sessions is the numeric Syllable session ID** (e.g., `824`) — *not* the Twilio `CA<hex>` call SID. Any `session_id`-keyed call (`sessions get/transcript/summary`, `GET /sessions/full-summary/{session_id}`, `sdk.sessions.getById`) returns **400** on a `CA…` SID; that value is the session's `channel_manager_sid`. To resolve one from the other: `sessions list --search-field channel_manager_sid --search "CA…" -o json`. See [`references/sessions-and-debugging.md`](references/sessions-and-debugging.md).

**Generated commands.** When the API adds an endpoint that has no hand-written command, the CLI generates one from its spec, often under a new group. They are marked `[generated]` in `--help` listings and listed in [`references/commands.md`](references/commands.md) § *Generated commands*. Each takes path parameters as arguments and query parameters as flags, reads a JSON body from `--file` (or `--file -`), and prints the raw JSON response. Its `--help` lists the request body's required and optional fields with an example, and `--dry-run` reports missing required fields. Deletes and other body-less changes need `--yes` when run non-interactively.

For exact flag syntax, table-column listings, get-fields, inline-create flag sets, and resource-specific notes (e.g. `users get`/`update`/`delete`/`send-email` are keyed by **email address**, not a numeric ID), see [`references/commands.md`](references/commands.md).

For send-test-message conversation flow details (greeting / follow-up / silence / DTMF), see `references/commands.md` § *Conversation Test API*.

## Auth

All requests use the header:
```
Syllable-API-Key: <api-key>
```

Auth is skipped for `help` and `completion` commands. HTTP client timeout is 30 seconds. Change it with `--request-timeout`, or read a big list with `--all`.

**Headless / CI auth (v1.7+):** the `SYLLABLE_API_KEY` environment variable, when set, **takes priority over** `~/.syllable/config.yaml` — the CLI runs with no `syllable setup` at all (CI pipelines, scheduled routines, scripts). For interactive use keep using `syllable setup`; never echo, log, or hardcode a key when wiring the env var (inject it from a secret store).

## Dual Input Pattern

Most create commands support two modes:

1. **File mode:** `--file path/to/body.json` — reads a full JSON body from disk
2. **Inline flags:** Individual flags like `--name`, `--type`, etc. — builds a minimal body with default empty maps/arrays for nested fields
3. **Stdin:** `--file -` — reads JSON from stdin (useful for piping)

Update commands require `--file` (no inline flags).

## API Patterns

- **Endpoints:** `/api/v1/{resource}/?page=...&limit=...`
- **Search:** `&search_fields=<field>&search_field_values=<value>`
- **Date filters:** `&start_datetime=ISO8601&end_datetime=ISO8601`
- **Default page size:** 25 items
- **Table fallback:** If table format parsing fails, falls back to JSON output

## Update Commands Are Full Replacements (PUT, Not PATCH)

All `update` commands send a full PUT request — the server replaces the entire resource. **Any field omitted from the update body will be set to null or its default.** This means:

- Always start your update body from the full resource JSON (use `get <id> -o json` first)
- Include all required fields — especially large text fields like `context` on prompts, which have NOT NULL constraints and will cause a 500 error if omitted
- The pattern is: **get → edit → put**, not just patch the fields you want to change

**Positional ID is enforced (v1.7+).** On the body-routed update commands (`agents`, `prompts`, `custom-messages`, `language-groups` update by `id`; `users` by `email`; `tools` by `name`), the positional argument is now injected into the body when missing, and a body carrying a **different** identifier is a hard error before any request is sent (`positional argument "574" conflicts with id=575 in the request body`). Pre-1.7, the positional was silently ignored and the body's `id` decided what got updated — make the two match.

Example for prompts:
```bash
# Get the current state first
syllable --env staging prompts get 950 -o json > prompt-update.json

# Edit the file (change tools, llm_config, etc.)
# Then update with the full body
syllable --env staging prompts update 950 --file prompt-update.json
```

## Workflow Tips

- Use `--output json` to get raw API responses for scripting or piping to `jq`
- Use `--dry-run` to preview what API request would be sent before executing
- Use `--debug` to inspect HTTP request/response details when troubleshooting
- Create/update commands read a JSON body from `--file path/to/body.json` or `--file -` for stdin
- List commands default to 25 results per page. Use `--all` to read the whole list, or `--limit` and `--page` for one page
- **Bulk analysis with JSON list output:** `prompts list -o json` returns full prompt text (`context` field), `agent_count`, `llm_config`, `tools`, and all metadata for every prompt in a single call. This is far more efficient than calling `prompts get` on each prompt individually. The same applies to other resources — `agents list -o json`, `tools list -o json`, etc. all return complete objects. Use `--all` to fetch every resource for audits, bulk analysis, or scripting. It reads in small pages, because one request with a high `--limit` can take longer than the 30-second timeout in a big org.
- Source and releases: https://github.com/asksyllable/syllable-cli

## References

Detailed reference files (loaded on demand, not every session):

- `references/gotchas.md` — CLI/API gotchas: payload formats, validation rules, shell pitfalls, creation ordering, LLM config
- `references/common-patterns.md` — CLI recipes: data source wiring, cross-org cloning, tool reuse, variable config, batch testing
- `references/payload-examples.md` — JSON templates for tool, prompt, agent, and data source payloads
- `references/telephony-and-channels.md` — Telephony config fields, channel service enums, target modes, email/Twilio config, ReDi bridge phrases, campaign voicemail detection
- `references/variables-and-messages.md` — Variable syntax (3 formats with missing-value behaviors), system variables, message time-based rules, day-of-week enums
- `references/sessions-and-debugging.md` — Session fields, transcript structure, tool actions, latency analysis, session-debug commands, Console URL patterns
- `references/insights.md` — Insights system: folders, tool definitions, tool configs, workflows (lifecycle, conditions, activation), outputs
- `references/outbound-campaigns.md` — Campaign lifecycle, batch statuses, request statuses, results correlation, variable scoping
