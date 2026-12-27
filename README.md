# intent-plane

**For AI agents that take irreversible actions, intent-plane provides a fail-closed authorization gate and an audit record that third parties can re-verify without trusting the gate.**

Before an agent makes a payment or files a report, the declarant submits the agent's intent.
The deterministic gate checks that intent against a policy specification signed by a human attester.
It authorizes or refuses the action and commits the decision to a single durable record.

```mermaid
flowchart TD
    subgraph PLATFORM["platform side — the integrator"]
        S["the platform team —<br/>how agents call tools"]
        DECL["declarant/<br/>one integration point,<br/>every agent inherits it"]
        S --- DECL
    end
    subgraph PLANE["the intent plane"]
        G{"the gate<br/>agents propose —<br/>it disposes"}
        FEED[("append-only feed<br/>one durable record<br/>per decision")]
        G -->|fail-closed| FEED
    end
    subgraph AUDIT["audit side — the accountability function"]
        V["verifier/<br/>re-derives every record<br/>from the feed alone"]
        D["audit · compliance ·<br/>model risk · diligence"]
        V --- D
    end
    DECL -->|"declare · await the terminal"| G
    FEED -->|"recompute — no trust<br/>in the gate"| V
    D -.->|"requires examinable records"| S

    classDef neutral fill:#e5e7eb,stroke:#6b7280,stroke-width:1.5px,color:#111827;
    classDef pkg fill:#f59e0b,stroke:#b45309,stroke-width:3px,color:#111827;
    classDef durable fill:#93c5fd,stroke:#1d4ed8,stroke-width:2px,color:#111827;
    class S,D,G neutral;
    class DECL,V pkg;
    class FEED durable;
    style PLATFORM fill:#f8fafc,stroke:#94a3b8,stroke-dasharray:6 4,color:#111827;
    style AUDIT fill:#f8fafc,stroke:#94a3b8,stroke-dasharray:6 4,color:#111827;
    style PLANE fill:#f8fafc,stroke:#94a3b8,color:#111827;
```

The platform team embeds `declarant/` once at the framework layer, and every agent inherits the gate.
The gate refuses anything it cannot evaluate and writes one durable record per decision to the feed.
Auditors run `verifier/` to check each decision record by recomputing its trajectory hash from the feed alone.
A test fails if the Go verifier imports any gate code.

## What it refuses

- The gate refuses an intent if required data is missing, the scorer is unreachable or the specification is unsigned, revoked or empty.
- The declarant derives an idempotency key from the action's canonical identity. The gate refuses a repeat once that key is reserved.
- Before declaring anything, the declarant's MCP adapter refuses calls it cannot key, including those with unreadable schemas or missing required arguments.
- The built-in Go and Python SDK clients decline HTTP redirects, as does the gate when it calls the scorer.
- The declarant classifies outcomes outside the contract's closed vocabulary as `Unknown` and treats them as refusals.
- The reporting adapter keys regulatory reports by identity. The gate refuses a second submission under the same key even if the content changes.

The [full list of refusals](docs/overview.md#what-it-refuses) includes their limits, and the [assurance map](docs/assurance.md) links each claim to its mechanism.

## Try it

Run the build and test suites from the repository root in Bash with Go 1.26 and Python 3.11+.
For the Python commands, [create the virtual environment](core/scorer/README.md) at `core/scorer/.venv` and use `.venv/Scripts/python` on Windows (shown below) or `.venv/bin/python` elsewhere.

```bash
go build ./... && go vet ./... && go test ./... -count=1          # Build, vet and test all Go packages
(cd core/scorer && .venv/Scripts/python -m pytest)                # Python scorer
go test ./core/internal/contractcheck -count=1 -v                 # Contract and import rules
go test ./verifier -count=1 -v                                    # Go verifier
core/scorer/.venv/Scripts/python -m pytest verifier/pyverifier    # Python verifier
go test ./declarant -count=1 -v                                   # Go declarant
core/scorer/.venv/Scripts/python -m pytest declarant/pydeclarant  # Python declarant and adapters
```

On the two frozen feeds, the verifier prints `RESULT: VERIFIED` for the good feed (exit 0) and `RESULT: REFUTED` for the tampered feed (exit 1).

```bash
go run ./verifier/cmd/intent-verify core/contract/feed/events-good.jsonl
go run ./verifier/cmd/intent-verify core/contract/feed/events-tampered.jsonl
```

The [live demonstration](treasury/README.md) starts a real gate and scorer and runs a ladder of probes against them.

```bash
powershell -File treasury/quickstart.ps1   # Windows
sh treasury/quickstart.sh                  # Linux, macOS, WSL
```

## Layout

```text
intent-plane/
├── CONTRACT.md   # Current contract for the code
├── core/         # Go gate, Python scorer, wire and feed fixtures
├── plane/        # Signed envelopes, specification store and resolver (verification only)
├── planetable/   # Plane table seats (authoring/, control/, authority/) and unitrecord/
├── treasury/     # Specification drafts, probe payloads, flow test and demo quickstarts
├── verifier/     # Audit package in Go, cmd/intent-verify and pyverifier/
├── declarant/    # Platform package in Go, cmd/intent-declare and pydeclarant/ with adapters
├── docs/         # Overview, architecture, assurance, integration and decision records
├── scripts/      # release.sh builds the examiner's kit locally
└── go.mod        # Single Go module (Go 1.26)
```

## Status

*Enforced and pinned.* A failing test refutes the claim.
The gate executes exactly the specification bytes the attester signed. Signed specifications are sealed and revocable.
The gate refuses thin specifications, including those with no criteria or invalid volatility.
Only `PASS` satisfies a criterion. Both `FAIL` and `UNEVALUABLE` stop authorization.
Just before dispatch, the gate rechecks volatile criteria and the specification's revocation status.
The decision and its record are one byte-exact event.
Every completed authorization, including a refusal or shadow decision, ends with a record carrying the trajectory hash of the intent's events.

*Built, test-grade.* These mechanisms run with documented production blockers.
They include signing envelopes, the Go and Python verifiers and declarants, and the Python adapters.
This class also covers staged rollout through a signed enforcement posture, the plane table's maker-checker flow and the external judge hook.

*Staged, not built.* This covers role separation by workload identity, record signing for the feed and push-based trace export.

Authority rests on key possession. The code enforces separation between author and attester. Deployment enforcement is staged.
The author's drafting seat holds no keys. A test checks that only `planetable/control`, the attester's seat, imports `planetable/authority` in production code.

Key authority remains test-grade until production key authority exists.
Every signature made with a key generated here carries `key_authority: "test"`.

Unit records are built, test-grade (`CONTRACT.md` §2.6): a
signed record for a unit and a record version, a resolution rule that asks for
that record, a `stop` command for the record's owner, and a read-only command
from a grant to the unit its specification names. What is claimed of them,
with its tests, is `CONTRACT.md` §5.4 claim 22, and limits known of it are
listed there and in [`docs/unit-record-probes.md`](docs/unit-record-probes.md).
The idea of a unit and of who answers for it is from "The Unit of Governance:
Mapping Accountability for Agentic AI" (World Economic Forum, December 2026,
p. 5), and no conformance to it is claimed.

Today, from the feed alone, the verifier shows that a record's trajectory hash recomputes.
Proving that the record was not rewritten requires record signing for the feed, which is staged.

## Read next

- [Assurance](docs/assurance.md) identifies what is enforced, test-grade or staged and what an audit firm can re-run.
- [Integration](docs/integration.md) covers the synchronous terminal response, idempotency keys, adapters and feed consumption. The Python declarant includes optional adapters for LangChain tools and MCP servers (your own or one you proxy unchanged), an adapter for submitting regulatory reports and a dictionary-based bridge for CDM `WorkflowStep`.
- [Architecture](docs/architecture.md) explains the mechanism. [CONTRACT.md](CONTRACT.md) is the source the code is held to.
- The [overview](docs/overview.md) covers four ways to gate a call, the two sides, all refusals, [distribution](docs/overview.md#distribution), the three commitments, the decision flow and the live demonstration.
