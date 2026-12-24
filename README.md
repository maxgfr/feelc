# feelc

[![CI](https://github.com/maxgfr/feelc/actions/workflows/ci.yml/badge.svg)](https://github.com/maxgfr/feelc/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/maxgfr/feelc?sort=semver)](https://github.com/maxgfr/feelc/releases)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](./LICENSE)
[![Go](https://img.shields.io/badge/go-1.25%2B-00ADD8.svg)](https://go.dev/)
[![Playground](https://img.shields.io/badge/try-WASM%20playground-4ea1ff.svg)](https://feelc.maxgfr.fr/playground/)

Write business rules (prices, eligibility, discounts) as short readable tables. feelc proves that no case is missing or
contradictory, then runs them and shows which rule gave each answer.

[![Demo: delivery prices written as rules, the forgotten 5 kg case found and fixed, then a parcel priced with the rule behind the answer](docs/img/demo.webp)](https://feelc.maxgfr.fr/playground/)

> **An AI-native business-rules engine** (DMN/FEEL) **compiled to Go**: an LLM writes and explains the
> rules, and the engine *proves* and runs them — **100% deterministic, reproducible and auditable**
> (no LLM in the core). In the spirit of IBM ODM/ILOG, reimagined for the age of LLMs: author by
> chatting with your own model, visualize the decision graph, prove completeness & consistency, and ship
> a single CGO-free binary or try it in your browser via WebAssembly.

**▶ [Try the playground](https://feelc.maxgfr.fr/playground/)** — the real engine, compiled to
WebAssembly, runs entirely in your browser (no backend). Or [read the docs](https://feelc.maxgfr.fr/).

## Quick start

One CGO-free static binary, no runtime dependencies:

```sh
git clone https://github.com/maxgfr/feelc && cd feelc
go build -o feelc ./cmd/feelc          # Go 1.25+ (or: docker build -t feelc .)

cat > tax.rules <<'RULES'
model "tax" {}

input income : number >= 0
decision band : string {
  needs: income
  hit: first
  >= 50000 => "high"
  >= 20000 => "medium"
  default  => "low"
}
RULES

./feelc verify --rules tax.rules                                  # proves it's complete & conflict-free
./feelc run    --rules tax.rules --decision band --input '{"income":30000}'   # → "medium"
./feelc serve  --ui                                              # or author it by chatting with your LLM
```

`verify` is the point: before you ever run a rule, the engine **proves** every input is covered and no
two rules conflict — with a concrete counterexample when they don't. Then `serve --ui` lets an LLM draft
the next rule while the engine keeps proving it.

## Why

Classic rule engines pit *business readability* against *reliable execution*. `feelc` reconciles
the two:

- **AI writes, the engine executes.** Rules are written in a readable `.rules` DSL (DMN paradigm:
  a graph of decisions, each a decision table, expressions in FEEL). An LLM can generate it
  natively. The Go compiler transforms it into typed, checked IR, executed by a small deterministic VM.
- **Formal verification.** `feelc verify` proves **completeness** (no uncovered case),
  the **absence of conflicts**, and detects **dead rules / redundancies** — with concrete counterexamples.
- **Hot-reload.** Rules are *data*: you update them on the fly, without recompiling the binary.
- **Auditable.** Each decision is replayable (model hash + explanation trace citing the source).
- **Scales to projects.** A workspace of many `.rules` modules links into one deterministic model;
  editing a single module re-compiles and re-verifies **only that module** (incremental, O(1) in
  project size), so AI authoring stays fast across hundreds of modules.

## What makes it AI-native

The LLM lives **only** at the authoring boundary; the engine (compile, verify, VM, explain) is pure,
deterministic Go that never calls a model. That separation is the point — it makes AI authoring *safe*:

- **Bring your own LLM.** Author by chatting with your own provider/model/key (Anthropic or any
  OpenAI-compatible endpoint); the key stays in your browser. No key ⇒ AI endpoints return `501` and
  the engine still works fully.
- **MCP server (`feelc mcp`).** Expose verify/run/explain/required/check/graph/model as
  [Model Context Protocol](docs/mcp.md) tools over stdio, so any agent (Claude Code, Cursor, …) can
  author rules and have the deterministic engine decide outcomes — the verification moat as an agent tool.
- **Verify → repair → converge.** The **ingest** endpoint (`POST /v1/ingest`) drafts a model, runs
  `verify` / `check`, feeds the deterministic blockers (with counterexample witnesses) back to the LLM,
  and repeats until clean — the **engine**, never the model, decides when it's done.
- **Traceability from the compiled model.** `@source` mappings and explanation traces are read from the
  compiled IR, never from LLM prose, so every decision cites its real origin.
- **Project-aware editing at scale.** Edit one module with full cross-module context via deterministic
  lexical retrieval (no embeddings) — see [Project mode](#project-mode).

## How it compares

Most rule engines make you **hand-write** rules and then **trust** them. feelc's bet is the opposite: the
**AI writes** the rules (plain text you review like code) and the **engine proves** them before they ship.

| | **feelc** | Drools | Camunda DMN | GoRules / ZEN | json-rules-engine |
|---|---|---|---|---|---|
| **AI authoring** | native — drafts *and* repairs against the engine | — | — | — | — |
| **Rule format** | plain-text `.rules`, **git-diffable** | DRL text | DMN 1.x **XML** | JSON model | JSON conditions |
| **Formal verification** | **in-engine**: completeness · conflicts · subsumption **(+ SMT)** | table analysis¹ | table analysis¹ | — | — |
| **Types & numbers** | typed · **exact decimal** (money-safe) | typed (JVM) | FEEL · decimal | dynamic | untyped JS |
| **Deploy** | **one static binary** / ~16 MB Docker, no LLM at runtime | JVM | JVM / BPM platform | Go/Rust lib | npm lib |
| **Try in browser** | **WASM playground** | — | modeler demo | playground | — |

¹ In fairness, Camunda (dmn-js *verify table*), Trisotech and Drools/DMN **do** offer decision-table
gap/overlap analysis — as modeling-tool features. feelc's is built into the **compiler** (adds subsumption
+ counterexamples + optional SMT) and ships in a single portable binary / WASM.

Rough by nature — each tool has strengths feelc doesn't (Drools' Rete/CEP, Camunda's BPM suite, GoRules'
polished visual editor). What's **unique to feelc** is the combination: text rules an AI drafts, a
deterministic engine that *proves* them, and a decision graph you can actually read — in a single binary.
Measured details: **[comparison & gaps](https://feelc.maxgfr.fr/docs/comparison.html)** ·
**[conformance](https://feelc.maxgfr.fr/docs/conformance.html)** (DMN TCK + 6 engines) ·
**[benchmarks](https://feelc.maxgfr.fr/docs/benchmarks.html)** · **[embed in your app](https://feelc.maxgfr.fr/docs/embedding.html)**.

![feelc decision-requirements graph — modules colour-coded, cross-module dependency dashed, verification findings overlaid](docs/img/decision-graph.png)

*The built-in decision graph (`feelc serve --ui` or `feelc graph`): inputs and decisions across modules,
colour-coded per module, with the cross-module dependency dashed and verification findings overlaid. Pan,
zoom and click any node to inspect its type, hit policy, source line and findings.*

## Commands

```sh
feelc run     --rules m.rules --decision <name> --input '{…}' [--json]  # evaluate a decision
feelc compile --rules m.rules [-o m.ir.bin]                             # compile to canonical IR
feelc verify  --rules m.rules [--json]                                  # formal check (gaps/conflicts)
feelc explain --rules m.rules --decision <name> --input '{…}' [--json]  # justification trace
feelc check   --rules m.rules --claims claims.json [--json]             # NL↔rule semantic gate
feelc fmt     --rules m.rules [-w] [--check]                            # canonical pretty-printer
feelc import  --in model.dmn  [-o m.rules]                              # import DMN XML
feelc export  --rules m.rules [-o model.dmn]                            # export to DMN XML
feelc tck     --suite <dir>   [--json] [--min <pct>]                    # DMN TCK conformance
feelc graph   --rules m.rules [--format mermaid|dot|json]               # decision graph (DRG) + findings
feelc inputs  --rules m.rules --decision <name>                         # inputs a decision needs (question-flow)
feelc docs    --rules m.rules [-o DOC.md]                               # Markdown reference + Mermaid graph
feelc serve   --rules m.rules [--addr 127.0.0.1:8080] [--watch] [--strict] [--ui] # HTTP service + hot-reload (+ AI UI)
feelc serve   --project <dir>  [--addr 127.0.0.1:8080] [--watch] [--strict] [--ui] [--allow-edit] # multi-module PROJECT
feelc version                                                          # print the build version
```

The CLI flags, exit codes and the full HTTP route table are in the
[CLI reference](https://feelc.maxgfr.fr/docs/cli.html) and
[HTTP API reference](https://feelc.maxgfr.fr/docs/http-api.html).

## Project mode

For more than a single file, a **project** is a directory of `.rules` modules plus an optional
`feelc.project.json` manifest. The modules are namespaced (`module__decision`) and **linked into one
deterministic model** the engine runs unchanged — a single hash, one verification pass, one decision
graph. Modules reference each other through a manifest `uses` binding (a local input wired to
`other.decision`); cross-module cycles and dangling refs are rejected at load. The web UI (`--ui`) gains
a module navigator, a project health dashboard, and a cross-module graph; adding **`--allow-edit`**
(off by default — the editing surface is unauthenticated, so keep it on a trusted/loopback host) enables a
per-module editor with server-side **Save** + create/delete, persisted to the mounted directory under a
golden rule: an invalid edit is rejected and the live project is kept. See the
**[project-mode guide](docs/project-mode.md)** (also on
the [docs site](https://feelc.maxgfr.fr/docs/project-mode.html)), [`sample-project/`](sample-project/),
and [ADR 0015](docs/adr/0015-project-mode.md). Ships as a Docker service:

```sh
docker build -t feelc .
docker run --rm -p 127.0.0.1:8080:8080 -v "$PWD/sample-project:/work" feelc   # open http://localhost:8080/
```

## Status

Core **operational**: language → compiler → IR → deterministic VM (exact decimal), 7 DMN hit policies,
**formal verification** (completeness/conflicts/dead rules with counterexamples), **HTTP service +
hot-reload**, **semantic gate** (`check`), **DMN XML import**. Verified reference models live under
[`examples/`](examples/). Optional **SMT (Z3) backend** (`-tags smt`,
[ADR 0007](docs/adr/0007-smt-backend.md)) discharges non-geometric `Op=Prog`
residuals — completeness *and* conflict proofs over `if/then/else`, `floor/ceiling/round`,
cross-column cells (honest `not-verifiable` when `z3` is absent).

Modelling reach: **decision-graph visualization** (`feelc graph`
+ the UI, ADR 0009), **rule metadata & law/source traceability** (`@title/@doc/@question/@source`,
ADR 0010), an **interactive question-flow / simulator** (ADR-backed `feelc inputs` + the UI form),
**progressive brackets** (`bracket:`, ADR 0011), **physical units & money** with compile-time
dimensional analysis (ADR 0012), **applicability** (non-applicable values, ADR 0013), and **date /
duration** types with sound whole-day arithmetic (ADR 0014). Deferred: multi-arg built-ins
(ADR 0004 §3) and out-of-subset temporal forms (times of day, date-times, year-month durations).
Generate docs with `feelc docs` (Markdown + Mermaid graph), or scaffold a cited repo reference with
the external [ultradoc](https://github.com/maxgfr/ultradoc) skill.

## AI writes the rules (two paths)

Per the thesis — **AI authors, the engine executes** — there are two interchangeable authoring paths.
The LLM only drafts `.rules`; every result you see comes from the deterministic engine
(see [ADR 0008](docs/adr/0008-ai-authoring-layer.md)).

![The red→green ingest loop: the LLM drafts, the engine verifies each round, blockers drive the next repair until it converges](docs/img/ingest-loop.png)

*The **engine**, not the LLM, decides when authoring is done: it drafts, verifies, and feeds the
deterministic blockers (with counterexamples) back for repair until the model is provably complete and
consistent (`POST /v1/ingest`, or the skill's red→green loop).*

**1. In-browser chat UI (bring-your-own LLM).** `feelc serve --ui` serves a zero-dependency embedded
UI: chat to describe your rules, the assistant drafts the model, and one click runs `verify` / `run`
on the deterministic engine. It also renders the **decision graph**, builds a **simulator form** that
asks only the inputs a decision needs, narrates a result in **plain English** ("Explain"), and
**generates test cases** that are then checked deterministically. Configure your own
provider/model/API key in ⚙ settings (Anthropic or any OpenAI-compatible endpoint). The key stays in
your browser and transits only your local server; it is never stored or logged. With no key (request
or `ANTHROPIC_API_KEY` env), AI endpoints return `501` and the engine still works. The server listens on
this machine only unless you say otherwise (`--addr :8080`, with `--auth-token`; see the
[CLI reference](docs/cli.md#listening-beyond-this-machine)).

```sh
feelc serve --ui            # then open http://localhost:8080/ (no --rules needed)
```

**2. Coding agents + the bundled skill.** A **portable skill** (Claude Code, Codex, OpenCode, Cursor…) lives in
[`skills/feelc-rules/`](skills/feelc-rules/): it guides an agent through the *interview → DSL →
`verify` → `run` → iterate* flow, using `feelc` as a deterministic oracle. See
[`skills/feelc-rules/SKILL.md`](skills/feelc-rules/SKILL.md). Install it with [`npx skills`](https://github.com/vercel-labs/skills):

```sh
npx skills add maxgfr/feelc        # any agent (Claude Code, Codex, OpenCode, Cursor…); -g for global, -a <agent> to pick one
npx skills update                  # later: pull the latest skill
```

**MCP server.** `npx skills` installs the skill only; register `feelc mcp` with your agent separately:

```sh
claude mcp add feelc -- feelc mcp      # Claude Code
codex mcp add feelc -- feelc mcp       # Codex
opencode mcp add feelc -- feelc mcp    # OpenCode (--global for ~/.config/opencode/opencode.json)
feelc mcp install                      # print the mcpServers JSON + these commands; --path <file> merges it into a file
```

OpenCode by hand, in `opencode.json` / `.opencode/opencode.json`:
`{"mcp":{"servers":{"feelc":{"type":"local","command":["feelc","mcp"]}}}}`.

Installed the old Claude Code plugin? Run `/plugin uninstall feelc@feelc` and `/plugin marketplace remove feelc`, then use the commands above.

Or run the skill's wrapper directly (it locates the `feelc` binary itself):

```sh
node skills/feelc-rules/scripts/feelc-skill.mjs verify --rules examples/credit/credit.rules --json
```

## Example

```
model "credit" {
  rounding: half_even
}

input credit_score  : number in [300..850]
input annual_income : number >= 0
input monthly_debt  : number >= 0
input age           : number in [0..120]

type Eligibility = context { eligible: boolean, reason: string }

decision dti : number = monthly_debt / (annual_income / 12)

decision eligibility : Eligibility {
  needs: credit_score, dti, age
  hit: first
  #  credit_score | dti     | age   => eligible | reason
     < 580        | -       | -     => false    | "insufficient score"
     -            | > 0.43  | -     => false    | "debt too high"
     -            | -       | < 18  => false    | "minor"
     [580..680)   | <= 0.43 | >= 18 => true     | "approved with conditions"
     >= 680       | <= 0.43 | >= 18 => true     | "approved"
     default      |         |       => false    | "not covered"
}
```

## Upgrading from 1.14 or earlier

`verify` could call a table complete although it answers nothing for some inputs, or although two of its cells
contradict each other. What the engine cannot fully interpret is now refused before anything is proven.

| Refused now | What to change |
|---|---|
| A cell that no value of its column can match: `true` in a column of strings, `"18"` in a column of numbers, `"2026-01-31"` in a column of dates | Write a value of the declared type: `"true"`, `18`, `? = date("2026-01-31")`. |
| An expression that compares, orders or adds two types, that gives a string in one branch and a number in the other, or that gives another type than its decision declares | Fix the expression or the declared type. |
| The same field twice in a `context`, the same parameter twice in a `bkm` | Rename or remove one. Only the last one was kept. |
| Decisions that depend on each other in a circle | Break the circle. They failed when they ran. |
| A type that is not declared, a `unit` that contradicts the expression or that is written on a table, a `needs:`, `hit:` or `priority:` line that the decision does not read, a tranche in `not(…)` | Remove or fix it. It had no effect. |
| In a project, a `uses` input declared with another type than the decision it is bound to | Declare the type of that decision. |
| A claims file without `claims`, with an empty list, or with an unknown field (`claim`, `expected`), and a claim without `decision` or `expect`. The same goes for `POST /v1/check`, `/v1/ingest` and `feelc_check` | Fix the name. `null` can be expected. |
| The same key twice in `--input`, in a claims file or in the file given to `mcp install --path` | Keep one. |
| A number of more than 1,000 characters, a unit that combines more than 64 symbols, a model whose `bkm` calls expand to more than a million instructions | Shorten it. Such a model kept a server busy for minutes. |

- `verify` now reports a gap for a table without any rule, and next to a bound of more than 34 digits. A project
  is `warnings` instead of `clean` when a module relies on a domain that the decision it is bound to may leave.
- `verify` stops after about a billion steps and calls the tables it did not finish "not proven", for instance a
  table of 100,000 rows. It lists at most a million pairs of rules in conflict.
- The `ETag` of a module is the hash of its text, not of the compiled model: a client that sends the `hash` of
  `GET /v1/modules` as `If-Match` must send its `etag` instead.

## Upgrading from 1.13 or earlier

A file or a call that was read and then partly ignored, or that crashed the verifier, is now an error. The
message gives the line; this is what to change.

| Refused now | What to change |
|---|---|
| An input of another type than declared (`"18"` for a number, `"true"` for a boolean) | Send a JSON number or boolean. `null` is still accepted. |
| A name the model does not have (`incom`), when an input that the decision needs is missing | Fix the name: the message gives both, and its best guess. When nothing needed is missing, extra fields of a record are still ignored; the command line names them on stderr. |
| An input with the name of a decision. It used to replace what the model computes, without a word | Send the inputs of that decision. |
| A table output or `priority:` value of another type than declared | Fix the value or the declared type. A date is `date("2026-01-31")` or `"2026-01-31"`. A `collect count` decision is a `number`. |
| A name declared twice (inputs and decisions share their names), a second `default`, `model`, `needs:`, `hit:`, `priority:`, `bracket:`, `applicable if` or `= …` line, the same annotation twice | Keep one, or rename. |
| A decision with both an expression and table rows, or a `bracket:` with an expression or `applicable if` | Split it into two decisions, one using the other. |
| A reversed range, `[10..0]`, in a domain, a cell or a bracket | Write `[0..10]`. |
| A domain that was ignored because it is not one of the [supported forms](docs/dsl-grammar.md): a range of dates, a computed bound, `!= 0` | Write a supported form, or remove it and say it in a comment or an `@doc`. It had no effect. |
| An empty domain, `(1..1)` or `in {}`, and a number range on an input that is no number (`string >= 0`) | Give the values the input can have, or remove the domain. |
| `<`, `>` or a range with strings | List the strings: `"a", "b"`. |
| In the `model` block, anything other than `rounding: half_even` | Remove it. It had no effect: the engine always rounds half-even. |
| Text after the `}` of `model`, after the value of an annotation, or after a unit | Put it on its own line, or in a `#` comment. A domain goes before the unit. |
| On the command line, an argument left over (`serve --ui true --auth-token t` ignored the token) | Remove it. A switch takes no value, or `--ui=true`. |

`feelc fmt` now keeps comments, the `model` block, blank lines and the order of the file. A file that was
formatted before stays as it is, unless accented letters had put its columns out of line.

## Contributing

Build & test instructions, the [architecture map](docs/architecture.md), and the append-only
**decision-record** lifecycle are in [CONTRIBUTING](./CONTRIBUTING.md). Browse the
[decision records](https://feelc.maxgfr.fr/docs/adr/) to see *why* feelc is built the way it is.

## License

Apache-2.0. See [LICENSE](./LICENSE).

## Manual skill invocation

These skills run when explicitly invoked: `feelc-rules`. Use `$name` in Codex or `/name` in Claude Code and OpenCode.

The skill bundle disables implicit selection: Claude Code and OpenCode read `disable-model-invocation: true` from `SKILL.md`.
