# OpsAI contributor instructions

These rules apply to every contributor and AI agent. This file is the single
source of truth: `CLAUDE.md` only imports it for Claude Code, so edit rules here.

## Scope

Read [the project blueprint](docs/OpsAI-Project-Blueprint.md) completely before
changing the project. Use [the README](README.md) for the product overview,
[the API reference](docs/API-Reference.md) and
[the worker and analysis guide](docs/Worker-and-Analysis.md) for implemented behavior, and
[the setup guide](docs/Local-Automation-Setup.md) for local commands.

### Authorized work

Current scope includes Milestone 1 (Go API foundation), Milestone 2A (PostgreSQL
foundation), Milestone 2B (device management), and local validation automation.
Milestone 2A includes PostgreSQL Compose setup, pgx/v5 pooling, database readiness,
Goose migrations for the devices table, and sqlc configuration. Milestone 2B
includes device create, list, get, update, and delete endpoints, domain validation,
repository queries, generated sqlc code, and unit/handler/repository integration tests.
Local automation includes the versioned Postman collection, the PowerShell runner,
and setup documentation. Automated Postman execution currently covers only the
System folder (health and readiness); preserve the saved device folders.
Milestone 3A is complete: incident creation
and durable analysis-job enqueueing in one transaction, with tests and documentation.
Milestone 3B is complete: read-only incident
list/detail, cursor pagination, exact filters, job-status mapping, tests, and local
Postman/documentation updates. Milestone 4A is complete in [the task status](docs/Tasks.md):
the separate fake worker, claim-token/lease migration 00003, bounded retries and
recovery, tests, local configuration, and documentation. Implementation and this
migration were approved together by the user's request to execute the plan.
Future migrations still need explicit approval. Fake execution stays on localhost:
the default isolated target uses a separate database ending in _worker_test, and
WORKER_DATABASE_TARGET=main must be chosen explicitly. Milestone 4B
(4B.1-4B.4) is complete: the fake worker validates results and stores them
atomically with job completion, and incident detail returns them as a labeled
`analysis` field. H1 (HTTP hardening) is complete: a standard-library ServeMux
router, request ID/access log/panic recovery middleware, the check-local
-Integration option, tests, and docs. L1 is complete: an explicit
WORKER_DATABASE_TARGET=main option for the fake worker and incident status
transitions in the job transactions. Milestone 4C is complete: Claude and OpenAI
analyzers behind the worker's Analyzer interface with one shared versioned prompt,
the approved official SDKs github.com/anthropics/anthropic-sdk-go/v2 and
github.com/openai/openai-go/v3, migrations 00005 and 00006, and the additive
analysis provenance fields. Live Claude and OpenAI runs cost money and need the
user's go-ahead each time. Milestone 5A is complete: the review and resolve
endpoints (the only incident update endpoints), migrations 00007 and 00008 (00008
adds the `cancelled` job status, so resolving stops further analysis), tests, local
Postman, and docs.
Milestone 5B is complete: PostgreSQL-only retrieval of up to three similar
resolved incidents as worker context, migrations 00009 and 00010 (an alarm-code
index), stored `similar_incident_ids`, evidence limited to retrieved incidents,
prompt incident-analysis-v2, tests, local Postman, and docs.
Milestone 5C is complete: 12 synthetic evaluation cases, deterministic keyword
scoring, and the database-free `cmd/evaluate` command; no migration and no new
dependency. Live evaluation runs are billed and need a go-ahead each time.
Milestone 6A is complete: `cmd/demo` plays the eight-step MVP scenario through the
public API, seeding resolved incidents through the API; no migration, no new
dependency, and no API change.
No later milestone is authorized yet.
Do not add further incident update endpoints, more AI providers, AI tools, embeddings or
document retrieval, MQTT,
authentication, cloud synchronization, CI workflows, or later features without
an explicit new user request. The blueprint is a roadmap, not blanket authorization.

Maintain status and active checklists in `docs/Tasks.md`. Finished milestones keep
only their status and short outcome there; preserve lasting contracts in README
and guides. Do not create separate milestone/progress files. Planned tasks are
not authorization to implement later features.

## Architecture

- Module: `github.com/knyongki/opsai-incident-platform`.
- `cmd/api` wires configuration, logging, HTTP startup, and shutdown.
- `cmd/worker` wires the explicitly chosen analyzer (fake, claude, or openai), the provider startup check, and bounded shutdown.
- `cmd/demo` plays the MVP scenario against a running local API and worker (localhost `-base-url` only).
- `cmd/evaluate` scores one analyzer (explicit `EVAL_ANALYZER`) against `internal/evaluation`'s
  embedded synthetic cases without a database; `internal/analyzer/provider` builds the analyzer for both commands.
- `internal/worker` owns job processing, retry policy, and consumer-owned interfaces.
- `internal/analysis` owns the versioned result contract, provenance, and provider-independent validation.
- `internal/analyzer/prompt` owns the shared, versioned prompt and schema; any change requires a new Version.
- `internal/analyzer/claude` and `internal/analyzer/openai` are provider adapters for the worker's
  Analyzer, using the official Anthropic and OpenAI Go SDKs. A new provider is one adapter package.
- `internal/config` loads and validates environment configuration.
- `internal/platform/logging` constructs `log/slog` structured logging.
- `internal/device` owns device models, validation, service logic, and the repository interface.
- `internal/incident` owns incident creation, review, and resolution validation, service logic, and the atomic repository contract.
- `internal/platform/database` owns PostgreSQL pooling, startup checks, and device/incident repositories.
- `db/migrations` holds Goose migrations; `db/queries` holds SQL queries and
  `db/sqlc.yaml` configures generation into `internal/platform/database/dbgen`.
  Regenerate sqlc output rather than editing generated files manually.
- `internal/transport/http` owns routing, request middleware (request IDs, access logs, panic
  recovery), handlers, JSON envelopes, and HTTP server settings.
- `api/postman/OpsAI API` is the versioned local API collection.
- `scripts/start-local.ps1` starts PostgreSQL, migrations, and the API.
- `scripts/start-worker.ps1` starts only the fake worker; -MigrateOnly migrates its separate test database
  (the main target refuses it, because start-local.ps1 migrates the main database).
- `scripts/check-local.ps1` runs local validation.
- `scripts/local-environment.ps1` loads private local configuration for the local scripts.

## Go conventions

- Prefer idiomatic Go and the standard library. Ask before adding third-party dependencies.
  The user has authorized pgx/v5, Goose, and sqlc for the PostgreSQL foundation.
- Keep architecture simple; introduce interfaces only where a consumer needs one.
- Domain/service code must remain independent of transport and providers.
- Pass contexts across operations and use bounded timeouts at process boundaries.
- Return consistent JSON success/error envelopes; test HTTP behavior with `httptest`.
- Explain important Go concepts briefly for the learner.

## Code comments

- Remove needless comments that repeat names, obvious statements, or code flow.
  Prefer clear names and simple code over explanatory clutter.
- Keep concise comments that explain intent, invariants, non-obvious behavior,
  security constraints, ownership, or a deliberate tradeoff. Keep useful package
  and API documentation; explain beginner concepts in docs or review notes.
- Update or remove stale comments when behavior changes. Do not remove useful
  context merely to reduce the comment count.
- Preserve compiler/build directives, Goose and sqlc annotations, generated-file
  notices, and license/copyright notices. Never hand-edit generated code.
- Apply this review to Go, tests, scripts, SQL, and Postman scripts. Comment cleanup
  must not change runtime behavior or remove required tooling metadata.

## Workflow and validation

Inspect repository status and preserve all existing files and uncommitted work.
Give a short plan before implementation.

### Test first

Every behavior change starts with a test, before the function, handler, query, or
API it covers:

1. Write or update the test that describes the new or changed behavior: a unit
   test for domain, worker, config, or analyzer logic; an `httptest` handler test
   for HTTP behavior; a tagged integration test for SQL, transactions, and
   migrations; and a local Postman assertion for API contract changes.
2. Run it and confirm it fails for the expected reason. A compile error from a
   missing function counts; a test that passes before the change proves nothing.
3. Implement the smallest change that makes it pass, then run the full checks below.

Plans in `docs/Tasks.md` list the tests to write first for each step. Reports state
which tests were written first and that they failed before the implementation.
Bug fixes start with a test that reproduces the bug. Documentation-only changes,
comment cleanup, and regenerated sqlc code need no new test; pure refactors rely on
the existing tests passing unchanged.

### After Go changes

Run these commands:

```text
gofmt -w cmd internal
go mod tidy
go vet ./...
go test ./...
docker compose config --quiet
```

Fix problems introduced by the changes. Review tracked diffs and new files for
secrets, unnecessary files, and scope violations. Report changed files, decisions,
actual validation results, assumptions/issues, and the next small task. Never
claim an unexecuted or failed check passed.
Use the documented example environment for configuration-only Compose checks.
For live checks, preserve configured local credentials; never replace an existing
database password with the example value. Keep unit tests independent of PostgreSQL.
For runtime, database, or automation changes, verify container health, migration
status, and live API readiness when the required tools and credentials are available.
Report unavailable tools and unrun checks. Documentation-only changes need a diff
and consistency review, not a database startup.

### Local startup and validation

Configure private `.env` once with the required keys from `.env.example`, or securely
configure `DATABASE_URL` and matching PostgreSQL settings in the terminal.
New WORKER_/JOB_ keys are optional for existing API configurations. The worker
binary requires WORKER_ANALYZER; `.env.example` supplies the free `fake` analyzer,
and real analyzers (claude, openai) always need an explicit choice and a key. Keep
every `.env.example` key commented with its purpose, and mark values users must
replace (passwords, keys, URLs) as "SET YOUR OWN" with obvious placeholders.

| Task | Command after `powershell -NoProfile -ExecutionPolicy Bypass -File` |
| --- | --- |
| Start the API without tests | `scripts/start-local.ps1` |
| Full local validation | `scripts/check-local.ps1` |
| Checks without services or private configuration | `scripts/check-local.ps1 -ChecksOnly` |
| Full validation plus normal-database integration tests | `scripts/check-local.ps1 -Integration` |

For example:

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/check-local.ps1
```

The runner defaults to PostgreSQL on localhost:5432 and a temporary API on
localhost:18080. It preserves existing container configuration with --no-recreate,
applies forward migrations, runs the Postman System folder, stops its own API,
and leaves PostgreSQL running. It loads private .env through the shared literal
parser; .env values take precedence over inherited settings. -ChecksOnly uses
only safe example values. It does not publish collection changes.
Use scripts/start-local.ps1 for startup without tests. Keep Go environment-based.
Follow the [setup guide](docs/Local-Automation-Setup.md) for prerequisites and
private configuration, and the [Postman quickstart](docs/Postman-Quickstart.md)
for manual requests.
Never ask the user to paste credentials into chat.

Use -ChecksOnly for formatting, vet, unit tests, and Compose configuration checks
without starting services. The runner checks formatting but does not run gofmt -w
or go mod tidy; it does not replace those required steps after Go changes.
Device and incident repository integration tests are separate: use the explicit integration
build tag and OPSAI_TEST_DATABASE_URL as documented in the setup guide, or -Integration
for the normal-database subset; the job and worker suite remains a manual command. A passing System
folder does not establish device API or repository integration coverage.
Preserve collection/request IDs and review related local collection changes with
API changes. Cloud publication and synchronization require a separate user request.

## Safety and private configuration

- Private Git-ignored `.env` files are allowed for local configuration. Never print,
  stage, or commit their contents or real secrets. Never overwrite an existing .env.
- Use only placeholder/example values in `.env.example`.
- Do not delete or overwrite unrelated files.
- Do not use destructive Git commands, including `git reset --hard`, force push,
  or branch deletion.
- Do not push to a remote repository.
- Do not create a Git commit unless the user explicitly requests it.
- Do not install system-level software or change operating-system configuration.
- Ask before adding any third-party dependency.
- Bind the server to localhost by default.
- Never log environment secrets or authorization values.
- Never print DATABASE_URL or raw database driver errors; they may contain secrets.
- Keep `.env` ignored and `.env.example` tracked.
- Do not delete Docker volumes or run `docker compose down -v`.
- Do not execute destructive database commands. A Goose Down migration is provided
  for reversibility but must not be run without explicit authorization.
- Never silently ignore errors.
- If requirements conflict or important information is missing, stop and ask
  before making a major assumption.

## Public repository hygiene

- Treat every tracked file as publicly readable, including documentation, scripts,
  API collections, saved responses, fixtures, screenshots, and generated reports.
- Use repository-relative paths or clearly generic example paths in new documentation.
  Do not add personal workstation paths, private workspace names, account/tenant
  identifiers, internal hostnames, or private resource links unless they are needed
  for the project and explicitly approved for publication. Existing public project
  identifiers such as the Go module path are intentional and should be preserved.
- Prefer links to versioned local API files over links to a contributor's personal
  Postman workspace. Collection/request IDs are not credentials; preserve existing
  IDs needed for stable tooling, but do not copy them into prose unnecessarily.
- Before adding API exports or examples, inspect authorization fields, headers,
  cookies, URL query parameters, variables, scripts, and saved response bodies for
  secrets or real user/customer data. Use synthetic data and localhost/example URLs.
- Never embed access tokens, signed URLs, private keys, real passwords, or connection
  strings with real credentials in tracked files. Document environment variable
  names and hidden input prompts instead. Keep local logs and reports ignored.
- Before a requested commit, review the exact staged diff and new files for sensitive
  content and verify that local credentials and build artifacts remain excluded.
  An ignore rule does not protect a file already tracked by Git.
- If sensitive content is found, report its location and category without repeating
  the value. Removing it from the working tree does not remove it from Git history.
  For an exposed real credential, recommend revocation/rotation; do not rewrite
  history, force-push, or change external credentials without explicit authorization.
- State the scope of any safety review. Do not describe a documentation review or
  pattern search as a complete repository/history secrets audit.

<!-- trail:start -->
## Trail — repo context graph

This repo is indexed in `.trail/cache/`: small linked markdown nodes that explain each
system and carry exact file:line spans, kept in sync with the code through git.

For ANY task here — understanding how something works, finding where code lives,
or scoping a change — get context from the graph before grepping or opening
source files. Re-ask freely (it's cheap) and reuse literal identifiers you
already have (symbol, error string, file name) as the query. New to this repo?
Run `trail map` first — a token-budgeted orientation (dir clusters, hubs,
hotspots), no LLM, no key.

- Run `trail ask "<your question>" --source` → ranked nodes with the relevant
  code spans inlined (each hit's ≤8-line crux by default; `--full` for whole
  definitions when the crux isn't enough). Match the tool to the task shape:
  for understanding or editing, the top node IS the answer — cite its
  `covers:` file:line spans and edit straight from `--source`. For
  exhaustive tasks ("every occurrence / every caller of this pattern"), ranked
  results are top-N, not complete — run `trail grep "<literal>"` instead
  (exhaustive over indexed files, grouped by enclosing symbol), falling back
  to raw `grep -rn` only for unindexed files.
- `trail skeleton <file>` → every definition's signature + span, ~10× cheaper
  than reading the file; use it to skim an API surface.
- `trail callers <symbol>` gives precomputed, exact edges — who calls this.
  Add `--direction out` for what it calls, or `--depth N` to walk
  transitively for the full blast radius. For structural questions, skip
  ranking and use this directly.
- Or browse: `.trail/cache/INDEX.md` lists every node; follow the links.
- Monorepos and folders of multiple repos rank fairly across sub-projects —
  hits carry `[scope/]` labels naming which one they're from. Narrow with
  `trail ask "<task>" --in <scope>/` once you know where you're working.

If a returned span is truncated ("+N more lines"), open the file at that exact
range before finalizing. Only open source files when a node genuinely lacks a
needed detail, and then at the exact file:line the node points to — never
re-read whole files.

After big code changes, refresh the graph with `trail build` (deterministic,
no API key, $0).
<!-- trail:end -->
