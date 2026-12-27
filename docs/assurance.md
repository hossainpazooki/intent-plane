# Assurance — what a reviewer can verify, and what is honestly not yet true

For the accountability function: audit, compliance, model risk, a
counterparty's diligence. Read the system's cost structure as a revealed
preference: per-intent logical clocks with no wallclock, a JSON-free
length-prefixed hash encoding, byte-frozen cross-language fixtures, a durable
fsync before every success, exactly one authorization record per key — none
of it buys anything at decision time. It pays off in exactly one scenario:
when someone who does **not** trust the gate re-derives the record afterward.

## Where the examiner sits

```mermaid
flowchart LR
    subgraph DECLARANT["the declarant (platform side) — embeds once"]
        AG["agent proposes"] --> FW["framework layer (the declarant)<br/>declare · await terminal ·<br/>proceed or surface"]
    end
    subgraph PLANE["the intent plane"]
        G["gate — sole ACHIEVED authority<br/>fail-closed · deterministic"]
        FEED[("append-only feed<br/>fsync per append · cursor seq")]
        G -->|"exactly one durable record<br/>per authorized action"| FEED
    end
    subgraph VERIFIER["the verifier (audit side) — the accountability function"]
        V["verifier — audit · compliance ·<br/>model risk (runs verifier/,<br/>shipped in this repo)"]
    end
    ATT["attester (human officer)<br/>signs the policy spec"] -.->|"signed, content-addressed,<br/>revocable artifact"| G
    FW -->|"POST /v2/intents"| G
    G -->|"synchronous terminal:<br/>ACHIEVED or a closed refusal set"| FW
    FEED -->|"poll by cursor — settle only<br/>from observed ACHIEVED"| S["settlement consumer<br/>at-most-once ledger"]
    FEED -->|"re-derive hashes · replay lifecycle ·<br/>count grants — no trust in the gate"| V
    VERIFIER -.->|"requires examinable records"| DECLARANT

    classDef neutral fill:#e5e7eb,stroke:#6b7280,stroke-width:1.5px,color:#111827;
    classDef durable fill:#93c5fd,stroke:#1d4ed8,stroke-width:2px,color:#111827;
    classDef star fill:#f59e0b,stroke:#b45309,stroke-width:3px,color:#111827;
    class AG,FW,G,S,ATT neutral;
    class FEED durable;
    class V star;
    style DECLARANT fill:#f8fafc,stroke:#94a3b8,stroke-dasharray:6 4,color:#111827;
    style VERIFIER fill:#f8fafc,stroke:#94a3b8,stroke-dasharray:6 4,color:#111827;
    style PLANE fill:#f8fafc,stroke:#94a3b8,color:#111827;
```

## What the record proves, by stage

The claim grows with the mechanism, and each stage is separable in review:

| Stage | What the record proves | Standing |
|---|---|---|
| Today, from the feed alone | This record is self-consistent and its hashes recompute — in your language, not ours. The terminal-position record of **every** completed authorization — grants, shadow records, and refusals alike — carries its trajectory hash (`CONTRACT.md` §2.3 refusal-hash commitment, pinned by `TestTerminalHashCommitment`), so a trimmed or edited refusal log is detectable by recomputation. | available now |
| + signed specifications | The gate executed the signed specification: criteria cannot arrive except through signature verification and content-address equality. | enforced (test key authority) |
| + record signing | This record was not rewritten: the feed itself becomes tamper-evident. | staged (R1) |
| + workload identity | This gate, and only this gate, produced it: sole-writer as a deployment fact. | staged (R2) |

## What an audit firm can re-run, without trusting the gate

From a decision record plus the feed (`GET /v2/events?since=`), in the
reviewer's own language with no vendor code: recompute the trajectory hash of
an authorization from its event records (the hash path never touches JSON,
which is what makes cross-language recomputation exact rather than
approximate); replay the lifecycle as a walk of the closed transition graph,
every refusal reason drawn from a closed, pinned vocabulary; prove
at-most-once — at most one authorization record per idempotency key across
the entire feed, sequence numbers gap-free; bind records to declarations via
the deterministic intent identity; and check the witnesses — which scoring
authority answered (`scorer_id`), which key attested the specification.

**And they don't have to start from prose:** this SDK ships the independent
verifier (`verifier/` — a Go package plus `cmd/intent-verify`, and a
stdlib-only Python twin in `verifier/pyverifier/`). The twins' canonical
reports are byte-compared; a golden feed fixture ships with a tampered
standing mutant (one flipped byte must refute, forever, in both languages)
and frozen expected reports under `core/contract/feed/` (`CONTRACT.md` §9.1);
an import pin proves the verifier tree runs none of the gate's code
(§7.1 — it imports nothing from this module outside its own tree); and the
quickstart's recompute probe (`treasury/quickstart.ps1` / `.sh`) runs both
twins over a live feed and byte-compares their reports. The traps an independent implementation must
mind are pinned by that fixture rather than only listed here: length prefixes
are **byte** lengths (not code points), `scorer_id` and the global `seq` are
**hash-exempt** feed fields, and the store tolerates CRLF and a torn trailing
line. Verdicts are tri-state like the gate itself — verified, refuted,
unverifiable — and unverifiable never passes (the twins' first live run
refuted a correct feed by demanding an optional field; the ruling that
absence-of-an-optional-passthrough is never a finding is itself
fixture-pinned).

**Stated honestly, what it proves today:** the record is self-consistent and
its hashes recompute. Not yet provable: that the log was never rewritten
(record signing, R1) or that the gate was the sole writer (workload
identity, R2) — those rows below carry their own standing.

## Claim-to-mechanism map

Every load-bearing claim, with its current standing. **enforced & pinned** =
a failing test refutes the claim; **built · test-grade** = the mechanism
runs, with a named production blocker; **staged · asserted** = recorded
intent, not demonstrated. The separation is deliberate: nothing below asks to
be believed. (P-numbers are the premise clauses from the intent-plane spec;
normative role vocabulary — declarant / author / attester / gate — is
`CONTRACT.md` §1.)

| Claim | Status | Mechanism / boundary |
|---|---|---|
| One signed object — attested bytes are executed bytes (P1) | **enforced & pinned** (test key authority) | The wire has NO criteria field (`core/cmd/server/main.go` `specDTO`; the old shape 400s). Criteria reach the gate only through §2.6 resolution: ed25519 envelope verification + content-address equality (`plane/store.go` `Resolve`); an unattested hash refuses before any scoring (`TestUnattestedSpecRefuses`); a single flipped payload byte refuses verification (`TestTamperedPayloadRefuses`). |
| Artifacts are the only crossings (P2) | enforced gate-side | Four routes only (`newMux`) + the durable feed; the core package set and import adjacency pinned mechanically (`TestImportBoundary`). |
| Authority is key possession — the drafting side cannot sign (P3) | **code graph enforced · deployment graph staged** | The core contains no signing seat at all: it is verification-only and imports no application package (`TestImportBoundary`). Seats live outside the core under a name-free rule: any `<tree>/authority` is importable in production code only from `<tree>/control` (`TestKeyPossessionBoundary`). The key-operations seat that ships here is held by that rule — a drafting-seat import reaching for it turns that pin red. stdlib crypto stays reachable by any Go code, so "cannot sign at all" is the DEPLOYMENT half (workload identity, R2) — asserted, not demonstrated. |
| Sealed, revocable artifact; the attester is author of record | **enforced & pinned** | Attestation seals the payload under the attester's key (keyid witnessed in resolution). Revocation is a signed tombstone; a forged tombstone does not revoke (`TestForgedTombstoneDoesNotRevoke`); revocation is checked at declaration AND re-checked at the dispatch edge, with the tombstone's reason carried into the refusal (`TestRevokedResolutionWinsOverUnattested`). |
| Tri-state verdicts; unevaluable never passes (P4) | **enforced & pinned** | Closed scoring domain; every transport/decode/non-2xx error ⇒ `Unevaluable` (`core/internal/scoring/scorer.go`). Since 2026-08-20 that matrix has a 3xx row: the scorer client NEVER follows a redirect, because a 3xx sends the criterion evaluation to an origin that is not the configured scorer — and with 301/302/303 the POST is downgraded to a body-less GET, so the responder is not even told which criterion it is answering about. Measured before the fix: all five redirect codes produced `Pass`. It now fails closed through the existing non-2xx row (§2.4; the same defect class as the declarant's redirect rule, found the same day, in shipped code). The zero-configuration deployment authorizes nothing: no trust root ⇒ every spec unattested; no scorer ⇒ every criterion unevaluable. |
| Last-moment re-verification of stale checks | **enforced & pinned** | Volatile criteria re-scored at the dispatch edge; any non-pass stops with the distinct `FAILED_AT_DISPATCH` terminal naming where the error entered. Authority gets the same treatment (revocation re-check). |
| One byte-exact event — record and decision inseparable (P5) | **enforced & pinned** | The `ACHIEVED` event and its durable record are one emit; replay from the same inputs is byte-identical (`TestDeterminismReplay`). Every SCORED/RECHECK record carries a `scorer_id` witness, so a test-forced decision is never byte-indistinguishable from a live one — and `force_scores` itself is guarded (`INTENT_UNSAFE_FORCE_SCORES=1` at boot, else a loud 400). |
| Standard signing envelopes, independently verifiable | built · test-grade | DSSE-shaped envelopes (PAE v1, ed25519) verifiable by standard tooling. Key authority is test-grade and every signature says so (`key_authority: "test"`); production key management (R1) is the named blocker before this row reads "enforced". |
| Role separation enforced by workload identity | staged · asserted | Not built. Today's separation is the code-graph fact above (R2). |
| Logs index, gates decide | record authority built · trace export staged | The durable feed is the sole authority and the exportable index (cursor reads, per-intent replay). Push-based OTel emission is staged (R4), permitted only if trivially additive. |
| Staged rollout, itself signed — shadow until promoted | built · test-grade | Enforcement posture lives inside the signed payload; shadow runs are fully scored and durably recorded but authorize nothing and reserve nothing (`SHADOW_RECORDED`). Promotion is a fresh attestation producing a new hash — an authority act, never a config toggle. The governance decision recording this terminal is Proposed, not ratified. |
| Judgment routed to humans; abstention is the system working (P6) | gate-side **enforced & pinned** · chassis application-side | `Unevaluable` is a first-class score, and an unresolved `human_judgment` entry refuses (`unevaluable:human-judgment:<name>`, `TestHumanJudgmentRefuses`) — an invented number cannot replace a human decision. The authoring chassis that routes obligations into those entries is application-side and now ships here (`planetable/authoring`); since the fold its routing is pinned end to end by the chassis flow test (claim 19) — every provision lands as a criterion, a human-judgment entry or a named unknown, and a new draft defaults to shadow. The drafting intelligence that fills the seat is future work. |
| Thin-spec defense — attestation does not launder vacuity (P7) | **enforced & pinned** | Zero criteria ⇒ `FAILED unevaluable:empty-criteria`; unknown volatility ⇒ `FAILED unevaluable:invalid-volatility:<name>` — both refuse BEFORE any scoring (`TestFailClosedEmptyCriteria`, `TestFailClosedInvalidVolatility`); "no criterion failed" is never satisfied by "no criterion existed". |
| Every completed authorization commits to its trajectory — refusals included | **enforced & pinned** | The terminal-position feed record carries `trajectory_hash` computed over the complete per-intent log including the final event; no non-terminal record carries one (§2.3; `TestTerminalHashCommitment`, mutant: stamp the hash one event early). Residual, honestly: step-1 refusals log no `FAILED` transition *event* — the trajectory is committed, but for those paths the terminal classification lives in the synchronous response, not the feed. |
| The record can be re-derived without trusting the gate | built · test-grade | `verifier/` twins (Go + stdlib-only Python), byte-compared canonical reports, tri-state verdicts where unverifiable never passes (§9.1); frozen good/tampered fixtures with the tampered mutant standing guard (`core/contract/feed/`), generator-tested against the real gate so the fixture can never drift; §7.1 import pin — the examiner's recomputation is a genuinely second implementation. What it proves is bounded by the stage table above: self-consistency now; never-rewritten and sole-writer arrive with R1/R2. |
| The embedding discipline ships as code — declare once, inherit everywhere | built · test-grade | `declarant/` (Go, §2.7): exact §2.2 wire marshal pinned by golden request bytes; `DeriveKey` makes idempotency keys deterministic from action identity; terminal classification is TOTAL over the closed cause vocabulary with a fail-closed `Unknown` (mutant: dropping the fallback goes red); the 500 edge consults the per-intent feed BEFORE deciding (`httptest`-pinned call order); `force_scores` exists in no declarant type (reflection-pinned). The Python twin (`declarant/pydeclarant/`, 2026-08-18) is held to the SAME frozen golden bytes, the same total classification with fail-closed `Unknown`, and an in-process-HTTP call-order proof of the 500-edge feed consult; its core modules (`declare.py`, `client.py`, `gating.py`) are stdlib-only — the TWO exceptions are the optional adapters, which import `langchain_core` and `fastmcp` respectively (tests use pytest, like the verifier twin's). **Redirects are never followed (2026-08-20):** a 301/302/303 answer to a declaration would make an ordinary client downgrade the POST to GET and DROP the declaration body, and an `ACHIEVED`-shaped 200 from the redirect target would then read as authorization for an action never declared; both clients now decline redirects and treat a 3xx like any other non-200 (feed consult first, unreachable feed ⇒ `Indeterminate`), pinned by a test in each lane that answers the declaration with a 3xx to a second origin and asserts no Proceed and no declaration body at that origin. Honestly stated: the hole was found by a 2026-08-20 mutation pass in code that had already shipped and been live-proven — what was green over the redirect-following clients was a suite that asserted nothing about a 3xx at all. Live, here: the quickstart's Go-SDK and Python-twin declarant probes — each declares ⇒ `PROCEED`, same-key re-declare ⇒ `ALREADY_RESERVED` — were run from this repo on 2026-09-15 in a ladder that printed `RESULT: 15/15 probes passed` (`treasury/quickstart.ps1` / `.sh`). The named blocker this row carried — that the live proof ran elsewhere — is discharged: a reader of this repo can now re-run every byte/mutant pin AND the live ladder. |
| Framework adapter fail-closed — a gated LangChain tool executes only on `Proceed` | built · test-grade | `langchain_adapter.py` (§2.7, claim 16): every non-`Proceed` class — fail-closed `Unknown` included — raises a structured refusal with the wrapped tool's call count unchanged (mutant: executing on `Indeterminate` goes red); each invocation declares under its own per-call intent, pinned by a consult-URL test that a wrap-time seed fails; a `Proceed` read back from the 500-edge consult is historical and refuses (`ALREADY_ACHIEVED`) rather than re-firing the consequence — execution requires a synchronous `Proceed`; canonicalization is a fixed recipe so input form cannot fork the idempotency key; string input is refused before any declaration; each invocation declares under a FRESH intent (key + per-invocation nonce), so no intent id is ever redeclared. Live: the quickstart's LangChain-adapter probe (`treasury/probes/adapter_live.py`, shipped 2026-08-18, green on both OS lanes; run from this repo in the 15/15 ladder of 2026-09-15) — its FIRST live run was refuted by the verifier on a reused episode seed the unit double could not see, which is the fix the fresh nonce records. Named blocker: adapter tests skip visibly where `langchain_core` is absent — the live leg itself runs here. |
| MCP gate fail-closed — a gated MCP tool call executes only on `Proceed`, on a server you own or one you merely front | built · test-grade | `mcp_adapter.py` (§2.7, claim 17, 2026-08-20): `IntentGateMiddleware` gates a server the operator owns; `gated_proxy` attaches the SAME middleware to a proxy front end, so a server the operator does NOT own is gated without changing it and never sees a refused call at all. Every non-`Proceed` outcome — fail-closed `Unknown` and the adapter-level `ALREADY_ACHIEVED` included — raises a `ToolError` carrying the class, terminal, reason, and retry position with the tool's call count unchanged (mutant: executing on `Indeterminate` goes red). The idempotency key is invariant across every SPELLING of one logical action — a nested object left empty or spelled out, an omitted `default_factory` value, `500` vs `500.0` — asserted against a KEY-AWARE gate double that refuses an already-reserved key, so the battery proves NON-DUPLICATION (one execution, an `ALREADY_RESERVED` refusal on the second spelling) rather than the weaker key-equality the old key-BLIND double already satisfied; mirrored negative controls prove genuinely different arguments still execute twice. Every call carries its own fresh episode seed, including across INDEPENDENT middleware instances — the stateless multi-replica case, live-proven by a second instance refusing the same retry with its own counter at 0. On the proxy path, an omitted property with no schema-discoverable default is refused BEFORE any declaration (`strict_args`; `strict_args=False` is the written opt-out). Recorded residual, honestly: on the proxy path a genuine `anyOf`/`oneOf` union with more than one non-null branch is keyed as spelled — a standing **fail-open** (§2.7), not closed. Live: the quickstart's MCP-middleware and gated-proxy probes (`treasury/probes/mcp_gate_live.py`, `treasury/probes/mcp_proxy_live.py`; 2026-08-20; the proxy's INNER counter is what proves the refused call never reached the backend), run from this repo in the 15/15 ladder of 2026-09-15. Named blocker: MCP tests skip visibly where `fastmcp` is absent — both live legs themselves run here. |
| Reporting adapter fail-closed and content-blind — `gate_submission` invokes the caller's `submit()` only on a fresh synchronous `Proceed`, and the idempotency key is a function of the report's regulatory IDENTITY alone, never its content | built · test-grade | `reporting_adapter.py` (§2.7, claim 18, 2026-08-21): every other outcome, out-of-vocabulary `Unknown` included, raises `IntentRefused` with `submit` never called. A same-identity/different-content pair against the KEY-AWARE double asserts one key, `ALREADY_RESERVED`, and a submit count of exactly 1, while two identities differing only in `rule_set`, `as_of`, `event_ref`, or `prior_ref` derive different keys. A non-keyed discriminator that is non-empty, an unknown action type, or an empty base field is refused BEFORE any declaration POST; an erasure declares under its own action type's spec hash and is refused by the GATE's human-judgment abstention, not by this module. `reconcile` recomputes keys from a submission log and reports exactly the bijection defects — including the case where the gate's OWN at-most-once invariant breaks (one key ACHIEVED twice, logged once), which reads as a gate-side defect, never a log-side one. Mutants: execute `submit()` on `Indeterminate` ⇒ the refusal matrix goes red; include the non-keyed discriminator in the canonical payload instead of refusing ⇒ the strictness battery goes red; drop `rule_set` from the payload ⇒ the negative control goes red. Live: the reporting-gate probe (`treasury/probes/reporting_gate_live.py`; 2026-08-21, both OS lanes, and run from this repo in the 15/15 ladder of 2026-09-15 — a valuation submitted ONCE on a live `Proceed`, repository counter 1; the same identity with DIFFERENT report bytes was refused `ALREADY_RESERVED`, counter still 1; an erasure under a human-judgment spec was refused by the GATE, counter 0; an unkeyable report declared nothing — the recompute probe's intent count landing on 21 rather than 22 is the evidence, and the ladder now asserts that number). Recorded residual: letter case in identity fields is not normalized (§2.7). |
| Maker-checker chassis, end to end — a draft becomes enforceable only by passing through the attester's seat, and every step is an artifact | built · test-grade | `go test -count=1 ./treasury` (`flow_test.go`, §5.4 claim 19) takes the maker-checker chain as the unit rather than mocking it: it builds the real seat binaries and execs them as an operator would — author, keygen, trust root, attest, publish, promote, revoke — asserting each refusal edge where it naturally occurs (a second keygen over the same key file, a publish under a foreign trust root, a second promotion of an already-enforcing payload). What it pins: passage-exact source pins and shadow-by-default out of authoring; attested bytes identical to executed bytes through the store; promotion as a NEW artifact rather than an edit in place; revocation scoped to exactly one content address. Non-vacuity comes from three plant-red runs recorded when the claim was written (2026-08-12); they were not re-run at the fold. Named blocker: the seats sign at test key authority until production key authority lands (R1). |
| Names that would defeat the refusal classifier cannot be sealed | **enforced & pinned** | `plane.ParseSpecPayload` refuses an empty, duplicated or `:`-carrying criterion / human-judgment name (`CONTRACT.md` §2.6 name rules, claim 20), and every seal point — attest, publish, resolve, and the authoring chassis — parses before it writes. Pre-rule payloads that violate it resolve as unattested and refuse. |
| An external probabilistic judge scores a criterion without a probability entering the record | built · test-grade | The showcase's System One (TypeSafe AI, Jev) fact source behind the unchanged `/ml/evaluate` wire (`CONTRACT.md` §8 hook, claim 21): the noul is the fact, the signed threshold decides, every upstream failure is `UNEVALUABLE`; a human-judgment provision refuses with the judge never consulted (two witnesses: adapter call log, feed SCORED count); an unverifiable rule-artifact citation refuses before the fact lookup (Linux/WSL lane). Replayed from a committed recording; the judge itself is not deterministic and is not claimed to be. |
| Unit records (`CONTRACT.md` §2.6) exist as a signed record for a unit and a record version, a resolution rule that asks for that record, a `stop` command for the record's owner and a read-only command from a grant to the unit its specification names; what is claimed of them, with its tests, is `CONTRACT.md` §5.4 claim 22, and limits known of it are listed there and in [`unit-record-probes.md`](unit-record-probes.md) | built · test-grade | Unit records (`CONTRACT.md` §2.6, claim 22). `plane/store.go` `Resolve` asks for the honored record of the unit and version the signed payload names (`TestResolutionRowsByTheStorePath`, `TestResolutionRowsByTheWirePath`); `PublishRecord` files a record once and never replaces one (`TestPublishRecordFilesOnce`); `planetable/control stop` asks of every listed hash, the ones it left included, whether the owner signed its tombstone, and exits non-zero if one lacks it (`TestStopFailsWhenAHashDoesNotAnswerRevoked`, `TestStopReadsBackEveryListedSpecification`), and after an exit of zero the answers the test asks for are the same whichever of three trust roots that hold the owner's key the command was given (`TestStopHoldsUnderOtherTrustRoots`); it writes only where the bytes in the store show a specification of the record's unit and version (`TestStopWritesOnlyOnItsOwnUnitsSpecifications`, `TestStopLeavesOtherHashesUnderARootWithoutTheirSigner`), and where the store could not show one it is to be run again once the store can (`TestStopIsRunAgainOnceTheStoreShowsTheSpecification`); in the server's own handlers, driven in process, a tombstone the test writes while the dispatch edge is scoring stops the grant (`TestUnitRecordThroughTheGate`). `planetable/unitrecord/cmd/unit-record` prints what the store and the feed hold, and of a tombstone for the hash that verifies under the trust root it is given one signer, the first whose signature verifies, and otherwise no tombstone line, and draws no conclusion; it opens no store file itself, and goes from a granted step to the unit by `Store.StoredUnit`, which reads the store's own envelope by the tests `Resolve` applies (`TestStoredUnitReadsWhatResolveReads`, `TestExplainAGrantedStep`). The record's statement — who answers for the unit, the permitted set in words, risk tiers, dates — is the owner's assertion: `authoring record` checks its shape when it drafts one, a draft made another way is signed and filed with any JSON object there, and nothing enforces it. Named blockers: test key authority (R1), and no run under the live ladder yet. |

## Known production-posture gaps, recorded rather than hidden

(This repo carries no roadmap document; the gaps below are the record.) `force_scores` is guarded and witnessed but remains
a total scoring bypass wherever the boot flag is set; key authority is
test-grade until production key authority lands (R1); workload identity (R2) is asserted; the feed read
surface is unauthenticated by design (network isolation is a deployment
decision); with more than one key in a trust root, revocation authority is flat
(any root key revokes any spec) — a who-may-revoke theory is production key-authority (R1) scope.

## What a reviewer can re-run — and where

**In this repo:** the import-boundary gate pins the core package graph, the
name-free key-possession rule, and the consumer trees' (verifier, declarant)
imports-nothing rule;
the determinism gate replays a full lifecycle and byte-compares the records;
the tamper gate flips one payload byte and watches verification refuse; the
feed-fixture lanes run both verifier twins over the frozen good and tampered
fixtures and byte-compare their reports (`go test ./verifier`,
`core/scorer/.venv` python `-m pytest verifier/pyverifier`), and the
generator test re-drives the good fixture through the real gate; the
declarant lanes pin the golden request bytes, the total classification, and
the 500-edge call order (`go test ./declarant`); the
contractcheck seven (boundary, key-possession, neutrality, vocabulary presence,
forbidden nouns, retired noun, internal references) run inside the named gate (see the root
README's build section).

**Also in this repo, live:**
the end-to-end probe ladder runs the whole plane — keygen, attest, publish,
authorize against a signed spec, collide on idempotency, refuse an unattested
hash, revoke and watch the reason surface, declare through the declarant SDK
(derived key ⇒ `PROCEED`, same key again ⇒ `ALREADY_RESERVED`), gate a
LangChain tool, gate an MCP server through the middleware and a second one
through the proxy (each firing its consequence exactly once), submit a
regulatory report through the reporting adapter and watch a same-identity
retry and an unresolved human-judgment obligation both get refused, kill the
scorer and watch the system deny, then re-derive the whole live feed with
both verifier twins and byte-compare their reports — in one command,
self-asserting, against the live scoring service
(`treasury/quickstart.ps1` / `.sh`). Run from this repo on 2026-09-15 it
printed `RESULT: 15/15 probes passed`, with exactly 7 `ACHIEVED` among 149
events and the twins' recompute reading
`VERIFIED intents=21 verified=21 refuted=0 unverifiable=0` — the Go and
Python reports identical. Re-run 2026-11-10 with the two 2026-11-03 probes
(a CDM step scored by an external judge through the unchanged wire; the
authoring plane as provenance root): `RESULT: 17/17 probes passed` on
Linux/WSL, `16/16 (1 skipped)` on Windows.

The ladder is also the only place the gate runs as the built binary: it
builds `core/cmd/server` to `bin/intent-gate`
(`.exe` on Windows) and starts it, so `main()` (its environment reads for
the data dir, spec store, trust root, force-scores flag and listen
address, and the listener itself) executes there and nowhere else.
`go test ./core/cmd/server` pins the routes, the `ACHIEVED`, `FAILED` and
`FAILED_AT_DISPATCH` terminals, and the wire guards in-process (`newMux`
driven through `httptest`) and never calls `main()`.
This repo carries no CI, so that path is checked when the ladder is run,
not on every change.
