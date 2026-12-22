---
name: syllable-sync
description: >
  Reconciles the Syllable CLI Go codebase with a new OpenAPI spec file provided by
  the backend team. Use this skill whenever the user says the API has changed, they
  have a new openapi.json, endpoints were added or removed, or they want to sync/update
  the CLI. Also trigger when the user mentions "openapi", "spec diff", "new endpoints",
  "sync the CLI", or "update the CLI to match the API". The spec is sourced from the
  TypeScript SDK repo (asksyllable/syllable-sdk-typescript, main branch, openapi.json).
  This skill handles the full workflow: diff the specs, identify what changed, update
  Go cmd files, update docs, run tests.
---

# syllable-sync

Reconcile the Syllable CLI with a new version of the OpenAPI spec. This is a
guided, step-by-step workflow — follow each phase in order.

**Detection is automated:** `.github/workflows/spec-drift.yml` checks for drift
daily and files a `spec-drift` tracking issue — this skill is the *reconciliation*
half. A scheduled Claude Code routine can run this skill automatically (see
CONTRIBUTING.md → "Spec sync"). Always replace the embedded spec and update the
code that implements it in the **same** PR — never ship a spec-only bump.

## Key paths

| What | Where |
|------|-------|
| CLI source | `scripts/syllable-cli/` |
| Embedded spec | `scripts/syllable-cli/internal/spec/openapi.json` |
| Cmd files | `scripts/syllable-cli/cmd/` (one `.go` file per resource) |
| HTTP client | `scripts/syllable-cli/internal/client/client.go` |
| Diff script | `.claude/skills/syllable-sync/scripts/diff_specs.py` (repo-relative; committed) |
| Reviewed operation mappings | `scripts/syllable-cli/cmd/sdk_operations.go` |
| Spec-backed query flags | `scripts/syllable-cli/cmd/query_parameters.go` |
| Actual SDK differential tests | `tests/sdk-parity/` (exact package version, lockfile, implementation manifest) |

---

## Phase 1 — Get the new spec

The latest spec is published automatically when the TypeScript SDK is deployed:

```
https://raw.githubusercontent.com/asksyllable/syllable-sdk-typescript/main/openapi.json
```

Download it and copy the current embedded spec for comparison:

```bash
python3 -c "
import urllib.request
url = 'https://raw.githubusercontent.com/asksyllable/syllable-sdk-typescript/main/openapi.json'
data = urllib.request.urlopen(url, timeout=15).read()
open('/tmp/openapi_new.json', 'wb').write(data)
import json; d = json.loads(data)
print('Version:', d['info']['version'], '| Paths:', len(d['paths']), '| Schemas:', len(d['components']['schemas']))
"

cp scripts/syllable-cli/internal/spec/openapi.json /tmp/openapi_old.json
```

Compare the version in the new spec against the embedded one:
```bash
python3 -c "
import json
old = json.load(open('/tmp/openapi_old.json'))['info']['version']
new = json.load(open('/tmp/openapi_new.json'))['info']['version']
print(f'Embedded: {old}  →  SDK repo: {new}')
"
```

If the versions match, run the diff anyway — schema changes can land without a version bump
(as seen in practice). Only skip if the diff also shows no changes.

---

## Phase 2 — Diff the specs

Run the diff script and capture the output:

```bash
python3 .claude/skills/syllable-sync/scripts/diff_specs.py --exit-code \
  /tmp/openapi_old.json /tmp/openapi_new.json
```

The script reports:
- **NEW PATHS** — endpoints that don't exist in the current CLI
- **REMOVED PATHS** — endpoints the current CLI calls that are gone
- **CHANGED PATHS** — existing endpoints with new/removed HTTP methods
- **NEW SCHEMAS** — new request/response types (with fields)
- **REMOVED SCHEMAS** — types that no longer exist
- **CHANGED SCHEMAS** — field-level diffs on existing types
- **CHANGED OPERATION/SCHEMA CONTRACTS** — deep differences in parameters, request/response schemas, defaults, nullability, required fields, and constraints (including inside unions). Review these even when the shallow field-level report is unchanged.

Present the summary to the user and ask them to confirm before making any changes:
> "Here's what changed. Want me to proceed with updating the CLI?"

---

## Phase 3 — Plan the changes

Based on the diff output, categorize the work into a checklist:

**For each new operation:** after Phase 4, run `go generate ./cmd` (from
`scripts/syllable-cli`). It gives every new JSON operation that uses the API key a
generated command (named from its tag and operationId, frozen in
`cmd/generated_commands.json`) and refreshes the "Generated commands" blocks in
`AGENTS.md` and `references/commands.md`. Hand-write a command only for an operation
it reports it can't generate (uploads, downloads, form bodies, required header
parameters, anonymous calls). Optional headers become flags automatically. A generated command ships to users as soon as it's released, so a
later hand-written replacement must keep its name, or it's a breaking rename. To
hand-write one:
- [ ] Create `scripts/syllable-cli/cmd/widgets.go` following the standard pattern
- [ ] Register the new command in `scripts/syllable-cli/cmd/root.go`

**For each removed path group:**
- [ ] Remove or stub the corresponding cmd file
- [ ] Remove the registration from `root.go`

**For each changed schema (field added/removed on a Create/Update type):**
- [ ] Update flags in the relevant `create` or `update` subcommand

**For deep contract changes on existing operations/models:**
- [ ] Expose new query parameters, and check changed defaults, constraints, required fields, and nullable types
- [ ] Verify response JSON preserves new fields and renamed response models
- [ ] Preserve renamed schema lookups with aliases when appropriate; document actual removals
- [ ] Add every hand-written operation to `cmd/sdk_operations.go` (that retires its generated command); `cmd/api_surface_test.go` must show complete coverage, by hand-written or generated commands, with only documented policy exceptions
- [ ] Verify spec-backed flags through `TestSDKQueryParameterSerialization` and test new nested request fields through file input
- [ ] Bump the pinned SDK in `tests/sdk-parity/` whenever npm has a **stable** `syllable-sdk` release newer than the pin (`npm view syllable-sdk dist-tags`; ignore `-rc` versions). Don't wait for one that matches the embedded spec: upstream `main` is always ahead of the last stable release, so that never happens, and the pin once sat two months behind. Update the exact dependency and lockfile, set the upstream source commit in `generate-manifest.cjs`, refresh the manifest with `npm run refresh-manifest --prefix tests/sdk-parity`, run the suite, and review the diff against the actual SDK. If an operation fails only because the CLI already follows a newer spec than that SDK release, record it as "parity pending" in the PR rather than holding the bump. New commands the pinned SDK doesn't know are logged as "parity pending" too (still gated by the Go coverage tests), so a sync never waits on an SDK release.

**Doc updates:**
- [ ] README.md — add/remove/update the resource's section under Commands
- [ ] AGENTS.md — update the Resource Overview table and any relevant constraints

Share the plan with the user before writing any code. This is especially important
for removals — confirm the user wants to remove them, not just deprecate them.

---

## Phase 4 — Update the embedded spec

Replace the embedded spec first, before changing any code:

```bash
cp /tmp/openapi_new.json scripts/syllable-cli/internal/spec/openapi.json
```

Run the spec test to confirm it's valid, then name commands for any new
operations (this also refreshes the generated-commands docs blocks):
```bash
cd scripts/syllable-cli && go test ./internal/spec/... -v
cd scripts/syllable-cli && go generate ./cmd
```

---

## Phase 5 — Implement code changes

### Adding a new resource

Read an existing cmd file for a similar resource first (e.g., `cmd/agents.go` for
a full CRUD resource, `cmd/events.go` for a read-only resource, `cmd/outbound.go`
for a nested resource). Then follow this pattern exactly.

> **Note:** simple CRUD resources are being migrated to the shared generic
> helpers in `cmd/runners.go` (`runList`, `runGet`, `runDelete`, `listQuery`,
> `readJSONBody`). `cmd/roles.go` and `cmd/incidents.go` are the migrated
> reference shape — prefer copying one of those for a new plain resource, which
> is far shorter. The hand-written pattern below still works and is correct for
> resources with special behavior (binary output, ID fallback, custom timeouts,
> multipart, nested subcommands).

```go
package cmd

import (
    "github.com/asksyllable/syllable-cli/internal/output"
    "github.com/spf13/cobra"
)

func widgetsCmd() *cobra.Command {
    cmd := &cobra.Command{
        Use:   "widgets",
        Short: "Manage widgets",
        Example: `  syllable widgets list
  syllable widgets get 42
  syllable widgets create --file widget.json`,
    }
    cmd.AddCommand(widgetsListCmd())
    cmd.AddCommand(widgetsGetCmd())
    cmd.AddCommand(widgetsCreateCmd())
    cmd.AddCommand(widgetsUpdateCmd())
    cmd.AddCommand(widgetsDeleteCmd())
    return cmd
}
```

Key conventions:
- API path: derive from the OpenAPI path, e.g., `/api/v1/widgets/` → `"/api/v1/widgets/"`
- Table headers and row fields: derive from the response schema's properties
- Use `printTable()` (not `output.PrintTable()`) — the wrapper applies `--fields` filtering
- Use `readFile(file)` (not `os.ReadFile()`) — the wrapper supports `--file -` for stdin
- IDs in URLs: use `fmt.Sprintf("/api/v1/widgets/%d", id)` for integer IDs, `%s` for string IDs
- Truncate long fields: `output.Truncate(val, 40)`
- For list commands, always support `--page`, `--limit`, `--search`

Register in `root.go` `init()`:
```go
rootCmd.AddCommand(widgetsCmd())
```

Also add a hint in `hintForError()` if the resource has a common 409/422 pattern.

### Updating an existing resource (field changes)

For added fields on a Create/Update schema:
- Add a flag: `cmd.Flags().StringVar(&newField, "new-field", "", "Description")`
- Include in the JSON body map when non-empty

For removed fields:
- Remove the flag and its usage from the body map
- Don't remove quietly — if the field was required, add a comment explaining the change

### Removing a resource

Before deleting, check `cmd_test.go` for any tests referencing the command and
remove those too. Then delete the cmd file and remove the `rootCmd.AddCommand()` line.

### Integration tests for new commands

Unit tests (stubbed HTTP in `cmd_test.go`) prove the request shape; they cannot
catch spec-vs-reality drift. For **every new command**, also add a black-box test
to `scripts/syllable-cli/integration/integration_test.go` so `spec-live-check.yml`
exercises it against the live CI org:

- **Mutable resource (create/update/delete):** a full create → list → update →
  delete cycle, with `registerCleanup` so the resource is removed even on failure.
  Use a safe, identifiable test value (a TEST-NET-3 `203.0.113.0/24` CIDR, or the
  `[TEST-INTEG]` prefix via `testName(...)`). See `TestOrganizationsSipIPRangesCRUD`.
- **Read-only (list/get):** call it with `mustRunCLI` — a clean exit proves the
  path, auth, and parsing work against the live API. See `TestAgentsLabels`.
- **Needs a precondition** (an existing tool, a Twilio channel, a phone number):
  gate it behind an env var and `t.Skip` when unset, like `TestToolsCRUD`
  (`SYLLABLE_TOOL_SERVICE_ID`) and `TestToolsHistory` (`SYLLABLE_TEST_TOOL_ID`).

A new command with no live test means the QA gate isn't actually covering it —
say so explicitly in the PR if you genuinely can't add one.

---

## Phase 6 — Update documentation

### README.md

- **New resource**: add a section under `## Commands` following the same format as
  existing sections (brief description, then the command signatures)
- **Removed resource**: remove its section; update the "Other Resources" table if applicable
- **Changed fields**: update flag descriptions or command signatures as needed

### AGENTS.md

- **New resource**: add a row to the Resource Overview table (Name | Purpose | Key Fields | Constraints)
- **Removed resource**: remove its row; note any deprecation if it was replaced
- **Dependency changes**: update the Resource Dependencies section if creation order changed

---

## Phase 7 — Test and verify

```bash
# Run all tests
cd scripts/syllable-cli && go test ./...

# Build to confirm compilation
go build -o /tmp/syllable-test .

# Smoke test the new command
/tmp/syllable-test widgets --help
```

From the repository root, also run the independent SDK request/response comparison:

```bash
npm ci --prefix tests/sdk-parity --ignore-scripts --no-audit --no-fund
npm test --prefix tests/sdk-parity
```

This uses synthetic credentials and a loopback mock server. It must pass every allowed operation in the pinned SDK without skips; expected totals derive from the pinned manifest, so there are no counts to bump. Do not refresh the manifest just to silence failures, and keep fixture-dependent live behavior distinct from mock contract coverage.

Fix any compilation errors or test failures before proceeding.

---

## Phase 8 — Commit

Stage and commit in logical groups:

```bash
# 1. Spec update
git add scripts/syllable-cli/internal/spec/openapi.json
git commit -m "chore: update embedded OpenAPI spec to vX.Y.Z"

# 2. Code changes
git add scripts/syllable-cli/cmd/
git commit -m "feat: add widgets command / fix: update agents for renamed fields"

# 3. Docs
git add README.md AGENTS.md
git commit -m "docs: sync README and AGENTS with spec vX.Y.Z"
```

Every change the API makes ships, removals and new requirements included: the
server enforces its own rules whatever CLI version sends a request, so holding the
CLI back protects nobody. List each change a user can notice in the PR's release
notes (what the API removed and what to use instead, a new limit or required field),
and keep commands working where the CLI can by adding or retiring flags. An
API-driven removal is not a CLI major version, so never mark the commit `!` or
`BREAKING CHANGE`. The full policy is at the top of `routines/full-cycle.md`.
