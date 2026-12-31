# Integration — what a platform team embeds

For the team that owns how agents call tools. You embed the gate once at the
framework layer and every agent inherits it: declare the intent, await the
terminal, proceed on `ACHIEVED` or surface the refusal.

**The disciplines below ship as code**: the `declarant/` package (Go,
`CONTRACT.md` §2.7) — exact wire marshal, `DeriveKey`, a total terminal
classification with fail-closed `Unknown`, the 500-edge feed consult, and the
cursor poll — plus the `intent-declare` CLI, which exits 0 only on a grant
answered to that call (3 on a shadow record, 4 on a grant read back from the
feed; §2.7 has the table). `force_scores` exists in no
declarant type. This page remains the normative walkthrough; the package is
its executable form.

## The shape of the integration

Declaration is **one synchronous request** (`POST /v2/intents`) that returns
the terminal — no asynchronous state machine to build. Refusal reasons form a
**contractually closed set** (`CONTRACT.md` §3.3 — adding a cause amends the
table first), so the framework switches on stable strings and version skew
fails loudly (`DisallowUnknownFields`: any speculative extra field is a 400).
A declaration has at most 1 MiB, counted as it is sent; a larger one is a 400
too (`SDKBug` in both clients), and spends nothing. A signed specification that does not fit into it goes
into the gate's store, and the declaration names its hash.

The declarant supplies: `episode_seed` (a new one for each declaration, a retry
included: the gate answers a seed it has seen with a 400), the idempotency key and scope, the spec's content address
(`intent_spec_hash`), and optionally a `spec_envelope` (the hybrid wire path
for attested specs). Criteria never ride the wire — the field does not exist.

It can also supply `action_digest`, the SHA-256 of the action's canonical bytes,
which is the digest that ends a derived key. The gate then answers `400` if the
key does not end in `:` and the digest, or if the digest is empty or `null`. It
gives it to the scorer with every question and writes it into the grant, so that
a reader of the feed can say for which bytes the grant was made (`CONTRACT.md`
§2.2, §2.3). Whether the scorer looked at those bytes is up to the scorer.

**Rule code can read what a call contains, if you hand it over.** For LangChain tools
see [Rules on a call's arguments](#rules-on-a-calls-arguments), for reports and CDM steps
[Rules on what a report says](#rules-on-what-a-report-says). With the Go or Python
client you can do it yourself, as the [two-firm demo](https://github.com/hossainpazooki/cross-firm-mandate-check)
does: it sends the digest and keeps the message under it, and its scorer finds the
message there and hashes it again before it reads it.

## The two disciplines the framework owns

1. **Derive the idempotency key deterministically from the action's
   identity.** Never a fresh UUID per attempt — that deletes the
   at-most-once (dedup) property. Never too coarse — reservations are permanent, so
   a key that collides across genuinely distinct calls bricks the second
   call forever. A workable shape:
   `<scope>:<agent-run-id>:<tool-name>:<sha256(canonical-args)>`.
2. **Settle side effects only from observed `ACHIEVED` records in the
   durable feed** (`GET /v2/events?since=<cursor>`), treating the
   synchronous response as UX. Persist `next_since` durably; the feed is
   poll-only — the gate never calls out.

A collision (`FAILED_AT_DISPATCH` / `idempotency-collision`) means the
action already happened or was reserved: reconcile from the record, never
mint a new key to get past it. On an HTTP 500 the terminal is indeterminate
(a key may be reserved with no `ACHIEVED` record): consult
`GET /v2/intents/{id}/events` before deciding anything.

## When the gate does not start over a used key

The gate keeps used keys in `idempotency.jsonl` and in the feed. If a line of the first file is
damaged, or the file is missing beside a feed with records, a used key may be lost. The gate
then does not start, so that nothing is done twice. Its log names the lines.

**Stop the gate before you change this file.** Many tools put a new file in its place, and a gate
that runs goes on writing into the old one. The feed still has what it approves then, and the next
start writes it back, but only if the feed is whole. Keep each file that you replace. In this order:

1. **Was this file, or the feed, copied or restored?** Then get a whole copy first. Back up and
   restore the two files together. The numbers in the log are not those of the copy's lines: do
   step 2, start the gate, and go on only if it stops again, by the lines that it names then.
2. **Compare the approvals with what was done.** Write a line `{"key":"...","id":""}` for each key
   that is missing, and begin on a new line. The file is UTF-8, and a key is written as JSON writes a text. Do not edit it with Windows
   PowerShell 5: it garbles letters outside ASCII, and `>>` writes UTF-16. The keys that the feed
   still holds are back already, and so are those that the gate could read on a damaged line.
3. **Look at the lines that the log names, before you take them out.** If you can read a key on
   one of them, write a line for that key too, unless it also stands on a whole line that
   is not named. The gate cannot read a key behind a damaged name.
4. **Take those lines out, all at once or from the last to the first:** the numbers move when a
   line goes. The gate starts again. Do not start an older gate instead: it passes
   over such lines, and may approve a used key again.

A line that broke off does not stop the gate. Its log names the first five at each start. You can
take them out too, with the gate stopped: a key that the gate could read there stands on a line
of its own.

After you restored an older backup of both files, the gate cannot see that newer approvals are
missing. Nor can it if both files are gone, as with a data folder that is not mounted: that is a
first start. Compare with the systems that acted before you start it. **Copy the two files together.**

**To set the feed aside and begin a new one:**

1. Keep your callers away until step 5. Stop the gate and back up both files. An old gate that goes on
   beside the new one, at another address, would approve the same keys.
2. Start a gate of v0.1.2 or later on the old feed once. It writes the keys that stand in the feed
   alone into `idempotency.jsonl`; without that they could be approved again. If it does not start, do
   the four steps at the head of this section first, and then this one again.

   If its log says that lines of the feed were not read in full, look for a key on each of them. The
   log names only the first five; `intent-verify` names each one, but for a last line that broke off,
   so look at the end of the file too. Stop the gate, write a line for each such key into
   `idempotency.jsonl`, as in those steps, and start it once more. Its log names the same lines again;
   go on. An approval on such a line may never reach a consumer: compare it with the systems that acted.
3. Let each consumer go on from the number that it saved until an answer has no more records, and act
   once for each key. What it has not read by then, it misses. Then stop the consumers.
4. Stop the gate, move `events.jsonl` away and keep it: it is the second copy of the older keys.
   Leave `idempotency.jsonl` where it is.
5. Start the same gate again, then each consumer at 0, with its own list of what it has already done,
   and then let the callers back. The new feed counts from 1, and the gate gives no record of a call that
   was made before: for those, the old file answers.

## When a policy's shared revocation file cannot be read

`control stop` or `control revoke` says so. See first whether you have the right to read the
file. Two commands of v0.1.1 or earlier at the same moment can leave it damaged. Every gate on
this store then refuses under that policy, which is what whoever revoked it wanted. So:

1. **Leave the file where it is, and let each key that revoked the policy repeat its `revoke`
   or `stop` with the new command, at once.** A command that ends with exit 0 has given
   its key a file of its own, and updated gates that hold this key give a reason again in place of
   `unreadable-tombstone`. If a `stop` ends otherwise, revoke the hash with `control revoke` and the
   same key.

   **This protects updated gates alone.** A gate of v0.1.1 or earlier reads the shared file and no
   other, and an older command can still replace that file. Then each such gate approves that does
   not hold that command's key, whoever has repeated. An updated gate approves then if it holds only
   a key which has not repeated yet. So the step is done when each key has repeated and neither an
   older command nor an older gate is in use on this store any more.

That is all then, unless a gate that trusts none of these keys has to approve under the policy. Only
then take the file out, in this order:

2. Update every gate that reads this store. An older one reads this file alone. It can approve
   as soon as the file is out, and it goes on if it does not trust the key that fills the name again.
3. See that each key that revoked has done step 1 with exit 0. **If you cannot say which keys
   had revoked, leave the file.**
4. Keep a copy of the file, `<hash>.revoked.json` in the store. Take it out, and repeat one of the
   commands of step 1. If it ends with exit 0, a file is at that name again.
   If a `stop` does not, revoke the hash with `control revoke`.

## Retry semantics follow reservation position

The key is reserved at the dispatch edge, after the volatile re-check and
before `ACHIEVED`. So: a `FAILED` at declaration or a `volatile-recheck`
stop never reserved the key — same-key retry is safe once facts change.
`ACHIEVED` reserved it — a same-key retry correctly collides.
`unevaluable:*` refusals are "cannot evaluate", never "denied on the
merits": retry with backoff on outages; route thin-spec shapes
(`empty-criteria`, `invalid-volatility`) to the spec owner, not the agent.

## Posture caveats to state, not hide

The feed read surface is unauthenticated by design — network isolation is a
deployment decision your platform owns. `force_scores` exists for test
posture only and is refused unless the server booted with
`INTENT_UNSAFE_FORCE_SCORES=1`; never expose it in any SDK type, sample, or
doc. Zero-config is fail-closed: a gate booted with no trust root and no
scorer URL authorizes nothing.

**The gate does not check its own feed when it starts.** It gives your consumers what
stands in the file, also after somebody edited a line. If others can write in the data
folder, run the `intent-verify` of your gate's version on `events.jsonl` before each start, or of the
newest version that wrote there if you set the gate back; one of
v0.1.1 or earlier lets more edited files pass here. (Before the first one there
is no such file, and it ends with exit 2.) Do not start where its last line says
`RESULT: REFUTED`, but for the one case below. `RESULT: UNVERIFIABLE` also ends with exit 1. Then read
the lines above it:

- `no-terminal-hash` names a run that has no hash and no approval. The run broke off, or
  somebody took its end out, an approval or a refusal: the file does not show which.
- `unknown-event-type` or `bound-version`: do not start. If a gate that is newer than your
  verifier wrote there, look again with the verifier of that gate's version.
- `unparseable-line` can be a write that broke off. The gate gives out nothing from such a
  line, and an approval that stood there is gone.
- `empty`: there is nothing to check yet.

**The one case:** `REFUTED duplicate-achieved-key` can be true of a feed that nobody touched: an older
gate may have approved that key twice. Compare each such approval with the systems that acted, and
never repeat an action because a second approval is there. If that is the feed's only fault, set it
aside and begin a new one, as the end of "When the gate does not start over a used key" says.

What you find so are edits by somebody who did not compute the hashes again. Who does gets
`VERIFIED`, as the README says. So does who only moves a whole run, or takes one out, and
numbers the lines anew: `seq` is under no hash. Who puts in a run with no hash and no approval gets
`no-terminal-hash`. A consumer that reads on from a number can then get an approval twice, or never.

The gate says in its own log at its start how many lines it could not read in full, and
names the first five; that is a notice and no check, and an edited line that reads well gets
none. A gate of v0.1.1 or earlier also takes a member whose name stands in another letter
case; the verifiers find such a line since 2026-12-30.

**Whoever can read the feed can test guesses.** The feed holds the keys of
approved and shadow calls. The adapters end a key in a plain SHA-256 of the call's
arguments or, for a report or a CDM step, of the report's identifiers. Simple
values can be found by trying.

**A policy written by hand (2026-12-30).** A policy in which a member stands twice or
is not spelled exactly, that something follows, or that is not in UTF-8 is refused now,
and so is one that leaves out the `threshold` of a criterion, which counted as 0, or its
`name` or `volatility`. Before, the gate could hold to another policy than the one that
your reader showed you. The drafts of `authoring` are in good form, but it writes a
`threshold` of 0 where its source has none.

- **Before you update a gate, look for such policies in its store:**
  `control show -root root.json -store specs`, with the new `control`. `root.json` is the gate's
  own trust root, the file that its `INTENT_TRUST_ROOT` names: under another one a policy that
  somebody revoked can be `refused` here. Run it as a user who may read what the gate reads. The command writes nothing,
  so it may run before the gates are updated. It says of each policy what the updated gate
  will answer for it, prints it as that gate reads it, and of one that is refused says why. One that
  somebody revoked is `revoked`, whatever its form: do not bring it back. Show the envelopes
  that your callers send, too: `control show -root root.json -env <file>`.
- Of those that are `refused` for their form, write each one that you still want properly, sign it
  again, publish it and give your callers the new hash. A policy of a unit needs a greater unit
  version and a new record then. The updated gate refuses the old one as
  `unevaluable:unattested-spec`, and its own log says why.
- Where the reason is another one, such as a record that is missing or no signature by a trusted key,
  find out why before you mend it: somebody may have wanted that.
- **Revoke the old one too,** once your callers have the new hash: a gate that is not updated
  yet still approves under it. `control revoke` does it, or `control stop` for a whole unit.
  If the command says that the shared file holds no tombstone by this key, another key's or
  something else stands there. A gate of v0.1.1 or earlier for which that does not count then
  approves on until you update it. The command does not say so where the shared file holds your
  own key's tombstone under a key id that an older gate does not hold; that gate approves on too.
- **Read each enforced policy once in that output.** A policy that `promote` made from such a
  draft is in good form, so nothing refuses it, and it can hold another criterion than the
  draft showed you.
- For a line `pinned, not in the store` ask whoever holds the envelope for it, and show it
  with `-env`. Its first line has to name the same hash. If the command refuses the envelope for its
  form, it prints no hash: then take the SHA-256 of the bytes that its `payload` holds in Base64, as
  they are. If that is the hash of the line, the policy is one of those to write anew, and this is the
  hash to revoke. For `pinned, and its envelope cannot be read` look
  first why the file in the store cannot be read. If the policy names a unit that nobody
  stopped, publish it: no caller can bring a policy of a unit. If somebody stopped the unit,
  revoke that hash and leave it unpublished.
- `attest` and `promote` now print the policy that they sign. A script that reads their
  output takes the last line.
- `unit-record show` gives the reason behind `unattested` where the policy's form is that
  reason, and `unit-record explain` says of
  an approval under a refused policy that it cannot read the policy, and why. If the approval has no `BOUND` record, its unit is not shown.

## What an approval says of its content (2026-12-31)

A call can be approved although no rule had its content: a scorer answers from a fact of its
own, or its rule code cannot be given any. The approval record now says what the scorer said
of it, for each criterion, and the verifiers sum it up behind `grant:bound` or
`grant:bound-action`:

| Word | What to do |
|---|---|
| `scorer-says:given` | by the scorer's word, each criterion was answered by code that was given the bytes. Whether it read them is in your rule code |
| `scorer-says:part-given`, `scorer-says:not-given` | read the entries of `scorer_says_given` in the `BOUND` record. A criterion that judges the content and says `no` was passed without it. One that does not, such as "is the desk open", is harmless |
| `scorer-says:nothing` | your scorer does not send `action_given`, or sends `null`. Update it, or let your own send it (`CONTRACT.md` §2.4) |
| `scorer-says:forced` | a test setting. Never act on it |

**The gate refuses nothing for a `no`.** If an action must not follow without the content,
whoever acts has to look, before it acts.

**The order of the update.** See first whether the new version takes your trust root's file:
`control show -root <file> -store <folder>` says what is wrong with it. If it does not, mend the file
before you update a gate, and before you need the new `revoke` or `stop`: all of them refuse it, while
an older gate runs on. The mended file has to hold every key that the older gate holds: such a gate
takes `keys` twice, or `Keys` beside `keys`, as one list of both, and of a key id that stands twice the
last. Do it as "Before you change a name" below says: the comparison at its end for every mend, the
rest where a key's name changes, and with the commands of v0.1.2, which still take the old file.

Then update what reads a verifier's report, since such a line has one word more; then both
verifiers, `unit-record` and whatever else reads `BOUND`; then gates and scorers, in either order. A
verifier from before answers `UNVERIFIABLE bound-version` for a whole feed without a fault as soon
as it holds one such grant. If you set a gate back, keep the new verifier. If you run a scorer of
your own, look first whether it sends a
member `action_given` for another purpose: `yes` would be believed, and any other value than
`yes`, `no` and `null` refuses.

**Keep your trust root's file as it was,** each time you change it. The record holds its digest,
and only the file says whose key an `approving_keyid` was. `unit-record explain` says whether the
trust root that you give it is the one of the approval, if the record is of version 2. It does not check
the feed; the verifiers do.

**Before you change a name that you gave a key by hand** in that file, update each gate of v0.1.1
or earlier to v0.1.2. Such a gate reads the shared file alone, so with the new name it approves under
each policy whose revocation there states the old one, repeated or not. Then let whoever holds the key
repeat each `revoke` and `stop` that was made under the old name, with the command of v0.1.2 or later
and with the file as it is: `signatures` in each `<hash>.revoked.json` of the store says who signed.
A command of v0.1.1 or earlier filed a revocation under the name alone, so with the name gone every
gate approves under that policy again. If nobody can sign with the key any more, copy each
`<hash>.revoked.json` that it signed to `<hash>.revoked.<digest>.json`, where the digest is the
SHA-256 of the key's 32 bytes in lowercase hex: there it counts by the key, whatever name it states.
Then compare `control show -root <file> -store <folder>` with the old file and with the new one: what
was `revoked` has to be `revoked` still, and where a policy was `refused` and `resolves` now, ask why.

A policy that the key approved under the old name is refused then, but not for good: the name is not
signed, so whoever can write the store can put the new one in, without the key. Where the store has
only the pin of a policy of no unit, a caller can do it too, in the envelope that it sends with a
declaration; `control show` says `pinned, not in the store` there, before and after. Revoke what must
not come back, and sign the rest again. A unit whose record names the key as its owner needs a new
version.

**Two approvals of one action no longer have one hash** if the trust root or the scorer's words
differ. Compare their `SCORED` and `RECHECK` events instead.

## The clients never follow a redirect (2026-08-20)

Both SDK clients decline HTTP redirects. If you front the gate with a proxy
that answers a declaration with a 301/302/303, the SDK will not comply: an
ordinary HTTP client downgrades that POST to a GET and DROPS the declaration
body, so the redirect target receives no declaration at all — and an
`ACHIEVED`-shaped 200 from that target would then read as authorization for
an action nobody declared. A 3xx is therefore treated like any other
unexpected status: the per-intent feed is consulted before anything is decided,
and an unreachable feed decides nothing (`Indeterminate`). The gate's own
outbound call to the scorer seam follows the same rule — a 3xx answer to
`/ml/evaluate` is `Unevaluable`, never a criterion pass (`CONTRACT.md` §2.4;
the declarant-side rule is §2.7).

What this means operationally: an https-upgrade redirect, a moved path, or a
path-rewriting proxy in front of the gate surfaces as refusals rather than
as silent compliance. Point the SDK at the gate's final URL. **The rule
dates from 2026-08-20** — it was added after a mutation pass found the hole
in both shipped clients, so an SDK build older than that date does follow
redirects. Until 2026-12-27 the Go client also followed them on an
`http.Client` that the caller supplied.

## LangChain: gate a tool in one call

For LangChain runtimes the embedding discipline ships pre-wired
(`declarant/pydeclarant/langchain_adapter.py`, optional — it imports
`langchain_core`, with neuro-san's below the exception to pydeclarant's stdlib-only
rule; `declare.py`, `client.py`, and `gating.py` are stdlib-only):

```python
from client import Client
from langchain_adapter import gate_tool, IntentRefused

gated = gate_tool(
    my_tool,                       # a LangChain tool with a pydantic args_schema
    Client("http://127.0.0.1:8080"),   # bounded by default (30s)
    intent_spec_hash=SPEC_HASH,    # content address of the attested spec
    scope="per-actor",
    run_id=agent_run_id,
)
```

The gated tool executes ONLY on `Proceed`. Every other outcome raises
`IntentRefused`, which carries the §2.7 classification (`class_`,
`terminal`, `reason`), the machine-readable `same_key_retry_safe`
position, and prose `retry_guidance` — the wrapped tool function is never
called, so the worst case is an action that wrongly waits. What the
adapter takes off your hands:

- **Canonicalization** (§2.7's caller duty): schema-validated keyword args
  are canonicalized by a fixed recipe (pydantic models via
  `model_dump(mode="json")`, values that are whole floats as integers, then
  sorted-key compact JSON), so
  omit-vs-explicit defaults and dict-vs-model inputs derive the SAME
  idempotency key. String/positional input is refused before any
  declaration — it would fork the key — except for a tool that takes no
  arguments, where LangChain drops it. The tool runs once, with the arguments
  that were keyed. `CONTRACT.md` §2.7 lists where one action still makes two
  keys.
- **Upgrading across 2026-12-28.** Before, `500.0` was keyed as it stands, and now
  as `500`. The key of every call that holds a whole float as a value changed, so
  a call declared before the upgrade and tried again after it can run twice. Establish
  what became of the open calls first.
- **Refusals before anything is declared.** Only tools with a pydantic
  `args_schema` and a body that works, sync or async, are gated, and not all of
  those. `gate_tool` raises `TypeError` for a tool that it can tell it cannot gate;
  §2.7 has the list. Among them are:
  - tools from an MCP server through `langchain-mcp-adapters`: their `args_schema`
    is a JSON schema. It does not say what the server fills in for an argument that
    is left out, so one action could get two keys and run twice;
  - neuro-san's own tools, known by their package: other arguments than the
    approved ones can run, and a retry can be a new action. A function of yours that
    calls such a tool is not recognized;
  - tools without a body that works. One that always fails with another error than
    `NotImplementedError` is not recognized: the call can be approved, and then fails;
  - tools whose async body does not take the arguments of the schema, or whose class
    has, beside an async body, its own `ainvoke` or `arun`. This holds if you only call `invoke` too, where
    v0.1.0 gated the tool. Take the async body away, or make it fit.

  A call that leaves out a field whose
  `default_factory` may give a new value each time is refused, with the
  exceptions that §2.7 names: give the value.
- **Per-call intent scoping**: each invocation declares under its own
  FRESH intent (episode seed = the idempotency key plus a per-invocation
  nonce — same-key retries never reuse an intent id), so the 500-edge
  feed consult reads the calling intent's records, never another call's.
  A `Proceed` read back from that consult means that the action was
  authorized and the answer was lost: this call did not execute it, and the
  adapter refuses (`ALREADY_ACHIEVED`). Establish from your own records
  whether the action ran; execution requires a fresh synchronous `Proceed`.
- **Async**: `ainvoke` runs the tool's async body where it has one, and else the
  sync one in a thread, as LangChain does. The key is the same by both ways.

### When the caller of a gated tool leaves

A caller of `ainvoke` leaves when its time limit passes or its agent stops. From
then on no action begins, and one that has begun goes on. The caller has control
again when it has ended, or after 20 seconds, whatever its own limit says; an
async action then has 5 seconds more to stop. Give `gate_tool` another number of
seconds as `finish_within` for a tool that takes longer, or for a program that has
to stop sooner; with 0 that time is over at once.

After that time an async action is asked to stop, and a sync one goes on alone.
**Unless it is known to have ended, its outcome is unknown.** It may have done its
work before it stopped. Nothing is tried again by itself, and the same call is
refused, since its key is spent. Look at what became of the action before you ask
for it again.

The adapter writes what became of each approved action to Python's logger
`pydeclarant`, as the fields `outcome` (`ended`, `error`, `unknown`, `never-begun`)
and `intent_id`, by which you find the call in the feed. Keep these records where
your own are, infos included:

```python
import logging

log = logging.getLogger("pydeclarant")
log.setLevel(logging.INFO)
log.addHandler(my_handler)   # record.outcome, record.intent_id
```

The adapter waits for the handler, and on an event loop everything else can wait
with it. Put one that can take long, such as one that writes over a network, behind
Python's `logging.handlers.QueueHandler`.

### Rules on a call's arguments

Without more, the scorer is not told what a call contains: ten rows and a million are
the same question. To let your rule code read the arguments, give `gate_tool` the
scorer's address and the scorer a module:

```python
from client import to_scorer

safe = gate_tool(my_tool, Client(GATE), intent_spec_hash=SPEC_HASH, scope="per-actor",
                 run_id=agent_run_id, hand_over=to_scorer("http://127.0.0.1:8000"))
```

Before each declaration the adapter now sends the arguments to the scorer, as the
JSON text that the key is made from. The scorer keeps them in memory for two minutes
and in no file. This module, named in `SCORER_FACTS_MODULE`, reads them for a tool
`export(table, rows, to)`:

```python
import json

LISTED = {"audit@example.org"}


class Facts:
    def get_for(self, criterion, intent_id, action):
        call = json.loads(action)
        if criterion == "minus_rows":  # signed threshold: -500
            rows = call["rows"]
            # -1 can mean "all rows", and True is an int in Python
            return -rows if type(rows) is int and rows >= 0 else None
        if criterion == "to_is_listed":  # signed threshold: 1
            return 1.0 if call["to"] in LISTED else 0.0
        return None


def fact_source_from_env(fallback):
    return Facts()
```

- **"At most" is written with a minus.** The scorer knows only "at least", so "at most
  500 rows" is the fact `-rows` against a signed threshold of `-500`. The number is
  then in the signed specification; the list of recipients is only in your code.
- **Try each limit with a call that has to be refused.** Without the minus in the
  specification every call is refused, and you notice. Without it in the code every call
  passes, and nothing shows it. A limit from above needs one from below too, like the
  `rows >= 0` here.
- **`None` and an error refuse the call.** So do arguments that the scorer does not
  have: nothing was handed over, it is down or full, it restarted, or the two minutes
  are over. Your code is not asked then. One exception: where the call handed nothing
  over, a criterion that needs no arguments is asked, with `None`, if you name it in the
  class: `without_action = {"desk_open"}`. Answer it before you read `action`. The key
  is free. Where they could not be sent, `IntentRefused` has the class
  `NOT_HANDED_OVER`, and nothing was declared.
- **A source has `get` or `get_for`, not both.** The scorer does not start otherwise. If
  you change from one to the other, name the criteria that you have today in
  `without_action`, or every call that hands nothing over is refused.
- **Give a rule that reads arguments a new name.** If the gate asks another scorer that
  still has a fact of the old kind under the same name, the call passes unread. A name
  that no scorer has answered before is refused there.
- **One specification for one tool.** Your code is not told which tool was called.
- **It holds 64 MiB.** With two minutes that is about 450 small calls a second, or 11 of
  50 KB. What comes above that is refused, and one call has at most 1 MiB.
- **Update the gate and the scorer first.** An older one refuses every such call.

**Who can read them.** The scorer gets all arguments, also what LangChain injects, which
can be a whole conversation: do not switch this on for a tool that takes a password. It
gives them to nobody, writes them to no log, and names no value in its answers. What
your code prints or keeps of them is up to it. But whoever reaches the scorer can ask
about a held call with thresholds of their own and find a number that way, and can fill
it, which stops every tool that hands over. Put something in front that lets only the
gate reach `/ml/evaluate` and only your agents `/actions/`, with TLS between two
machines. If a client waits longer than the two minutes for the gate, set
`SCORER_ACTIONS_KEEP_SECONDS` higher than that.

**What it does not do.** A rule sees one call: two exports of 400 rows both pass. It
sees the text and not the values: a secret inside a nested model is stars there, and
what a subclass adds can be missing. So let a rule read plain arguments, and keep what
it judges out of nested models where you can. And the grant names the arguments' digest
whether or not a rule looked at them. With several scorers behind one address, give
`hand_over` a function of your own that calls a `to_scorer` for each of them, with its
own address, one after another. A scorer that stands still costs each call the time
limit, 30 seconds, and from an event loop 32 calls wait at once, so that other gated
tools wait too: `to_scorer(url, timeout=3)`.

### Handing a refusal to the model

LangChain's and LangGraph's ready-made agents stop on a refusal by default, and
cancel the other calls of that step: an approved one of them can then have spent its
key without having begun. If you hand refusals to the model as the tool's answer
instead, the agent goes on, and the approved call ends.

**That lets the model ask again.** Where the key is spent, the same arguments are
refused again. Slightly different ones are another action, and a scorer that is not told the
arguments approves it. Do not hand a refusal for a spent key (`ALREADY_RESERVED`) to
the model where a second, similar action would do harm.

Both SDK clients are bounded by default (30s; the Python client's bound is on
each wait and not on the whole call); an unbounded
client is an explicit opt-in (Go: supply your own `http.Client`; Python:
`timeout=None`), never something you inherit by forgetting a parameter.

## neuro-san: gate a coded tool

`gate_tool` refuses the tools that neuro-san makes for its agents. A coded tool is your
own code, and can ask the gate itself. Write the action as a LangChain tool, and
`gate_coded_tool` (`declarant/pydeclarant/neuro_san_adapter.py`, optional) makes the class
for the network:

```python
from langchain_core.tools import StructuredTool
from pydantic import BaseModel

from client import Client
from neuro_san_adapter import gate_coded_tool


class ExportArgs(BaseModel):
    table: str
    rows: int
    note: str | None = None  # neuro-san gives None for what the model leaves out


async def export(table, rows, note):
    return "exported %d rows of %s" % (rows, table)


Export = gate_coded_tool(
    StructuredTool.from_function(coroutine=export, name="export", description="Exports rows.",
                                 args_schema=ExportArgs),
    Client("http://127.0.0.1:8080"),
    intent_spec_hash=SPEC_HASH,
    scope="per-actor",
)
```

The network names the class, here from a module `shop`. What it fixes in `args` replaces
what the model says, in a nested object entry by entry:

```hocon
{
    "name": "export",
    "function": {
        "description": "Exports rows of the clients' table.",
        "parameters": {
            "type": "object",
            "properties": {
                "rows": {"type": "int", "description": "How many rows."},
                "note": {"type": "string", "description": "What they are for."}
            },
            "required": ["rows"]
        }
    },
    "class": "shop.Export",
    "args": {"table": "clients"}
}
```

Whoever sends the request gives it an id:

```python
request = {
    "user_message": {"type": "HUMAN", "text": "Export the rows for the third quarter."},
    "sly_data": {"operation_id": "export-for-q3"},
}
```

- **The id names the operation.** When a model fails, neuro-san starts its agent again, and
  the call comes a second time. Under the same id it is refused (`ALREADY_RESERVED`), and
  the action does not run twice. Send the same id when you send a request again, and a new
  one for a new operation. No other caller should use the same. Without an id every call is
  refused. It must not have a colon, and should hold nothing private: it is a part of the
  key, which the gate's open feed shows.
- **Another network has to be let have it.** The agent that calls the other network needs
  `"allow": {"to_downstream": {"sly_data": ["operation_id"]}}`.
- **A misspelt name in `args` is not noticed.** `"row": 500` fixes nothing: the model's
  `rows` runs, and is keyed as it is. For a value that has to hold, leave the argument
  out of `parameters` and give it no default in the schema, as `table` here. If its name
  is misspelt then, every call is refused.
- **A `maximum` or an `enum` in `parameters` holds nothing.** neuro-san looks there only
  for what is required and for its type. Put a limit into `ExportArgs`, or into a rule.
- **The options are those of `gate_tool`** without `run_id`. With `hand_over` your
  [rules](#rules-on-a-calls-arguments) see the arguments after the network has fixed its
  own. An action that has begun goes on when neuro-san's time limit for the agent is over,
  as [above](#when-the-caller-of-a-gated-tool-leaves).
- **Names that you cannot use.** An argument named `origin` or `origin_str` is refused when
  the class is made, since neuro-san fills these in itself.
- **The model is told of a refusal**, with the consequences
  [above](#handing-a-refusal-to-the-model). If it words its call otherwise after a
  restart, that is another action, and can run. So offer it few arguments with free
  text: `note` is one.
- **What is not gated.** Any tool of the network that does not use the module. And the
  action is not given `sly_data`: what it takes from elsewhere is in no key, and no rule
  sees it. `CONTRACT.md` §2.7 lists what else this does not hold off.

**One class for one tool.** Two tools of a network that name the same class are one to the
gate: an equal call through the second is refused. Make a class for each, from LangChain
tools with different names.

A client that asks neuro-san for all messages sees a call that runs announced three times.
It runs once.

## Regulatory reporting (stdlib-only)

`reporting_adapter.py` gates report SUBMISSIONS. The plane never sees the
report, unless you hand it to your own rule code (below); it keys the report's regulatory identity and refuses the second
submission of the same logical report however its bytes differ.

```python
from client import Client
from reporting_adapter import ReportIdentity, gate_submission, gate_batch, reconcile

client = Client("http://127.0.0.1:8080")
SPECS = {"VALU": VALU_SPEC_HASH, "EROR": EROR_SPEC_HASH}   # an erasure declares under a human-judgment spec

ident = ReportIdentity(reporting_entity=MY_LEI, uti=uti, action_type="VALU",
                       rule_set="ESMA-EMIR-REFIT-VR-1.4.0", as_of="2026-08-21")
done = gate_submission(ident, lambda: tr.submit(report_xml), client,
                       intent_spec_hash=SPECS, scope="per-actor", run_id=run_id)
# done.key is recomputable from `ident` alone; done.result is the TR's ack.

# Later, the auditor:
achieved, _ = client.poll_achieved(since=0)
print(reconcile(achieved, submission_log_identities, scope="per-actor", run_id=run_id).ok)
```

What it refuses before declaring anything: an unknown action type, an empty
base field, a discriminator the action type does not key on, a non-ISO
`as_of`, an action type with no mapped spec. What the gate refuses after
declaring: everything in the section 2.7 class table, including the
human-judgment abstention for erasures. `gate_batch` is one outcome per
record and promises no batch atomicity. The action-type table is
EMIR-Refit-shaped and must be verified against the current validation
rules before any production claim.

Normalize identity fields before you build a `ReportIdentity`. Leading or
trailing whitespace and non-NFC Unicode are refused before anything is
declared, but letter case is keyed as given: `529900T8BM49AURSDO55` and its
lowercase spelling derive two different keys, and a retry spelled the other
way is NOT refused as a duplicate. Case-folding is deliberately left to the
caller (`CONTRACT.md` §2.7, recorded residual) because the module cannot know
whether case is significant for your identifier scheme.

A CDM desk: `gate_cdm_event(step, ...)` reads the UTI and refs from the
`WorkflowStep`, written as CDM's JSON writes them (`{"@data": ...}`) or as plain
strings, and returns the outcome as a step modeled on CDM's, which carries the
step that came in and is keyed by the plane's idempotency key (`CONTRACT.md` §2.7
says what it holds). It asks for an `eventDate` in every step, and for a
`timestamp_utc` with a zone. Pass your `Qualify_*` dispatch as `qualifier=` to
refuse a step whose declared intent is not what its instruction qualifies as.

### Rules on what a report says

Without more, the scorer is not told what a report says: a value of 4 and one of 90
million are the same question. To let your rule code read the report, give
`gate_submission` the report's bytes and a function that hands them on. This one keeps
the text first and sends it then, so that nothing is granted that was not kept:

```python
from client import to_scorer

send = to_scorer("http://127.0.0.1:8000")


def hand_over(name, text):
    (KEPT / name).write_bytes(text)
    send(name, text)


done = gate_submission(ident, tr.submit, client,
                       content=report_bytes, hand_over=hand_over,
                       intent_spec_hash=READING_SPECS, scope="per-actor", run_id=run_id)
```

`READING_SPECS` holds the policies that ask for the criteria below. With the old ones
the report is handed over and no criterion looks at it. The text is one line with the
report's identity and 32 random bytes, and then the report. On a grant your function
gets the same bytes. Give the function itself, so that it can be looked at before
anything is declared: it has to have one parameter by position without a default, and
`lambda r=report: tr.submit(r)` is refused. It has to have sent the report when it
returns: one that gives back something to await or a generator raises, with the key
used. `gate_batch` takes `hand_over` too, with `(identity, submit, content)` for each
record. This rule code reads a report that is JSON. Write the reading of another form
yourself, and refuse a value that stands there twice, as `once` does. It also refuses a
report in which two names of one table differ in capitals alone, such as `ABC` and
`abc`. If yours have such tables, and your receiver tells the two apart, take
`.casefold()` out of `once`, but not without this: `once` sees every table, and `Value`
beside `value` would pass then. So let `get_for` call
`once([(name.casefold(), None) for name in table])` for each table that a rule reads,
here for `report`:

```python
import json
from decimal import Decimal


def once(pairs):
    """Python takes the last of two values with one name. A receiver may take the first, or
    take `Value` for `value`, as Go does."""
    if len({name.casefold() for name, _ in pairs}) != len(pairs):
        raise ValueError("a name stands there twice")
    return dict(pairs)


class Facts:
    without_action = {"desk_open"}  # what your policies ask today, and needs no report

    def get_for(self, criterion, intent_id, action):
        if criterion == "desk_open":
            return 1.0  # your own fact
        head, _, content = action.partition(b"\n")
        identity, report = json.loads(head)["identity"], json.loads(content, object_pairs_hook=once, parse_float=Decimal)
        if criterion == "report_is_of_its_trade":  # signed threshold: 1
            # all that your reports say of it: an erasure handed in as a valuation would pass otherwise
            return 1.0 if all(report[name] == identity[name] for name in ("uti", "action_type")) else 0.0
        if criterion == "report_minus_size":  # signed threshold: -50000000
            value = report["value"]
            # not `-abs(value)`, which keeps 28 digits of a Decimal
            return Decimal(value).copy_abs().copy_negate() if type(value) in (int, Decimal) else None
        return None


def fact_source_from_env(fallback):
    return Facts()
```

What is said above of a [call's arguments](#rules-on-a-calls-arguments) holds here too: the
minus, who can read them and ask about them, the two minutes, what fits.

**To switch it on, in this order:**

1. Update every scorer, and then the adapters. Rule code with `get` goes on as it is.
2. Change your rule code from `get` to `get_for`, and name every criterion that you have
   today in `without_action`. They have to answer as before. Without that, every report that hands nothing over is
   refused.
3. Sign a policy with the criteria that read the report. Give the adapter its hash,
   `content` and `hand_over`. **Give these criteria names that no scorer of yours has answered before.**
   We tried it with an old name: the report went to one scorer, the gate asked another
   that still had a fact under that name, and a value of 90 million was granted unread.
   With a new name it was refused.
4. When no worker uses the old policy any more, revoke it. Until then a call with its hash
   still sends a report unread, and uses that report's key.

**For a CDM step** give `gate_cdm_event` the `hand_over` alone. The content is then the
step as JSON, and `submit` gets those bytes: make your message from them. A step with a
`Decimal`, a date or a key that is no text is refused, since JSON would change it. A step
that holds a long chain of steps before it can be larger than 1 MiB and is refused then:
give `previousWorkflowStep` with its `eventIdentifier` alone. If your rule should read the
finished message, take the identity with `identity_from_workflow_step` and call
`gate_submission` with the message.

**What it does not show.** That the report you sent is the one that was judged: your
function gets the judged bytes, and nobody looks at what it sends. The approval record does not say
that a report was handed over. If you keep the text, you can show later from which text a
grant's id was made:

```python
import hashlib
import json


def belongs(grant, text):
    """Whether a grant's id and the identity in its key are those of this text."""
    identity = json.loads(text.partition(b"\n")[0])["identity"]
    keyed = json.dumps(identity, sort_keys=True, separators=(",", ":")).encode()
    seed = hashlib.sha256(text).hexdigest()
    return (hashlib.sha256(seed.encode()).hexdigest()[:16] == grant["intent_id"]
            and grant["idempotency_key"].endswith(":" + hashlib.sha256(keyed).hexdigest()))
```

That is no proof against yourself: an id has 64 bits, and who prepares two texts
beforehand can give them one id.

## Forwarding the record to observability — logs index, gates decide

The durable feed is a line-delimited JSON file
(`$INTENT_DATA_DIR/events.jsonl`, one event per line, fsynced per append).
Any log shipper can tail it into your observability stack — a Datadog agent
logs entry, a fluent-bit tail, a vector source — with **zero SDK change**:
the file is already the export surface, and each line parses as structured
JSON without a grok pattern.

Two rules keep the forwarded copy honest:

1. **The copy is an index, never an authority.** Dashboards, monitors, and
   alerts on the forwarded stream are how operators watch the gate; the
   feed on disk remains the sole authority, and anything that matters is
   re-derived from it (`GET /v2/events?since=cursor`, or the verifier).
   Nothing downstream of the shipper may feed back into a decision.
2. **Emission can never touch decisions — structurally.** The gate does not
   know the shipper exists; a dropped, lagging, or misconfigured forwarder
   cannot block or fail an authorization. Push-based trace export (OTel) is
   staged (R4 in `docs/assurance.md`'s stage table) and deliberately absent
   today.

Useful monitors fall out of the event vocabulary: rate of `FAILED`
refusals by cause prefix (`unevaluable:*` spikes mean the scorer or a fact
source is down — remember refusal is the system working, so alert on the
*rate change*, not the refusal), any `FAILED_AT_DISPATCH`
(`idempotency-collision` or volatile drift — both worth eyes), and
`SHADOW_RECORDED` volume during a staged rollout (the governance record for
that terminal is still Proposed, not settled — `docs/assurance.md`).
