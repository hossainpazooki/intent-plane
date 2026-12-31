# CONTRACT — the intent plane

This is the SINGLE SOURCE OF TRUTH for the intent plane. Code is written against
THIS document, not against other code. Do not change any exported name,
signature, package path, wire key, route, or normative rule fixed here without
amending this document FIRST.

- Module path: `github.com/hossainpazooki/intent-plane`. Go 1.26.
- **Go side: stdlib only — no external dependencies, no new modules.** The
  stdlib-only rule does NOT extend to the Python scorer service (§8).
- No network in any unit test; all test IO under `t.TempDir()`.
- Build agents never run git.

The plane is a domain-agnostic authorization layer: a declarant declares an
intent, the gate decides deterministically whether it is authorized, and the
decision is emitted exactly once to a durable append-only feed. The gate settles
nothing itself (**emit-and-observe**); a downstream consumer settles from the
feed. Since the 2026-09-15 fold this repo is no longer the SDK alone: it holds
the core (`core/`, `plane`) and the plane table (`planetable/` — the drafting,
control and key-operations seats).

---

## §1 Roles & vocabulary

### §1.1 Actor roles

Five roles, and only these, for actors in normative text:

| Role | Meaning |
|---|---|
| **declarant** | the caller that declares an intent (`POST /v2/intents`) and consumes verdicts / the completion feed |
| **author** | the drafting function (authoring plane); proposes IntentSpecs, holds no keys, cannot sign/publish/activate |
| **attester** | the human author of record; what they sign is what the gate is meant to execute |
| **gate** | this repo's deterministic core; sole ACHIEVED authority |
| **verifier** | the independent ex-post examiner (audit, model risk, a counterparty) that re-derives the record from the feed WITHOUT trusting the gate; its seat is the `verifier/` tree, which imports nothing from this module (§7.1) |

Pre-existing non-actor senses (HTTP "client", Go-doc "caller", build-meta
"agent"/"owner") stay as they are — they denote no actor role. Mechanically
enforced by `core/internal/contractcheck/vocab_test.go` (required presence +
forbidden list).

**Role seats in code (2026-08-05 layering ruling; supersedes the plane-roles
amendment's seating):** the core is a minimal SDK for agentic deployments and
hosts NO human-authority seats. `core/` is the gate; `plane/` is the boundary
artifact — envelope, payload, spec store, resolver, **verification only**:
the core verifies what applications sign. The seats live in the APPLICATION
built on the core, and since the 2026-09-15 fold that application tree — the
plane table — ships here: the author chassis is `planetable/authoring`; the
attester's seat — the only production importer of `planetable/authority`'s
key operations — is `planetable/control` (attest, publish, revoke, promote, show;
for unit records, §2.6, attest-record, publish-record, stop);
`planetable/authority` holds every private-key operation, still under test-grade
key authority (§2.6). Declarants are external agents on the wire. The core structurally
cannot sign and never imports an application package (`TestImportBoundary`,
`TestKeyPossessionBoundary`): "layers bind to the artifact, never to each
other" is the pinned import graph.

### §1.2 plane / gate / interface

Three words, each answering a different question; any sentence self-selects its
term:

- **plane** — *where does it sit?* The architectural position among peers: "the
  intent plane" (= gate + scorer + contracts, everything this repo ships),
  beside the authoring plane, the artifact plane, and the settlement
  plane. A "plane crossing" is a signed artifact moving between them.
  Never a code component — nothing inside the repo is "a plane."
- **gate** — *what decides?* The deterministic enforcement component within the
  plane, and the fourth role above (role and component are deliberately the same
  word — the role IS the deciding component). Use wherever agency appears: the
  gate refuses, emits, holds sole ACHIEVED authority. Corollary: the gate is
  *smaller than* the plane — the scorer is in the plane but not in the gate, so
  **the gate consults the scorer**, never "the gate scores facts."
- **interface** — *what do you code against?* Reserved for the contract surface
  only: the four routes, the wire DTOs, the JSONL feed shape, the `/ml/evaluate`
  seam, the pinned package adjacency, the role vocabulary itself. Always
  lowercase and descriptive ("the plane's interface"). This document is what
  *states* the interface.

The pre-repositioning proper noun for the contract surface is **retired**;
`TestRetiredProperNouns` pins it at zero in `README.md` and this file.

### §1.3 Public terminology

**`ACHIEVED` is the public API term** for the gate's success terminal — wire
values (`terminal`, feed record `type`, accepted `?type=` query), field names
(`achieved_seq`), exported identifiers, and the cross-repo trace contract all
speak it. `COMPLETED` is not used anywhere in this repo and MUST NOT be
introduced; buyer-facing prose yields to the wire, not the reverse.

### §1.4 Mechanization

| Gate | Test | Pins |
|---|---|---|
| vocabulary presence | `TestRoleVocabularyPresent` | `README.md` and `CONTRACT.md` speak declarant / attester / gate |
| forbidden actor nouns | `TestForbiddenActorNouns` | zero occurrences across `.go` / `.md` / `.py`, except the dated-record ledgers `docs/handoff/` and `docs/learnings/`, which are exempt so a record can quote a regulatory or historical term verbatim (2026-09-15) |
| retired proper noun | `TestRetiredProperNouns` | zero occurrences in `README.md` / `CONTRACT.md` |
| import boundary | `TestImportBoundary` | §7 package set + adjacency |
| core neutrality | `TestCoreNeutrality` | no domain vocabulary under `core/` (§9 exemption) |

---

## §2 The interface

The gate's ONLY public surface, in full: four HTTP routes, plus two non-HTTP
wire surfaces (the durable feed's JSONL record format, §2.3, and the
`/ml/evaluate` scorer seam, §2.4). No Go symbol is public API: every package
except `core/cmd/server` lives under `core/internal/`.

### §2.1 HTTP routes

| Route | Purpose |
|---|---|
| `POST /v2/intents` | declaration in; verdict record out (`terminal`, `reason`, `trajectory_hash`, `achieved_seq`) |
| `GET /v2/events?since=&type=` | the completion feed, cursor read — a **by-design gate-free read** (emit-and-observe); note it is unauthenticated (deployment posture — a recorded finding, carried in the maintainers' working notes) |
| `GET /v2/intents/{id}/events` | per-intent records, ascending `intent_seq` |
| `GET /healthz` | `200 "ok"` (`text/plain`) |

`core/cmd/server` is a thin shell; the gate is the substance. Routes are wired
with Go 1.22+ method patterns; the per-intent route reads `id` via
`r.PathValue("id")`.

**`GET /v2/events`** — `since` parses to int (absent/blank ⟹ 0, which returns
everything); optional `type` (e.g. `ACHIEVED`) filters by record type. Returns
`feed.Since(since, type)` serialized as the raw `durable.Record` JSON:

```jsonc
// 200 application/json
{
  "events": [
    {"seq": 6, "intent_seq": 0, "intent_id": "ab12…", "type": "DECLARED", "detail": "ab12…"},
    {"seq": 12, "intent_seq": 7, "intent_id": "ab12…", "type": "ACHIEVED", "detail": "ab12…",
     "idempotency_key": "key-1", "rule_artifact_hash": "rule-…", "intent_spec_hash": "…",
     "trajectory_hash": "…"}
  ],
  "next_since": 12   // max GlobalSeq returned, or the input `since` if none returned
}
```

**`GET /v2/intents/{id}/events`**:

```jsonc
// 200 application/json
{ "intent_id": "ab12…", "events": [ /* durable.Record objects, ascending intent_seq */ ] }
```

**Wire shape rule:** the objects inside `events[]` are the `durable.Record` JSON
verbatim (the tags in §2.3 ARE the wire contract); do not re-tag them in a DTO.

### §2.2 Declaration DTOs

**2026-08-04 plane-roles amendment:** the wire carries NO criteria, no action
class, and no posture. Those live ONLY in the attested spec payload and reach
the gate through §2.6 resolution. `DisallowUnknownFields` makes the old shape
a loud 400 (`json: unknown field "criteria"`) — P1 is closed at the type
level: the field a declarant would smuggle criteria through does not exist.

```go
package main // core/cmd/server

// specDTO carries ONLY the declarant-owned spec field.
type specDTO struct {
	IdempotencyScope string `json:"idempotency_scope"`
}

// forceScore carries the forced result for a single criterion, per phase. An
// empty string means "unspecified" and defaults to Pass.
type forceScore struct {
	Declaration string `json:"declaration"` // "PASS" | "FAIL" | "UNEVALUABLE" | ""
	Dispatch    string `json:"dispatch"`    // "PASS" | "FAIL" | "UNEVALUABLE" | ""
}

type intentRequest struct {
	EpisodeSeed      string                `json:"episode_seed"`
	IdempotencyKey   string                `json:"idempotency_key"`
	RuleArtifactHash string                `json:"rule_artifact_hash"`
	ActionDigest     json.RawMessage       `json:"action_digest"`    // optional: a text, SHA-256 of the action's bytes; "" and null are a 400
	IntentSpecHash   string                `json:"intent_spec_hash"` // content address of the attested payload
	Spec             specDTO               `json:"spec"`
	SpecEnvelope     json.RawMessage       `json:"spec_envelope,omitempty"` // hybrid wire path (§2.6)
	ForceScores      map[string]forceScore `json:"force_scores"` // GUARDED (§2.5)
}

// intentResponse: the gate no longer settles, so there is no settlement field;
// achieved_seq is >=1 iff the terminal is ACHIEVED.
type intentResponse struct {
	Terminal       string `json:"terminal"`
	Reason         string `json:"reason"`
	TrajectoryHash string `json:"trajectory_hash"`
	AchievedSeq    int    `json:"achieved_seq,omitempty"` // >=1 iff ACHIEVED
}

// eventsResponse wraps the raw durable.Record objects (no re-tagging DTO).
type eventsResponse struct {
	Events    []durable.Record `json:"events"`
	NextSince int              `json:"next_since"` // max GlobalSeq returned, or the input since
}

type intentEventsResponse struct {
	IntentID string           `json:"intent_id"`
	Events   []durable.Record `json:"events"`
}
```

The decoder rejects unknown fields (`dec.DisallowUnknownFields()`); a decode
failure is `400`, and so is a declaration that has one of its own members twice,
in any letter case (2026-12-29): two readers could take it differently. An `Authorize` error is `500`, with one exception:

**One declaration per episode seed (2026-12-27).** The intent id derives from
`episode_seed` alone, and the gate takes one declaration per intent id. One
whose id the feed already holds is answered `400`, with a body that says that
the seed was declared before, and it writes nothing: no record, no reserved
key, no question to the scorer. It is a `400` because the declarant's clients
follow any other unexpected status with a read of the feed under that id
(§2.7), where they would find the first declaration's record. Before this rule
a repeated seed put two runs under one id, and the verifier refuted an honest
feed. An intent that a crash cut short keeps its id where its `DECLARED` record
reached the file whole: its caller declares again with a new seed, and the key
says whether the action was reserved. Where the first record failed to write, it
may have reached the file: the seed is refused until the gate is started again,
and after that only if the record is there. A new seed is right in each case. A
request
that a proxy delivers twice is authorized once and answered `400` the second
time; a caller that sees only the second answer executes nothing.

**The size of a declaration (2026-12-29).** The body has at most 1 MiB
(1,048,576 bytes, counted as they are sent: the two clients do not write every
character in the same number). A larger one is answered `400` before it is
decoded: no record, no reserved key, no question to the scorer, and neither the
seed nor the key is spent. It is not a `413`, because after any status but `200`
and `400` both clients read the feed (§2.7), which has no record of a
declaration that was not taken, and nothing would be decided; a proxy in front of
the gate that answers `413` by itself brings that back. The gate reads such a
body to its end before it answers, and holds no more of it than 1 MiB and one
byte: a client that is still sending when a server stops reading can lose the
answer. It has no limit on time: a caller that never stops sending holds one
connection. A signed specification that is too large for `spec_envelope` goes
into the gate's store, and the declaration names its hash (§2.6).

**The action's digest (2026-12-29).** A declaration may carry `action_digest`,
the SHA-256 of the bytes of the action, as 64 lowercase hex digits. Where it
does, the idempotency key has to end in `:` and that digest, as `DeriveKey`
makes it (§2.7). A digest of another form, or a key that does not end in it, is
answered `400` before the specification is resolved: no record, no reserved
key, no question to the scorer. An empty text and a `null` are digests of another
form too; only a member that is left out changes nothing. The gate sees the digest and never the bytes. It gives the digest to the scorer with
every criterion (§2.4) and writes it into the grant (§2.3); whether the scorer
looked at the bytes is not something the gate knows.

**`force_scores`** is the documented test affordance, preserved verbatim: a
request carrying it scores through the inline `forceScorer` (criterion →
`{declaration, dispatch}` result), so a probe can drive any terminal without a
live scorer. A missing criterion, or a missing/blank/unrecognized result for the
phase, defaults to `Pass`.

> **Production-posture note (guard BUILT 2026-08-04; residual recorded).**
> `force_scores` is honored only when the server booted with
> `INTENT_UNSAFE_FORCE_SCORES=1` (§2.5); any other boot answers a request
> carrying it with a loud 400 (`wire_guard_test.go`), and every SCORED/RECHECK
> record carries a `scorer_id` witness, so a forced grant is never
> byte-indistinguishable from a live-scored one. The residual: wherever that
> flag IS set, the bypass is total — it qualifies "unevaluable never passes",
> "fail-closed twice", and "artifacts are the only crossings" in any
> production claim, so the flag must never reach production. (No roadmap file
> ships in this repository; the residual is recorded outside its product
> surface.)

### §2.3 The durable feed record (JSONL)

One physical file `<dir>/events.jsonl`. Every gate event for every intent is
mirrored here with a `GlobalSeq`. This is the shared substrate every consumer
reads.

```go
package durable // core/internal/durable

// Record is one durable, append-only event line (JSONL). Field order below IS the
// on-wire and on-disk order. GlobalSeq (json "seq") is monotonic across ALL
// intents; IntentSeq (json "intent_seq") is the per-intent logical clock, copied
// UNCHANGED from audit.Event.Seq. The three provenance fields ride ONLY on
// SHADOW_RECORDED + ACHIEVED; trajectory_hash rides on the TERMINAL-POSITION
// record of every completed authorization (refusal-hash commitment, below).
// "seq" is always >=1; "intent_seq" may be 0 (the DECLARED event), so it is
// NOT omitempty.
type Record struct {
	GlobalSeq        int    `json:"seq"`
	IntentSeq        int    `json:"intent_seq"`
	IntentID         string `json:"intent_id"`
	Type             string `json:"type"`
	Detail           string `json:"detail,omitempty"`
	ScorerID         string `json:"scorer_id,omitempty"`          // SCORED/RECHECK only
	IdempotencyKey   string `json:"idempotency_key,omitempty"`    // SHADOW_RECORDED + ACHIEVED
	RuleArtifactHash string `json:"rule_artifact_hash,omitempty"` // SHADOW_RECORDED + ACHIEVED
	IntentSpecHash   string `json:"intent_spec_hash,omitempty"`   // SHADOW_RECORDED + ACHIEVED
	TrajectoryHash   string `json:"trajectory_hash,omitempty"`    // terminal-position record of EVERY completed authorization
}
```

**Refusal-hash commitment (2026-08-08 amendment — the consumer-research
memo's Q2, answered YES).** The **terminal-position record** of an intent is
the LAST record `Authorize` emits for it — the one carrying the intent's
maximum `intent_seq` once the call returns. For ACHIEVED and SHADOW_RECORDED
that is the record already carrying the four trace fields; for refusals it is
the `FAILED` / `FAILED_AT_DISPATCH` transition record, or — on the step-1
paths that log no terminal transition (§4.2 step 1) — the final
`UNEVALUABLE` / `REVOKED` event record. The terminal-position record carries
`trajectory_hash` computed over the complete per-intent log **including that
final event**; no non-terminal record ever carries it. Before this amendment
only ACHIEVED/SHADOW_RECORDED committed the hash, so a refusal's trajectory
was recompute-only: the feed asserted WHAT was refused but committed no
fingerprint a verifier could hold it to. Now every completed authorization —
grant, shadow, or refusal — commits durably to its own trajectory (§9 feed
fixtures; §5.4 claim 13). Recomputing the hashes shows a changed event type or
detail, and the sequence numbers show a gap. From the feed alone a reader does
not see that whole intents were cut from its end, or cut with the sequence
numbers rewritten, or that a log was rewritten together with its hashes. That
needs record signing, which is staged (`docs/assurance.md`, R1). The three
provenance fields are UNCHANGED (SHADOW_RECORDED + ACHIEVED only). The hash is
made of each record's number, type and detail, so it does not cover them. On a
grant they are compared with records that it does cover, as the next paragraph
says; on a shadow record a changed one does not show.

**What a grant is bound to (2026-12-29).** Among an intent's records, directly
before the `ACHIEVED` record of a grant stands a `BOUND` record, and before it the
`IDEMPOTENCY_RESERVED` record with the grant's key. (In the file, records of other
intents can stand between them.) The detail of `BOUND` is one JSON object with
exactly these members, in this order:

| Member | What the gate writes |
|---|---|
| `binding_version` | the integer 2; before 2026-12-31 it was 1, and the last two members were not there |
| `intent_spec_hash` | the specification the grant was decided under, as on the `ACHIEVED` record |
| `rule_artifact_hash` | as on the `ACHIEVED` record; empty where the declaration gave none |
| `approving_keyid` | the key id under which the specification's signature verified; where several keys signed it, the first that did |
| `unit`, `unit_version` | the unit and version that the specification names (§2.6); empty and 0 where it names none |
| `unit_record` | the address of the unit record it resolved under; empty where there is no unit |
| `owner_keyid` | the owner that this record names; empty where there is no unit |
| `action_digest` | the digest that the declaration carried (§2.2), or empty |
| `trust_root` | the SHA-256, 64 lowercase hex digits, of the bytes that the gate read as its trust root when it started |
| `scorer_says_given` | a list with one entry for each criterion, in the specification's order. An entry is a list of three texts: the criterion's name, and what the scorer said at declaration and at dispatch of whether it had given the action's bytes to the rule code that answered (§2.4) |

The text has one form: no white space between members; a string holds printable ASCII as it is,
but for `"` and `\`, which take a backslash; every other character is written
`\u` and four lowercase hex digits, one for each UTF-16 unit. No list is empty, and an entry has
its three texts, no fewer and no more. For example, on one line:

```
{"binding_version":2,"intent_spec_hash":"<64 hex>","rule_artifact_hash":"","approving_keyid":"41c2…","unit":"rates-desk","unit_version":2,"unit_record":"<64 hex>","owner_keyid":"9be0…","action_digest":"<64 hex>","trust_root":"<64 hex>","scorer_says_given":[["within-limit","yes",""],["desk-open","no","no"]]}
```

**What the scorer says of the bytes (2026-12-31).** A scorer passes a call although no rule had
its content, where its rule code cannot be given any. `scorer_says_given` shows it:

| Word | When |
|---|---|
| `yes`, `no` | the scorer said so of this answer |
| `unsaid` | its answer has no such member, or `null`: a scorer from before this amendment, or another's. It does not say that no content was given |
| `forced` | the scores came with the declaration (`force_scores`, §2.2), so no scorer was asked. Then every word is `forced` |
| the empty text | at dispatch, for a stable criterion: it is not asked again |

`yes` says that this scorer passed bytes to the rule code, and not that the rule code read them.
Whether a criterion needed the content is in the policy's own words, which neither the gate nor
a verifier can weigh. Where the declaration carries a digest, a scorer of this repository
whose rule code reads the action (`get_for`, §8) answers with a word only if it holds the bytes, and
one whose rule code has `get` alone always says `no`. So a `no` there says that the rule code which
answered cannot be given content. Where it carries none, as for a report, `no` can also mean
that none was handed over. The gate refuses nothing for a `no`.

The trajectory hash covers this text as it covers every detail, so a grant's
record commits to who approved the policy, under which unit record, and for
which bytes. Its limits. The names are those that the gate's store and trust
root gave when the specification was resolved, and a key id is a name in that
trust root (§2.6), which can be any text that §2.5 lets stand there, an empty one included. Who sends an
envelope on the wire chooses which of its signers `BOUND` names, and which of two
ids where the root holds one key under both, since no signature covers the order
or the id. `action_digest` is what the
caller declared and the scorer was told: that the scorer read those bytes is the
scorer's claim. So is each word of `scorer_says_given`: it is what a service that asks for no
authentication answered, copied into a feed that is not signed, and it does not say which
service behind the address that was. `trust_root` names a file as it was, to the byte: a
change of white space gives another digest. Who wants to know later which key an
`approving_keyid` was keeps the file.
`rule_artifact_hash` is what the caller passed: the gate checks nothing about it,
and a scorer does only where it has an artifact resolver (§8). A log that is
rewritten together with its hashes can name anything. And a refusal, a
collision and a shadow record carry no `BOUND`: they authorize nothing. So a policy that is
tried in shadow does not show whether its rules are given the content.

`plane.Binding` writes this text and `plane.ParseBinding` reads it, in version 1 and in
version 2, and refuses any other form; the verifiers read it with code of their own. A
`plane.Binding` holds a list since version 2, so two of them no longer compare with `==`, and
one made without `Version` writes a text that `ParseBinding` refuses. It, `plane.TrustRoot` and
`plane.Resolution` have more fields than before, so a literal without field names no longer compiles.

A grant from before this amendment has no `BOUND`, and the verifiers say so
(§9.1). A reader of the feed skips an event type that it does not know. The
verifiers from before this amendment never answer `VERIFIED` for a feed that
holds one. They answer `UNVERIFIABLE unknown-event-type:BOUND`, or `REFUTED`
where they find a contradiction as well. So replace the verifier first, with
whatever reads its report: a verified grant's line has a word more, for an old
grant too (§9.1). Then replace the gate, and only then declare an
`action_digest`, which a gate from before answers with a `400`.

Version 2 goes the same way: first what reads a verifier's report, since the line of such a
grant has one word more (§9.1), then both verifiers, `unit-record` and whatever else reads
`BOUND`, then gates and scorers in either order. A verifier from before answers `UNVERIFIABLE
bound-version` for the grant, and so for a feed without another fault. A gate that is set back writes
version 1 again, and those grants show nothing of this; the feed still needs the newer verifier. If you run a scorer of your own, look first
whether it already sends a member `action_given` for a purpose of its own: a `yes` there is
taken for this one, and a value that is no such word refuses. And look first whether your trust
root has one reading (§2.5): `control show -root <file> -store <folder>` of this version names what
is wrong with it. The new `revoke` and `stop` refuse such a file as well, while an older gate still runs on it.

`scorer_id` ("forced" | "live") witnesses WHICH scoring authority answered a
SCORED/RECHECK event, so a forced grant is never byte-indistinguishable from a
live-scored one in the feed. Like `seq` it is **feed-level and hash-exempt**
(§6): it never enters the in-memory event log or the TrajectoryHash. The gate takes it from
the word that the score came with: `forced` for `forced`, else `live`. So on a grant with a
`BOUND` of version 2 a changed one on a `SCORED` or `RECHECK` record shows, since the words there are under the hash (§9.1). On
an older grant, a refusal and a shadow record it does not.

The four trace fields `{idempotency_key, rule_artifact_hash, intent_spec_hash,
trajectory_hash}` plus `intent_id` and `seq` are the **cross-repo trace
contract** external consumers code against.

**Encoding and recovery rules (contractual):**

- Each line is `json.Marshal(Record)` + `'\n'`. The file is opened
  `O_APPEND|O_CREATE|O_RDWR`.
- `GlobalSeq` starts at **1** (first record ever) and is monotonic thereafter,
  across intents and across reopen (`recovered max + 1`). `since=0` returns
  everything.
- **An intent id is declared once.** `Append` refuses a `DECLARED` record for an
  id the feed already holds and writes nothing. The check stands under the same
  lock as the write, and the known ids are recovered on `Open`. The id counts
  as known before its first write, which may reach the file and still fail; after a
  restart it is known only if the record is there. A feed that
  already holds a repeated id still opens and reads as it did.
- fsync (`*os.File.Sync()`) after **every** append, before returning success.
- Single-process; a **mutex-guarded single writer**. Reads (`Since`, `ByIntent`)
  take the same lock.
- Full-scan recovery on `Open`: read the file start-to-end line by line (raise
  the `bufio.Scanner` buffer or use `bufio.Reader` — a record line may exceed
  the default limit), `json.Unmarshal` each line, recover `max(GlobalSeq)` and
  retain records for reads. A trailing
  partial/blank line is ignored (torn last write); everything before it is
  authoritative. **Recovery MUST NOT re-fsync or rewrite existing lines.**
  **Members are read by their exact names (2026-12-30)**, as the verifiers read them
  (§9.1), and a name that is not above counts for nothing. Of two with one name the last
  counts, whatever the first one's value is; the verifiers refute such a line. Before,
  recovery took a member in any letter case, with U+017F for an `s` and U+212A for a `k`.
  So one member more on one line could turn a shadow run into an approval, or give an approval
  another `idempotency_key`, at the gate's next start,
  while both verifiers still answered `VERIFIED`. Recovery checks no hash and no number:
  a line that was plainly edited is given out as it stands. Who wants to know runs a
  verifier on the file before the gate starts.
  At its start the server writes to its own log how many lines of the feed it did not read
  in full, with the numbers of the first five and why: `does not parse` (a line that is no
  object is one, and so is one nested deeper than 100 levels, which the verifiers do not read
  either, §9.1: from a line that they call `unparseable-line` the gate gives out nothing), `a value of the wrong kind` in a member above (a `null` is one, as for the
  verifiers, and the line is passed over), or `a known name in other letters` (that member
  counts for nothing). On a 32-bit build a number above 2³¹−1 is of the wrong kind too. It
  adds that a write that broke off leaves only lines that do not parse, and that a
  verifier checks the file. **This is a notice, not a check of the feed:** a line that was plainly
  edited gets none, and neither does one with the exact name twice.
  Because a torn tail is left in place, the first append after recovering one
  writes a leading `'\n'` so new records never glue onto it. An append after one
  whose write or sync failed does the same, since a part of that line can stand in
  the file. Where nothing stands there, this makes an empty line, which recovery
  and the verifiers pass over. Where all of the record stands there and the gate
  goes on without a restart, the next record has the same `seq`, and the verifiers
  refute that feed.
- `GlobalSeq` is **never** part of the per-intent `TrajectoryHash` (it is
  non-deterministic across replay by design).

### §2.4 The `/ml/evaluate` seam

The gate's scoring authority. `Unevaluable` never collapses into pass, and EVERY
failure of the network, the service, or the facts is `Unevaluable`. **A scorer
outage must only ever make the gate refuse.**

```go
package scoring // core/internal/scoring

// DefaultTimeout bounds one /ml/evaluate call. A slower scorer is Unevaluable
// (a timeout is a transport error like any other).
const DefaultTimeout = 5 * time.Second

// Score is the tri-state result of scoring a criterion.
type Score int

const (
	Pass Score = iota
	Fail
	Unevaluable
)

func (s Score) String() string // "PASS","FAIL","UNEVALUABLE"

// Given is what a scorer says, with a score, of whether it gave the action's bytes to the
// rule code that answered (§2.3).
type Given string

const (
	GivenYes    Given = "yes"
	GivenNo     Given = "no"
	GivenUnsaid Given = "unsaid" // the answer does not say; never sent by a scorer
	GivenForced Given = "forced" // no scorer was asked; never sent by a scorer
)

// Scorer scores ONE named criterion for an intent in a given phase. It is the
// single scoring authority, consulted by the gate at declaration and again
// (volatile only) at the dispatch edge. A transport/timeout error MUST surface
// as Unevaluable (fail-closed), never as a silent pass.
type Scorer interface {
	Score(ctx context.Context, i intent.Intent, c intent.Criterion, phase intent.Phase) (Score, Given)
}

// HTTPScorer calls the Python "/ml/evaluate" endpoint. On any
// HTTP/transport/decode error or non-2xx it returns Unevaluable.
type HTTPScorer struct {
	Endpoint string // e.g. "http://localhost:8000/ml/evaluate"
	Client   *http.Client
}

// NewHTTPScorer returns an HTTPScorer whose client times out at DefaultTimeout.
// An empty endpoint yields a scorer whose every Score is Unevaluable — the
// zero-config server authorizes nothing.
func NewHTTPScorer(endpoint string) *HTTPScorer

func (h *HTTPScorer) Score(ctx context.Context, i intent.Intent, c intent.Criterion, phase intent.Phase) (Score, Given)

// EvalRequest is the /ml/evaluate request JSON contract. Evolution is ADDITIVE
// ONLY — nothing renamed, retyped, or removed.
type EvalRequest struct {
	IntentID         string  `json:"intent_id"`
	Criterion        string  `json:"criterion"`
	Threshold        float64 `json:"threshold"`
	Phase            string  `json:"phase"`
	Volatility       string  `json:"volatility"`                   // "stable" | "volatile"
	RuleArtifactHash string  `json:"rule_artifact_hash,omitempty"` // opaque passthrough
	IntentSpecHash   string  `json:"intent_spec_hash,omitempty"`   // opaque passthrough
	ActionDigest     string  `json:"action_digest,omitempty"`      // SHA-256 of the action's bytes, as declared
}

// EvalResponse — Basis is observability only; it MUST NOT enter the audit log.
// ActionGiven is "yes", "no", or nil where the answer does not say. It is read by its
// exact name.
type EvalResponse struct {
	Result      string  `json:"result"`
	Basis       string  `json:"basis,omitempty"`
	ActionGiven *string `json:"action_given,omitempty"`
}

// ScoreKey identifies a (criterion name, phase) pair.
type ScoreKey struct {
	Criterion string
	Phase     intent.Phase
}

// FakeScorer is the in-package test double used by the gate acceptance tests.
// Results is keyed by (criterion name, phase). A key absent from Results defaults
// to Pass (documented ergonomic default; tests set only the failing/unevaluable
// ones). Says is keyed the same way, and a key absent from it says GivenUnsaid.
// Calls is appended on every Score call, in order, for call-count assertions.
type FakeScorer struct {
	Results map[ScoreKey]Score
	Says    map[ScoreKey]Given
	Calls   []ScoreKey
}

func (f *FakeScorer) Score(ctx context.Context, i intent.Intent, c intent.Criterion, phase intent.Phase) (Score, Given)
```

`HTTPScorer.Score` populates `Volatility` from `c.Volatility`, and the two hashes
and the action's digest from the intent; the default branch of its result mapping is `Unevaluable`.

Wire example (the service IGNORES unknown fields for forward compatibility; the
five original fields are required):

```json
{
  "intent_id":          "5193ff14a8ec15d6",
  "criterion":          "alpha",
  "threshold":          100.0,
  "phase":              "declaration",
  "volatility":         "stable",
  "rule_artifact_hash": "opaque-or-absent",
  "intent_spec_hash":   "opaque-or-absent",
  "action_digest":      "64-hex-or-absent"
}
```

```json
{ "result": "PASS", "basis": "alpha=250.00 >= 100.00", "action_given": "no" }
```

- `phase` ∈ `"declaration" | "dispatch"` (mirrors `intent.Phase`).
- `volatility` ∈ `"stable" | "volatile"` — so the service can log/route without
  inferring from phase.
- `action_digest` (2026-12-29) is on every call for a declaration that carried
  one, the calls at the dispatch edge included. It lets a service that holds the
  action's bytes answer `FAIL` or `UNEVALUABLE` unless they have that digest, so
  that what was judged and what was granted are the same bytes. The service in
  this repository does so for rule code that asks for them (§8).
- The two hashes are optional (`omitempty`) and OPAQUE to the wire. Which of
  them the service verifies is a boot-time choice (`SCORER_VERIFY_HASHES`, §8):
  `all` (the default) verifies every hash present against the artifact store;
  `rule` (2026-11-03) verifies `rule_artifact_hash` only, because
  `intent_spec_hash` is the plane's own signed-payload hash (§2.6), which no
  artifact store holds and which the plane's verifier already re-derives.
  **When a hash is to be verified and a resolver is configured, verification
  failure ⟹ `UNEVALUABLE`, answered BEFORE any fact is looked up.** When a
  hash is to be verified but no resolver is configured, verification is
  skipped and `basis` says so (`resolver=null: verification skipped; `). In
  `rule` mode a request with no `rule_artifact_hash` is UNBOUND (`basis`
  starts `rule-artifact: unbound; `). In `all` mode a request carrying
  neither hash has nothing to verify and is scored with no verification note.
  In each of these three cases the fact is then scored.
- Tri-state on the wire is the closed string set `"PASS" | "FAIL" |
  "UNEVALUABLE"`. Any other value, absent field, or malformed body ⟹ the client
  scores `Unevaluable`.
- `result` required, closed set. `basis` optional free-text, observability only.
  Unknown response fields are ignored by the Go client.
- `action_given` (2026-12-31) is optional: `"yes"` if the service passed the action's bytes to
  the rule code that gave this answer, `"no"` if it did not. Left out or `null`, the gate writes
  `unsaid`. Any other value makes the answer `UNEVALUABLE`, `unsaid` and `forced` among them:
  these two are the gate's own words. If the member stands there twice, the last one counts.
  Of an answer that is part of a grant it reaches the feed (§2.3), as the one text besides the
  result; no free text does.
- **Service errors are still evaluations**: for a well-formed request the
  service returns `200` with `"UNEVALUABLE"` (unknown criterion, missing fact,
  resolver failure, internal exception). Non-2xx is reserved for malformed
  requests (`400`; FastAPI's `422` is acceptable as-is) and infrastructure
  failure — the client maps those to `Unevaluable` anyway, so both paths fail
  closed.
- **Acknowledged debt**: `threshold` is `float64` on this wire while
  artifact-plane IntentSpecIR thresholds are exact `ScalarValue` (no floats) — a lossy
  boundary, consciously deferred to the resolver-extraction slice (where the
  exact scalar actually crosses), not fixed here.

**Redirects are NEVER followed on this seam either (2026-08-20).** A 3xx
answer to `/ml/evaluate` sends the criterion evaluation to an origin that
is not the configured scorer — with 301/302/303 the POST is downgraded to
a body-less GET, so the responder is never even told which criterion it is
answering about — and a `200 {"result":"PASS"}` from that responder would
otherwise bind as a criterion PASS. Measured before the fix: all five
redirect codes produced `Pass`. The scorer client therefore sets
`CheckRedirect` to return `http.ErrUseLastResponse`, after which the
existing non-2xx row below fails it closed. This is the same defect class
as the declarant's redirect rule (§2.7) and was found the same day.

**Client fail-closed matrix** (each row is a test in `core/internal/scoring/scorer_test.go`):

| Failure | Client result |
|---|---|
| connection refused / DNS / TLS | `Unevaluable` |
| timeout (`DefaultTimeout`) or ctx cancel | `Unevaluable` |
| non-2xx status (400, 422, 500, 503…) | `Unevaluable` |
| **3xx redirect (301/302/303/307/308)** | `Unevaluable` — the client NEVER follows a redirect (2026-08-20) |
| body not JSON / truncated | `Unevaluable` |
| `result` absent or outside the closed set | `Unevaluable` |
| `action_given` there, not `null`, and neither `"yes"` nor `"no"` (2026-12-31) | `Unevaluable` |
| empty `Endpoint` | `Unevaluable` |

**Service fail-closed matrix** (each row is a pytest):

| Condition | Service response |
|---|---|
| unknown criterion | `200 {"result":"UNEVALUABLE","basis":"unknown criterion"}` |
| fact source has no fact | `200 {"result":"UNEVALUABLE", ...}` |
| resolver configured + verify fails | `200 {"result":"UNEVALUABLE", ...}` |
| evaluator raises | `200 {"result":"UNEVALUABLE", ...}` (handler catches all) |
| malformed request | `400`/`422` (client maps to `Unevaluable`) |

**`basis` never enters `audit.Event.Detail`, the durable feed, or any hash** —
it is free text and would poison determinism.

**The action's bytes (2026-12-30).** The gate names the action's digest and never
has the bytes. A scorer that judges them is sent them by the caller, before the
declaration: `PUT /actions/<action_digest>`, with the bytes as the body.

| Answer | When |
|---|---|
| `204` | the body has that name and is held, whether it was held before or not |
| `400` | the body has neither that digest nor, for an intent's id (below), that id |
| `404` | the service has no rule code that asks for the bytes (§8). A service from before this amendment has no such route and answers the same |
| `409` | another body is held under that intent's id, and stays |
| `413` | the body is larger than 1 MiB |
| `503` | there is no room for another of its size, also where this one is held already. The service holds 64 MiB, and counts 1 KiB for each body beside its own size. What it holds, it keeps |

Anything but a `204` means that the bytes were not taken, and the caller declares
nothing. No answer repeats what was sent, and no route gives a body back. A body is
held in the memory of the one process, in no file, for 120 seconds after it was last
sent (`SCORER_ACTIONS_KEEP_SECONDS`), and is dropped then without another request. What
rule code keeps of it, in a name or an error, is not.
A question whose bytes are not there is `UNEVALUABLE`: after a restart, after the
time is over, also between the gate's two questions about a volatile criterion, or
where another process of several is asked. The key is free in each of these cases.

**Bytes under an intent's id (2026-12-30).** The key of a report names who reports what
and not what the report says (§2.7), so it cannot end in a digest of the content, and
the declaration carries no `action_digest`. There the caller makes the seed out of the
bytes: `episode_seed` is their SHA-256, as 64 lowercase hex digits. It sends them to
`PUT /actions/<intent_id>`, the id that the gate makes from this seed: the first 16 hex
digits of the seed's SHA-256. The service takes only a body that gives this id. A
question without `action_digest` is answered from the bytes that are held under its
`intent_id`. A question with one never is, and a name of the one kind finds no bytes of
the other. A seed is declared once (§2.2), so the bytes have to be new for each
declaration: they hold a random part. That also keeps the feed and the gate from telling
what they say, since neither has more than a digest of them.

The limits. The route asks for no authentication, as the service's other one does. So
whoever reaches the service can fill it, and then every caller that hands bytes over is
refused until there is room; and whoever knows a digest or an intent's id, which the
feed shows, can ask about held bytes with thresholds of their own, and find a number
that way. Only the gate should reach `/ml/evaluate`, and only its callers `/actions/`.
Between two machines the bytes travel as they are, unless TLS stands in front. A caller
that never ends its body holds a connection and up to 1 MiB that is not counted. And the
time has to be longer than a caller waits for the gate: both SDK clients wait 30 seconds
by default.

### §2.5 Environment

| Variable | Side | Meaning |
|---|---|---|
| `INTENT_DATA_DIR` | gate | directory for `events.jsonl` + `idempotency.jsonl`; default `./data` (for `main` only — no test may write it) |
| `INTENT_SCORER_URL` | gate | the FULL `/ml/evaluate` endpoint (e.g. `http://host:8000/ml/evaluate`). Unset ⟹ empty endpoint ⟹ every non-forced Score is `Unevaluable` ⟹ **the zero-config server authorizes nothing** |
| `INTENT_ADDR` | gate | listen address; default `:8080` |
| `INTENT_TRUST_ROOT` | gate | path to the trust-root file (`{"keys": {"<keyid>": "<b64 ed25519 pub>"}}`). Unset ⟹ EMPTY trust root ⟹ every spec is unattested ⟹ **the zero-config server authorizes nothing** (§2.6). Read once, at the start; each grant names the SHA-256 of its bytes (§2.3). Since the digest names the file, these refuse the start, and `control` and `unit-record` refuse them too (2026-12-31): a member that stands twice, letter case aside, `keys` in another spelling, a key id twice, one that holds U+FFFD, or half of a surrogate pair, which the decoder reads as one, and bytes that are no UTF-8. Nothing else in the file is held to one reading. A key id is any other text, so `a` and `A` are two |
| `INTENT_SPEC_DIR` | gate | spec-store directory; default `<INTENT_DATA_DIR>/specs` |
| `INTENT_UNSAFE_FORCE_SCORES` | gate | `1` ⟹ `force_scores` accepted (TEST POSTURE). Any other value ⟹ a request carrying `force_scores` is a loud 400. **Never set in production** |
| `SCORER_HOST`, `SCORER_PORT` | scorer | uvicorn bind; defaults `127.0.0.1`, `8000` |
| `SCORER_FACTS_JSON` | scorer | criterion → number JSON object. Unset ⟹ EMPTY fact map ⟹ every criterion `UNEVALUABLE` (§8) |
| `SCORER_ARTIFACT_DIR`, `SCORER_VERIFY_INPUTS_DIR`, `SCORER_EXPORTED_AT_UNIX` | scorer | resolver config, all-or-nothing (§8) |
| `SCORER_VERIFY_HASHES` | scorer | `all` (default) or `rule` (§2.4, §8). Any other value, or `rule` without the resolver block, is a boot refusal |
| `SCORER_FACTS_MODULE` | scorer | importable module exposing `fact_source_from_env(fallback) -> FactSource` (§8); unset ⟹ the static map alone; set but not importable, or without the factory ⟹ boot refusal |
| `SCORER_ACTIONS_KEEP_SECONDS` | scorer | how long the bytes of an action are held after they were last sent (§2.4); default `120`. Anything but a number above 0 is a boot refusal |
| `SCORER_CONTRACT_DIR` | scorer tests | override for the §9 fixture directory |
| `SCORER_GOLDENS_DIR` | scorer tests | the wheel-lane artifact goldens checkout — the lane's ONLY wiring; unset ⟹ the lane skips VISIBLY |

**Scorer selection in `core/cmd/server`:** `force_scores` present AND the
server booted with `INTENT_UNSAFE_FORCE_SCORES=1` ⟹ the per-request forced
scorer (guarded test affordance; the feed witnesses it via `scorer_id:
"forced"`). `force_scores` present WITHOUT the flag ⟹ 400 — never a silent
ignore (a silently dropped bypass is a bypass in waiting). Otherwise ONE
boot-time shared `HTTPScorer` built from `INTENT_SCORER_URL`.

**Boot:** `dir := os.Getenv("INTENT_DATA_DIR")` defaulting to `"./data"`;
`durable.Open(dir)`; `idempotency.OpenStore(dir)` (fatal on error). The durable
feed and the durable idempotency store are wired **ONCE at boot** and shared by
every handler; the per-request `Gate` value is a thin wrapper over those shared
singletons (it may be constructed per request to carry the per-request scorer;
the **stores are never per-request**).


### §2.6 Spec resolution — the plane (2026-08-04 amendment)

The signed artifact and its stores live in the top-level `plane` package
(core-side, verification only); the application seats operate on it from
outside the SDK packages — in this repository, the plane table:
`planetable/control` (attest, publish, revoke, promote, show, and for unit records
attest-record, publish-record, stop; the ONLY production
importer of `planetable/authority`) and `planetable/authoring`, which holds no
keys by import graph. `TestKeyPossessionBoundary` pins that separation here and
governs any other in-tree instantiation by the same name-free rule.

**Envelope (DSSE-shaped).** `{"payloadType", "payload" (b64), "signatures":
[{"keyid", "sig", "key_authority"}]}`. The signature covers
`PAE(payloadType, payload)` (DSSE v1 pre-authentication encoding), ed25519.
`payloadType` is `application/vnd.intent-plane.spec+json` for specs and
`application/vnd.intent-plane.revocation+json` for tombstones. `keyid` =
first 16 hex of sha256(pubkey), as `KeyIDFor` and the control seat make it; a
trust root's file can name a key otherwise, and is taken as it is. **`key_authority` is `"test"` until
production key authority lands (R1)** — every envelope says so.

**Content address.** `intent_spec_hash` = lowercase-hex sha256 over the RAW
payload bytes inside the envelope. The bytes a human attested are the bytes
the gate executes: byte-for-byte is a hash equality, not a metaphor.

**Spec payload** (strict-decoded; unknown fields refuse): `spec_version`,
`action_class`, `enforcement_posture` (`enforce`|`shadow`), `criteria`
(name/threshold/volatility), `source_pins` (name + `passage_sha256` of the
exact policy passage), `named_unknowns` (unmapped provisions, surfaced not
omitted: `provision_id`, `passage_sha256`, `note`), `human_judgment`
(deliberately-unquantified obligations: `name`, `passage_sha256`; any
unresolved entry ⟹ the gate refuses, §3.3).

**Name rules, enforced at parse (2026-09-22).** Every `criteria[].name` and
every `human_judgment[].name` is non-empty, contains no `:`, and is unique
within its list. `ParseSpecPayload` refuses otherwise, so no seal point —
`control attest`, `Store.Publish`, `Store.Resolve` — can carry such a payload;
a payload published before this rule that violates it now resolves
`ErrUnattested` and the gate refuses `unevaluable:unattested-spec`
(fail-closed, never a silent pass). Zero criteria still parse: thinness is
the gate's refusal (§4.2 step 1b), not a parse error.

**A spec payload has one reading (2026-12-30).** It is one JSON object, and nothing but
JSON's white space follows it. At every depth, each member stands at most once in its object
and is spelled exactly as this section has it; a JSON escape that denotes the same
characters is the same name. Each of the `criteria` has its three members, none `null`,
and the payload's bytes are valid UTF-8. `ParseSpecPayload` refuses otherwise and says
why, so the seal points above refuse too, and so does `promote`. Where it refuses a policy
at a gate, by this rule or by another, and the policy's signature and hash are good, the
server's own log names the hash and the reason, once for each declaration. Of a policy that
a caller sends and that is not pinned here it says nothing.
Before, only the rules on names and on a unit stood beside Go's decoder. It takes a name in
any letter case, U+017F for an `s` and U+212A for a `k`. Of two with one name it takes the
last, keeps a first text or number where the last is `null`, and mixes two lists. It did
not read what follows the object, and a `threshold` that was `null` or left out counted as
0. So a draft could show its attester one policy in another reader, and hold the gate to
another. A payload published before this rule that does not keep it, and that is not
revoked, resolves `ErrUnattested`, as under the name rules.
One that `promote` wrote from such a draft keeps the rule and holds the criteria that the
gate had read, so the rule does not find it.

**Two readers are not held to this rule, on purpose, since it would take away a stop.**
A tombstone whose payload `ParseRevocationPayload` refuses does not revoke. And `stop`
signs nothing for a policy whose unit it cannot read, while a gate from before this rule
still resolves it: so `Store.PayloadUnit` reads the unit as before.

**What an attester is shown (2026-12-30).** `control show` prints a policy as
`ParseSpecPayload` reads it, which is what the gate holds to. It takes no key,
writes nothing and makes no folder. Before, `attest` and `promote` showed a hash
alone, and no command showed the text that `promote` writes. Three forms:

- `-draft <file>`: the policy of a draft.
- `-root <file> -env <file>`: the policy of an envelope that a key of that root
  signed. It says that it looked into no store.
- `-root <file> -store <folder>`: each policy of which the store has an envelope or a
  pin, once, by its hash. Where there is none, it says so.

`attest` and `promote` print the policy that they sign in the same form, before
their last line, which is as it was.

For a store, `show` also says what `Store.Resolve` answers for the hash now, by one word
that stands nowhere else outside quotation marks, unless a message of the operating system has it: `resolves`; `revoked`, with the
reason or with the words that a tombstone cannot be read; `refused`, with the reason;
or `pinned`, where the store has the pin and no envelope that can be read, so that a
caller can still bring that policy (step 3 below), unless it is one of a unit (row C4).
It ends with exit 0 whatever these answers are. A policy that is refused is not shown, and
neither is what stands under a revoked hash and is no policy of it. A unit's policy whose
record is not filed is refused too: `-env` shows it.

```text
policy 332f0373e107d621a4e2a8e84d47b255c05ee9fe937123cc932d18e11a5f4746
  posture       enforce
  action class  "release"
  unit          none
  criterion     "loose" threshold 0 stable
  spec version  1
```

Every member that the payload has is printed, and each entry of a list on lines of its
own that begin with what it is. An empty list is as one that is not there, for the gate too. An empty text is `""`, and where there is no unit or no
criterion it says `none`. A policy can resolve and still approve nothing. Where the gate
refuses every call under it by what a line shows, the line ends with `this policy never
approves`: no criterion, an entry of human judgment, and a posture or a volatility that §2.6
does not have. Of `shadow` it says nothing more, though that approves nothing either. Texts stand in quotation marks in plain ASCII, with the escapes
of JSON for any other character; only a posture and a volatility that §2.6 has may stand
without the marks. Numbers stand as the gate holds them, without an exponent. The reason
of a revocation is such a text, and that of a refusal is plain ASCII too. This form is for
people: a script takes the last line of `attest` and `promote`, and nothing else.

**Spec store** (`INTENT_SPEC_DIR`): `<hash>.env.json` (published envelope),
`<hash>.pin` (pin marker), `<hash>.revoked.<key>.json` (a SIGNED revocation
tombstone in the own file of the key that signed it, `<key>` being all 64
lowercase hex digits of the sha256 of that public key; 2026-12-30, below) and
`<hash>.revoked.json` (a tombstone in the file that all keys share; in
neither does a stranger-signed tombstone revoke). No wallclock
anywhere. Publish is verify-then-write: unverifiable envelopes never enter.

**Resolution (hybrid rule).** Given a declared `intent_spec_hash` and an
optional wire `spec_envelope`: (1) a verified tombstone, or a file at the
tombstone's name that cannot be read, below ⟹ `RevokedError`;
(2) the store's envelope, if it verifies against the trust root AND its
payload hashes to the claimed hash ⟹ resolve, source `store`, except for a
unit specification, below; (3) a wire
envelope ⟹ resolve source `wire` ONLY if it verifies against the SAME trust
root, hashes to the claimed hash, AND that hash is pinned in the store —
the store stays authoritative — except for a unit specification, below;
(4) otherwise `ErrUnattested` ⟹ the gate
refuses `unevaluable:unattested-spec`. Bare criteria cannot arrive at all:
the wire DTO has no such field (§2.2).

**Status of the unit-record amendment below.** Built, test-grade: §5.4 claim 22
says what is claimed and its tests; limits known of it are listed there and in
[`docs/unit-record-probes.md`](docs/unit-record-probes.md).

**Unit records (amendment, 2026-12-24).**

**The member.** A spec payload MAY carry one member `unit`, an object with exactly two members: `name`, 1 to 63
characters of `a-z`, `0-9` and `-`, not starting with `-`; and `version`, an integer from 1 to 2147483647,
written in digits only (no sign, no fraction, no exponent). A payload that carries it is a *unit specification*.

| Row | The payload's top-level members | `ParseSpecPayload` |
|---|---|---|
| P1 | none is named `unit` | a plain specification, as before this amendment |
| P2 | `unit` stands there; its value is an object with exactly the members `name` and `version`, neither null, both valid; and `spec_version` stands there, and its value is the integer 1, written as the digit `1` | every other member is parsed as before this amendment; if the payload parses, it is a unit specification |
| P3 | `unit` stands there, and the payload is not row P2 (its value is null, or not such an object; or `spec_version` is absent or anything but the digit `1`) | refuses |

The rows are of payloads with one reading (above); every other is refused before them. Until 2026-12-30 only these
were held to that: the members `unit` and `spec_version` of a unit specification, the members inside `unit`, and
what follows its object.

A gate built from the commit before this amendment refuses every row P2 payload, because the payload is
strict-decoded and the member is unknown to it.

**The record.** Payload type `application/vnd.intent-plane.unit-record+json`. The payload is an object with
exactly these members, each once, spelled so (a JSON escape that denotes the same characters is the same name), none null, and nothing but white space after it: `record_version` (the integer
1), `unit` and `version` (as in the member), `owner_keyid` (non-empty text), `specs` (one or more spec hashes,
none repeated), and `statement` (a JSON object, which the plane carries and does not read). The payload's
bytes are valid UTF-8, and a payload whose bytes are not is refused. The record's
*address* is the lowercase-hex sha256 of its raw payload bytes.

**A record is honored** for a unit `U` and version `n` when all of this holds: the store's file
`unit.<U>.<n>.record.json` reads; it is an envelope of the record payload type whose payload parses as above
and names `U` and `n`; and the envelope carries a signature whose key id is the payload's `owner_keyid` and
which verifies under the key the trust root holds for that id. Other signatures on the envelope, their order,
and other keys in the trust root do not change the answer.

**Filing.** `PublishRecord` files a record only if it would be honored for the unit and version it names; every
hash it lists has a stored envelope that reads, verifies against the trust root, hashes to its name and is a
unit specification naming that unit and version; `RevokedRef` answers not revoked for each listed hash; and no
file is at the record's name. It writes the envelope whole under a fresh temporary name that matches no store
pattern, syncs it to disk, links it to the record's name, and removes the temporary name; the link fails if
the record's name exists. So a record that appears under its name was written whole, and `PublishRecord` never
replaces one. The store has no call
that changes or removes a record.

**Resolution.** Step (1) of the hybrid rule comes first, for a unit specification too. Then:

| Row | State | `Resolve` |
|---|---|---|
| C1 | the payload that would resolve under steps (2) or (3) is not a unit specification | as before this amendment |
| C2 | the store's envelope for `H` reads, verifies, hashes to `H`, and is a unit specification naming `(U, n)`; the record for `(U, n)` is honored and lists `H` | resolves, source `store` |
| C3 | as C2, but the record for `(U, n)` is not honored (its file is absent, cannot be read, or fails any part of the test above), or it does not list `H` | `ErrUnattested` |
| C4 | step (3) is reached and the wire envelope's payload is a unit specification | `ErrUnattested`: a unit specification never resolves from the wire |

A specification that resolves under row C2 is answered together with the record that row read
(`Resolution.Record`, 2026-12-29), so that a grant names that record's address and owner (§2.3) and no second
read of the store can answer with another.

Tombstones mean the same for every specification, one of a unit or not. **A file at a tombstone's name that
cannot be read counts as a revocation (2026-12-27):** where the gate finds a file there and cannot read it
(another program holds it, or access is denied), or it does not parse as an envelope (it is empty, or torn while
it is written), the specification is revoked, at declaration and at the dispatch edge. Of its own, the gate gives
the reference `unreadable-tombstone` only where none of the files that it reads holds a verified tombstone (below);
a signer can write the same text as a reason.
Before, the gate took such a file for no tombstone and granted. An envelope that parses and
does not verify is ignored, as before (a file that holds the word `null` is read as one), and so is one whose
signed payload is not of the form that `Revoke` files, one member more included, whoever signed it. No key is
reserved, so the same call can be made again once the file reads or is gone. This holds for the shared file and for
the own file of each key that the gate holds. **A tombstone whose reference is
blank (2026-12-28)** revokes like any other, and its reference is read as `no-reason-given`. Before, a declaration
under one with an empty reference was refused as `unevaluable:unattested-spec`, which hid that the specification
had been revoked. The seats sign none any more. A tombstone has force at a gate
only while a key that signed it is in that gate's trust root, and whoever can write the store's folder can
replace or remove any file in it; the plane trusts that folder's writers.

**A key's tombstone has a file of its own (2026-12-30).** Before, all keys' tombstones for a hash had one name, and
each write took the place of the last. After the owner's `stop`, another key's `revoke` left that key's tombstone
alone, and a gate that does not hold that key resolved the specification again. Now `Store.Revoke`, which takes a
tombstone only if one of its signatures verifies under the key id that it states, files it for every key of its
trust root that made one of its signatures, by the key itself, whatever key id that signature states:

| Row | What stands for that key and hash | Its own file |
|---|---|---|
| T1 | its own file holds a tombstone for the hash that the key signed | stays as it is |
| T2 | not T1, and the shared file holds one that the key signed | gets the shared file's bytes as they stand |
| T3 | neither | gets the new tombstone, in place of anything that stands there |

So no later `Revoke` replaces the tombstone in a key's own file, and it returns the reference that stands there for
the first of the signers, in the order of the keys' sha256. The shared file is written only where no file is at its
name: with the new tombstone if one of its signers now has these bytes in its own file (T3, or T1 from an earlier
time) or if filing one of these own files ended with an error, and otherwise with the bytes that stand for the first
signer. So where one of two signers had revoked the hash before, `Revoke` can return that earlier reference while the
shared file gets the new one. Whatever stands there stays, also where it is no tombstone, since another gate may hold the key
that signed it. **One that cannot be read stays too (2026-12-31).** Two commands of v0.1.1 or earlier that revoke one
hash at the same moment can leave it damaged, and both end with zero. Every gate then refuses under that hash. It can
have held the tombstone of a key that has no file of its own yet, so no command of this tree writes over it (one of
v0.1.1 or earlier does); `stop` and `revoke` name it, and `docs/integration.md` says how to clear it. A command looks at a name before it writes anything for it:
where the key's own file holds its tombstone and a file is at the shared name, it needs no room for a new one. Each file is written and synced under a temporary
name and then linked to its own, which fails if that name is taken; in rows T2 and T3 a file that is no tombstone of
that key is replaced by a rename. Where the file system
makes no hard link, the file is created under its name, which also fails if the name is taken, and it can be seen
half written. So before a command replaces an own file that it cannot read, it waits up to half a second for another
command with that key to finish it. If one file cannot be written the others are still tried, and `Revoke` returns the error.

A gate reads the shared file as before, and the own file of each key that it holds. In a key's own file only a
signature by that key counts, whatever key id it states. The hash is revoked if one of these files revokes it. The
reference given is that of the shared file if that is a verified tombstone, otherwise that of the first own file in
the order of the keys' sha256, and `unreadable-tombstone` only where none of them is verified and one cannot be
read. The own file of a key that the gate does not hold says nothing to it, also where it cannot be read. So an older
command, which writes over the shared file, can still change the reference that a gate gives, also with the same key;
the key's own file keeps its own.

**A gate or a command from before.** A gate of v0.1.1 or earlier reads the shared file alone. It does not see a
tombstone that stands in a key's own file alone, so a stopped specification can resolve again at a gate that is set
back to such a version. Nor does a second tombstone reach it: where another key's stands in the shared file, a `stop`
of v0.1.1 replaced that file, and today's leaves it. An older gate that does not hold that other key can then resolve
the specification. That is why the gates come first: update every gate, and then the commands. A `revoke` or `stop`
of v0.1.1 or earlier writes the shared file alone, over what stands there. So repeat each `stop` as soon as the new
command is there, not only when the old commands are gone: until then an old command can take away a stop that
stands in the shared file alone. The same holds for a `revoke`, repeated with the key that made it.

**The seats** (`planetable/control`). Each subcommand takes its flags, each once and with a value. An argument it
cannot pair, a flag it does not know, a flag given twice, a blank value and a missing flag (`promote`'s
`-unit-version` can be left out) are refused before any key is read or file written (2026-12-28). Before, a misspelled `-ref`
signed a revocation without a reason. `attest-record` signs a record draft and refuses unless its key's id is
the draft's `owner_keyid`; `publish-record` calls `PublishRecord`; `stop` reads the honored record for a unit
and version from the store, refuses unless its key's id is the record's `owner_keyid`, and takes each hash the
record lists, in listed order. Of each it asks what the store's own envelope for that hash shows by its bytes, and
asks for no signature: whether the envelope's payload hashes to that hash and reads, as `ParseSpecPayload` read before
the rule of one reading (above), as a specification that names the record's unit and version (since 2026-12-30, with the owner's own file):

| Row | The store's envelope for the hash | `stop` |
|---|---|---|
| S1 | shows a specification of the record's unit and version | keeps a tombstone that the owner signed before (rows T1 and T2); where there is none, signs one whose reference is the record's address and files it with `Store.Revoke` |
| S2 | cannot be shown: the file cannot be read, is not an envelope of the specification type, or its payload cannot be decoded, does not hash to the hash or does not read so | keeps a tombstone that the owner signed before (rows T1 and T2), and signs nothing |
| S3 | shows a specification of no unit, or of another unit or version | writes nothing, whatever stands there |

In rows S1 and S2 it also puts the owner's tombstone into the shared file where no file is at that name. After a
write that fails it goes on to the next hash. It prints of each hash what it did; in row S2 without a tombstone
it says that nothing was written, and why; in row S3 it says so too, or that the owner had revoked the hash before. It then reads the store again and exits zero only if, for every
listed hash, the owner's own file holds a tombstone for that hash that verifies with the key the trust root the
command was given holds for the record's `owner_keyid`, and a file is at the shared name. For each hash where this
is not so it prints what is missing and what to do. For a hash in row S2 for which the owner signed nothing, that is
to revoke the hash with the owner's key and to repeat the `stop`, and not to put the envelope back first: the
specification could resolve from then until the `stop` is repeated. For each hash that is so secured, and whose shared
file can be read and holds no tombstone that the owner's key signed, whatever key id it states, a line says so, and
that a gate of v0.1.1 or earlier reads that file alone. (Such a gate counts a tombstone only under a key id that it
holds. Where the owner's states another one, no line says so.) For each listed hash whose shared file the command cannot read, a line
says that, that a gate which cannot read it either refuses under that policy, and to leave the file where it is. The exit rests on neither
line. Apart from that the command prints
whether each listed hash shown to name the record's unit and version is revoked in the owner's own file. `revoke`
signs a tombstone for any hash and files it with `Store.Revoke`, exits zero only if that wrote or found every file
that it should, and prints the same lines on the shared file; where the key had revoked the hash before with another
reference than the one signed now (a byte that is no UTF-8 is signed as U+FFFD), it prints the one that the key's own
file keeps and that the new one was not filed. `promote` on a unit specification
refuses unless it is given a unit version greater than the draft's, which it writes into the promoted payload;
given a unit version for a draft that names no unit, it refuses.

### §2.7 The declarant discipline (2026-08-12)

The declarant-side rules any embedding must encode. The `declarant/` tree
ships them as code (the platform team's half of the two-sided sale); this
section is the normative text it is held to.

- **Request marshal.** Exactly the §2.2 declarant-owned fields:
  `episode_seed`, `idempotency_key`, `intent_spec_hash`,
  `spec.idempotency_scope`; `rule_artifact_hash` is an optional passthrough
  (omitted when empty); `action_digest` optional (2026-12-29, omitted when
  empty; `-action-digest` in `intent-declare`); `spec_envelope` optional (§2.6
  hybrid path). A gate from before 2026-12-29 answers a declaration that
  carries `action_digest` with a `400`.
  **`force_scores` exists in no declarant type** — the guarded test
  affordance is unreachable through the SDK by construction. The server's
  `DisallowUnknownFields` makes any extra field a loud 400: version skew
  fails loudly, and additive SDK evolution amends §2.2 FIRST.
- **A new episode seed for each declaration.** A retry keeps its idempotency
  key and takes a new seed; a seed that was declared before is a `400` (§2.2),
  which both clients classify `SDKBug`: nothing was declared, and nothing runs.
- **Key derivation.** Idempotency keys are deterministic from the action's
  identity, never random per attempt:
  `<scope>:<agent-run-id>:<tool-name>:<sha256-hex(canonical-args)>`
  (`declarant.DeriveKey`). Canonicalizing the args is the CALLER's duty (a
  stable byte serialization); the SDK hashes the bytes it is given. A fresh
  UUID per attempt deletes the dedup property the gate exists to enforce; a
  too-coarse key bricks a genuinely distinct call forever (reservations
  never expire, §7.2). The two faults are not alike. One action that makes two
  keys is **fail-open**: the second key has no reservation to collide with, and
  the action runs twice. Two actions that share one key are fail-closed: the
  second is refused. `action_digest` is the digest of the same bytes: the gate
  refuses a declaration whose key does not end in it (§2.2). The LangChain adapter
  sends it where it hands the arguments on (below); the other two do not, since
  their key names a report and not its content. They hand the content on under the
  intent's id (below).
- **Terminal classification is TOTAL** over the closed §3.2/§3.3 vocabulary,
  by prefix parsing (specific prefixes before generic; no regex), and
  carries retry-by-reservation-position semantics. Anything outside the
  closed vocabulary classifies fail-closed as `Unknown` (surface, no
  auto-retry): a new cause class amends §3.3 first, then this table.

| Terminal / reason shape | Class | Same-key retry |
|---|---|---|
| `ACHIEVED` | `Proceed` | collides (correctly — the action was authorized) |
| `SHADOW_RECORDED` | `ShadowRecorded` | permitted (nothing reserved, nothing authorized) |
| `FAILED`, `unevaluable:absent-key` | `SDKBug` | key not reserved — but never auto-retry; fix the caller |
| `FAILED`, `unevaluable:unattested-spec` | `SpecUnattested` | after attestation |
| `FAILED`, `unevaluable:invalid-posture` / `unevaluable:empty-criteria` / `unevaluable:invalid-volatility:<name>` | `SpecDefect` | route to the spec owner; never retry unchanged |
| `FAILED`, `unevaluable:human-judgment:<name>` | `HumanJudgment` | after a human resolves it (new attestation) |
| `FAILED`, `unevaluable:<criterion>` | `Unevaluable` | backoff retry; never treat as pass |
| `FAILED` or `FAILED_AT_DISPATCH`, `revoked:<ref>` | `Revoked` | only after a fresh attestation (for `revoked:unreadable-tombstone` that is stricter than needed: the key is free, and the call can be made again once the file reads, §2.6) |
| `FAILED_AT_DISPATCH`, `volatile-recheck:<name>` | `FactDrift` | permitted (the key was NOT reserved) |
| `FAILED_AT_DISPATCH`, `idempotency-collision` | `AlreadyReserved` | NEVER with intent to execute; reconcile from the feed by key |
| `FAILED`, joined criterion names (no `unevaluable:`/`revoked:` prefix) | `PolicyDenied` | permitted after facts change |
| anything else | `Unknown` | no; surface |

The PolicyDenied row is mechanically "non-empty and contains no `:`":
criterion names MUST NOT contain `:` — enforced at parse since 2026-09-22
(§2.6 name rules; withdrawn text: "nothing validates this today — a failing
criterion named `a:b` classifies `Unknown`, which errs fail-closed").
The retry column states reservation position; `SDKBug`'s "never auto-retry"
is caller guidance layered on top of it.

- **The 500 edge.** HTTP 500 implies no terminal guarantee (§4.1): the key
  may be reserved with no ACHIEVED record. The declarant consults
  `GET /v2/intents/{id}/events` BEFORE deciding anything; only an observed
  record decides, and an unreachable feed decides nothing (`Indeterminate`,
  fail-closed).
- **The exit of `intent-declare` (2026-12-28).** A script that acts on exit 0
  acts on a grant answered to that call, and on nothing else. Before, the
  command also exited 0 on a shadow record, which authorizes nothing, and on a
  grant read back from the feed, whose action may already have run. A script
  that relied on 0 for a shadow run has to take 3.

  | Exit | Meaning |
  |---|---|
  | 0 | `PROCEED`, answered to this call |
  | 1 | anything else: refused, a 400 (`SDK_BUG`), not decided (`INDETERMINATE`) or outside the vocabulary (`UNKNOWN`) |
  | 2 | wrong usage, or no answer to the declaration that can be read: a lost connection, the client's time limit, a body that does not begin with a JSON answer |
  | 3 | `SHADOW_RECORDED`, answered to this call or read back: nothing was authorized |
  | 4 | `PROCEED` read back from the feed: the action was authorized once, and may already have run |

  The feed is read after an answer that can be read and has another status
  than 200 and 400. Exit 2 comes without that read: unless the usage was
  wrong, the action may have been authorized, and the feed has to be consulted
  before a retry. `read_back=true` in the printed line says that the class
  came from the feed. A script acts on the exit and not on the line, which
  prints a reason as it came.

  Three wrong usages exit 2 since the same day, and declare nothing. `-h`
  exited 0. An argument that is no flag made the command drop every flag after
  it and declare. A `-scope` or `-args` left out, where the key is derived,
  was taken as empty: the same action declared once with it and once without
  had two keys, and could run twice.

  **Upgrading.** A script that left `-scope` or `-args` out has to give an
  empty one, `-scope=` or `-args=`, to keep its keys. Any other value makes
  another key, and an action declared before the upgrade can run again.
- **Settlement.** Side effects key off observed ACHIEVED records from the
  cursor feed (`?since=<durable cursor>`, §5.3 `feedConsumer` discipline),
  never off the synchronous response alone.
- **Client timeout (operator ruling 2026-08-18).** Both SDK clients default
  to a BOUNDED timeout of 30 seconds (`DefaultTimeout` /
  `DEFAULT_TIMEOUT`); a hung gate must hang the caller's one call, never
  the declarant forever. The Go client bounds each request it makes (a
  declaration, and the feed read that can follow it); the Python client
  bounds each wait on the connection, so an answer that keeps arriving slowly
  can take longer. An unbounded client is an explicit caller opt-in (Go:
  supply your own `http.Client`; Python: pass `timeout=None`), never the
  default.
- **A caller can hang up (2026-12-29).** One that leaves while the gate is asked
  ends the connection, and a gate that has not had the scorer's last answer then
  scores no further, refuses, and leaves the key free. After that answer nothing
  changes. Go: end the `ctx`. Python: set `LINE` to a `Line` around `declare`, and
  call its `hang_up` from another thread; call it too when `declare` has returned,
  since it closes a handle of the line's own. The thread that waits wakes with it,
  but not on Windows where it waits on a plain connection or in the TLS handshake:
  there it stays until the gate closes its side or the timeout is over. Connecting
  cannot be cut short.
- **Redirects are NEVER followed (2026-08-20).** A 301/302/303 answer to a
  declaration makes an ordinary HTTP client downgrade the POST to GET and
  DROP the declaration body, so the redirect target receives no declaration
  at all — and an `ACHIEVED`-shaped 200 from that target would then be read
  as a fresh authorization for a call that was never declared. Both SDK
  clients therefore decline redirects (Go: `CheckRedirect` returning
  `http.ErrUseLastResponse`; Python: an opener whose redirect handler
  declines), the Go client also on an `http.Client` of the caller's own, of
  which it uses the timeout, the transport and the cookie jar and not the
  redirect policy (2026-12-27; a `Transport` that follows redirects by
  itself is not seen), and a 3xx is treated like any other unexpected status:
  the per-intent feed is consulted BEFORE anything is decided, and an
  unreachable feed decides nothing (`Indeterminate`). The realistic trigger
  is infrastructural rather than adversarial — an https-upgrade redirect, a
  moved path, or a proxy in front of the gate silently converting "declaring"
  into "not declaring". Found by the 2026-08-20 mutation pass, in BOTH
  clients, after the LangChain adapter had already shipped on top of them.

**The discipline ships as code twice (Python twin added 2026-08-18):**
`declarant/` (Go, the reference) and `declarant/pydeclarant/` (Python twin,
mirroring the `verifier/pyverifier/` precedent; its core modules
`declare.py` and `client.py` are stdlib-only — the
exceptions in the tree are two optional adapters below: LangChain's, which
imports `langchain_core`, and neuro-san's on top of it). Both are held
to the same frozen golden request bytes
(`request-golden.json` and `request-golden-action-digest.json` in
`declarant/testdata/`), the same total classification
table with the same fail-closed `Unknown`, and the same 500-edge call order
(feed consult BEFORE deciding; unreachable feed ⟹ `Indeterminate`; over a feed
answer that ends early, its connection closed, or is not JSON, the Python
client raises instead, and nothing is decided). The twin's lane:
`python -m pytest declarant/pydeclarant`. Like the verifier's twin, it imports
nothing from this module outside its own tree (§7.1).

**Framework adapter (`langchain_adapter.py`, 2026-08-18).** `gate_tool`
wraps a LangChain tool so invocation becomes declare → await terminal →
proceed-or-refuse: the wrapped tool executes ONLY on `Proceed`; every
other class — `ShadowRecorded` (recorded, NOT authorized),
`Indeterminate`, the fail-closed `Unknown` included — raises a structured
refusal carrying the class and the same-key-retry position, and the tool
function is never called. Each invocation declares under its OWN, FRESH
intent: the episode seed is the derived idempotency key plus a fresh
per-invocation nonce — same-key retries are same-key/fresh-episode. The
gate refuses a reused seed
(§2.2). Before it did, a reused seed replayed `intent_seq` 0 under one id and
the verifier REFUTED the whole feed on sequence contiguity — the adapter's
first live run (2026-08-18) showed exactly this, when the seed was derived
from the key alone. The fresh seed also scopes the 500-edge
consult to the calling invocation's own records: it can never authorize
one call with another call's terminal. The adapter discharges the caller's
canonicalization duty for this framework with a fixed recipe: pydantic
model values are converted recursively via `model_dump(mode="json")`, a value
that is a whole float is written as the integer it equals, and
the schema-validated keyword args are serialized as sorted-key compact
JSON. Non-keyword (string) input is refused BEFORE any declaration rather
than being given a second key; for a tool that takes no arguments LangChain
drops it, and the call is that tool's one action. A `Proceed` read back from the 500-edge
feed consult is not a fresh synchronous authorization. It says that the
action was authorized and that the answer was lost on its way back: the call
that asked executed nothing, and the feed cannot say whether the action ever
ran. The adapters refuse (`ALREADY_ACHIEVED`) and tell the caller to
establish that from their own records. Until 2026-12-27 the refusal said that
the consequence had already fired, which was false for the call it answered.
Execution requires a synchronous `Proceed`, nothing less.

The adapter is optional: hosts without `langchain_core` skip its tests visibly
and lose nothing else.

**Whole numbers (2026-12-28).** `500` and `500.0` in a value typed `Any`,
`dict` or `int | float` made two keys, and one action could run twice. They are
one action now, also inside a model, a list or a dict, and `500.5` stays another. A
tool that takes `5` and `5.0` for two actions has the second refused. A dict's
keys are written as before. **The key of every call that holds a whole float as a
value changed with this**, plain `float` arguments included: a call declared before an upgrade across this change and
tried again after it is a new action, and can run twice. Establish what became
of the open calls first. `derive_key` and the golden bytes shared with Go did
not change.

**What a gated LangChain tool runs, and what is refused (2026-12-27).** The
tool is handed the arguments that were read, checked and keyed, once, and its
schema is not applied to them again. Before, LangChain applied it a second
time: a validator that multiplies by 100 ran 50000 on a grant for 500, and an
argument with an alias and no default was granted and never ran. A program that calls the
tool with an object of its own can change that object while it is handed over or the
gate is asked. So the arguments are written once more in the last step before the body
(2026-12-30): where they are not what was keyed, the body does not begin. The refusal is `ARGUMENTS_CHANGED`, and
the key is used. A change while the body runs is not seen.

`gate_tool` raises `TypeError` when it wraps the tool, before anything can be
declared, for:

- a tool that is gated already;
- a tool whose `args_schema` is not a pydantic model class (v1 or v2), such as
  a JSON-schema dict: LangChain would check nothing, and `500` and `500.0`
  would be two keys. The tools that LangChain makes from an MCP server have such
  a schema. It does not say what the server fills in for an argument that is left
  out, so leaving it out and giving it could be two keys for one action as well;
- a tool of neuro-san's, known by the package that its class, a class above that
  or a body comes from (2026-12-29). This adapter cannot gate them safely yet:
  other arguments than the approved ones can run, and a retry can be a new action.
  It does not see a function of one's own that calls such a tool;
- a tool without a body that works. A body that only raises `NotImplementedError`
  does not count (2026-12-28), as the
  sync half of an async tool often does: it was granted, used its key and never
  ran. Nor does an async function given as the sync body, or an object that is called
  as one, since nobody awaits what it gives back (2026-12-29). The adapter reads the
  first from the compiled body: it does nothing but make a text before it loads that
  error, it raises in one place, it never returns, and what a call in it gives is
  raised at once. That reading was run on Python 3.11, 3.12 and 3.14. A contrived
  body that works can read the same and is refused at wrapping: one that names
  that error first and then raises a `ToolException`, or writes to something
  without a call;
- a tool whose class has an `invoke`, `run`, `_parse_input` or
  `_to_args_and_kwargs` of its own, since it could run other values than the
  ones keyed;
- where its async body would run (2026-12-29), a tool whose async body does not
  take the arguments of its schema, or takes from the runtime an argument or
  LangChain's id of the call that the schema does not name, and one whose class has
  an `ainvoke` or `arun` of its own. It is refused for a caller of `invoke` alone
  too, though v0.1.0 gated it where its sync body worked. Take the async body away,
  or make it fit;
- a tool with an argument named `config` or `run_manager`, which LangChain
  takes for itself and drops;
- a tool with an argument named `args` or `kwargs` that has a default, unless
  its function takes that name as its `*args` or `**kwargs`: LangChain does not
  fill that default in, so leaving it out and giving it would be two actions;
- a tool that takes LangChain's id of the call, which is new each time;
- a tool with an injected argument that its `args_schema` does not name, or
  gives an alias, where LangChain sees the mark. It does not see one that the
  `args_schema` leaves out while the function's annotations are text (`from
  __future__ import annotations`): that tool is wrapped, and the argument is
  dropped before the key and the run, as without the gate.

A call is refused before any declaration when it leaves out a field, one of a
model or dataclass nested in it or in a list, tuple or dict included, whose
`default_factory` is not `list`, `dict`, `set`, `tuple` or `frozenset`: such a
default may be new each time, and a retry would then be a new action. That
holds for a model that is itself made from a default (`{}`, where pydantic
checks defaults) and for a factory written in the annotation of a dataclass's
field itself, too. The list below has the places where the adapter does not see
one. No factory is judged by calling it, so one that always gives the same
value is refused too; the caller gives the value. A dataclass field with such a
default that is given by an alias counts as left out, and so does such a field
of a pydantic model that is itself a ready-made default and does not equal its
own copy. A call is also refused when its arguments are written differently a
second time (a computed field that is new each time), when JSON would write two of
them under one name (below), when it does not write
one of them (a `Decimal`, a date or a set as an argument of its own; inside a
model they are written), and when a single-argument `Tool` is given another
number of arguments.

**Two values under one name (2026-12-30).** Where a model lets extra fields in, a call
can give one the name that another field has in Python: `{"n": 1000000, "rows": 10}`
with `rows: int = Field(alias="n")`. Inside another model the text held the 10, and the
tool got the 1000000. The same went for a dict with the keys `1` and `"1"` inside a
model, and for one of floats with two NaN keys. A language model that calls the tool can
write the first and the last of these. Such a call is refused now where the two values
differ, with `ValueError` and nothing declared, with and without a hand-over. A model
that writes its aliases (`serialize_by_alias`) has both values in the text, under two
names, and the call runs. A call with a model that pydantic cannot write as JSON text at
all is refused too, where it could run before: one with a text that UTF-8 cannot write, or
with a field that only a `model_dump` of the class's own can write.

**RECORDED RESIDUAL — LangChain, and FAIL-OPEN.** One action still makes two
keys, and can run twice, in these cases. The list is what was found and is not
claimed to be complete: a default that is new each time can be hidden in other
ways of this kind:

- a dict's key given as the number `5` and as `5.0`, which JSON writes as two
  texts;
- inside a model, a `Decimal` given as `5` and as `5.0`, one instant given in
  two time zones, and a set of text, whose order can change with the process;
- a default that is not of its field's own type (`"100"` for an `int`), left out
  and then given;
- a default that may be new each time, left out where the adapter does not see
  it: in a model held by a container of another kind, a `deque` for one; in the
  annotation of a `TypedDict`; in an annotation reached through a `type` alias,
  of a model's field or a dataclass's; in that of a dataclass's field that also
  has a pydantic `Field` as its value; and in that of a dataclass whose
  annotations Python cannot read back;
- a default that the program makes when it starts and that is another one at the
  next start, such as a ready-made model with such a field, where the retry
  comes from another process;
- a field named `args` or `kwargs` of a function that takes that name as its own
  `*args` or `**kwargs`, left out and then given by that name;
- such a default in a model that stands in another model's extra fields;
- a value that a validator makes new on each call, which the adapter does not
  see, also where it writes over a default from a factory.

The other way round, two actions share one key, and the second is refused,
where their JSON form hides the difference: inside a model, a `SecretStr`, a
field that the model excludes, or an infinite number or NaN in a value typed
`Any` or in an untyped `dict`, which is written as `None` is; and inside a model
and outside it, a dict's key given as a number, a truth value or `None` and as the
text that is written for it (`5` and `"5"`). An excluded argument of the tool itself is not
handed to the tool, whose own default runs; where a sync body has none, the call is
granted and fails. The same goes for an async body without a default of its own where
a field is excluded for some values only (`exclude_if`): that is not seen at wrapping.
State that the runtime injects as an argument is part of the
key, so the same action one message later is another action. LangChain's own
run config is not: two calls that differ only in it are one action, and the
second is refused. In a tool made from a function that names an argument
`callbacks`, LangChain puts its own in that argument's place, and in any tool
in place of the first argument annotated as `RunnableConfig`, so the value
given is in the key and does not reach the tool. The gated tool does not return
an artifact. A body that never works is not always seen. It is granted and
does not run where it raises another error, raises in more than one place or on a
condition, does or calls something first, calls something to make its message,
raises one with a message `from` something, or stands behind a decorator that wraps
it.

**Handing the arguments on (2026-12-30).** `gate_tool` takes a function
`hand_over(digest, text)`. Where it is given one, it calls it for each call, after its
own refusals and before the declaration, in the thread that asks the gate, and then
declares with `action_digest`. `text` is the canonical JSON that the key is made from,
and `digest` its SHA-256, in which the key ends. `client.to_scorer(url)` makes such a
function: it sends the text to the scorer at `url` (§2.4). If the function raises,
nothing is declared, and the call is refused with `NOT_HANDED_OVER`; the key is free,
and the same call can be made again. What ends the program, such as `KeyboardInterrupt`,
goes through as it is, and nothing is declared either. The refusal names the kind of the
error and not its text, which could hold the arguments; the error itself is its
`__context__`, which a traceback does not print. A function of one's own has to raise
where the text was not taken. An async one or a generator is refused at wrapping, since
it would do nothing, and one that gives back something to await or a generator is taken
for one that raised. `to_scorer` uses no proxy from the environment, which the
declaration does: the arguments would pass it. From an event loop the function runs in
one of the 32 threads that ask the gate. A scorer that stands still holds a thread for
as long as the function waits, and calls of other tools with it. Where the caller
leaves, or that of a gated call around this one, nothing is declared.

Without `hand_over` the adapter's requests are as before. With it no key changes. The
scorer gets all of the text, also what LangChain injects, which can be a whole
conversation, and secrets that a tool takes as arguments. It gets the text and not the
values: what the JSON form hides (above), rule code cannot see, nor what a model's own
serializer leaves out or writes otherwise, nor the extra fields of a pydantic dataclass,
nor which member of a union it is where two are written alike. Nor does it see what an
instance of a subclass adds where pydantic writes it as the class above. That goes for a
program's own instance where the schema names the class above it. It goes for a call too
where a nested model has a union of both and the subclass then holds a value that is not
of its field's type: a default such as `rate: float = 0`, or what a validator gives back,
such as a set for a list. `{"rows": 5, "include_private": true}` can be `{"rows": 5}` in
the text then. It is not told the tool's name, so one specification should serve one
tool. That a rule looked at the text is the scorer's claim: the grant names the digest
either way.

**Called from an event loop (2026-12-29).** `ainvoke` runs the tool's async body
where it has one that works, and else its sync body in a thread, as LangChain does.
`invoke` runs the sync body, and fails before any declaration where there is none.
Both make the same key. Before, `ainvoke` ran the sync body too, and a tool with an
async body alone was refused. No key changed with this. The gate is asked in a
thread of the adapter's own, one of 32.

A caller of `ainvoke` can leave: its time limit passes, or the agent around it
stops. **Once the adapter has heard of it, no action begins, and one that has begun
goes on:**

| The caller leaves | The key | The action | The caller has control |
|---|---|---|---|
| before the gate has the scorer's last answer | free, if the gate hears of it in time: the adapter closes the connection | does not begin | at once |
| after that, before the body begins | spent | does not begin | at once |
| while the body runs | spent | goes on. `finish_within` seconds after the caller has left its limit is over. That is 20, unless `gate_tool` is given another number | when it has ended, or when its limit is over; an async one then has 5 seconds more to stop |

In the second row, a callback that holds a cancel off is waited for, 5 seconds at
most. A caller's own time limit does not hold while an action runs. At
`finish_within` an async body is asked to stop, by a cancel, and has 5 seconds for
it; a sync body cannot be asked, and goes on alone. **Unless the body is known to
have returned, the outcome is unknown then:** it may have acted before it stopped.
The adapter never tries an action again, and the gate refuses the same call, since
its key is spent. A person has to look what became of the action before it is
asked for under another key.

**The record of it.** For each approved action, by `invoke` too, the adapter writes
to Python's logger `pydeclarant` a record with two fields of its own. `intent_id`
is the id that the feed has beside the key. `outcome` is one of four:

- `ended`: the body returned. That is no success where a tool returns its errors as
  text, or where a sync body gives back a coroutine, which nobody has awaited yet;
- `error`: the body raised an error of its own. That does not say that nothing was
  done;
- `unknown`: it was stopped, or still runs. In the second case another record follows
  when it has ended, failed or stopped;
- `never-begun`: the caller had left before, or a callback before the body raised an
  error. Where the caller left while the gate was asked, the adapter does not know
  whether the key was spent, and the message says so.

The record is a warning where the caller has left or the outcome is unknown, and
else an info, which Python drops unless it is told to keep infos. Where the caller
leaves in the moment in which the action ends, there is an info, and mostly a
warning after it with the same outcome. A record holds no arguments and no key. An
approved action without a record is one whose body still runs, whose program was
killed, whose approval was lost on its way from the gate, or whose info was not
kept. Where a handler of the log raises, the caller gets what it would have got,
and the outcome goes to standard error as one line, where a program has one. The
adapter waits for the handlers: one that takes long can hold the caller up for as
long, past any limit, and the event loop with it. One that waits for the event
loop itself can hold both up for good.

**A gated tool that a body calls** does not begin either once the caller of the
outer one has left; it is refused with `CALLER_LEFT`. Its limit is over with the
outer one's, to within a fifth of a second, where its own caller has left too. One
that a body starts as a task, and that nobody cancels, goes on to its end. The
adapter knows the outer call by a context variable. In a thread that a body starts
without handing the context on, an inner tool begins all the same. The other way
round, a task that a body starts and that outlives it is refused every gated call
once that body's caller has left, unless it was started in a context of its own
(`asyncio.create_task(..., context=contextvars.Context())`).

**What this does not hold off.** Whatever cancels all tasks of the loop, as a second
Ctrl-C and the end of `asyncio.run` do, stops an async body before its limit, and
its outcome is unknown. A library that cancels on every turn of the loop, as anyio
does, keeps the processor busy while an action goes on. Where hanging up does not
wake the thread that asks the gate, the caller has control at once all the same, and
the thread ends with the client's timeout; 32 such threads make a later call wait. A
client class that is not built on `Client` is not hung up on.

**What a grant does not say (2026-12-27).** An `ACHIEVED` says that the action
was authorized. It does not say that it ran: the tool can raise or be
cancelled, and the answer to the declaration can be lost. The key stays
reserved then, so a retry is refused. It covers the arguments that the body is
given, for one call. What the body makes of them, or repeats inside, the plane does
not see.

**Coded tools of neuro-san (`neuro_san_adapter.py`, 2026-12-30).** `gate_tool`
refuses the tools that neuro-san makes itself (above). A coded tool, whose code is its
author's, can ask the gate from inside. `gate_coded_tool(tool, client, **options)` makes
a class that a network names as a tool's `class`. `tool` is a LangChain tool as
`gate_tool` takes it, and the options are those of `gate_tool` without `run_id`. The
module imports `neuro_san.interfaces.coded_tool` and nothing else of neuro-san's. It is
a second exception to the stdlib-only rule, optional as the first: its tests skip
visibly without neuro-san. They were run with 0.7.32.

neuro-san makes an object of the class for each call. The object takes the run from the
caller, `sly_data["operation_id"]`, gates the tool with `gate_tool` under that run, and
calls it. What is said above of a gated LangChain tool that is called from an event loop
holds for it, a caller that leaves included: neuro-san's own time limit for an agent is
one. Beside that:

- **The arguments are the ones after the network's.** A network can fix arguments, and
  they replace the model's, in a nested object entry by entry. That is done before the
  object is called. So the key, the text for the scorer and the action hold the fixed
  ones. For an argument that the network offers and neither requires nor fixes, and that
  the model leaves out, neuro-san gives `None`, also where the network's `parameters`
  name a `default`. A schema that does not take `None` there refuses the call.
- **The caller's id is the run.** When a model fails, neuro-san starts its agent again,
  and the same call comes a second time. Under the same id it is the same action and is
  refused, also where an agent above was started again. A new id is a new action. The id
  is a text of printable characters, is not blank and has no `:`, which parts the key. It
  is taken as it stands: two callers that send the same id with the same arguments ask for
  one action, and the second is refused. neuro-san keeps `sly_data` out of its chat, but
  this id is a part of the key, and the feed shows keys to whoever reads it (§2.1).
  Without such an id nothing is declared, nothing runs, and the model is told why.
- **The schema tells the tool's arguments from the others.** neuro-san adds arguments of
  its own. The object hands on what stands under the name or an alias of one of the
  schema's fields, and drops the rest. So what the tool does not have reaches no key, no
  scorer and no action, whether the schema forbids, ignores or allows more. It is
  dropped without a word, since a name that the network misspells cannot be told from
  one of neuro-san's: the model's value then runs, and is keyed and handed over as what
  it is. That goes for the arguments; what stands inside one is up to the schema. A name
  that only a validator of the schema reads is dropped too. Where the model and the
  network give one argument under two of its names, the schema decides which holds.
- **An argument named `origin` or `origin_str`, by an alias too, is refused when the
  class is made.** neuro-san fills these in where a call leaves them out, and with
  another number after a restart: one action would have two keys. What else it adds are
  objects, which no key can hold. Where one of those stands in for an argument of its
  name and JSON would have to hold it, the call is refused before any declaration.
- **The arguments are copied.** The calls of one request share what the network fixes. An
  action that changed it would change the next call, and its key.
- **There is no second way in.** neuro-san calls `invoke` where `async_invoke` raises
  `NotImplementedError`. The object's `invoke` runs nothing and raises, and that error,
  the action's own included, leaves the object as a `RuntimeError`.
- **What the model is told.** neuro-san gives it the text of the error. A refusal's text
  has the class, the reason and what may be tried again, and no argument. Where the
  arguments do not fit the schema, it names the arguments and the kinds of the errors
  and not the values, since the model may not know what the network fixed. The same
  words come where the action itself raises an error of pydantic's, unless the tool
  handles it (LangChain's `handle_validation_error`): then the model gets what the tool
  makes of it. Where the model leaves out an argument that the network's `parameters`
  require, or gives one of another type, neuro-san refuses before it calls the object,
  and quotes what the model sent. It does not look at a `maximum` or an `enum` there:
  such a limit belongs in the tool's schema or in a rule. A validator of the schema that
  raises an error which is not pydantic's, such as a `KeyError`, goes through with its
  text.
- **Refused when the class is made:** all that `gate_tool` refuses at wrapping, what is
  no LangChain tool, a coded tool included, and `run_id` as an option. A subclass that
  has an `async_invoke` or an `invoke` of its own is refused when it is made, since it
  would go round the gate. That is for a slip: a class that is meant to go round it, by
  an `__init__` for one, can.

**What this does not hold off.** The first two are **FAIL-OPEN**: one action can run twice.

- A model that words its call otherwise after a restart makes a second action.
- A tool in the same network can write another id into `sly_data`. The call after that is
  a new action.
- A tool that does not use the module is not gated, and a network can name such a tool.
- Two equal calls in one request are one action: the second is refused. So it is where
  they go through two tools of the network that name one class: the key has the name of
  the LangChain tool, and not the network's.
- The id stops at the border of another network, unless the calling network lets it
  through (`allow.to_downstream.sly_data`). Without it the call there is refused.
- The action is given its arguments and not `sly_data`. What it takes from elsewhere is in
  no key, and no rule sees it.

**Regulatory-reporting adapter (2026-08-21).** `declarant/pydeclarant/reporting_adapter.py`
gates an agent's regulatory-report SUBMISSIONS. It is stdlib-only (no
dependency exception) and reuses the framework-adapter refusal core
(`gating.py`): execution — the caller's `submit()` — happens ONLY on a fresh
synchronous `Proceed`; every other outcome raises `IntentRefused` with the
submit callable never invoked. The plane stays PAYLOAD-BLIND: the adapter
keys a report's regulatory IDENTITY, never its content, because the
duplicate class it exists to refuse is "the same logical report submitted
again with different bytes" (a second valuation for one UTI and date). A
`ReportIdentity` carries `reporting_entity`, `uti`, `action_type`,
`rule_set`, `on_behalf_of` (always keyed; `""` when self-reporting) and the
discriminators `as_of`, `event_ref`, `prior_ref`. The action-type table is
a CLOSED SET and fixes which discriminator each type keys on:

| `action_type` | Keys on (beyond the five base fields) | Meaning (EMIR-Refit-shaped; VERIFY against the current ESMA validation rules before any production claim) |
|---|---|---|
| `NEWT` | — | new trade: one per UTI |
| `MODI` | `event_ref` | modification, by the firm's stable lifecycle-event id |
| `CORR` | `event_ref`, `prior_ref` | correction of a prior submission |
| `EROR` | `prior_ref` | erasure of a prior submission |
| `REVI` | `event_ref` | revival |
| `TERM` | `event_ref` | early termination |
| `VALU`, `COLU`, `POSC`, `MARU` | `as_of` (ISO date) | daily valuation / collateral / position / margin updates: one per UTI per day |

Canonical bytes are sorted-key compact JSON over EXACTLY the keyed fields;
the key is `derive_key(scope, run_id, "report-submit", canonical)`, and every
call declares under its OWN FRESH intent — episode seed = that key plus a
per-invocation nonce, never the bare key — so two submissions of one identity
share the key and never a seed (the framework-adapter rule, unchanged here). A
discriminator the action type does not key on that is NON-EMPTY is REFUSED
(`ReportUnkeyable`) before any declaration — dropping it silently would let
two spellings of one report fork, and keying it would let one report key
twice. Identity string fields are keyed VERBATIM: the module does not
normalize them on the caller's behalf, so a value must arrive already in
the form that belongs in the key. A field with leading or trailing
whitespace, or not in Unicode NFC form, is refused (`ReportUnkeyable`)
before any declaration, because either would derive a different key from a
spelling a real system treats as the same identifier -- a fork, and a fork
is fail-OPEN. An unknown action type, an empty base field, a missing required
discriminator, or a non-ISO `as_of` is likewise refused before declaring.
`rule_set` is keyed ON PURPOSE: a re-report under a new validation rule set
is a new action (the Refit go-live precedent), never a duplicate.
`intent_spec_hash` may be a per-action-type MAPPING, so an erasure declares
under a spec whose `human_judgment` list is non-empty and the GATE refuses
it `unevaluable:human-judgment:<name>` (§3.3) — approval is the plane's
attestation mechanism, not adapter code. `gate_batch` runs records
INDEPENDENTLY and promises NO batch atomicity (a file with per-record
ACK/NACK is neither ACHIEVED nor REFUSED as a whole; a batch terminal would
be an amendment here first). `reconcile(achieved_records, submissions)`
recomputes every logged submission's key and reports the bijection against
ACHIEVED records: a key with two log entries is the defect class this
adapter prevents; a key with two ACHIEVED records is the gate's invariant
broken and belongs to the verifier. Recorded limits: one reporting entity
per declaration (no multi-party terminal); no Go twin (adapters are
Python-only by precedent); the content of what was submitted is evidenced
by the firm's log, bound to the feed by key, never by the plane (what a hand-over adds
stands below).

**RECORDED RESIDUAL -- letter case is NOT normalized, and that is an
operator ruling, not an oversight.** Two spellings of one identifier that
differ only in case (an LEI or a UTI in upper vs. lower case, for example)
derive two DIFFERENT keys today, and both can execute: this is a real fork
the whitespace/NFC refusals above do not close. It is left open on purpose.
Case-folding in this module would merge two identifiers a scheme might
legitimately treat as distinct, and a merge here is fail-CLOSED in the
worst possible way -- reservations never expire, so a false-match merge
bricks a legitimate report forever, with no retry that can ever get through
again. Whether case is significant for a given identity scheme is a
domain-policy question the operator must rule on; it is not this library's
call to make. Until that ruling lands, the caller MUST normalize case
upstream, before constructing a `ReportIdentity`.

**Handing a report on (2026-12-30).** `gate_submission` takes `content`, the report's
bytes, and `hand_over`, the function of the LangChain adapter's hand-over (above). Both or
neither: `TypeError`. With them it writes one text for each call:

```
{"identity":<the canonical identity, from which the key is made>,"salt":"<32 random bytes, 64 hex digits>"}
<the content, byte for byte>
```

The first line holds no line break, so the first one ends it. The declaration's seed is
the text's SHA-256, and `hand_over(intent_id, text)` is called before the declaration
(§2.4). If it raises, nothing is declared, and the refusal is `NOT_HANDED_OVER`. The rule
code can read the text (§8). Then `submit(content)` is called on a grant, with the same bytes.
No key changes. A second content for a report that was granted is refused, by a rule or
else as a repeat.

`submit` is looked at before anything is declared. It has to have exactly one parameter
by position without a default, and nothing else that has to be given; an async function,
a generator, and one whose signature cannot be read are refused (`TypeError`). A
`submit` for a call without a hand-over takes no argument: it would fail after the
grant, with the key used and nothing sent. And `lambda r=report: send(r)`, the usual
form in a loop, would take the content in place of its `r`. What cannot be seen
beforehand is a plain function around an async one or a generator. Where `submit` gives
back something to await or a generator, `TypeError` says so after the grant: the key is
used, and nothing may have been sent. Without a hand-over it is given back as the
result, as before. What a decorator with `functools.wraps` shows is the innermost
function's. That one and the one that is called both have to take the content; one
between them is not looked at.

`gate_batch` takes `hand_over` too, and then each item is `(identity, submit, content)`.
The `submit` and the content of all items are looked at before the first is declared.
Each has an outcome of its own, and each that has a key a text of its own. An error out
of `submit` that is not a refusal itself, such as that `TypeError`, ends the batch, as
it does without a hand-over: the items after it are not declared. `gate_cdm_event` takes
`hand_over` alone: its content is the step, written as compact JSON from the copy that
it takes first, before a `qualifier` is called. A step that JSON does not write and read
back the same is `ReportUnkeyable` there: a `Decimal`, a date, a NaN, a tuple, a key
that is no text. `submit` is called with the step's bytes. A text that was not handed
over comes back as a rejected step, like a refusal of the gate's, though nothing was
declared: the caller has one way to see that a report was not allowed and can be tried
again. Where the rule should read the finished message and not the step that it is made
from, take the identity from the step with `identity_from_workflow_step` and call
`gate_submission`.

What this shows, and what not:

- **The rule code can read what is submitted.** Whether it checks it is up to it and the
  policy. The gate does not know what `submit` sends: it is handed the bytes that were
  judged and can send others, and from a CDM step another message is made anyway.
- **Who keeps the text can show later from which text a grant's id was made,** and that the
  identity in it is the one in the key: both are recomputed from the text and the feed. It
  does not show that the service ever had it. An intent's id has 64 bits. To fit another
  text to a given id takes a stranger about 2^64 tries. The caller itself can prepare two
  texts with one id in about 2^32, hand over the one and declare the other. So this is no
  proof against the caller.
- **The service is not told the key.** That the identity in the text is the key's is this
  adapter's doing. A client of one's own can declare one report with a text about another;
  the rule compares the text with itself, and only the kept text and the feed show it.
- **The approval record shows the scorer's word alone.** `BOUND` has no digest here, and the
  verifiers say `grant:bound` (§9.1), with a hand-over and without. `scorer_says_given` (§2.3)
  says of each criterion whether the service gave the rule code a text. It does not say which:
  a caller's own code can hand over one report and declare another. The feed names each criterion and how
  it was answered, so who knows a limit learns on which side of it a value lies.

**CDM bridge (2026-08-21, dict-shaped).** `declarant/pydeclarant/cdm_adapter.py`
reads a `WorkflowStep` of the FINOS Common Domain Model, as CDM 7.1.0's JSON
writes it, into the reporting adapter's `ReportIdentity`, and answers with a step
modeled on CDM's, as plain dicts: it imports no CDM package. `identity_from_workflow_step`
reads the UTI from `businessEvent.after[].trade.tradeIdentifier[]` (or the
`proposedEvent` path) where `identifierType == "UniqueTransactionIdentifier"`,
the `event_ref` from the step's `eventIdentifier`,
the `prior_ref` from `previousWorkflowStep`'s event identifier, and the
action type from `action` by a DEFAULT mapping (`New` to `NEWT`, `Correct`
to `CORR`, `Cancel` to `EROR`) that the caller overrides with an explicit
`action_type`, because CDM's `ActionEnum` is a message-level action and the
regulatory action types are not the same vocabulary. A step with no UTI, an
ambiguous one (two different UTIs), no `eventIdentifier`, an unknown CDM
action with no explicit override, an explicit `action_type` override that is
not in the closed table, or a step missing the discriminator its resolved
action type keys on -- a `Correct` or `Cancel` step with no
`previousWorkflowStep`, or a daily type (`VALU`/`COLU`/`POSC`/`MARU`) whose
event carries no `eventDate` -- is `ReportUnkeyable` -- refused, never
guessed. The bridge refuses a step it cannot key rather than build an
identity the reporting adapter would only refuse later; its message names
the missing CDM field (`previousWorkflowStep`, `eventDate`), never the
reporting adapter's field name (`prior_ref`, `as_of`).

**What a refusal says of a field that is written wrongly (2026-12-30).** Its
name and what is wrong with it, and not what stands there: an identifier, a
list of them, the previous step, the action, and an `eventDate` that is no
date where the type is keyed on it. Before, the message repeated it, the whole
previous step too, and took it into every log that the error reached. Still in
a message are two different identifiers, a declared intent beside what the
instruction qualifies as, and what the caller gives beside the step
(`action_type`, `timestamp_utc`, and the types in an `intent_spec_hash` that has
none for this one). Who calls `identity_from_workflow_step` and `gate_submission`
themselves still gets the reporting adapter's words for an `eventDate` that is no
date, and they repeat it.

**How the bridge reads an identifier (2026-12-28).** CDM's JSON writes a field
that can carry a scheme as an object, `{"@scheme": ..., "@data": ...}`. The
bridge reads the text in `@data`, or a plain string, and refuses anything else
(`ReportUnkeyable`), a number and a Python date included. It reads so the UTIs,
the event's own identifier, and the previous step's identifier and the event
date where the report's type is keyed on them. Of the UTIs in the trade states
it reads, one that has no text is refused beside one that has. CDM's mapping
from FpML can put a report tracking number in the same trade identifier as the
UTI: such a step is refused as two different UTIs, and the caller gives the UTI
alone. Before, the bridge took the whole object for text, so the key held the
scheme and the order of the members. A system that wrote a trade the same way
each time was refused the second time; one trade written in two ways made two
keys, and its report could be submitted twice.

**Several event identifiers.** CDM allows several, in any order: one from each
party, or one that names something else (one of CDM's own samples holds a
compression's beside the event's). The bridge took the first, so another order
made another key, and the report could be submitted twice. It does not choose
between them now: where the type is keyed on the event's identifier (`MODI`,
`REVI`, `TERM`, `CORR`) or on the previous step's (`CORR`, `EROR`), two
different ones are refused, and so is one that cannot be read beside one that
can. The caller gives the step with the one that the firm keys on. The same
text twice is one. Other types take a step with several, and read the first
alone.

**Upgrading.** The key of every step that writes its identifiers as objects
changed with this. A report declared before an upgrade across this change and
tried again after it is a new action, and can be submitted twice, and
`reconcile` does not match the old key with the new. A step of plain strings
with several event identifiers, or with a second text beside the UTI, was keyed
on the first and is refused now: for a report already declared, give the one
that stood first. Establish what became of the open reports first.

**What the key of a CDM step leaves out.** The scheme, the issuer and the
version of an identifier are not in the key: two that differ only there make
one, and the second report is refused. So a second correction that CDM marks by
a raised version alone is refused. A trade state that holds no identifier typed
as a UTI is passed over beside one that does, and one that stands elsewhere, as
in `businessEvent.instruction`, is not read. An identifier with white space at
either end is refused where it is part of the key, as a plain string is; one of
CDM's own samples has a line break in its UTI. CDM's JSON can write
`previousWorkflowStep` as a reference, `{"@ref": ...}`, which holds no
identifier, so a correction or a cancellation written so is refused.

**Another text for the same thing still makes another key.** The bridge
compares texts. Two steps are one report only where the UTI, and whatever else
the type is keyed on, are the same text. The same thing under another text is a
new action, and its report can be submitted twice. The cases found, the
likeliest first:

- A message sent again under a new identifier. CDM's mapping from FpML makes
  the message's identifier the first event identifier, so a retry with a new
  one is a new `MODI`, `REVI`, `TERM` or `CORR`.
- A UTI written whole in the identifier (say, issuer `ISSUER1`, identifier
  `ISSUER1T1`) or split, with its first part in the issuer alone (identifier
  `T1`). CDM's own samples write both, and the bridge does not read the issuer.
- Each party's own event identifier, given alone, for the same types; and the
  previous step's, for `CORR` and `EROR`.
- An event date that differs by the time zone it was taken in, for the daily
  types.
- A UTI that changes between a proposal and its acceptance.

The list is not complete. A firm settles what stands in these fields before the
bridge.

**What comes back (2026-12-28).** `workflow_step_for` answers the step that
came in with a step of its own. It carries what came in and does not rebuild
it:

| The step came in with | Granted | Refused |
|---|---|---|
| `proposedEvent` | `businessEvent` with the proposal's fields, and no `after` | `proposedEvent` as it came |
| `businessEvent` | `businessEvent` as it came | `proposedEvent` with the event's fields, but not `after` and `eventQualifier`, which a proposal cannot have |

In each case `previousWorkflowStep` is the step that came in, whole. CDM's JSON
can write that field as a reference into a list of steps; the bridge returns
one step alone, where a reference would point at nothing. The `eventIdentifier`
is the idempotency KEY, with the reporting entity as its `issuer`, so a CDM
consumer can recompute the plane's record by key. A refusal is `rejected`, with
`workflowStatus` `Rejected` and the class and reason in `workflowState`'s
`comment`. The `action` is the one of the report's type, and the time is the
caller's `timestamp_utc`.

Only the fields that both sides have in CDM cross over; an object's own `meta`
does not, since the key in it is another object's. No trade is moved from
before the event to after it, or back: the bridge does not compute what an
event does. So the step that comes back for a granted proposal has no trade
after the event, and the bridge cannot read it in its turn.

**What the returned step needs is asked before anything is declared:** one
event, and not two (CDM's third kind, an event of a position, counts, and an
empty one is none); an `eventDate` in it, whatever the report's type is keyed
on; and a `timestamp_utc` with a zone, as `2026-08-21T09:00:00Z`, or with
`+02:00` in place of `Z` (seconds may be left out, and a fraction of them has
nine digits at most). CDM lets a proposal go without a date, and a
`BusinessEvent` not. The date has to be there and is carried as it came: where
the key does not hold it, it is not read. Nothing else is asked for, since a
report should not stop over a field that the gate never reads. Both possible
answers are made before the declaration, so that nothing is left to go wrong
once the submission has run.

**What it meets.** What the bridge writes itself has the fields, the counts and
the kinds of CDM 7.1.0's types, and meets four of their conditions: one issuer
for an identifier, one event for a step, no business event in a rejected step,
and a date for a business event. The tests hold it to
`declarant/testdata/cdm-types.json`, a table of names and numbers that
`scripts/cdm_types.py` makes from the model's own files. What the bridge copies
is as complete as what came in, and is not checked. No step has been run
against CDM's own types (below).

**Before 2026-12-28** the bridge built its step from the parts of the key:
identifiers as plain text and without an issuer, a trade without its date, and,
for the six types that are not keyed on a date, the day of the submission as
the event's date. Whoever took a refusal from `messageInformation.messageId`
finds it in `workflowState.comment`, and an identifier's text in its `@data`.
`unit-record explain` (§2.6) reads both forms. `workflow_step_for` takes the
step that came in as `step=`, and no `previous_event_ref`. This change left the
keys as they were; the reading of identifiers, of the same date, changed some
(above). What was taken and is refused now, before anything is declared: a step
without an `eventDate`, a step with two events, a time with no zone or in
another form (`20260821T090000Z`, `+02`), a time that is none
(`2026-02-30T09:00:00Z`, `23:59:60`, a zone of `+18:30`), and a step that
Python cannot copy, such as one nested some hundred deep, which raises Python's
own error.

`workflow_step_for` refuses (`ReportUnkeyable`) an `identity.action_type`
outside the CDM action mapping rather than raising a bare `KeyError`.
`gate_cdm_event` closes the loop: CDM step in, gated submission, a step out. It
reads the identity from a copy that it takes first, so a `submit` or a
`qualifier` that changes the step changes nothing that is declared or comes
back; gates the caller's `submit()` exactly as `gate_submission` does; and
returns the outcome as such a step. What `submit()` raises passes through, an
`IntentRefused` of its own too: until 2026-12-28 that one came back as a
rejected step, though the gate had granted. Both
functions accept `rule_artifact_hash: str = ""` (2026-11-03): a non-empty
value rides the declaration as the §2.4 passthrough (omitted from the wire
when empty) and neither adapter reads it -- the citation is the caller's,
the verification is the scorer's (§8), and the record is the plane's. Gate
refusals are RETURNED as steps, never raised -- the refusal step IS the
record a CDM consumer stores, carrying the SAME `eventIdentifier` (the key)
an ACHIEVED step for that identity would, so a consumer can correlate the
two. Refusals before the declaration still raise, a step that cannot be keyed `ReportUnkeyable`, because there is
no record to emit when nothing was ever declared (a text that was not handed over is the
one exception, above) -- this includes an optional
caller-supplied `qualifier(step) -> event name | None`: a CDM desk passes its
own `Qualify_*` dispatch, and when the step's declared `intent` does not
equal what the instruction QUALIFIES as (or the instruction qualifies as
nothing), the agent said one thing and proposed another and nothing is
declared. The qualifier hook is compared only as a string, keeping this
module free of any CDM dependency.

The `finos-cdm` package is a TEST-TIME ORACLE ONLY, and as of 2026-08-21
(7.1.0), re-measured 2026-11-03 (7.9.0), it cannot serve even that role:
`test_cdm_adapter.py` validates the emitted
shape with `WorkflowStep.model_validate` and SKIPS VISIBLY, because 7.1.0
cannot construct a `WorkflowStep` carrying a populated `eventIdentifier` --
`model_validate` refuses it ("Input should be None") since the lazily
bundled `Identifier` type resolves to `None`. That was measured on BOTH
Linux (Python 3.12.3) and Windows (Python 3.14.2) with byte-identical
exception text, so it is a property of the distribution, not a platform
artifact, and the oracle lane stays skipped until an upstream release fixes
it. A skipped oracle is never a green one: until then the bridge's emitted
shape is asserted against this section and the table above, never against CDM's own types.
Recorded limit: CDM's `proposedEvent`/`businessEvent` are being consolidated
upstream; the mapping is one function per direction so a re-map is one edit.
The 2026-11-03 re-measurement localised the cause: the Python generator
emits `None` placeholders for lazily bundled nested types, so `Identifier`
inside `WorkflowStep.eventIdentifier` stays `None` at validation; 7.9.0 also
makes `timestamp` required. The fix belongs upstream in the generator, not
in this bridge.

---

## §3 Lifecycle & cause classes

### §3.1 States and transitions

```go
package lifecycle // core/internal/lifecycle

type State string

const (
	Declared         State = "DECLARED"
	Resolving        State = "RESOLVING"
	Active           State = "ACTIVE"
	Verifying        State = "VERIFYING"
	Achieved         State = "ACHIEVED"
	Failed           State = "FAILED"
	FailedAtDispatch State = "FAILED_AT_DISPATCH"
	ShadowRecorded   State = "SHADOW_RECORDED" // governance decision Proposed, not ratified (2026-08-04 canon bump)
)

// IsTerminal reports whether s is one of ACHIEVED, FAILED, FAILED_AT_DISPATCH,
// SHADOW_RECORDED.
func (s State) IsTerminal() bool

// IsValidTransition reports whether from->to is permitted by the lifecycle graph.
//
// Permitted edges (and ONLY these):
//   DECLARED  -> RESOLVING
//   RESOLVING -> ACTIVE, FAILED
//   ACTIVE    -> VERIFYING, FAILED
//   VERIFYING -> ACHIEVED, FAILED, FAILED_AT_DISPATCH, SHADOW_RECORDED
// Terminal states have no outgoing edges.
// FAILED_AT_DISPATCH is reachable ONLY from VERIFYING (table-enforced); the gate
// further restricts it to the dispatch-edge path (code-enforced).
func IsValidTransition(from, to State) bool
```

The transition table is used purely for membership lookups, so its
map-iteration order never reaches the event log.

### §3.2 Terminals

`ACHIEVED`, `FAILED`, `FAILED_AT_DISPATCH`, `SHADOW_RECORDED`.
**`FAILED_AT_DISPATCH` ⟹ no settlement event, every time** — no `ACHIEVED`
record exists in the feed, so no consumer ever settles.

**`SHADOW_RECORDED`** (its recording governance decision is Proposed, not
ratified) is the terminal of a
shadow-posture intent: fully scored — declaration AND dispatch-edge recheck —
then durably recorded with the four trace fields, and **NOT authorized**: no
`ACHIEVED` event, no idempotency-key reservation, no consumer ever settles.
Enforcement posture lives INSIDE the signed payload (`enforcement_posture`);
promotion shadow→enforce is a NEW attestation with a NEW hash — an authority
act, never a config toggle (config-toggled shadow remains forbidden, R3).

Refusals that occur before any lifecycle transition (absent key, thin spec)
carry terminal `FAILED` in the `Result` without logging a `FAILED` transition
event: `DECLARED -> FAILED` is not a lifecycle edge, and those paths append
`UNEVALUABLE` only.

### §3.3 FAILED_AT_DISPATCH cause classes

`FAILED_AT_DISPATCH` names **where the error entered** — the dispatch edge — via
a **closed set** of reason cause classes:

| Cause class | Meaning | Status |
|---|---|---|
| `volatile-recheck:<name>` | volatile fact drifted between scoring and dispatch | built |
| `idempotency-collision` | key already reserved (near-duplicate) | built |
| `revoked:<ref>` | the pinned spec was revoked between verification and dispatch, or a file at a tombstone's name cannot be read (`unreadable-tombstone`, §2.6) | **ACTIVATED 2026-08-04** — the gate re-consults the revocation signal (the spec store's verified tombstones, and files at their names that cannot be read) at the dispatch edge (`gate.go` step 4a2, `TestRevokedBetweenVerifyAndDispatch`). The key is NOT reserved on this path. When the gate is built without a revocation checker, no signal reaches it — signal absence is not non-revocation being proven |

Revocation observed at the edge IS a volatile-fact drift, routed exactly as
the reserved row recorded. **Adding any other cause class means amending this
table first.**

**Declaration-side refusal causes** (terminal `FAILED`, closed set; the first
four append `UNEVALUABLE` only, before any lifecycle transition):

| Cause | Meaning |
|---|---|
| `unevaluable:absent-key` | no idempotency key |
| `unevaluable:unattested-spec` | no VERIFIED spec for the claimed hash — not in the store, no pinned+verified wire envelope, a payload that §2.6 refuses for its form (the server's own log then says why), or a unit specification with no honored record that lists it (§2.6). Criteria that did not survive signature verification + content-address equality never reach the scorer |
| `unevaluable:invalid-posture` | the attested payload's `enforcement_posture` is neither `enforce` nor `shadow` — the zero value never silently becomes enforce |
| `unevaluable:human-judgment:<name>` | the attested payload carries an unresolved deliberately-unquantified obligation; abstention is the plane working (P6) |
| `unevaluable:empty-criteria`, `unevaluable:invalid-volatility:<name>` | thin-spec defense (§4.2 step 1b) — attestation does not launder vacuity |
| `revoked:<ref>` | a verified tombstone existed at declaration (resolver or live checker) and the ref names it, or a file at a tombstone's name could not be read (`unreadable-tombstone`, §2.6); a blank ref is read as `no-reason-given`. Ordering: a revoked resolution WINS over unattested — collapsing it into `unevaluable:unattested-spec` would erase a fact the feed exists to witness (`TestRevokedResolutionWinsOverUnattested`) |

---

## §4 Gate algorithm

### §4.1 Types

```go
package gate // core/internal/gate

import (
	"context"

	"github.com/hossainpazooki/intent-plane/core/internal/audit"
	"github.com/hossainpazooki/intent-plane/core/internal/durable"
	"github.com/hossainpazooki/intent-plane/core/internal/idempotency"
	"github.com/hossainpazooki/intent-plane/core/internal/intent"
	"github.com/hossainpazooki/intent-plane/core/internal/lifecycle"
	"github.com/hossainpazooki/intent-plane/core/internal/scoring"
	"github.com/hossainpazooki/intent-plane/plane" // plane.Binding, for the text of BOUND
	// NOTE: core/internal/adapter is NOT imported here (emit-and-observe).
)

// Result is the terminal outcome of one authorization. There is no Settlement
// field: the gate emits and stops; a downstream consumer settles from the feed.
// Events + TrajectoryHash are the per-intent log (no GlobalSeq) and are
// byte-identical across replay.
type Result struct {
	Terminal       lifecycle.State // ACHIEVED | FAILED | FAILED_AT_DISPATCH
	Reason         string          // failed criterion names / "unevaluable:<crit>" / "idempotency-collision" / ""
	Events         []audit.Event   // per-intent append-only log
	TrajectoryHash string          // per-intent hash over Events
	AchievedSeq    int             // GlobalSeq of the emitted ACHIEVED record; 0 if not ACHIEVED
}

// Gate authorizes intents against the scorer, the durable feed, and the
// idempotency store. It holds NO settlement dependency.
// A Gate stamps scorer_id on each SCORED and RECHECK record from the word that the score came
// with (§2.3), so the two cannot differ.
type Gate struct{ /* unexported: scorer scoring.Scorer; feed *durable.Store; store *idempotency.Store */ }

// New constructs a Gate over the scorer, the (shared, durable) feed, and the
// (shared, durable) idempotency store.
func New(s scoring.Scorer, feed *durable.Store, store *idempotency.Store) *Gate

// Authorize drives the full lifecycle deterministically and returns the terminal
// Result. Any feed.Append error aborts: the partial Result built so far is
// returned with a non-nil error, and no terminal guarantee is implied.
func (g *Gate) Authorize(ctx context.Context, i intent.Intent) (Result, error)
```

### §4.2 The algorithm

Every step appends to the in-memory per-intent log via `core/internal/audit`
**and** mirrors the event to the durable feed as a `durable.Record`
`{IntentID: i.ID(), IntentSeq: e.Seq, Type: e.Type, Detail: e.Detail}`,
preserving the per-intent `Seq` and `TrajectoryHash` exactly.

1. **DECLARED.** Append `DECLARED` with detail `i.ID()`. The feed refuses it for
   an id it already holds, and `Authorize` returns that error with nothing
   written (§2.2). If
   `i.IdempotencyKey == ""` ⟹ append `UNEVALUABLE` detail `absent-key`,
   terminal `FAILED`, reason `unevaluable:absent-key`, no settlement. Return.

   **1a2. Revocation-at-resolution.** `Resolution.RevokedRef != ""` (the
   resolver found a verified tombstone, or a file at a tombstone's name that it could
   not read, §2.6) ⟹ append `REVOKED` detail `<ref>`,
   terminal `FAILED`, reason `revoked:<ref>`. Revocation WINS over unattested
   (§3.3 ordering note).

   **1a3. Attestation defense.** `!Resolution.Attested` ⟹ append
   `UNEVALUABLE` detail `unattested-spec:<intent_spec_hash>`, terminal
   `FAILED`, reason `unevaluable:unattested-spec`. **The scorer is never
   consulted:** criteria that did not arrive through §2.6 resolution do not
   exist as far as scoring is concerned (P1's fail-closed floor).

   **1a3b. Revocation at declaration (live checker).** The gate's
   `RevocationChecker` (the spec store) answers ⟹ append `REVOKED`, terminal
   `FAILED`, reason `revoked:<ref>`.

   **1a4. Posture defense.** `Spec.Posture` neither `enforce` nor `shadow`
   (including the zero value) ⟹ append `UNEVALUABLE` detail
   `invalid-posture:<raw>`, terminal `FAILED`, reason
   `unevaluable:invalid-posture`. A posture default would be a config toggle
   wearing a trench coat.

   **1a5. Human-judgment defense.** `len(Spec.HumanJudgment) > 0` ⟹ append
   `UNEVALUABLE` detail `human-judgment:<first>`, terminal `FAILED`, reason
   `unevaluable:human-judgment:<first>`. Abstention as a success state (P6).

   **1b. Thin-spec defense.** After the resolution defenses, before any
   lifecycle transition or scoring. These checks apply to the RESOLVED payload
   (the pinned property is *a resolved spec with zero criteria never
   reaches ACHIEVED, regardless of where resolution happens*) — attestation
   does not launder vacuity.

   - **Empty criteria** (`len(Spec.Criteria) == 0`, nil and empty alike): append
     `UNEVALUABLE` with detail `empty-criteria:<intent_spec_hash>` (the refusal
     record witnesses WHICH claimed spec was thin; a blank hash yields the bare
     `empty-criteria:`), terminal `FAILED`, reason
     `unevaluable:empty-criteria`. **The scorer is never consulted.**
   - **Unknown volatility** (neither `stable` nor `volatile`, including blank /
     field omitted): append `UNEVALUABLE` with detail
     `invalid-volatility:<name>:<raw>`, terminal `FAILED`, reason
     `unevaluable:invalid-volatility:<name>`. This closes the stale-pass hole
     where a typo'd `volatile` silently became stable and skipped the
     dispatch-edge re-verify. **Behavior change on the wire:** a criterion with
     omitted/blank volatility previously scored as stable; it now refuses.

2. **`DECLARED -> RESOLVING -> ACTIVE -> VERIFYING`**, each a logged,
   `IsValidTransition`-checked transition (event type = the destination state).

3. **Declaration scoring.** For EACH criterion (stable AND volatile) in **slice
   order** (never map order), consult `scorer.Score(.., Declaration)` and append
   `SCORED` with detail `<name>:<score>`. Keep the word that came with the score.
   - On `Unevaluable` (or any out-of-domain score, §4.3): append `UNEVALUABLE`
     detail `<name>`, transition to `FAILED`, reason `unevaluable:<name>`, no
     settlement. Return. (Fail-closed; never a pass.)
   - On `Fail`: collect the name. After all criteria, if any failed: transition
     to `FAILED`, reason = the joined failed names (comma-separated), no
     settlement. Return.

4. **Dispatch edge** (only if all criteria passed at declaration):
   1. For each **VOLATILE** criterion ONLY, consult
      `scorer.Score(.., Dispatch)` and append `RECHECK` detail
      `<name>:<score>`. Keep its word too. Any score that is not exactly `Pass` ⟹ transition to
      `FAILED_AT_DISPATCH`, reason `volatile-recheck:<name>`, no settlement.
      Return. (`Unevaluable` additionally appends a distinct `UNEVALUABLE`
      event before the terminal transition. **Stable criteria are NOT
      re-scored.**)
   2. **Revocation re-check (4a2).** Re-consult the `RevocationChecker` at the
      last moment before the consequence: a verified tombstone, or a file at a
      tombstone's name that cannot be read (§2.6) ⟹ append
      `REVOKED`, transition to `FAILED_AT_DISPATCH`, reason `revoked:<ref>`,
      no settlement, **key NOT reserved** (re-declaring after a fresh
      attestation is legitimate). This is the §3.3 reserved cause class,
      activated — the same last-moment discipline as volatile criteria,
      applied to authority itself.
   3. **Shadow posture (4a3).** `Spec.Posture == shadow` ⟹ append
      `SHADOW_RECORDED` (detail `i.ID()`), compute the TrajectoryHash
      INCLUDING it, `feed.Append` the SHADOW_RECORDED record carrying the four
      trace fields, terminal `SHADOW_RECORDED`, reason `""`. **No idempotency
      reservation, no ACHIEVED, nothing settles** — fully scored, durably
      recorded, not authorized (§3.2).
   4. **Idempotency reserve:** `store.Reserve(i.ID(), i.IdempotencyKey)`. On
      collision (`ok == false`) ⟹ transition to `FAILED_AT_DISPATCH`, reason
      `idempotency-collision`, no settlement. Return. On success append
      `IDEMPOTENCY_RESERVED` with detail = the key.
   5. **Binding:** append `BOUND` with the detail of §2.3, made from the
      intent's own specification hash, rule artifact hash and action digest,
      from the names and the trust root's digest that the resolution carried, and
      from the scorer's words of steps 3 and 4.

5. **Authorize — EMIT-ONLY.** Append the single `ACHIEVED` event in-memory
   (detail `i.ID()`), compute `th := log.TrajectoryHash()` (which INCLUDES the
   ACHIEVED event), then `feed.Append` the ACHIEVED `durable.Record` carrying
   the four trace fields `{IdempotencyKey, RuleArtifactHash, IntentSpecHash,
   TrajectoryHash: th}`. Set `Result.AchievedSeq` to that record's `GlobalSeq`.
   Terminal `ACHIEVED`, reason `""`. **The gate calls no adapter and settles
   nothing in-process.**

**Terminal-record hash commitment (every step above, uniformly):** whenever a
step emits the intent's FINAL record — the ACHIEVED or SHADOW_RECORDED record,
a `FAILED`/`FAILED_AT_DISPATCH` transition record, or the last
`UNEVALUABLE`/`REVOKED` record on a step-1 refusal path — the gate first
appends the event to the in-memory log, computes `log.TrajectoryHash()`
INCLUDING it, and stamps that hash on the mirrored `durable.Record`
(§2.3 refusal-hash commitment). Non-final records never carry the hash.

Event types appearing in the log: `DECLARED`, `RESOLVING`, `ACTIVE`,
`VERIFYING`, `SCORED`, `RECHECK`, `UNEVALUABLE`, `REVOKED`,
`IDEMPOTENCY_RESERVED`, `BOUND`, `ACHIEVED`, `FAILED`, `FAILED_AT_DISPATCH`,
`SHADOW_RECORDED`.

### §4.3 Out-of-domain scores fail closed

`scoring.Score` is an open `int`. The declaration switch treats anything that is
not exactly `Pass` or `Fail` as unevaluable — mirroring the dispatch edge's
exact-`Pass` check. Before this rule, a custom `Scorer` returning `Score(3)`
fell through as an implicit pass, yielding the self-contradictory log
`SCORED <name>:UNEVALUABLE` → `ACHIEVED`. Unreachable via any in-repo scorer;
closed anyway (pinned by `TestFailClosedOutOfDomainScore`, proven red-first).

---

## §5 Invariants

### §5.1 The eight invariants

1. **Single ACHIEVED authority.** The gate is the sole emitter of the `ACHIEVED`
   event; it is a single append-only event, fsynced to the durable feed before
   success. A consumer of the feed acts ONLY after observing it. The adapters of
   §2.7 act ONLY on the gate's own synchronous answer.
2. **Tri-state scoring, fail-closed, non-vacuously.** A criterion scores `Pass`,
   `Fail`, or `Unevaluable`. ANY `Fail` or `Unevaluable` ⟹ not authorized.
   `Unevaluable` is logged distinctly and MUST NEVER collapse into pass. In
   full:

   > Authorized ⟺ the criteria set is **non-empty**, every criterion is validly
   > shaped, and every criterion scores `Pass` (volatile ones again at the
   > dispatch edge). **"No criterion failed" is never satisfied by "no criterion
   > existed."**

   This wording supersedes any reading of "`allPassed` ⟺ every criterion
   `Pass`" that an empty set would satisfy. The scorer-side twin of this guard
   is `core/scorer/src/scorer/resolver.py`'s hashless-verify refusal
   (`all([]) is True` would be fail-open).
3. **Stable vs volatile.** Stable criteria scored once (at declaration).
   Volatile criteria scored at declaration AND re-verified at the dispatch edge
   by the SAME gate before authorizing. A volatile criterion that is not `Pass`
   at re-verify ⟹ `FAILED_AT_DISPATCH`, nothing dispatches.
4. **Idempotency by construction.** The key is required; an empty key ⟹ refuse
   at declaration (`FAILED`, unevaluable: absent key). The key is reserved at
   the dispatch edge; a near-duplicate (same key, different intent hash)
   collides and is refused ⟹ `FAILED_AT_DISPATCH`. At-most-once holds on the
   settlement log, and holds **across requests and across process restart**.
5. **`FAILED_AT_DISPATCH` ⟹ no settlement event**, every time. Reachable ONLY
   from `VERIFYING` via the dispatch-edge path (volatile re-check fail OR
   idempotency collision). Never any other way.
6. **Determinism / replay.** See §6.
7. **Thin-spec defense (step 1b).** Zero criteria ⟹ `FAILED`
   `unevaluable:empty-criteria` (the `UNEVALUABLE` detail binds the claimed spec
   hash); unknown volatility ⟹ `FAILED`
   `unevaluable:invalid-volatility:<name>`. Both refuse BEFORE any scoring; the
   scorer is never consulted. Out-of-domain `scoring.Score` values fail closed
   at declaration (§4.3).
8. **The boundary and the vocabulary are pinned mechanically.** The import
   adjacency and package set by `core/internal/contractcheck/boundary_test.go`
   (§7); the role vocabulary and retired proper noun by `vocab_test.go` (§1);
   core neutrality by `neutrality_test.go` (this invariant; the fixture
   exemption lives in §9). **Amend this document FIRST,
   then the pinned tables — never the reverse.**

**Honesty bounds on invariant 7.** Step 1b closes the *vacuous* case only: a
**thinned** set (three criteria where the source document requires five) is
structurally invisible gate-side and belongs to the artifact plane's
minimum-criteria/coverage invariant. The volatility check closes the *typo* case
only: a criterion semantically mislabeled stable is authoring/attestation
territory the string cannot reveal. Every gate-side `unevaluable:empty-criteria`
event is evidence a spec escaped compile that shouldn't have — a measurable
cross-repo signal.

### §5.2 Locked decisions and hard rules

- Code against THIS contract, NOT against other agents' files. Do not change any
  exported name, signature, or package path fixed here.
- stdlib only on the Go side; no new modules; **no network in any unit test**
  (`httptest` in Go, `TestClient` in Python).
- JSONL everywhere durable: one JSON object per line, `\n`-terminated.
- Single-process server; a mutex-guarded single writer per durable store; reads
  take the same lock. No sleeps to paper over a race.
- fsync after **every** durable append, before returning success.
- Full-scan recovery on `Open`; recovery never rewrites a line. The feed is not synced
  by it; `idempotency.jsonl` is, after the keys that it lacks were appended (§7.2).
- **All test IO under `t.TempDir()` (wired through `INTENT_DATA_DIR`). No test
  may write `./data` or any repo-relative path.** The `./data` default is for
  `main` only.
- Deterministic only: no wallclock, no unseeded `math/rand`, no map-iteration
  order in any log. `GlobalSeq` never enters the per-intent `TrajectoryHash`.
- Never weaken the closed result set; the default branch of every mapping is
  `Unevaluable`.
- Never weaken or skip an existing assertion — every invariant keeps the
  successor assertion in §5.3.
- The Python service never imports from the Go tree and vice versa — the wire
  fixtures (§9) are the ONLY shared surface.
- Implemented-vs-planned stays visible: `NullResolver` and `StaticFactSource`
  are labeled as such in `basis`; wheel-dependent tests skip loudly, never fake.
- Never run git.

### §5.3 Acceptance-assertion discipline

The gate acceptance suite (`core/internal/gate/acceptance_test.go`) uses
`scoring.FakeScorer`, `durable.Open(t.TempDir())`, `idempotency.NewStore()` (and
`idempotency.OpenStore(t.TempDir())` for the restart case). Because the gate no
longer settles in-process, every "no settlement" assertion is expressed against
the feed plus a **test-only feed consumer** — the successor to the in-process
adapter call:

```go
// feedConsumer drains ACHIEVED records from a durable feed past a cursor and calls
// OnAchieved on a ReferenceAdapter (recompute path), enforcing at-most-once via the
// adapter's key-idempotency PLUS its own cursor. Poll(feed) is safe to call
// repeatedly and after a feed reopen; it never double-settles a key.
type feedConsumer struct{ ref *adapter.ReferenceAdapter; cursor int; intents map[string]intent.Intent }
```

The consumer looks up the original `intent.Intent` by `record.IntentID` from the
map the test populated at submit time (it cannot invert `ID()` from the record),
advances its cursor to `max(GlobalSeq)` seen, and calls `ref.OnAchieved`.

| Invariant | The assertion that must exist |
|---|---|
| **(a) Determinism / replay** | Two Gates, **each with its own `durable.Open(t.TempDir())`** + own idempotency store, same intent ⟹ equal per-intent `Events` and `TrajectoryHash` (byte-identical; `GlobalSeq` explicitly excluded from the compare). The ACHIEVED record's `trajectory_hash` == `Result.TrajectoryHash`. A `feedConsumer` draining each independent feed calls `OnAchieved` exactly once per key and the resulting `SettlementEvent`s are byte-identical (payload determinism), proving the RECOMPUTE path ran rather than a re-read. |
| **(b) Fail-closed unevaluable + absent key** | For EACH criterion, `FakeScorer` `Unevaluable` at declaration ⟹ `FAILED`, never `ACHIEVED`, never a hang; the log contains `UNEVALUABLE`. Empty idempotency key ⟹ `FAILED` `unevaluable:absent-key`. No-settlement successor: `feed.Since(0,"ACHIEVED")` has zero records for that intent AND the consumer's `Settlement()` is empty. |
| **(c) Verification failure** | A criterion `Fail` at declaration ⟹ `FAILED` naming it; no ACHIEVED record in the feed for that intent; consumer ledger empty for its key. |
| **(d) Volatile re-verify** | Volatile criterion `Pass` at declaration, `Fail`/`Unevaluable` at dispatch ⟹ `FAILED_AT_DISPATCH`; a STABLE criterion is scored exactly once (no Dispatch call) and a VOLATILE one exactly twice (via `FakeScorer.Calls`). No-settlement successor as in (c). |
| **(e) Idempotency collision** | Two intents, same key, different `IntentSpecHash`, **SHARED** store ⟹ first `ACHIEVED`, second `FAILED_AT_DISPATCH` `idempotency-collision`. The feed has **exactly one** ACHIEVED record for the key; the consumer records **exactly one** settlement. **Restart clause:** `Close`+`OpenStore` the idempotency store from the same dir, submit a third intent with the same key ⟹ still `idempotency-collision`; reopen the feed, re-poll the consumer from cursor 0 ⟹ still one ACHIEVED, no new settlement (at-most-once **across process restart**). |
| **(f) Terminal separation** | For every `FAILED` / `FAILED_AT_DISPATCH` result, `feed.Since(0,"ACHIEVED")` contains **no** record for that intent (the feed is the successor to `Settlement == nil`). The ACHIEVED path has exactly one ACHIEVED record, ordered **after** the `RECHECK` record of the volatile criterion (asserted by `IntentSeq` / `GlobalSeq` order in `ByIntent`). |
| **(g) Thin-spec defense** | `TestFailClosedEmptyCriteria`, `TestFailClosedInvalidVolatility`, `TestFailClosedOutOfDomainScore` — with wire twins `TestEmptyCriteriaRefusedOverWire`, `TestInvalidVolatilityRefusedOverWire` in `core/cmd/server/main_test.go`. All demonstrated red against the pre-amendment gate, then green. |
| **(h) Scorer-identity witness + wire guards** | `TestDeterminismConditionalOnScores` asserts `scorer_id` POSITIVELY on every SCORED/RECHECK record ("forced"/"live") before its equality carve-out — deleting the stamping fails the suite (plant-proven in a temp copy, 2026-08-05; before this row the deletion left every gate green). The loud-400 wire guards are pinned by `TestOldWireShapeCriteria400`, `TestTopLevelCriteria400`, `TestForceScoresRefusedWithoutFlag` (incl. the empty-map form) in `core/cmd/server/wire_guard_test.go`. Discipline note: a new §2.3 wire field MUST land with its §5.3 row in the same amendment — this row exists because `scorer_id` initially did not. |

`core/cmd/server/main_test.go` drives the shared-store server via `httptest`,
using `t.Setenv("INTENT_DATA_DIR", t.TempDir())` and a boot helper that builds
the mux over stores opened in that temp dir (no `./data`, no bound port). It
covers: healthz; ACHIEVED (terminal + `achieved_seq >= 1` + the record appears
in `GET /v2/events?type=ACHIEVED`); FAILED_AT_DISPATCH (no `achieved_seq`, no
ACHIEVED record in the feed); cursor paging (`since` advances, `next_since`
correct); per-intent endpoint order; the **restart** case (reopen stores over
the same dir; at-most-once must hold); zero-config refusal (no `force_scores` +
unset `INTENT_SCORER_URL` ⟹ `FAILED`, reason `unevaluable:<first criterion>`);
and a live scorer (`INTENT_SCORER_URL` pointing at an `httptest` scorer ⟹ the
terminal follows the scorer's answers).

### §5.4 Load-bearing claims and their probes

Each claim is verified by re-running its probe, and each probe is proven
non-vacuous by mutating a COPY of the tree and watching it go red.

A date inside a row records when that row's observation was
first made, not a re-run.

| # | Claim | Probe |
|---|---|---|
| 1 | Feed durability/recovery: events survive process restart with `GlobalSeq` intact. | `go test ./core/internal/durable -run Recovery` — append N records across two intents, `Close`, `Open` same dir, assert `ByIntent`/`Since` return all N and `max(GlobalSeq)` is preserved; truncate the last line and assert everything before it still recovers. |
| 2 | `GlobalSeq` is globally monotonic with no reset or gap, across intents and across reopen. | `go test ./core/internal/durable -run GlobalSeq` — interleave appends from two intent IDs, assert `seq` strictly increases 1,2,3,…; `Close`, `Open`, append once more, assert it continues at `prevMax+1`. |
| 3 | Idempotency at-most-once holds ACROSS requests AND ACROSS process restart. | `go test ./core/internal/idempotency -run Restart` — `OpenStore`, `Reserve(k)==true`, `Close`, `OpenStore` same dir, `Reserve(k)==false`. Server probe: `POST /v2/intents` same key, reboot over the same `INTENT_DATA_DIR`, `POST` again ⟹ `FAILED_AT_DISPATCH` `idempotency-collision`. The store never writes outside `INTENT_DATA_DIR`, and no per-request store is constructed in `core/cmd/server/main.go`. Where a file is damaged or lost: claim 28. |
| 4 | Per-intent determinism is preserved and independent of `GlobalSeq`. | `go test ./core/internal/gate -run Determinism` — two Gates over separate temp feeds, same intent ⟹ equal `Events` + `TrajectoryHash`; the two runs' `GlobalSeq` values may differ while the hash does not. |
| 5 | Emit-and-observe: the gate never settles in-process, and settlement is at-most-once from the feed. | `grep -n "adapter" core/internal/gate/gate.go` returns **nothing** (no import, no `OnAchieved` call); exactly one ACHIEVED record per key in the feed; a `feedConsumer` that polls twice AND after a reopen records exactly one settlement per key. |
| 6 | Cursor reads are correct and ordered. | `go test ./core/cmd/server` — `GET /v2/events?since=N` returns exactly `GlobalSeq>N` ascending; `type=ACHIEVED` filters to ACHIEVED only; `next_since` equals the max returned; `GET /v2/intents/{id}/events` returns ascending `intent_seq` with the ACHIEVED record after its `RECHECK` record. |
| 7 | Client fail-closed, total: every row of the §2.4 client matrix yields `Unevaluable`. | The `httptest` table test. Mutant: default branch → `Pass`. |
| 8 | Service fail-closed, total: every row of the §2.4 service matrix yields `UNEVALUABLE`/4xx. | The pytest matrix. Mutant: unknown criterion → `PASS`. |
| 9 | Wire agreement: both sides accept every fixture with identical meaning. | The §9 tests green on both sides against the SAME fixture bytes. Mutant: rename one JSON key on one side. |
| 10 | Determinism conditional on scores: gate over `FakeScorer` vs gate over `HTTPScorer`+`httptest` returning the same scores, and for a grant the same words on the action's bytes under a trust root of the same bytes (§2.3, since 2026-12-31) ⟹ byte-identical `Events` and `TrajectoryHash`, and `basis` appears nowhere. A refusal and a shadow run have the same hash whatever the words are. A grant with forced scores and one with live scores differ, in `BOUND` and in the hash, and in no other event; in the feed `scorer_id` differs too, as it does for a refusal and a shadow run (§2.3). | For the two scorers `TestTheSameAnswersMakeTheSameRecord`, for forced and live scores `TestDeterminismConditionalOnScores`, and for a refusal and a shadow run `TestTheHashHoldsTheWordsAndTheTrustRootOfAGrantAlone` in `./core/internal/gate`. Mutant: append `basis` to the SCORED detail. |
| 11 | Stable-once / volatile-twice crosses the wire: a counting `httptest` scorer sees exactly one `declaration` call per criterion and exactly one extra `dispatch` call per volatile criterion. | `TestStableOnceVolatileTwiceAcrossWire`. Mutant: drop the phase guard. |
| 12 | Live outage refuses, never grants. | Two-process probe: gate `ACHIEVED` with the service up and facts passing; kill the service; the same action under a new seed and a fresh key ⟹ `FAILED`, `unevaluable:<criterion>`, no ACHIEVED record in the feed. The kill is real (`taskkill` / `kill`), not mocked. The probe is run by hand: no test in this repository stops a running scorer. `TestHTTPScorerDeadEndpoint` in `core/internal/scoring` holds that a scorer that is gone answers `UNEVALUABLE`. |
| 13 | Refusal-hash commitment: the terminal-position record of EVERY completed authorization carries `trajectory_hash`, it recomputes from the per-intent records, and no non-terminal record carries one. | `go test ./core/internal/gate -run TerminalHash` — drive one intent per terminal class (ACHIEVED, SHADOW_RECORDED, criteria-FAILED, volatile-recheck, idempotency-collision, and a step-1 refusal) and assert the hash placement + recompute. Mutant: stamp the hash one event early. |
| 14 | Verifier twins agree and are non-vacuous: Go and Python produce byte-identical reports on the frozen feed fixtures, `VERIFIED` on the good fixture, `REFUTED` on the tampered one. | §9 feed-fixture tests green in BOTH lanes against the SAME bytes. Mutant: the tampered fixture IS the standing mutant — one flipped detail byte must refute. |
| 15 | Declarant discipline (§2.7): the SDK marshals exactly the declarant-owned §2.2 fields (golden request bytes), `force_scores` exists in no declarant type, terminal classification is total with a fail-closed `Unknown`, and the 500 edge consults the per-intent feed before deciding. | `go test ./declarant/... -count=1` — golden-bytes marshal test; classification table test covering every §3.2/§3.3 cause class AND an out-of-vocabulary reason; an `httptest` 500-edge test proving the feed consult precedes the decision; the exits of the built `intent-declare` against a stand-in gate, 0 only on a grant answered to that call (`TestExitIsZeroOnlyOnAGrantAnsweredToThisCall`). Mutant: drop the `Unknown` fallback (default to retry) → classification test red. Redirect rule (2026-08-20): a 301/302/303 answer to a declaration is NOT followed in either client — a test in each lane answers the declaration POST with a 3xx pointing at a second origin that serves an `ACHIEVED`-shaped 200, and asserts the outcome is NOT a Proceed and that the second origin received no declaration body. Mutant: allow redirects again ⇒ that test goes red. What was green over the redirect-following clients was the PRE-EXISTING suite, which asserted nothing about a 3xx at all — which is how the hole shipped. Python twin (2026-08-18): `python -m pytest declarant/pydeclarant` — the SAME golden bytes byte-compared, the same classification totality incl. out-of-vocabulary, and an in-process-HTTP 500-edge call-order proof. |
| 16 | Framework adapter fail-closed (§2.7): a wrapped LangChain tool executes ONLY on `Proceed`; every other terminal — out-of-vocabulary `Unknown` included — raises a structured refusal with the wrapped tool's call count unchanged, and every invocation declares under its own FRESH intent (episode seed = idempotency key + per-invocation nonce; same-args invocations share the key, never a seed), so no intent id is ever redeclared and the 500-edge consult never authorizes one call with another call's terminal; the tool is handed, once, the arguments that were checked and keyed; a tool that cannot be gated so is refused at wrapping, and a call that the adapter sees leave out a default which may be new each time is refused before any declaration; called from an event loop, no action begins once the adapter has heard that its caller has left, one that has begun goes on to its end or its limit, and one that is not known to have ended is recorded as unknown (2026-12-29); where a hand-over is given, nothing is declared unless it took the arguments (2026-12-30); a coded tool of neuro-san's that `gate_coded_tool` made asks the gate with the arguments that the network has fixed and under the caller's id, so that a call repeated after a restart is refused, and without an id nothing is declared (2026-12-30). §2.7 lists what is refused, what this does not hold off, what the adapter does not see, and where one action still makes two keys. | `python -m pytest declarant/pydeclarant` (the adapter tests skip VISIBLY where `langchain_core` is absent) — call-counting refusal matrix incl. an out-of-vocabulary terminal; a consult-URL pin asserting the 500-edge GET carries the calling invocation's OWN intent id; string input refused with no declaration POST observed; a converting validator and an alias run with the value the ungated tool gets; each refusal at wrapping, and a left-out fresh default, nested ones included, with no POST observed; some limits of §2.7 pinned as they are; a same-key retry whose declare 500s while its OWN feed shows committed `ACHIEVED` is refused (`ALREADY_ACHIEVED`), never re-executed — execution requires a synchronous `Proceed`; for both kinds of body, a caller that leaves before, during and after the gate's answer, one, two and three cancels, the limit, and a gated tool inside another (`test_langchain_async.py`), and a scorer that is down, full, too old or silent leaves nothing declared (`test_hand_over.py`). For neuro-san its own session, networks written for the test and a scripted model (`test_neuro_san_adapter.py`, skipped VISIBLY where `neuro_san` is absent): fixed arguments, restarts of the agent and of the one above, a call from code, the time limit, each kind of wrong id. Mutants: make the adapter execute on `Indeterminate` → the call-count test goes red; apply the schema a second time, or drop a refusal → its test goes red. |
| 18 | Reporting adapter fail-closed and, without a hand-over, content-blind (§2.7): `gate_submission` invokes the caller's `submit()` ONLY on a fresh synchronous `Proceed`; every other outcome, the out-of-vocabulary `Unknown` included, raises `IntentRefused` with `submit` never called; the key is a function of the report's regulatory IDENTITY alone — two submissions with the same identity and DIFFERENT content derive ONE key and the second is refused `ALREADY_RESERVED` against a key-aware gate, while two identities differing only in `rule_set`, `as_of`, `event_ref`, or `prior_ref` derive different keys; a non-keyed discriminator that is non-empty, an unknown action type, or an empty base field is refused BEFORE any declaration POST; an erasure declares under the action type's own spec hash; `reconcile` recomputes keys from a submission log and reports exactly the bijection defects. With a hand-over (2026-12-30) nothing is declared unless it took the text, the grant's id is made from that text, `submit` gets the bytes in it, and no key changes. | `python -m pytest declarant/pydeclarant` — `test_hand_over_reports.py` for the hand-over; the refusal matrix incl. an out-of-vocabulary terminal; a same-identity/different-content pair against the KEY-AWARE double (`_Script(key_aware=True)`) asserting one key, `ALREADY_RESERVED`, and a submit count of exactly 1; mirrored negative controls for each keyed discriminator; a strictness battery in which each unkeyable identity is refused with its reason named, and zero POSTs asserted for each of them and for an action type that has no spec; a spec-mapping pin asserting the POSTed `intent_spec_hash` for `EROR`; a batch test with an unkeyable middle record (two POSTs, three outcomes, order preserved); reconcile fixtures for each defect class. Mutants: execute `submit()` on `Indeterminate` ⇒ the refusal matrix goes red; include the non-keyed discriminator in the canonical payload instead of refusing ⇒ the strictness battery goes red; drop `rule_set` or `prior_ref` from the payload ⇒ its negative control goes red; declare before the identity is checked ⇒ the strictness battery goes red. |
| 19 | Maker-checker chassis, end to end: authoring pins every provision to the sha256 of its EXACT source passage and defaults a new draft to SHADOW; the attested bytes are the executed bytes — the envelope payload is byte-identical to the draft file, its hash IS the content address, and store resolution returns that same payload; promotion is a NEW artifact, never an edit in place, and leaves the shadow artifact untouched; revocation is scoped to exactly one content address, so a promoted sibling still resolves. | `go test -count=1 ./planetable` — `flow_test.go` builds the REAL seat binaries and execs them as an operator would (author → keygen → root → attest → publish → promote → revoke; no production code is imported from the two `package main` seats), asserting each refusal edge at the point in the chain where it naturally occurs: keygen refuses overwrite right after keygen, wrong-root publish right after publish, double promotion right after promote. Non-vacuity: three plant-red runs recorded when the claim was first written (2026-08-12) — a defect injected into a temp copy, this test watched to fail; they have NOT been re-run since, and green-on-first-run alone proves nothing. |
| 20 | Name rules are enforced at parse (§2.6, 2026-09-22): a criterion or human-judgment name that is empty, contains `:`, or repeats within its list is refused by `ParseSpecPayload`, and therefore by every seal point that calls it — `control attest`, `Store.Publish`, `Store.Resolve` — and by the authoring chassis before a draft is written. Zero criteria still parse (thinness stays the gate's refusal, step 1b). | `go test ./plane -run TestParseSpecPayloadNameRules` (six refusals, two parses); `go test ./planetable/authoring` (`TestDraftRefusesDuplicateCriterionName` execs the real seat binary and asserts no file is written). Mutant: delete the `validateNames` call ⇒ both go red. Consequence for pre-rule payloads: resolve returns `ErrUnattested` ⇒ `unevaluable:unattested-spec` (fail-closed). |
| 21 | A live fact source plugs in behind the UNCHANGED `/ml/evaluate` wire (§2.4, §8, 2026-11-03): the module that `SCORER_FACTS_MODULE` names supplies the fact, the signed spec's threshold decides PASS/FAIL in the evaluator, and a missing fact or an exception is `UNEVALUABLE` ⟹ refusal. Rule code with `get_for` is given the bytes that the caller handed over under the declaration's digest, or, where it carried none, under its intent id, and where there are none the answer is `UNEVALUABLE` without asking it. One exception: where the declaration carried no digest, a criterion that it names as one that needs no bytes is asked without them (2026-12-30). A human-judgment provision refuses BEFORE the scorer is consulted; where an artifact resolver is configured, an unverifiable `rule_artifact_hash` refuses BEFORE the fact is looked up. | `core/scorer/tests/test_main_config.py` (`test_facts_module_receives_the_static_fallback`: the scorer finds the factory by its hook name and hands it the static map; a module that does not import, or has no factory, refuses the boot), `core/scorer/tests/test_evaluator.py` (threshold and missing fact), `core/scorer/tests/test_actions.py` (the bytes: held, late, another's, too large, no room, no answer that repeats them, and the guide's example with the calls that it has to refuse), `core/scorer/tests/test_app.py` (`test_evaluator_exception_is_200_unevaluable`; `test_rule_mode_failed_verification_never_reaches_the_fact_source`), `TestHumanJudgmentRefuses` in `core/internal/gate` (the scorer is never asked), and `declarant/pydeclarant/test_cdm_adapter.py` (`gate_cdm_event` posts no `rule_artifact_hash` field when none is given). Mutants, planted 2026-12-27 in copies of the tree: move the fact lookup above verification in `app.py`, or delete the human-judgment refusal in `gate.go` ⇒ its test goes red. |
| 22 | Unit records (§2.6), test-grade, said of trust roots that hold each key under its own key id alone and of signatures in the store that state the key id of the key that made them: a specification that names a unit and a record version resolves only from the store and only under a record for that unit and version, signed by the key the record names as its owner, that lists it; a key of the trust root files the record of a unit and version at whose name no file stands, naming itself its owner, and the same record again, or a record by another key of the trust root, is refused while that file stands (`TestPublishRecordFilesOnce`); what this row says a `stop` that is not refused writes, leaves or prints is said of a store in which no file at a tombstone's name is a symbolic link, is another hash's tombstone or is a tombstone whose payload holds more than `revoke` and `ref`, the command can read each of those files that is not a folder, and nothing else changes the store while the command runs (where the names for two listed specifications of the unit were links to one file, which held the owner's tombstone on the first, each hash had its own afterwards, and where the owner's own file for one hash was taken away while the command went on, the exit was not zero, `TestStopReadsBackEveryListedSpecification`); one `planetable/control stop`, run with the record owner's key under a trust root that honors the record, exits zero only when, at its read-back, for every listed hash the owner's own file holds a tombstone signed by the record's owner and a file is at the shared name (`TestStopFailsWhereTheOwnersOwnFileCannotBeWritten`, `TestTheCommandsFailWhereTheSharedFileCannotBeWritten`, `TestStopWritesNothingForAnotherUnitsSpecification`); the store finds a tombstone signed under a key id only where such a signature verifies with the key the trust root holds for that id (`TestTombstoneByAsksForOneSigner`); with a key file that states another key id of the trust root the `stop` is refused, and a listed hash that carried no tombstone is not revoked after it (`TestStopRefusesWithoutTheRecordOwnersKey`); what a gate over that store then answers for a listed hash is claimed only as `TestStopHoldsUnderOtherTrustRoots` shows it (after a `stop` that exited zero under each of three trust roots that hold the owner's key, every listed hash, each a specification of the record's unit and version, answers revoked under all three; under a trust root without the owner's key it is unattested, or revoked where that root holds another key that revoked it) and is otherwise not promised: limits of it, and of the rest of this row, are in the next cell, in its "Not tested" list and the one entry after that list, and in [`docs/unit-record-probes.md`](docs/unit-record-probes.md), a log of what probes showed that is not part of this claim, and none of these is complete; a `stop` names the listed hashes in the record's order (`TestStopRevokesEveryListedSpecification`) and is not one act: where its write of one tombstone fails, it goes on with the rest of the list, and the exit is not zero unless the owner's tombstone on that hash reads back from the owner's own file (`TestStopFailsWhenAHashDoesNotAnswerRevoked`); an earlier tombstone that the owner signed, with a reference that is not empty, is left byte for byte, also where another key signed it first (`TestStopHoldsUnderOtherTrustRoots`, `TestStopLeavesATombstoneTheOwnerAlsoSigned`), and, on a specification of the record's unit and version and on one that the store cannot show, stands so in the owner's own file after the `stop` (`TestStopKeepsTheOwnersEarlierRevocationWhereTheSpecificationIsGone`); nothing in the shared file is replaced, neither another key's tombstone nor any other content (`TestStopReplacesNothingInTheSharedFile`); a `stop` does not exit zero where a listed hash whose payload names no unit, or another unit or version, lacks a tombstone signed by the record's owner in the owner's own file, and the `stop` writes nothing on such a hash (`TestStopWritesOnlyOnItsOwnUnitsSpecifications`, `TestStopLeavesOtherHashesUnderARootWithoutTheirSigner`), and `PublishRecord` refuses a record that lists, after a specification of its own unit and version, one that names no unit, another unit or another version (`TestPublishRecordRefuses`); on such a hash the `stop` writes and replaces nothing, on one for which the store holds no envelope it signs nothing, and it says apart from its exit whether the listed hashes shown to be of the record's unit and version are revoked in the owner's own file; a hash the store cannot show may be shown later: where the owner signed no tombstone for it the `stop` says to revoke it by its hash first, and in that order the specification does not resolve when its envelope is back (`TestStopSaysWhatToDoWhereNothingByTheOwnerIsLeft`), while with the envelope put back first it can resolve until the `stop` is run again (`TestStopIsRunAgainOnceTheStoreShowsTheSpecification`); a key of the gate's trust root that attested a specification, or that owns its record, can revoke it where the tombstone can be written and the gate can read it (`TestResolutionRowsByTheStorePath`, `TestStopHoldsUnderOtherTrustRoots`); and a reviewer can go from the step the CDM bridge returned for a grant, by the `ACHIEVED` record the feed holds for its key, to the unit and record version that its specification names in the store, and where the feed holds none or two for the key the read-only command prints how many and the place of each in the feed, as `TestExplainAGrantedStep` shows it (over a step and feed lines the test writes, a store that holds the specification and a trust root under which its stored envelope verifies), by way of the feed's `intent_spec_hash`, which the trajectory hash covers only through the grant's `BOUND` record (claim 24), the committed hash recomputing from the types and details of the intent's feed records in their order (`TestTerminalHashCommitment`); the unit and record version are in the specification's payload bytes, which hash to the feed's `intent_spec_hash`; the unit record the reviewer then reaches (its owner, its statement, whether it is honored) is the one the store and the trust root hold when the reviewer asks, and for a grant that has a `BOUND` record the command prints the record address, the owner and the approving key that stand there and whether the store holds that record now (`TestExplainABoundGrant`); for a grant from before 2026-12-29 nothing in the feed says it. | `go test -count=1 ./plane`: `TestUnitMemberRows` and `TestPlainPayloadFollowedByAUnitObjectIsRefused` (rows P1 to P3), `TestUnitMemberVersionBound` and `TestUnitRecordVersionBound` (a version from 1 to 2147483647, in digits only), `TestUnitSpecificationSpecVersion` and `TestPlainSpecificationSpecVersionIsAsBefore` (in a unit specification `spec_version` is the digit 1, once; a plain one may have there, once, any whole number written in digits that fits the machine's `int`), `TestUnitSpecificationSpecVersionFurtherForms` (a long s that holds 1, and the numbers 10 and 2147483647), `TestRecordIsHonored` and `TestTheTrustRootDecidesWhetherARecordIsHonored` (several signers in either order, a root that gains a key, a root without the owner's), `TestPublishRecordRefuses`, `TestPublishRecordFilesOnce` and `TestLeftoverTemporaryFileCannotChangeAFiledRecord` (filing), `TestResolutionRowsByTheStorePath` and `TestResolutionRowsByTheWirePath` (rows C1 to C4), `TestAnotherRecordDoesNotCarryASpecification` (an honored record of another unit or another version that lists the hash), `TestUnitSpecificationResolvesWithItsAttestersKey`, `TestTombstoneByAsksForOneSigner` (whether one key signed a tombstone, with several signers in either order), `TestPayloadUnitReadsTheBytesAlone` (the unit a stored payload names, with no signature asked), `TestUnitRecordPayloadIsValidUTF8` and `TestUnitRecordFieldsAreValidUTF8` (a record's payload holding a byte that is not UTF-8, in its statement and outside it). `go test -count=1 ./planetable/...`: `TestStopRevokesEveryListedSpecification`, `TestStopHoldsUnderOtherTrustRoots` (a stop under each of three trust roots, then every listed hash asked under all three and under one that does not hold the owner's key; the owner's earlier tombstone stays byte-identical), `TestStopReplacesNothingInTheSharedFile`, `TestStopReadsBackEveryListedSpecification` (a hash the command left and whose tombstone is lost while it goes on, two names of one file, and hashes that only another key revoked), `TestStopKeepsTheOwnersEarlierRevocationWhereTheSpecificationIsGone`, `TestStopSaysWhatToDoWhereNothingByTheOwnerIsLeft`, `TestStopFillsTheSharedFileWhereNothingStands`, `TestStopFailsWhereTheOwnersOwnFileCannotBeWritten`, `TestStopWritesNothingForAnotherUnitsSpecification`, `TestStopWritesOnlyOnItsOwnUnitsSpecifications` (a record put in the store by hand that lists a plain specification, one of another unit, one of another version and a hash with no envelope: another key's tombstone on each stays byte-identical, and a gate that holds only that key answers as before), `TestStopLeavesOtherHashesUnderARootWithoutTheirSigner` (the same kinds, with another key's tombstone and with none, under a trust root that holds the owner's key alone), `TestStopNamesAnOwnSpecificationThatLostItsTombstone` and `TestStopNamesOnlyItsOwnSpecificationsAsLacking` (the line on the unit's own specifications), `TestStopIsRunAgainOnceTheStoreShowsTheSpecification` (an envelope removed and put back: nothing resolves the hash while it is absent, from the store or by the wire, it resolves when the envelope is back, and the second stop revokes it), `TestStopLeavesATombstoneTheOwnerAlsoSigned`, `TestStopWithAnotherKeyUnderTheOwnersIdFilesNothing`, `TestStopRefusesWithoutTheRecordOwnersKey`, `TestStopFailsWhenAHashDoesNotAnswerRevoked`, `TestStatementRequiredMembers`, `TestPromoteReissuesAUnitSpecificationUnderAGreaterVersion`. The walk from a granted step to the unit rests on `TestStoredUnitReadsWhatResolveReads` and `TestStoredUnitNeverAnswersFromTheWire` in `plane` (the unit the store's own envelope names, read by the tests `Resolve`'s store path applies, the same for a revoked hash and with no record) and on the read-only command's `TestExplainAGrantedStep` and `TestTheCommandOpensNoStoreFile`. `go test -count=1 ./core/cmd/server -run TestUnitRecordThroughTheGate`: the server's own handlers, in process, over a real store: unattested before the record, `ACHIEVED` under it, `FAILED_AT_DISPATCH` `revoked:<record address>` when tombstones the test writes land while the edge is scoring. `go test -count=1 ./planetable -run TestUnitRecordFlow`: the authoring and control binaries from draft to `stop`; the test then asks its one store, under its one trust root, and each version 1 specification answers revoked with the record's address; it then files version 2 of the unit, whose specifications resolve there while version 1's answer as before. `go test -count=1 ./core/internal/gate -run TestTerminalHashCommitment`: the hash committed for a completed intent recomputes from the types and details of its feed records in their order. `python -m pytest declarant/pydeclarant/test_cdm_adapter.py`: when the gate answers a refusal on the call itself, the step carries `revoked:<64 hex>` unchanged with nothing submitted; a grant read back from the feed after an answer of 500 is `ALREADY_ACHIEVED` with nothing submitted. Mutants, each planted in a copy of the tree: let the first signature that verifies stand for the owner's ⇒ `TestRecordIsHonored` red; drop the listing test ⇒ `TestResolutionRowsByTheStorePath` red; accept any honored record that lists the hash ⇒ `TestAnotherRecordDoesNotCarryASpecification` red; resolve a unit specification from the wire (row C4) ⇒ `TestResolutionRowsByTheWirePath` red; accept a repeated or mis-cased member ⇒ `TestUnitMemberRows` red; let filing replace a file ⇒ `TestPublishRecordFilesOnce` red; skip the signature test or the hash test in `StoredUnit` ⇒ `TestStoredUnitReadsWhatResolveReads` red; replace what stands in the shared file ⇒ `TestStopReplacesNothingInTheSharedFile` red; leave the hashes that carry no tombstone of the owner's out of the stop's last look, or ask it of `RevokedRef` or of either file ⇒ `TestStopReadsBackEveryListedSpecification` red; drop the stop's read-back ⇒ `TestStopFailsWhenAHashDoesNotAnswerRevoked` red; let the first signature that verifies stand for the owner's on a tombstone ⇒ `TestTombstoneByAsksForOneSigner` red; do not keep the owner's earlier tombstone where the store cannot show the specification ⇒ `TestStopKeepsTheOwnersEarlierRevocationWhereTheSpecificationIsGone` red; let the exit pass over a shared name without a file ⇒ `TestStopWritesNothingForAnotherUnitsSpecification` red; let the stop sign where the payload names no unit, another unit or another version, or cannot be shown ⇒ `TestStopWritesOnlyOnItsOwnUnitsSpecifications` red; write in advance where the store cannot show the hash and no tombstone stands ⇒ `TestStopIsRunAgainOnceTheStoreShowsTheSpecification` red; take the line on the unit's own specifications from the writes and not from the store ⇒ `TestStopNamesAnOwnSpecificationThatLostItsTombstone` red; name every lacking hash in that line ⇒ `TestStopNamesOnlyItsOwnSpecificationsAsLacking` red; ask for a signature before the stop takes a payload as shown ⇒ `TestStopHoldsUnderOtherTrustRoots` red; say that a refused write was made ⇒ `TestStopWithAnotherKeyUnderTheOwnersIdFilesNothing` red; hold the record's statement alone to valid UTF-8 ⇒ `TestUnitRecordFieldsAreValidUTF8` red. Not tested: the sync before the link (read in the code), a crash between them, a `stop` over a stored envelope that is there and cannot be shown, `PublishRecord` on a file system without hard links (it returns an error there; read in the code), a loss of power after a `stop` that exited zero (a tombstone's bytes are synced and the folder that holds its name is not; read in the code), that the read-only command counts `ACHIEVED` records only (read in the code; with that test of a record's type taken out, every Go package of this tree stays green), that the signer printed of a tombstone is the first whose signature verifies under the trust root the command was given, where an earlier one does not (read in the code), that a gate reads its trust root once, when it starts, so that a key taken out of that file would still be held by a gate already running (read in the code: the server reads the file in `main` and nowhere else; no test changes the file under a running gate), that a `stop` writes its tombstones one after another (read in the code: one loop writes them), that nothing recalls a grant made: its `ACHIEVED` record stays in the feed and a later revocation by itself adds nothing to the feed about it (an intent is declared once, claim 23; a feed older than that rule can hold two runs of one id, and theirs do not), that a trust root changed between a grant and the question changes what the reviewer is shown (read in the code: the command reads the trust root when it is run), and a unit record in a gate that runs as its own process. Held by no test in this tree, and shown by a probe that is not part of it: what the CDM bridge returns after a refusal whose answer is not a 200, and after no HTTP answer at all (the call then raises and returns no step). |
| 23 | One declaration per episode seed (§2.2, §2.3): a declaration whose intent id the feed already holds is answered `400` and writes nothing, asks no scorer and reserves no key; of two at once exactly one runs; it holds across a restart; and neither SDK client reads the feed when that `400` reaches it, so the first declaration's `ACHIEVED` is not taken for the second's; a proxy that turns the `400` into another error status undoes this. A declaration under a new seed is not affected. | `go test -count=1 ./core/internal/durable` (`TestAnIntentIsDeclaredOnce`, `TestTwoDeclarationsAtOnceWriteOne`, `TestAFailedFirstWriteSpendsTheSeed`, `TestAFeedThatHoldsARepeatStillOpens`), `./core/cmd/server` (`TestASeedIsDeclaredOnceOverWire`, `TestARefusedIntentIsDeclaredAgainUnderANewSeed`, `TestTwoDeclarationsOfOneSeedAtOnceRunOne`), `./declarant` and `declarant/pydeclarant/test_client.py` (the `400` with an `ACHIEVED` waiting in the feed), and `./planetable` (`TestASeedIsDeclaredOnceAcrossARestart`: the gate as its own process, stopped and started over one feed, which both verifiers then find `VERIFIED`; the Python one is skipped without Python 3.11, which `go test` shows with `-v`). Mutants: drop the check in `Append`, or do not read the known ids at `Open` ⇒ red; answer `409` ⇒ the clients read the feed and the `./planetable` test goes red. |
| 24 | A grant is bound to its policy, its approval and its bytes (§2.2, §2.3), said of a feed that was not rewritten together with its hashes, and of trust roots that hold each key under one key id alone: every grant of the gate carries, directly before `ACHIEVED` and under the trajectory hash, one `BOUND` record that names the specification's hash, the rule artifact hash, the approving key (where several keys signed, the first whose signature verified), the unit, its version, its record's address and owner where there is a unit, the declared digest of the action and, since 2026-12-31, the digest of the bytes that the gate read as its trust root and for each criterion what the scorer said, at declaration and at dispatch, of whether it gave the action's bytes to the rule code that answered; no text of a scorer's but these words gets into the feed, and an answer with another word is `UNEVALUABLE`; no refusal, collision or shadow record carries one; a declaration whose digest is malformed or does not end its key is answered `400` with nothing written, scored or reserved; the scorer is given the digest on every call; and both verifiers refute a grant whose key is not the one reserved for it or does not end in the digest that `BOUND` holds, whose specification hash or rule artifact hash is not the one there, or whose `BOUND` is in any other form or place, or in version 2 names other criteria than the intent's `SCORED` and `RECHECK` records do or does not fit their `scorer_id`, read a `BOUND` of version 1 as before, and answer `UNVERIFIABLE` for one of a later version. Not claimed: that the scorer looked at the bytes or told the truth about them, that a criterion needed them, that the caller declared the digest of the bytes it then used, that the approving key was still good when a reader asks. | `go test -count=1 ./core/internal/gate -run Bound` (the order, the exact text, nothing on the other terminals), `./plane -run 'Binding|TestResolutionCarriesTheRecordItRead'` (key ids outside ASCII, every other form refused), `./core/cmd/server -run ActionDigest` (both `400`s with the feed, the key store and the scorer untouched) and `-run TestBoundOverTheServer` (a plain, a wire and a unit specification), `./planetable -run TestAGrantNamesTheTrustRootOfTheStart` (the file as it was at the start), `./core/internal/scoring` and `core/scorer/tests/test_fixtures.py` (the `action-digest` pair), `./declarant` and `declarant/pydeclarant` (the second golden request), `./verifier` and `verifier/pyverifier` (§9.1: the faults, the feed from before, the reports of both byte for byte), `./planetable/unitrecord/... -run TestExplainABoundGrant`. Mutants: leave out the `BOUND` event, write it after `ACHIEVED`, drop either `400`, leave the digest out of a scorer call, drop the escaping, the colon before the digest or any one row of §9.1's table in either verifier ⇒ red. |
| 25 | A key's revocation is not taken away by another key's command (§2.6, 2026-12-30), said of the commands `revoke` and `stop` of this tree, where they can read the store's files, and of an older command that writes the shared file as v0.1.1 does, for any specification, one of a unit or not: once `Store.Revoke` of this tree has filed a key's tombstone, a gate of this tree that holds that key and not the other refuses, whichever came last; a tombstone that several keys of the command's trust root signed counts for each of them at a gate that holds that one alone, also where a third key's stood there before; a later `revoke` or `stop` of this tree with the same key does not replace the tombstone in the key's own file, and where the key had none there and one in the shared file, that one is taken over as it stands, but for a `stop` in row S3 of §2.6; `revoke` says which reference the own file keeps; while the shared file holds a verified tombstone the gate gives that one's reference, which an older command can change; the commands of this tree write the shared file only where no file is at its name, and a repeated `revoke` or `stop` puts the key's tombstone there, but for a `stop` in row S3 of §2.6; a file that cannot be written is an error, and the other writes are still tried; where the key's own file holds its tombstone and a file is at the shared name, for a `stop` so for each listed hash, a command writes nothing and ends with zero, also in a folder that takes no new file; a shared file that cannot be read is left as it is, and `revoke` and `stop` name it; the reference that one gate gives is the same in every answer while the files stay as they are; and an own file that cannot be read revokes at a gate that holds its key, and says nothing to another. Whoever can write the store's folder can still remove or replace any of these files, and any key of the trust root can still revoke any specification. A gate of v0.1.1 or earlier reads the shared file alone. | `go test -count=1 ./plane`: `TestAKeysRevocationOutlivesAnothers`, `TestARevocationIsFiledForEveryKeyThatSignedIt`, `TestAFailedWriteIsAnErrorAndTheOthersAreTried`, `TestALaterRevocationKeepsTheOneInTheOwnFile` (after a `Revoke` and after an older command, and with an older command in between), `TestATombstoneOfTwoSignersOneOfWhomRevokedBefore`, `TestARevocationThatDoesNotReadBackIsAnError`, `TestTheReferenceGivenIsAlwaysTheSame`, `TestWhatStandsAtAKeysOwnName`, `TestAReadableReasonComesBeforeAnUnreadableFile`, `TestTheSharedFileIsFilledOnlyWhereNothingStands`, `TestTheOwnFileIsNoSecondNameOfTheSharedOne`, `TestOneKeyAtTheSameMoment` (eight revocations by one key at once, with hard links and without: one reason stands, and each names that one), `TestAHalfWrittenOwnFileIsWaitedFor`, `TestRevokeOnAFileSystemWithoutHardLinks` (the call that makes a link is replaced by one that fails), `TestNothingIsWrittenWhereEveryFileStands`, `TestTheSharedNameIsTakenAfterTheLook`, `TestTheSharedFilesSignerIsAskedByTheKey`, `TestASharedFileThatCannotBeWrittenIsAnError`. `go test -count=1 ./planetable/control`: `TestAStopOutlivesAnotherKeysRevocation`, `TestASecondRevocationSaysWhichReasonIsKept`, `TestTheCommandsSayWhereAnOlderGateDoesNotSeeThem`, `TestRevokeNamesADamagedSharedFile`, `TestStopNamesEveryDamagedSharedFile`, `TestTheGuidesStepsClearADamagedSharedFile`, `TestARepeatedCommandWritesNothing`, `TestRevokeEndsWithOneWhereItCouldNotWrite`, `TestRevokeComparesTheReasonThatItSigned`, `TestAKeyUnderTwoIDsIsOneKey`, and on Linux and macOS `TestTheCommandsFailWhereTheSharedFileCannotBeWritten` and `TestNoRoomIsNeededWhereEveryFileStands`. Mutants, each planted in a copy of the tree: file nothing in the own file ⇒ `TestAKeysRevocationOutlivesAnothers` red; file it for the first signer alone ⇒ `TestARevocationIsFiledForEveryKeyThatSignedIt` red; name the file by 16 digits ⇒ `TestWhatStandsAtAKeysOwnName` red; make both names links to one file ⇒ `TestTheOwnFileIsNoSecondNameOfTheSharedOne` red; read the keys in no order ⇒ `TestTheReferenceGivenIsAlwaysTheSame` red; let the last of several commands with one key stand ⇒ `TestOneKeyAtTheSameMoment` red; do not wait for an own file that another command is writing ⇒ `TestAHalfWrittenOwnFileIsWaitedFor` red. Not tested: a real file system without hard links and an older command or gate as a program of its own (both were tried beside this tree, see [`docs/unit-record-probes.md`](docs/unit-record-probes.md)), a command killed between its files (the tests take a file away instead), two commands with one key that replace the same damaged own file at the same moment (in runs beside this tree the last one's reference stood, and the other had named its own or, on Windows, had ended with an error), a loss of power. |
| 26 | A specification's payload has one reading (§2.6, 2026-12-30): a payload that something other than white space follows, or in which any member, at any depth, stands twice in its object or is spelled otherwise than §2.6 has it, or whose criterion lacks one of its three members or has it `null`, or whose bytes are no UTF-8, is refused by `ParseSpecPayload`, with the reason, and therefore by `control attest` and `promote`, which then write no file, by `Store.Publish` and `control publish`, which then write no file either, by `Store.PublishRecord` for a record that lists it, and by `Store.Resolve` from the store and from the wire, so that the gate asks no scorer, and where the payload's signature and hash are good and it is not revoked, refuses `unevaluable:unattested-spec` and, unless a caller sent it and it is not pinned, names the reason in the server's own log; a revocation with a member spelled otherwise still revokes, and `stop` still revokes a unit's specification in each such form that the parser took before this rule. Not claimed: that an attester looked at the draft, that another reader takes each number as the gate does, that two names in a policy which look alike are the same name, that a `\u` escape which is half of a surrogate pair is read alike by every reader (Go reads U+FFFD), or anything of a policy that was promoted before this rule. | `go test -count=1 ./plane`: `TestASpecPayloadHasOneReading` (every member of every object, taken from the Go types), `TestASpecificationWithTwoReadingsNeverResolves`, `TestARevocationSpelledOtherwiseStillRevokes`. `./planetable/control`: `TestNoCommandSignsADraftWithTwoReadings`, `TestStopRevokesASpecificationFromBeforeTheRule`, `TestStopSignsNothingForWhatNoGateRead`. `./core/cmd/server`: `TestASpecificationWithTwoReadingsAsksNoScorer`, `TestTheServerSaysWhyAPolicyIsRefused`. |
| 27 | A line of the feed has one reading (§2.3, §9.1, 2026-12-30): both verifiers refute a line in which a member of §2.3 stands in another letter case or any name stands twice, letter case aside (§9.1), as `member-name`, and one whose `scorer_id` is no text, as `bad-record`, with the same report; they pass over a name that is not known and stands once; and on each line for which a verifier reports nothing of the line itself, a gate that starts on the feed reads the members of §2.3 as the verifiers do, and it gives out nothing from a line that they report as `unparseable-line`; a gate built for 32 bits passes over a line with a number above 2³¹−1 (§2.3). Not claimed: that a gate notices an edited line. A gate checks no hash of its feed when it starts: a line whose `type` was plainly changed to `ACHIEVED` is given to consumers as an approval after the next start; a verifier refutes it, also where its `trajectory_hash` was taken out too (`achieved-without-hash`, 2026-12-31). A gate of v0.1.1 or earlier also reads the names in any letter case. | `go test -count=1 ./verifier` (`TestFixtureMemberNamesRefute`, `TestMemberNameOnALastLineWithoutItsEnd`, `TestBadRecordOnALastLineWithoutItsEnd`, `TestALineIsReadToAHundredLevels`, `TestAnApprovalWithoutAHashRefutes`, `TestAReportShowsWhatTheFeedHolds`) and `verifier/pyverifier/test_verify.py` (`test_fixture_member_names_refute`, `test_member_name_on_a_last_line_without_its_end`, `test_bad_record_on_a_last_line_without_its_end`, `test_a_line_is_read_to_a_hundred_levels`, `test_an_approval_without_a_hash_refutes`, `test_a_report_shows_what_the_feed_holds`), on the frozen `events-member-names.jsonl`; `./core/internal/durable` (`TestALineTooDeepIsPassedOver`; `TestRecoveryReadsWhatTheVerifiersRead`: with one odd member more on a line, for each name of §2.3, and on every line of the frozen feeds that its report does not name); `./core/cmd/server` (`TestAnEditedLineGivesNoApproval`: an approval under another key and a shadow run, before and after a restart; `TestTheServerSaysWhichLinesItDidNotRead`). |
| 28 | A used key stays used across a restart where `idempotency.jsonl` or the feed is damaged, cut or lost, one of them and not both at the same key (§7.2, 2026-12-30): the key is refused, or the gate does not start and says why; a stop stands until its line is taken out, also where the gate is started again by itself; where one more byte of that line is damaged, outside a key's own text, the stop stands or the key is taken; losses of power alone never stop a start, unless they leave NUL bytes or take a new file out of a folder that the gate could not sync (§7.2); a clean pair of files, without a mark, is not changed. Not claimed: anything where both files lost the same key, or where one byte within a key's own text was changed in the one file that still holds it. | `go test -count=1 ./core/internal/idempotency` (`TestUsedKeysComeFromBothFiles`, `TestAStartStopsOnALineItCannotRead`, `TestAPieceOfALineStopsNothing`, `TestReturnedKeysAreSynced`, `TestWhatAStartSyncs`, `TestAFolderThatIsNotSyncedStopsTheStart`, `TestAFolderThatNothingSyncsStopsNothing`), `./core/cmd/server` (`TestAUsedKeyStaysUsedInEveryOrderOfFaults`: each order of up to three events, and a sample of those of four, with the real handlers and stores), `./planetable` (`TestAGateDoesNotStartWhereAUsedKeyMayBeLost`: the gate as its own process). |
| 29 | `control show`, `attest` and `promote` print the policy that the gate holds to (§2.6, 2026-12-30): every member of the payload with the value that `ParseSpecPayload` gives it; for `promote` the policy that is signed and not the draft; for a store that nobody changes meanwhile what the gate answers, apart from the policy; of a payload that is refused nothing but what the reason names, and, of an envelope or a store, no policy that no key of the root signed, though the reason can name, in quotation marks, the type of an envelope that nobody signed, or a member, unit, owner or specification of such a record, and without them a number that stands in it; `show` writes nothing and makes no folder. Not claimed: that the policy is right, or what the scorer does under a criterion's name. | `go test -count=1 ./planetable/control` (`TestShowPrintsEveryMember`, taken from the Go types; `TestShowOfAStoreSaysWhatTheGateAnswers`; `TestShowRefusesWhatNobodySigned`; `TestAttestAndPromoteShowWhatTheySign`), `./plane` (`TestHashesListsWhatTheStoreFinds`) and `./planetable` (`TestMakerCheckerFlow`). |

---

## §6 Determinism & replay

**Invariant 6.** Per-intent logical clock (`Seq` = 0,1,2,…; **never**
wallclock). IDs derive from `EpisodeSeed`. Same intent + seed ⟹ byte-identical
event log, trajectory hash, and settlement payload. Replay drives the consumer's
RECOMPUTE path (calls `OnAchieved` again), never a re-read of a stored event.

- Criteria are iterated in **slice order**; no map-iteration order ever reaches
  the log.
- `GlobalSeq` is explicitly **NOT** part of `Events` or the `TrajectoryHash`: it
  is non-deterministic across replay by design. Two independent runs may carry
  different `GlobalSeq` values and MUST carry the same hash.
- `basis` from the scorer never enters the log, the feed, or any hash.
- A grant's events hold what it is bound to (§2.3), so its hash is the same only
  where the policy was approved under the same key id and the same unit record
  stands behind it and, since 2026-12-31, only where the gate read a trust root of the same
  bytes and the scorer said the same of the action's bytes. So two grants
  with the same scores can have different hashes: compare their `SCORED` and `RECHECK` events for that. A
  refusal's and a shadow record's events hold none of this.
- Determinism is **conditional on scores** at the `/ml/evaluate` seam: given the
  same score per (criterion, phase), and for a grant the same word (above), the gate's events
  and hash are byte-identical regardless of which `Scorer` produced them. **Live facts are
  the only place nondeterminism is ALLOWED to enter**; nothing else may add any.

**`TrajectoryHash` canonical encoding (FIXED — changing it rehashes every golden
value).** Events are encoded in order. For each event, in field order `Seq`,
`Type`, `Detail`, write the field's byte length in decimal, a `':'` separator,
the field's raw bytes, then a `'\n'` terminator. `Seq` is first rendered to its
decimal-string form, then length-prefixed like the others:

```
<len(seqStr)>:<seqStr>\n<len(Type)>:<Type>\n<len(Detail)>:<Detail>\n
```

The digest is SHA-256 (stdlib `crypto/sha256`) over that byte stream, lowercase
hex. Length-prefixing every variable-width field makes the encoding
injection-safe: no choice of `Type`/`Detail` contents (including `':'` or
`'\n'`) can forge an event boundary, so distinct event sequences always produce
distinct byte streams. The hash is therefore stable (same events ⟹ same hash)
and order-sensitive.

---

## §7 Package boundary

**2026-08-04 plane-roles amendment, re-seated by the 2026-08-05 layering
ruling:** the CORE owns exactly one tree outside `core/` beside
`core/cmd/server`: `plane` (envelope, payload, store, resolver —
verification only), the boundary artifact the gate consumes. The authority
seats live in the APPLICATION, and since the 2026-09-15 fold that application
ships in this repo: the plane table `planetable/authority` (every
private-key operation; production-importable ONLY from `planetable/control`,
`TestKeyPossessionBoundary`), `planetable/control`
(attest/publish/revoke/promote/show, and for unit records
attest-record/publish-record/stop), `planetable/authoring` (drafting chassis;
holds no keys by import graph), `planetable/unitrecord` (the shape of a unit
record's statement, and a read-only command; holds no keys by import graph),
`planetable/flags` (how the three commands read their arguments), each importing
only `plane` from the SDK or nothing.
The core never imports an application package — applications depend on the
SDK, never the reverse. The
mechanical pin (`boundary_test.go`) is two-part and deliberately asymmetric:
CORE packages are pinned exactly, by table; application trees are pinned BY
RULE, never by name — the checks under `core/` carry no application
vocabulary (core-neutrality keeps that true), so a second application tree
is governed the day it appears, without amending the core's tables.

### §7.1 Package set and import adjacency

The intra-repo import adjacency and the package set are **pinned** by
`core/internal/contractcheck/boundary_test.go` (stdlib `go/parser`; runs inside
the named gate). A package missing from the table — or present in it but missing
on disk — is a boundary change. **Adding a package or an edge means amending
this document first**, then the pinned table; never the reverse.

Production edges (intra-module only):

| Package | May import |
|---|---|
| `core/cmd/server` | `core/internal/{durable, gate, idempotency, intent, scoring}`, `plane` |
| `plane` | — (leaf) |
| `core/internal/gate` | `core/internal/{audit, durable, idempotency, intent, lifecycle, scoring}`, `plane` (for the text of `BOUND` alone, §2.3) |
| `core/internal/adapter` | `core/internal/intent` |
| `core/internal/idempotency` | `core/internal/intent` |
| `core/internal/scoring` | `core/internal/intent` |
| `core/internal/audit` | — (leaf) |
| `core/internal/durable` | — (leaf) |
| `core/internal/intent` | — (leaf) |
| `core/internal/lifecycle` | — (leaf) |
| `core/internal/contractcheck` | — (leaf, test-only package) |

Sanctioned test-only extras (edges that exist ONLY in `_test.go` files):
`core/internal/gate` → `core/internal/{adapter, lifecycle}`; `core/cmd/server` →
`core/internal/lifecycle`. Core tests sign fixtures with TEST-LOCAL helpers
(`testKeyFile` in `core/cmd/server/main_test.go` and `plane/plane_test.go`) —
a core test importing an application tree is a layering violation, not a
sanctionable extra.

Application trees (rule-pinned, never by name): an application package may
import only `plane` and packages within its own tree — never
`core/internal/*` or `core/cmd/*`; within any tree, only `<tree>/control` may
import `<tree>/authority` in production code (`TestKeyPossessionBoundary`). One tree answers to
that rule here, the plane table `planetable/`, and the rule does not name it.

**Current instantiation (documentation, NOT a pinned table — the rule above is
name-free by design and stays so).** The import edges the application trees
actually have today (the core's own adjacency is pinned exactly by the table
above, and `core/cmd/server` belongs to it, not here):

- `planetable/authority` → `plane`
- `planetable/flags` → — (leaf)
- `planetable/control` → `plane`, `planetable/authority`, `planetable/flags`
- `planetable/unitrecord` → `plane`
- `planetable/unitrecord/cmd/unit-record` → `plane`, `planetable/flags`, `planetable/unitrecord` (and
  `planetable/authority` in `main_test.go` alone — a test edge, not a production one)
- `planetable/authoring` → `plane`, `planetable/flags`, `planetable/unitrecord`
- `planetable` → `plane` (in `flow_test.go`; the folder itself holds test files
  only — a test edge, not a production one)

The core imports no application package. Adding a tree or an edge here is a
documentation update; it is the RULE, not this list, that governs.

**Consumer trees (rule-pinned): `verifier/` (2026-08-08) and `declarant/`
(2026-08-12).** Each imports **nothing from this module outside its own tree
— not `core/*`, not `plane`, not any application tree — in production OR
test code**, and no package outside a consumer tree imports it. The
independence is structural, not asserted. For the verifier: the examiner
that re-derives the record cannot run the gate's code, so its recomputation
of the `TrajectoryHash` encoding (§6) and the feed's invariants is a
genuinely second implementation — and its stdlib-only Python twin
(`verifier/pyverifier/verify.py`) is held to the same reading by the §9 feed
fixtures. For the declarant: the embedding platform team runs none of the
plane's code — the SDK is a wire client only, so everything it can and
cannot send is visible in its own tree (`force_scores` exists in no
declarant type, §2.7). Pinned by `TestImportBoundary` (a consumer-tree file
importing the module prefix is a violation in prod and test alike).

Outside `core/internal/` the module's Go packages are only `core/cmd/server`,
`plane` (core), the application trees, and the consumer trees `verifier` and
`declarant` — non-Go trees (the Python scorer) are not
packages of this module and the adjacency pin does not walk them.
`contractcheck` ships no production code and no package imports it.

### §7.2 Pinned package surfaces

Each package's exported surface is fixed. Surfaces already stated in full
elsewhere are cross-referenced rather than repeated: `core/internal/lifecycle` →
§3.1, `core/internal/durable`'s `Record` → §2.3, `core/internal/scoring` → §2.4,
`core/internal/gate` → §4.1.

```go
package intent // core/internal/intent

// Intent is pure data. It carries NO mutable lifecycle state; the gate's runtime
// owns the state machine. The three audit hashes are opaque to this slice.

type Volatility string

const (
	Stable   Volatility = "stable"
	Volatile Volatility = "volatile"
)

type Phase string

const (
	Declaration Phase = "declaration" // first scoring pass
	Dispatch    Phase = "dispatch"    // volatile re-verify at the dispatch edge
)

type Criterion struct {
	Name       string
	Threshold  float64
	Volatility Volatility
}

type IdempotencyKey string

type IntentSpecParams struct {
	ActionClass      string // domain action class supplied by the declarant, e.g. "sample-action"
	Criteria         []Criterion
	IdempotencyScope string // e.g. "per-actor"
}

type Intent struct {
	EpisodeSeed      string // determinism source; the intent ID derives from this
	Spec             IntentSpecParams
	IdempotencyKey   IdempotencyKey // required; "" is invalid
	RuleArtifactHash string         // opaque
	IntentSpecHash   string         // opaque
	ActionDigest     string         // optional; checked by the server (§2.2), opaque here
	Resolution       Resolution     // how Spec was obtained (§2.6); zero value refuses
}

// Resolution says how the specification was obtained and which names a grant is
// bound to (§2.3). The server copies it from plane's.
type Resolution struct {
	Attested    bool
	Source      string // "store" | "wire" | "" when unattested
	KeyID       string // the key under which the specification's signature verified
	RevokedRef  string
	Unit        string // the four are empty and 0 for a specification of no unit
	UnitVersion int
	UnitRecord  string // address of the unit record it resolved under
	OwnerKeyID  string // owner that this record names
	TrustRoot   string // SHA-256 of the bytes that the gate read as its trust root
}

// ID is deterministically derived from EpisodeSeed (stable across runs): the
// first 16 hex characters of sha256(EpisodeSeed).
func (i Intent) ID() string
```

```go
package audit // core/internal/audit

// Event is one entry in a per-intent append-only log. Seq is a logical clock
// (0,1,2,…), NEVER wallclock.
type Event struct {
	Seq    int
	Type   string // "DECLARED","RESOLVING","ACTIVE","VERIFYING","SCORED","RECHECK","UNEVALUABLE","REVOKED","IDEMPOTENCY_RESERVED","BOUND","ACHIEVED","FAILED","FAILED_AT_DISPATCH","SHADOW_RECORDED"
	Detail string // free-form, deterministic (e.g. "alpha:PASS")
}

type EventLog struct{ /* unexported */ }

func NewEventLog() *EventLog

// Append adds an event with the next sequence number and returns it. The first
// appended event has Seq 0, the next 1, and so on (monotonic, gap-free).
func (l *EventLog) Append(typ, detail string) Event

// Events returns the events in order (a copy; callers must not mutate the log).
func (l *EventLog) Events() []Event

// TrajectoryHash returns a deterministic hash over the canonical serialization of
// the events (§6). Same events ⟹ same hash, byte-for-byte.
func (l *EventLog) TrajectoryHash() string
```

```go
package durable // core/internal/durable — Record is §2.3

// Store is the durable, append-only JSONL feed. Single-process, mutex-guarded
// single writer; reads take the same lock. GlobalSeq is persisted and recovered
// by full-scan on Open.
type Store struct{ /* unexported */ }

// Open opens (creating dir and file if absent) <dir>/events.jsonl, full-scans it
// to recover the max GlobalSeq and all prior records, and returns a Store ready
// to append. The file is opened O_APPEND|O_CREATE|O_RDWR.
func Open(dir string) (*Store, error)

// NotReadInFull names the lines of the feed that Open did not read in full, in their
// order, each with its number and why (§2.3). It is a notice and no check.
func (s *Store) NotReadInFull() []string

// ErrDeclaredBefore is Append's answer to a DECLARED record whose intent id the
// feed already holds. Nothing is written.
var ErrDeclaredBefore error

// Append writes ONE record, assigning the next GlobalSeq (recovered max + 1, then
// monotonic; first ever = 1), fsyncs the file, appends to the in-memory index, and
// returns the stored record with GlobalSeq set. The caller supplies IntentID,
// IntentSeq, Type, Detail, and (on ACHIEVED only) the four trace fields; the
// caller MUST leave r.GlobalSeq == 0 — Append assigns it and any caller-set value
// is ignored/overwritten.
func (s *Store) Append(r Record) (Record, error)

// Since returns all records with GlobalSeq > sinceGlobalSeq, in ascending GlobalSeq
// order. If typ != "", only records whose Type == typ are returned. The returned
// slice is a fresh copy.
func (s *Store) Since(sinceGlobalSeq int, typ string) []Record

// ByIntent returns all records for intentID, in ascending IntentSeq order (the
// per-intent event log). Fresh copy.
func (s *Store) ByIntent(intentID string) []Record

// Close closes the underlying file.
func (s *Store) Close() error
```

```go
package idempotency // core/internal/idempotency

// Store tracks reserved idempotency keys. Reserve is the dispatch-edge gate.
// A store from NewStore is in-memory only; a store from OpenStore is durable.
// Both satisfy the identical Reserve contract. Reserve is guarded by an
// unexported sync.Mutex: the boot-time store is shared across concurrent
// requests.
type Store struct{ /* unexported */ }

// NewStore returns a fresh, empty in-memory store (no file IO).
func NewStore() *Store

// OpenStore opens (creating dir/file if absent) a durable, file-backed idempotency
// store at <dir>/idempotency.jsonl, full-scans it and <dir>/events.jsonl to recover
// ALL previously reserved keys, and returns a Store whose successful Reserve appends
// {"key":..,"id":..} and fsyncs BEFORE returning ok=true. Reserve semantics are
// unchanged (fresh ok; collision refused; empty refused). Reservations survive
// process restart. Where a used key may be lost it returns an error that says what
// the owner has to do, and the server does not start.
func OpenStore(dir string) (*Store, error)

// Notice says in one line what OpenStore made good or could not read, or "" for a
// clean pair of files. It holds no key.
func (s *Store) Notice() string

// Close closes the underlying file of a durable store; a no-op in-memory.
func (s *Store) Close() error

// Reserve attempts to claim key for the given intent ID. It returns ok=true on a
// fresh key (now reserved), and ok=false on collision (key already reserved, by any
// intent). Empty key ⟹ ok=false (absent key is unevaluable).
func (s *Store) Reserve(id string, key intent.IdempotencyKey) (ok bool)
```

On a durable store, `Reserve` takes the mutex, checks the map, and on a fresh
non-empty key appends the line, `Sync()`s, then inserts into the map and returns
`ok=true`. **A collision or empty key must never write to disk.** A durable
write/fsync failure is fail-closed: `Reserve` returns `ok=false`, and the key is
not reserved in the running gate. The gate answers `idempotency-collision` to that
declaration too, though no action was granted. Where the key's whole text stands in
the file at the next start, with or without the rest of the line, the key is reserved
from then on, and a declaration that uses it is refused. A shorter part of the line can
stand there too, so the next reservation starts on a line of its own; joined to that
part it would be lost at a restart, and its key could be granted twice.
`OpenStore` reads a line of any length, since `Reserve` writes one.

**A used key stays used where one of the two files is damaged or lost (2026-12-30).**
Before, `OpenStore` read `idempotency.jsonl` alone, in Go's own way, and passed over a line
that did not parse. So one damaged byte, or a restore that left the file out, gave a used
key free, and the same action could be approved again.

- **Both files.** The keys are those of `idempotency.jsonl`, and of the feed the detail of
  each `IDEMPOTENCY_RESERVED` record and the `idempotency_key` of each `ACHIEVED` record. A
  `SHADOW_RECORDED` record gives none: nothing was reserved.
- **Read widely, not by exact names.** For this purpose alone each member of a line's own object
  (not of one within it) counts whose name is the one looked for, letter case aside (§9.1), also where it stands twice
  or on a line that is nested deeper than §2.3 reads, and nothing else on the line is looked at. Records that lost the line end between them
  are read as one, so the key of a shadow run can be taken with them. A key too many refuses, a key too
  few approves. For what the gate gives to consumers the reverse holds, and there §2.3 has
  exact names.
- **A whole line** of `idempotency.jsonl` is one object with a key that is not empty, in
  UTF-8, with nothing but JSON's white space around it. A line of white space alone is passed over,
  and so is a byte order mark at the start of the file, which some editors write. An older gate
  reads no key on the line behind a mark, so that line's key is written back as below. An
  older gate reads no key, or another one, on a line whose `id` is a number or anything else
  but a text or null, or in which two different keys stand. Unless such a line is the one behind the mark, this gate
  takes it for whole and writes nothing back for its keys, also where one of them stands on the
  marked line too. No gate writes such a line.
- **A piece of a line** is the beginning of a line as the gate writes one,
  `{"key":"...","id":"..."}`, with these names in this order and no white space between them, that
  ends too early, within a character too. Within the two texts each escape of JSON counts, since
  versions of Go write some characters differently. A piece is what a write leaves that broke
  off, and nobody was told of that approval. It stops nothing, and where the key's text is
  complete the key is taken.
- **Any other line is damaged,** also one in another form that ends too early, and while one stands in `idempotency.jsonl` the gate does not
  start. Two lines that a damaged line end joined are one. So are NUL bytes, also where a loss
  of power left them. The keys that it shows, read from its start as far as it can be read, are
  taken all the same. A line nested deeper than 10,000 levels is read up to that place: it is damaged
  here, and in the feed it shows only what stands in front of it.
- **Written back.** A key that stands on no whole line of `idempotency.jsonl` is written there
  on a line of its own, whether the feed holds it or a piece or a damaged line shows it, and
  also where the gate then does not start. So no key that the gate could read goes with a line
  that somebody takes out. A person can see one that the gate cannot read, behind a damaged name.
  The line has an `id` behind the key, an empty one: with nothing behind it, one damaged byte
  at the key's end would make the line pass for a piece. No line that stands there is changed.
- **Synced.** At every start the file is synced before the gate answers anything, since an
  earlier sync can have failed, and so is its folder. The gate goes on without the folder's sync
  on Windows, where a system says that it syncs no folder, and where the folder may not be listed.
- **Where the file is missing** beside a feed in which anything stands but white space, the
  gate does not start either. It writes the feed's keys and one line of plain text that begins
  with `stop:` and says why, under another name. That line does not begin with `{`, so no cut of
  it and no one damaged byte makes it a piece. It syncs that file, renames it into
  place and syncs the folder. So after a loss of power the file is missing or whole, and the
  next start stops either way.
- **What the gate says.** The error names the file, each damaged line by its number and no
  other line, and what to do, in the order below. The notice of a start says how many keys were
  written back, how many pieces stand in the file, the numbers of the first five, and whether
  the last piece shows its key. Neither holds a key.
- **Whoever owns the gate settles a stop:** restore a whole copy if a file was copied or
  restored, and then go by the lines that the next start names, since the copy has others; compare the approvals with what was done and write a line `{"key":"...","id":""}` for
  each key that is missing, beginning on a new line; look at the lines that the message names, and
  write such a line also for each key that can be read there, unless it also stands on a whole line
  that is not named; then take those lines out, all at once or from the last to
  the first, since the numbers move.
  Nothing is hashed over this file. The feed is never mended by hand.
- **What this does not hold off** needs two faults: `idempotency.jsonl` lost a key and no
  damaged line shows it (cut exactly between two lines, replaced by an older copy, a line that
  was damaged at the key's end and has nothing behind the key, or was cut there, a stretch lost
  across a line end, so that what is left reads as one good line, or a copy that broke off
  within a line, which looks like a write that broke off and loses every key behind the
  break), and the feed lacks the same key (cut, set aside, restored from before, or damaged
  at just that key). Both files restored from one older backup are the plain case. Both
  files gone are a first start, also where the data folder is not mounted, or where the gate had just
  made it and a loss of power took it: the folder above it is not synced. Who
  sets the feed aside has one copy of the older keys. An older gate passes over a line that stops
  this one, so nobody starts it to get past a stop.

```go
package adapter // core/internal/adapter — TEST-ONLY

// The package is TEST-ONLY: no non-test .go file imports it (the gate emits and
// stops). It is exercised solely by its own tests and by the acceptance suite's
// feedConsumer (§5.3).

// SettlementEvent is what a consumer records on ACHIEVED. Deterministic from the
// intent + key + seed.
type SettlementEvent struct {
	IntentID string
	Key      intent.IdempotencyKey
	Payload  string // deterministic, derived from intent (no wallclock, no randomness)
}

type Adapter interface {
	OnAchieved(i intent.Intent) (SettlementEvent, error)
}

// ReferenceAdapter is the deterministic, idempotent reference consumer. It is
// idempotent on the declared key: a second OnAchieved with the same key returns the
// SAME event and records NO duplicate.
type ReferenceAdapter struct{ /* unexported */ }

func NewReferenceAdapter() *ReferenceAdapter
func (a *ReferenceAdapter) OnAchieved(i intent.Intent) (SettlementEvent, error)

// Settlement returns all distinct settlement events recorded so far (one per key),
// in the order their keys were first recorded.
func (a *ReferenceAdapter) Settlement() []SettlementEvent
```

---

## §8 Scorer service contract

The Python resolver+scorer service lives at `core/scorer/` in THIS repo —
distribution `intent-scorer`, package `scorer`, FastAPI + pydantic + uvicorn,
Python 3.11+, pytest for the gate. It is the plane's ONE resolver+scorer
service. The Go stdlib-only rule does not apply here; the Python side never
imports from the Go tree and vice versa.

```
core/scorer/
  pyproject.toml              # fastapi, pydantic, uvicorn; dev: pytest, httpx
  src/scorer/models.py        # EvalRequest / EvalResponse (pydantic, extra="ignore")
  src/scorer/evaluator.py     # evaluate(req, fact) -> "PASS"|"FAIL"|"UNEVALUABLE"
  src/scorer/facts.py         # FactSource protocol + StaticFactSource(dict)
  src/scorer/resolver.py      # ArtifactResolver protocol + NullResolver + KeArtifactResolver
                              #   (ke-artifact-py behind a lazy import, Linux-only, executor-run)
  src/scorer/app.py           # FastAPI: POST /ml/evaluate, GET /healthz
  src/scorer/__main__.py      # boot: env config, all-or-nothing resolver
  tests/                      # pure-Python: the §2.4 matrix, no wheel, no network
```

**Evaluation.** `evaluate`: fact `>= threshold` ⟹ `PASS`; `< threshold` ⟹
`FAIL`; fact `None` or any exception ⟹ `UNEVALUABLE`. Deterministic given the
same fact — fixed 2-decimal `basis` rendering, no wallclock, no randomness. The
app's catch-all around the whole handler IS the contract: every internal failure
is an evaluation that answers `UNEVALUABLE`.

**Facts.** `FactSource.get(criterion, intent_id) -> float | None`.
`StaticFactSource` is both the test double and a deployment's configuration. A
LIVE fact source is loaded at boot through `SCORER_FACTS_MODULE` (2026-11-03):
the named module's `fact_source_from_env(fallback)` receives the static map, or
`None` where `SCORER_FACTS_JSON` is unset, and returns the `FactSource` the
service scores from; the service itself ships no live source. A module that
does not import, or lacks the factory, refuses the boot. `SCORER_FACTS_JSON`
carries a criterion → number JSON object; **unset means an EMPTY fact map**, so
every criterion is `UNEVALUABLE` and the gate refuses everything. That
fail-closed posture is what a neutral core boots into; a deployment injects
its own facts through the same seam. A non-object value is a boot refusal.
A fact source with `get` is asked by criterion and intent id alone, and the
service ignores `action_digest` for it.

**Rule code that reads the action (2026-12-30).** A fact source can have, in place of
`get`, `get_for(criterion, intent_id, action) -> float | None`. `action` is the bytes
that the caller handed over for this declaration, under its digest or, where it carries
none, under its intent's id (§2.4). Where none are held, the answer is `UNEVALUABLE` and
the source is not asked. One exception: a source can name the criteria that need
no action, in `without_action`, a set, frozenset, list or tuple of texts. Such a one
is asked with `None` where there was no digest and nothing is held; where there was a
digest and its bytes are not held, it is `UNEVALUABLE` too. Anything else in `without_action` refuses the boot:
of a single text every part would count as named. The fact is held
against the threshold as ever, and `basis` names the criterion and no value, since a
value would be a part of the arguments. A source with both methods, or with neither,
refuses the boot: a service from before this amendment would ask `get` and could pass
a call whose bytes it never had. With `get_for` alone it answers `UNEVALUABLE`. A
second service that still has a fact with `get` under the same criterion's name passes
the call unread, so a criterion that reads the action needs a name of its own.

**The answer says what was given (2026-12-31).** Every PASS and every FAIL carries
`action_given` (§2.4): `yes` if the service called `get_for` with bytes, `no` if it called
`get`, or `get_for` with `None`. It goes by what was passed, not by what was declared. An
answer that no source gave, such as one for an unknown criterion or for bytes that are not
held, says nothing. So the second service above still passes the call, and the approval record
then says `no` for that criterion.

The evaluation knows only "at least". "At most 500" is the fact `-n` against a signed
threshold of `-500`. For a number that is never below 0, a sign that is missing in the
specification refuses every call; one that is missing in the rule code passes every
call, and nothing shows it. So each limit needs a try with a call that has to be
refused, and the rule code has to refuse a number below 0.

**Resolver, all-or-nothing.** `ArtifactResolver.verify(rule_artifact_hash,
intent_spec_hash) -> bool`, run via `loop.run_in_executor` — `ke-artifact-py`'s
`verify()` holds the GIL through crypto and must not stall a concurrent
`/ml/evaluate` (recorded GIL caveat).

- `SCORER_ARTIFACT_DIR`, `SCORER_VERIFY_INPUTS_DIR`, `SCORER_EXPORTED_AT_UNIX`:
  set **all three or none**. Partially set ⟹ refuse to boot. Set without the
  `ke-artifact-py` wheel ⟹ the lazy import crashes the boot loudly. **A server
  the operator configured to verify must never silently not-verify.**
- Unset ⟹ `NullResolver`, the Windows-local default: verification is **skipped
  and said so on the wire** for a request carrying a hash (`basis` carries
  `resolver=null: verification skipped; `); a request carrying no hash has
  nothing to verify and gets no note. `NullResolver.verify` raises if ever
  called — calling it is a bug, and the app's catch-all fails that closed to
  `UNEVALUABLE`.
- `SCORER_VERIFY_HASHES` (2026-11-03): `all` (default) hands the resolver every
  hash on the request; `rule` hands it `rule_artifact_hash` alone and treats a
  request without one as UNBOUND (`basis` starts `rule-artifact: unbound; `,
  then the fact is scored). `rule` without the resolver block, or any other
  value, refuses the boot. With a resolver configured, verification precedes
  the fact lookup in both modes: an unverifiable citation never reaches the
  fact source.
- `KeArtifactResolver` indexes a directory of `.kew` files once, lazily, by
  manifest artifact hash; a file that does not decode as a canonical artifact is
  simply absent from the index, so requesting its hash fails closed. `verify()`
  returns `True` only if EVERY hash the gate sent is present, verdict-`verified`
  under the configured keydir/context/policy/registry evidence at the configured
  export instant, and re-addresses to the exact hash requested. The export
  instant is explicit — **no wallclock**, so determinism stays testable.
  Malformed input JSON raises rather than returning `False`: a config bug is an
  internal error, which also fails closed but with a distinct, diagnosable
  `basis`.
- **Hashless verify is refused.** `verify()` with no hash at all returns
  `False`: `all([])` is `True`, which would be fail-open. This is the
  scorer-side twin of invariant 2's non-vacuity (§5.1).

**The wheel is absent on Windows-local BY DESIGN** (it only builds on
Linux/CI — never rebuild a binding). Wheel-dependent tests **skip visibly**; a
skipped test is never a green one.

The service is run with `python -m scorer` (`SCORER_HOST`/`SCORER_PORT`); the
FastAPI title is `intent-scorer`.

---

## §9 Fixture discipline

Golden JSON pairs live at `core/contract/scorer/` — `request-<case>.json` /
`response-<case>.json` for six cases: **pass, fail,
unevaluable-unknown-criterion, volatile-dispatch, hashes-present,
action-digest**.

- The Go side (`core/internal/scoring/scorer_test.go`) asserts `EvalRequest`
  marshals **byte-identically** to each request fixture and decodes each
  response fixture to the expected `Score`.
- The Python side (`core/scorer/tests/test_fixtures.py`) parses each request
  fixture with pydantic and asserts its serialized response equals the response
  fixture byte-for-byte.
- Python locates them at `core/contract/scorer` by default;
  `SCORER_CONTRACT_DIR` overrides. **If absent, those tests skip visibly — a
  skipped fixture test is never a green one.**

These fixture bytes are the ONLY surface shared between the two languages, and
they are **frozen**: changing them is a wire change requiring both lanes to
re-green in the same commit.

**Neutrality exemption.** The fixtures carry a domain criterion name
(`"balance"`) from the plane's original deployment, so `core/contract/scorer/`
is exempt from the core-neutrality gate (§5.1 invariant 8), along with the two
files that reproduce those bytes:
`core/internal/scoring/scorer_test.go` and
`core/scorer/tests/test_fixtures.py`. The exemption is byte-pinned and
fixture-coupled, not a judgment call — it is stated explicitly in
`neutrality_test.go`. Regenerating the fixtures with neutral exemplar names
(both lanes re-greening in the same change) is a recorded follow-up, carried
in the maintainers' working notes.

### §9.1 Feed fixtures and the verifier twins (2026-08-08)

A second frozen surface extends the same discipline to the feed:
`core/contract/feed/` holds `events-good.jsonl` (one intent per terminal
class, NEUTRAL exemplar names — no §9 exemption applies or is needed),
`events-tampered.jsonl` (the good fixture with ONE detail byte changed — the
standing mutant), and the expected canonical reports `report-good.txt` /
`report-tampered.txt`. Three more since 2026-12-29: `events-before-binding.jsonl`,
the good fixture as the gate wrote it before `BOUND` (§2.3), which is never made
again; `events-binding-faults.jsonl`, one grant in version 1 for each fault of a binding,
with every hash made to recompute, so that the fault alone is what refutes; and
`events-odd-text.jsonl`, written by hand, with text that two languages' decoders
could read differently. Their reports are `report-before-binding.txt`,
`report-binding-faults.txt` and `report-odd-text.txt`. A sixth since 2026-12-30:
`events-member-names.jsonl`, with one intent for each way to give a member's name a
second reading and two for a `scorer_id` that is no text, and its `report-member-names.txt`.
Three more since 2026-12-31: `events-binding-version-1.jsonl`, the good fixture as the gate wrote it
before version 2 of `BOUND` (§2.3), which is never made again; `events-scorer-says.jsonl`, with
grants of both versions in one file and each word that a report has for them; and
`events-scorer-says-faults.jsonl`, one grant for each fault of the two new members and of
`scorer_id`. Their reports have the same names with `report-` and `.txt`.

- The **generator test** (`core/internal/gate`) re-drives the good fixture's
  scenarios through the real gate into a temp feed and asserts the produced
  `events.jsonl` matches the frozen bytes — the fixture can never drift from
  the gate that emits it. For the faults it has the same gate make one grant
  each, and then does the fault to its records.
- The **Go verifier** (`verifier/`) and the **Python twin**
  (`verifier/pyverifier/`) each run the nine fixtures and byte-compare their full
  report against the frozen expected reports: `VERIFIED` on good, on the two
  feeds from before and on the scorer's words, `REFUTED` on tampered, on the faults of both
  kinds, on the odd text and on the member names. If the fixture directory is absent those tests **skip
  visibly** — a skipped fixture test is never a green one.

**Verifier verdict semantics (contractual):** tri-state, like the gate it
audits — `VERIFIED` / `REFUTED` / `UNVERIFIABLE`, and unevaluable never
collapses into pass: an empty feed, an unparseable non-trailing line, an
unknown event type, or a terminal-position record carrying NO
`trajectory_hash` in an intent without an ACHIEVED (a pre-amendment or torn
intent) is `UNVERIFIABLE`, never `VERIFIED`. With an ACHIEVED anywhere in it,
such an intent is `REFUTED achieved-without-hash` (2026-12-31), unless an earlier
check decides, as with an unknown event type. No gate ever wrote such
an approval, and a gate that starts on the feed gives it out.
`REFUTED` is reserved for positive contradiction: a committed
hash that fails recomputation, a `seq`/`intent_seq` gap or duplicate, a
missing/mislocated DECLARED, a hash on a non-terminal record, a second
ACHIEVED for one intent or one idempotency key, or an ACHIEVED /
SHADOW_RECORDED record missing `idempotency_key` or `intent_spec_hash` — the
two fields the gate structurally guarantees nonempty on a grant.
`rule_artifact_hash` is an opaque artifact-plane passthrough a deployment may
legitimately omit: its absence is never a finding (ruled after the verifier's
first live run refuted a correct feed on it; the good fixture pins the
ruling with a grant that carries none). Overall verdict: `REFUTED` if anything refuted, else
`UNVERIFIABLE` if anything unverifiable, else `VERIFIED`; the CLI exits 0
ONLY on `VERIFIED`. The verifier reads `events.jsonl` directly and MUST
reproduce the store's read tolerance exactly (§2.3): trim trailing `\r\n`,
tolerate a torn/blank TRAILING line, never rewrite. Recomputation parses
records and re-derives hashes from raw field bytes (UTF-8 byte lengths, never
character counts); it never re-serializes a record for comparison. A byte that is
no UTF-8 and a `\u` escape that is half of a surrogate pair are each read as one
U+FFFD, in a member's name too. A line that is no object, or holds `NaN` or an infinity, does not parse; a
`null` for a text that they read is a bad record. A line nested deeper than 100 levels is not
read, and is `unparseable-line` also as the last one without its end: how deep
a JSON reader goes is its language's matter.

**A line has one reading (2026-12-30).** `feed REFUTED member-name:<line>`, once for a line: the line is an
object, and among its own members a name stands that is one of §2.3 (the ten of a record,
`scorer_id` included) but for its letters, or two names stand that are the same but for
their letters, whether §2.3 has them or not. The letters are folded so and in no other way:
A to Z as a to z, U+017F as `s` and U+212A as `k`. For the names of §2.3 that is what Go's
decoder takes; what a library calls lower case or case folding is another set. A JSON
escape that denotes the same characters is the same name. The check comes before that of
the values, and the line's record is not taken, as with `bad-record`. A name that is none
of these is passed over where it stands once, and so are the names inside a member's
value: a later gate may add members. Whoever adds one to §2.3 adds it to both verifiers, and names it so that it is
none of the others in other letters. `scorer_id` is a text where it stands, or the line is a
`bad-record`: before, the verifiers passed over another value there, and the gate, but for
a `null`, over the whole line, so that an approval could be missing at the gate and
`VERIFIED` here.

**What a report takes from the feed it writes in printed signs alone (2026-12-31):** an
intent's id, an event type that is not known and a key. A backslash is two, and any character
but `!` to `~` is `\u` and four small hex digits, one above U+FFFF as its two halves. Before, a
carriage return in a type could hide the rest of its line on a terminal, a line end in an id put
made-up lines into the report, and a long row of spaces could push a verdict out of sight. No id
and no type that a gate writes holds such a character. A key is its caller's text: the report on a
gate's own feed reads otherwise only where it names a key that was approved twice, as a gate of
v0.1.1 could (§7.2). `report-odd-text.txt` was made anew for it.

Since 2026-12-29 an intent whose records stand in the file in another order than
their `intent_seq` is `REFUTED intent-seq-order:<n>`, where n is the first place
that is wrong.

**What a grant's records say of each other (2026-12-29).** For an intent whose
hash recomputes, the verifiers then compare, in this order, and report the first
that fails:

| Report | When |
|---|---|
| `REFUTED bound-misplaced` | in any intent, a `BOUND` record that is not directly before the `ACHIEVED` record that ends it |
| `REFUTED key-not-reserved` | on a grant, the record before `ACHIEVED`, or before its `BOUND`, is not `IDEMPOTENCY_RESERVED` with the grant's `idempotency_key` as its detail |
| `UNVERIFIABLE bound-version` | the detail of `BOUND` begins with `{"binding_version":`, a whole number above 2 without a leading zero, and `,` |
| `REFUTED bound-form` | the detail is not byte for byte the form of §2.3 for its version; in version 2 `trust_root` is not 64 lowercase hex digits, or `scorer_says_given` has no entry, a name that is empty, holds a colon or stands twice, a first word that is none of `yes`, `no`, `unsaid` and `forced`, a second that is none of these and not empty, or `forced` beside another word; `action_digest` or `unit_record` is neither empty nor 64 lowercase hex digits; `unit` or `unit_version` is not as §2.6 has them; or these two, `unit_record` and `owner_keyid` are not all given or all empty |
| `REFUTED bound-spec-mismatch` | its `intent_spec_hash` is not the grant's |
| `REFUTED bound-rule-mismatch` | its `rule_artifact_hash` is not the grant's |
| `REFUTED bound-digest-mismatch` | its `action_digest` is not empty and the grant's key does not end in `:` and that digest |
| `REFUTED bound-criteria-mismatch` | version 2: the names in `scorer_says_given`, each followed by `:PASS`, are not in the same order the details of the intent's `SCORED` records; or those with a second word are not so the details of its `RECHECK` records |
| `REFUTED bound-scorer-id` | version 2: a `SCORED` or `RECHECK` record of the intent has another `scorer_id` than `forced` where the words are `forced`, or than `live` where they are not. One that is left out is another |

A verified grant's line in the report has behind `VERIFIED` a word that says how much of it
this covers: `grant:unbound` (no `BOUND`, as gates wrote it before 2026-12-29),
`grant:bound` (no digest of the action in it) or `grant:bound-action`. Behind it the line of a
grant with version 2 has a second word, on what the scorer said of the action's bytes (§2.3):

| Word | The words in `scorer_says_given`, the empty ones left out |
|---|---|
| `scorer-says:given` | each is `yes` |
| `scorer-says:part-given` | some are `yes`, and some `no` or `unsaid` |
| `scorer-says:not-given` | none is `yes`, and one or more are `no` |
| `scorer-says:nothing` | each is `unsaid` |
| `scorer-says:forced` | each is `forced` |

Neither word
changes a verdict or an exit. The verifiers never see the policy, so they do not know that
these were its criteria, and they cannot tell whether a scorer told the truth. A gate that writes `BOUND` writes it on every
grant, and so with version 2. So an unbound grant after a bound one in a feed, or one of version 1
after one of version 2, is for the reader to ask about: an older gate can have run in between
(§2.3). The verifiers do not refute it.

---

## §10 Provenance

This document was consolidated on **2026-08-03** from a four-file amendment
chain, which it **replaces in full**:

| Replaced file | Contributed |
|---|---|
| `CONTRACT.md` (slice 1) | lifecycle, intent/audit/scoring/adapter/idempotency surfaces, invariants 1–6, the gate algorithm |
| `CONTRACT-DURABILITY.md` (durability + emit-and-observe) | `internal/durable`, `OpenStore`, the emit-only gate, the V2 server surface, the acceptance successor map |
| `CONTRACT-SCORER.md` (the `/ml/evaluate` seam) | the wire protocol, both fail-closed matrices, the Python service, the golden fixtures |
| `CONTRACT-INTERFACE.md` (2026-08-02) | role vocabulary, the four-route surface, the thin-spec defense, cause classes, `ACHIEVED` as the public term |

The chain resolved conflicts by **later-wins**; this document states only the
winners, so the amendment framing is gone. **Git history holds the originals**
(baseline commit `a290d17`); it is the only lineage record and no summary here
substitutes for it.

**Amendments folded in by the 2026-08-03 repositioning**, applied throughout
above rather than annotated inline:

- Module path renamed from the pre-repositioning monorepo path to
  `github.com/hossainpazooki/intent-plane`.
- Go tree moved under `core/`: `cmd/server` → `core/cmd/server`, `internal/...`
  → `core/internal/...`, `contract/scorer` → `core/contract/scorer`.
- Gate env `TIC_DATA_DIR`/`TIC_SCORER_URL`/`TIC_ADDR` →
  `INTENT_DATA_DIR`/`INTENT_SCORER_URL`/`INTENT_ADDR`.
- Python service `scorer/` → `core/scorer/`, package `tis` → `scorer`,
  distribution `treasury-intent-scorer` → `intent-scorer`, env `TIS_*` →
  `SCORER_*`, and the two test-env directory overrides re-prefixed to
  `SCORER_CONTRACT_DIR` and the goldens override (renamed again on
  2026-08-16, below).
- Server binary `bin/tic.exe` → `bin/intent-gate.exe`.
- Domain exemplars in core vocabulary neutralized (`sample-action`,
  `alpha`/`beta`/`gamma`, `per-actor`); the frozen wire fixtures keep theirs
  under the §9 exemption.

**Amendment 2026-08-16 — resolver and goldens env vars de-named.** Two
scorer environment variables carried a codename for a sibling system that
has no meaning outside the maintainers' private estate, in a repository that
is public. They are now named for what they hold:

- resolver verify inputs → `SCORER_VERIFY_INPUTS_DIR` (§8 table above).
- wheel-lane goldens (tests only) → `SCORER_GOLDENS_DIR`.

This is a **breaking config-surface change with no compatibility shim**, by
explicit operator ruling. The retired spellings are not listed here — git
history holds them, per the lineage note above. Operators must migrate:
setting only a retired name leaves all three resolver variables unset, and
§8's all-or-nothing rule then selects `NullResolver`, so a server that was
verifying **silently stops verifying** rather than refusing to boot. That
outcome is the known, accepted cost of taking the shim-free path; it is the
one case in this document where the "never silently not-verify" rule is not
mechanically enforced against a stale deployment.

**Amendment 2026-08-18 — internal references de-numbered; goldens wiring
made explicit.** By operator ruling, two reference classes that resolved
only inside the maintainers' private estate were removed from this public
repository:

- **Private decision-record numbers de-numbered.** References of the form
  `ADR-NNNN` pointed at decision records a public reader cannot follow. Each
  reference now carries the decision's substance and status in place
  (e.g. "governance decision Proposed, not ratified"; "until production key
  authority lands (R1)"). No decision's status changed — only the pointer
  form. The R1–R4 stage labels remain: they are defined publicly in
  `docs/assurance.md`'s stage table.
- **Third-party project internals re-architected away.** The scorer's
  wheel-lane tests knew a sibling project's repository name and directory
  layout (a filesystem fallback beside this checkout). The lane's wiring is
  now `SCORER_GOLDENS_DIR` ONLY — explicit configuration, no layout
  knowledge; unset means a visible skip, never a guess. Upstream documents
  are described by role ("the upstream kind-aware policy"), not by name or
  number.

Both classes — plus the 2026-08-16 scrub's codenames — are now **pinned at
zero mechanically** by `TestInternalReferencesAbsent`
(`core/internal/contractcheck/internal_refs_test.go`), so a future port from
the private estate that re-introduces one fails the gate instead of
shipping.

**Deliberately NOT carried forward** (build-phase scaffolding, spent once the
build landed; recoverable from git history if ever needed): the three
file → owner maps that allocated files to parallel build agents, and the
phase-0/phase-1 scaffold-then-build narrative that went with them. No exported
name, signature, wire key, route, env name, or normative rule was dropped with
them.
