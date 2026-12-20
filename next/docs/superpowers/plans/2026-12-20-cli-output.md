# Next CLI output Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Give every structured operator result a readable default and preserve explicit JSON.

**Architecture:** Add optional validated output hints to commandkit.Command, shared by discovery and the generated catalog. Route local and remote results through one CLI encoder. Keep specialized streams and machine protocols intact.

**Tech Stack:** Go 1.26.3, encoding/json, x/term, Unicode display widths, GitHub Actions.

**Spec:** next/docs/superpowers/specs/2026-12-20-cli-output-design.md

## Global Constraints

Work inside next/ only. Use temporary HOME, TARIBOY_BASE_DIR and TARIBOY_RUNTIME_DIR and private listeners.
Use English plain text, two spaces between columns, no decoration, full identifiers.
Only --json selects machine mode. Preserve exit codes, diagnostics and operation semantics.

## Review Focus

- Malicious column labels must fail validation before display.
- Large numeric IDs must round trip exactly.
- Unknown fields in later rows must remain visible without metadata.
- Narrow terminals must preserve identifiers and wide Unicode characters.
- Watch snapshots must stream promptly without changing JSON Lines framing.

---

### Task 1: Describe tables

**Files:** libs/commandkit/command.go, output.go and output_test.go in that package.

**Interfaces:** Produce Command.Output *Output, WithOutput(Output) Option, Output{ListField string, Columns []Column}, Column{Field, Title, Format string, Verbose, Truncate bool}.

- [ ] TestOutput round trips a running column and rejects duplicate keys, invalid formats, control characters, empty columns and verbose-only declarations.
- [ ] Run go test ./libs/commandkit/... expecting missing types.
- [ ] Implement the optional JSON fields and check them inside Command.Validate so module and discovery validation share the same rules.
- [ ] Run go test ./libs/commandkit/... ./libs/moduleproto/... expecting PASS.
- [ ] Commit the metadata contract.

### Task 2: Render results

**Files:** internal/cli/output/output.go, table.go, output_test.go and next/go.mod for direct imports.

**Interfaces:** Consume *commandkit.Output. Produce New(w io.Writer, machine, verbose bool, layout *commandkit.Output) *Encoder and (*Encoder).Encode(any) error.

- [ ] TestOutput asserts exact text for OK, No results, nested sections, mixed rows, 9007199254740993, control characters and missing cells. TestTable covers narrow widths, CJK, protected IDs, verbose, redirected text and mismatched descriptors. Test JSON Lines and failed writes.
- [ ] Run go test ./internal/cli/output expecting missing encoder.
- [ ] Decode human results with UseNumber, sort keys, print scalar lines, indented objects and adaptive tables. Pass machine results directly to json.Encoder. Separate repeated text results with a blank line.
- [ ] Run go test ./internal/cli/output expecting PASS.
- [ ] Commit formatter and tests.

### Task 3: Connect commands and verify

**Files:** internal/api/commands.go, internal/cli/{help.go,local/local.go,remote/{remote.go,operation.go,catalog.json}}, CLI tests, scripts, docs/docs/{binaries/operator-cli.mdx,reference/commands.md,modules/index.mdx}.

**Interfaces:** Consume WithOutput and output.New. Retain all public CLI arguments.

- [ ] Test local config, remote agent list, direct RPC, watches, discovered definitions, operation completion and detach. Assert text by default and original machine payloads under --json even with -v.
- [ ] Run go test ./internal/cli/... expecting JSON in default text assertions.
- [ ] Bind seven list layouts using actual response keys. Regenerate with go generate ./internal/cli/remote. Replace result encoders, preserve dedicated streams, update JSON consumers, help and documentation.
- [ ] Run go test ./internal/cli/... ./internal/api/... and make full-check expecting PASS. Verify catalog regeneration and independent module builds.
- [ ] Commit integration after git diff --check and review.

## Delivery

Push the feature branch, create a PR and rebase merge only after green checks.
From merged main cut the next minor with scripts/set-version.sh, verify full-check,
merge the release PR after checks, tag its verified main commit, verify five
published assets and unchanged stable Latest. Check active operations before
the authorized server update and verify version and prior daemon state afterward.
