# Overview

## Gate the call, four ways

The gate sits at the tool-call seam, not in the prompt. Embed it once and
every agent inherits it:

```python
from client import Client
from langchain_adapter import gate_tool                    # needs langchain-core
from mcp_adapter import IntentGateMiddleware, gated_proxy  # needs fastmcp
from reporting_adapter import ReportIdentity, gate_submission  # stdlib only

client = Client("http://127.0.0.1:8080")     # bounded, 30s per call, by default

# (a) a LangChain tool — one call
gated = gate_tool(my_tool, client,
                  intent_spec_hash=SPEC_HASH, scope="per-actor", run_id=run_id)

# (b) an MCP server you OWN — attach the middleware
server.add_middleware(IntentGateMiddleware(
    client, intent_spec_hash=SPEC_HASH, scope="per-actor", run_id=run_id))

# (c) an MCP server you do NOT own — front it, unchanged
gated = gated_proxy(backend, client,
                    intent_spec_hash=SPEC_HASH, scope="per-actor", run_id=run_id)

# (d) a regulatory-report submission — the plane never sees the report
done = gate_submission(ReportIdentity(reporting_entity=LEI, uti=uti, action_type="VALU",
                                      rule_set=RULES, as_of="2026-08-21"),
                       lambda: tr.submit(xml), client,
                       intent_spec_hash=SPECS, scope="per-actor", run_id=run_id)
```

The tool body runs **only** on a fresh synchronous `Proceed`. Everything
else — a failed criterion, an unsigned or revoked spec, a duplicate action,
an outage, an outcome outside the closed vocabulary — surfaces as a
classified refusal with the body never called. Path (c) is the one the
others cannot do: the fronted server never learns the gate exists, and a
refused call never reaches it at all — governance imposed by the operator,
with **no cooperation from the tool's owner**. Or skip the adapters and
speak the wire directly: the Go and Python declarant SDKs are the same
discipline as plain libraries ([`docs/integration.md`](integration.md)).

## Two sides, one record

This system is bought by one function and installed by another, and the repo
is laid out for both:

| | who | their question | their artifact |
|---|---|---|---|
| **audit side** (the verifier) | the accountability function — audit, compliance, model risk, a counterparty's diligence | "prove what your agents did, without asking us to trust your code" | **`verifier/`**: a Go package + CLI and a stdlib-only Python twin that re-derive every record from the feed alone — import-pinned to run none of the gate's code |
| **platform side** (the declarant) | the platform team wrapping the agent runtime ("how our agents call tools") | "one integration point, every agent inherits it" | **`declarant/`**: exact wire marshal, derived idempotency keys, a total terminal classification, the 500-edge feed consult — plus the LangChain, MCP, and regulatory-reporting adapters above, and a dict-shaped CDM `WorkflowStep` bridge |

The audit side *requires*; the platform side *satisfies the requirement* by
embedding once. What connects them is not a report either side writes — it
is the record itself, examinable by construction. (The full system picture —
settlement consumer, wire seams, where each package sits — is drawn in
[`docs/assurance.md`](assurance.md).)

## What it refuses

Fail-closed is a posture, and these are its teeth:

- **Anything unevaluable.** Missing data, an unsigned, revoked, or thin
  spec, an unreachable scorer — all deny. "Cannot evaluate" never collapses
  into a pass, and an empty criteria set refuses rather than vacuously
  granting.
- **Duplicates, however spelled.** The idempotency key is *derived* from
  the action's canonicalized identity, never remembered: an elided default
  and an explicit one, `500` and `500.0`, a nested object left empty and
  spelled out — one action, one key, and the repeat is refused with the
  consequence fired exactly once. That also makes replicas free: a retry
  landing on a different instance derives the same key and is refused just
  as correctly, with no shared state.
- **Calls it cannot key honestly.** An unreadable schema, an absent
  required argument, or (on the proxy path) an omitted property whose
  effective value no schema can reveal — refused *before* anything is
  declared, so the record never carries an authorization for a call that
  never ran.
- **Redirects.** Neither SDK client, nor the gate's own scorer call, ever
  follows a 3xx — a followed redirect silently swaps the origin and (for
  301/302/303) drops the request body, which would let an unrelated origin's
  200 read as authorization. A redirect is treated as what it is: not an
  answer.
- **The unknown.** Any outcome outside the contractually closed vocabulary
  classifies as `Unknown` and refuses. New cause classes amend the contract
  first.
- **The same report twice, however its bytes differ.** A regulatory
  submission is keyed by its regulatory identity — entity, trade, action
  type, rule set — never by its content, so a second valuation for one trade
  on one day is refused even when the number inside has changed. That is the
  duplicate a trade repository will *not* reject for you. One stated limit:
  identity fields are keyed verbatim after a whitespace and Unicode-form
  check, and letter *case* is deliberately not folded — normalize case
  upstream, or two casings of one identifier are two reports
  (`CONTRACT.md` §2.7 records why that stays the operator's call).

Each of these is pinned by tests that were made to fail before the guard
existed — the claim-by-mechanism map is [`docs/assurance.md`](assurance.md).

## Distribution

Four pieces ship from this repo, by four different routes, to two kinds of
reader. One route is "you build it yourself", and the diagram says so:

```mermaid
flowchart LR
    subgraph SHIPS["what ships from this repo"]
        GO["Go packages<br/>verifier/ · declarant/<br/>stdlib-only, Go 1.26"]
        PY["Python twin + adapters<br/>declarant/pydeclarant/<br/>core modules stdlib-only"]
        KIT["the examiner's kit<br/>intent-verify + frozen fixtures"]
        CON["CONTRACT.md<br/>the source the code is held to"]
    end
    subgraph ROUTE["how it reaches you"]
        GET["go get<br/>module proxy + checksum database"]
        VEND["vendor the tree<br/>no PyPI package exists"]
        BUILD["scripts/release.sh<br/>you build it — not a published release"]
        READ["read it here<br/>pinned by contractcheck"]
    end
    subgraph TAKES["who takes it"]
        PLAT["the platform team<br/>embeds once"]
        AUD["the auditor<br/>runs it on a feed"]
        ANY["any reader"]
    end
    GO -->|"sumdb checksum"| GET
    GET --> PLAT
    PY -->|"golden bytes shared with Go"| VEND
    VEND --> PLAT
    KIT -->|"SHA256SUMS + reproducible<br/>build flags"| BUILD
    BUILD --> AUD
    CON --> READ
    READ --> ANY

    classDef pkg fill:#f59e0b,stroke:#b45309,stroke-width:3px,color:#111827;
    classDef durable fill:#93c5fd,stroke:#1d4ed8,stroke-width:2px,color:#111827;
    classDef neutral fill:#e5e7eb,stroke:#6b7280,stroke-width:1.5px,color:#111827;
    classDef self fill:#fef3c7,stroke:#b45309,stroke-width:2px,stroke-dasharray:6 4,color:#111827;
    class GO,PY,KIT pkg;
    class CON durable;
    class GET,VEND,READ,PLAT,AUD,ANY neutral;
    class BUILD self;
    style SHIPS fill:#f8fafc,stroke:#94a3b8,color:#111827;
    style ROUTE fill:#f8fafc,stroke:#94a3b8,stroke-dasharray:6 4,color:#111827;
    style TAKES fill:#f8fafc,stroke:#94a3b8,stroke-dasharray:6 4,color:#111827;
```

| piece | how you get it | integrity |
|---|---|---|
| **Go packages** — `verifier/`, `declarant/` | `go get github.com/hossainpazooki/intent-plane`. Public module, Go 1.26, **stdlib-only on the Go side** — no transitive dependency to review | the module proxy's checksum database |
| **Python twin + adapters** — `declarant/pydeclarant/` | **Vendored: copy the tree.** There is no PyPI package — packaging is not built. `declare.py`, `client.py`, `gating.py` are stdlib-only; the LangChain and MCP adapters are optional and need `langchain-core` / `fastmcp` respectively | the frozen golden request bytes both languages are held to |
| **The examiner's kit** — `intent-verify` + frozen fixtures | **Build it: `scripts/release.sh`.** Cross-compiles for linux/amd64, linux/arm64, darwin/arm64 and windows/amd64, and bundles the byte-frozen good/tampered feed pair with their expected reports ([`verifier/KIT.md`](../verifier/KIT.md)) | `SHA256SUMS` in the kit, plus three load-bearing build flags (`-trimpath -buildvcs=false -ldflags=-buildid=`) so an auditor can rebuild and match |
| **The contract** — [`CONTRACT.md`](../CONTRACT.md) | Read it here. It is the source the code is held to, not a summary written after the fact | the pins in `core/internal/contractcheck` |

Three things this section deliberately does not claim. The kit is **not
published as a release artifact** — `dist/` is gitignored and there is no
release automation, so today you build it and hand it to your auditor
yourself. Release integrity stops at **checksums, not signatures**:
signing releases is a decision that has not been taken, and saying so is
cheaper than implying a chain of custody this project does not have. And
the showcase application (`treasury/`, below) is **not a fifth shipped
piece**: nothing in it is meant to be embedded or vendored. It is a
demonstration you run in place from this clone — which is a different
claim, and a smaller one, than shipping.

## Three commitments

1. **One signed object.** The bytes the attester signs are the bytes the
   gate executes — a hash equality, not an alignment of documents. Criteria
   cannot ride the wire at all; they reach the gate only through signature
   verification plus content-address equality.
2. **Authority is key possession.** The AI-facing drafting side (the author
   role) holds no keys and structurally cannot sign; nothing is enforceable
   until a human attester signs it, and a signed tombstone revokes it —
   maker-checker for what agents act on. (The seats live here, one layer
   out from the core, in the plane table: `planetable/authoring` drafts and
   holds no keys, `planetable/control` is the attester's seat, and
   `planetable/authority` is the key-operations package only that seat may
   import in production code — a pinned import-graph fact, not a code-review promise. The core
   itself has no signing seat, and key authority stays test-grade until
   production key authority lands.)
3. **Fail-closed, twice, with one record.** Verdicts are pass / fail /
   unevaluable — which never passes. Volatile facts and the authority itself
   are re-verified at the last moment before the consequence fires, and the
   decision and its audit record are one byte-exact event.

The authority chain behind commitments 1 and 2 — who may draft, who may
sign, what the gate will execute:

```mermaid
flowchart LR
    A["author — drafts the spec<br/>holds no keys"]
    ATT["attester — human officer<br/>author of record"]
    ART["signed artifact<br/>sealed · content-addressed · revocable"]
    G["gate<br/>executes exactly the signed bytes"]
    A -->|proposed payload| ATT
    ATT -->|signs · publishes| ART
    ART -->|resolved by hash equality| G
    ATT -.->|signed tombstone revokes| G
```

Details, the signed artifact, and the invariants: [`docs/architecture.md`](architecture.md).

## The decision flow

```
DECLARED -> RESOLVING -> ACTIVE -> VERIFYING
         -> ACHIEVED | SHADOW_RECORDED | FAILED_AT_DISPATCH | FAILED
```

- **ACHIEVED** — one durable record; consumers settle from it.
- **SHADOW_RECORDED** — fully scored, durably recorded, not authorized.
- **FAILED_AT_DISPATCH** — a drifted fact, pulled spec, or duplicate key at
  the last moment before the consequence fires.
- **FAILED** — anything unevaluable, at any step: missing key, unattested /
  revoked / thin spec, unreachable scorer, failed criterion.

The state machine, exactly as the lifecycle table permits it (terminal
states have no outgoing edges; `FAILED_AT_DISPATCH` is reachable only from
`VERIFYING`):

```mermaid
stateDiagram-v2
    [*] --> DECLARED
    DECLARED --> RESOLVING
    RESOLVING --> ACTIVE
    RESOLVING --> FAILED
    ACTIVE --> VERIFYING
    ACTIVE --> FAILED
    VERIFYING --> ACHIEVED: all pass · fresh key
    VERIFYING --> SHADOW_RECORDED: shadow posture
    VERIFYING --> FAILED_AT_DISPATCH: drift · duplicate key
    VERIFYING --> FAILED: fail · unevaluable
```

(Refusals at the door — a missing key, an unattested, revoked, or thin
spec — answer `FAILED` synchronously at declaration; the scorer is never
consulted.)

Every branch fails closed. No `FAILED` or `FAILED_AT_DISPATCH` intent ever
leaves an `ACHIEVED` record in the feed — a refused or duplicate intent
means **no value moved**. And the terminal-position record of *every*
completed authorization — grant, shadow, or refusal — carries its
trajectory hash, so a trimmed or edited log is detectable by recomputation.
The decision flow with every guard, branch by branch, is drawn in
[`docs/architecture.md`](architecture.md).

## The live demonstration

There is also a one-command live demonstration — a real gate and scorer, a
17-probe ladder running keygen, attestation, revocation, declarations from
both SDK languages, a gated LangChain tool, a gated MCP server, a gated MCP
proxy fronting a server the operator does not own, a live reporting-adapter
submission refused for a same-identity retry and for an unresolved
human-judgment obligation, a CDM step scored by an external judge
(TypeSafe AI's System One, model `jev-1.14.0`, replayed from a committed
recording), a rule-artifact citation verified against the authoring plane
(Linux/WSL; skipped visibly on Windows), a scorer outage, and a
final recompute of the whole live feed by both verifier twins. It ships
here now, with the showcase application in [`treasury/`](../treasury/README.md),
and boots both processes itself:

```bash
powershell -File treasury\quickstart.ps1   # Windows
./treasury/quickstart.sh                   # Linux · macOS · WSL
```

Run from this tree on 2026-09-15 it printed `RESULT: 15/15 probes passed`,
with exactly seven `ACHIEVED` records among the 149 events it wrote and both
verifier twins recomputing that live feed to `VERIFIED intents=21
verified=21 refuted=0 unverifiable=0` — Go and Python reports identical.
Re-run 2026-11-10 with the two 2026-11-03 probes (a CDM step scored by an
external judge through the unchanged wire; the authoring plane as provenance
root): `RESULT: 17/17 probes passed` on Linux/WSL, `16/16 (1 skipped)` on
Windows.
Everything above runs here too: the full suite including every
byte-comparison and mutant pin, and the examiner's kit against its frozen
fixture pair ([`verifier/KIT.md`](../verifier/KIT.md)).
