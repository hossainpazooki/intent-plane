# intent-plane

intent-plane is a test-grade gate for AI agents. It decides whether an agent may take an irreversible action, such as filing a regulatory report or sending another firm a proposal.

An agent can ignore a limit in a prompt. A wrapped tool runs only when the gate approves the call. The gate has no control over unwrapped tools.

1. A person, the *attester*, signs a policy.
2. The agent's software, the *declarant*, declares the proposed action to the *gate*: a key that stands for the action, and the policy it falls under.
3. The gate has each of the policy's criteria scored and returns an approval or a refusal to the declarant. If it cannot complete a check, it refuses.

The gate never sees the action itself, and an approval does not show that the action ran.

```mermaid
flowchart LR
    A["attester<br/>signs the policy"] --> G{"gate"}
    D["declarant<br/>declares the action"] --> G
    G -->|"approved or refused"| D
    G --> F[("feed<br/>every decision")]
    F --> V["verifier<br/>recomputes each hash"]
```

## Verify a sample log

The gate records each decision it completes in an unsigned log called the *feed*. Each decision ends with a hash. Anyone with the feed can recompute the hashes without running the gate's code.

With Go 1.26, run the verifier from the repository root. The file contains eight decisions from a gate test. One letter in the first decision has been changed.

```bash
go run ./verifier/cmd/intent-verify core/contract/feed/events-tampered.jsonl
```

```text
intent fb854994e0408042 REFUTED hash-mismatch
intent ae8a3c8ce2e2fd98 VERIFIED
intent 791d7be16122ae27 VERIFIED
intent f40336d4a0dd3cb0 VERIFIED
intent 79bd54475d38a50b VERIFIED
intent 57f16447940b9311 VERIFIED
intent 8ae053b840f2ce5e VERIFIED grant:bound scorer-says:nothing
intent 74fc7a3078b71c2a VERIFIED grant:bound-action scorer-says:nothing
RESULT: REFUTED intents=8 verified=7 refuted=1 unverifiable=0
```

The unchanged file, `events-good.jsonl`, gives `RESULT: VERIFIED`.

`grant:bound` marks an approval whose hash also covers the policy's hash, the id of the key that signed the policy, a rule hash if the declarant gave one and, for a policy in a [unit](#unit-records), the address of its unit record. `grant:bound-action` adds a digest of the action, as the declarant gave it. The gate does not check the rule hash or compare the digest with the action. Where a `scorer-says` word stands behind it, the hash also covers a digest of the gate's trust root, and for each criterion what the scorer said of whether it gave the action's bytes to the code that answered. `scorer-says:given` stands where it said so for all of them; `CONTRACT.md` §9.1 lists the other words. This is the scorer's word, and `given` does not mean that the code read the bytes.

### Limits of verification

The verifier detects a changed event when its hash no longer matches. It also refutes a line that holds a name twice, letter case aside, or a name of the record in another letter case. Among the changes it does not detect:

- Someone rewrites the feed along with its hashes.
- Someone removes decisions from the end of the feed.
- Someone moves a whole decision, or removes one from the middle, and numbers the lines anew. No hash covers `seq`, a line's number.
- Someone changes the text of `scorer_id`, the label that says whether scores were forced, on a refusal, a shadow run or an approval without a `scorer-says` word. On an approval with one the verifier refutes it.
- Someone changes the policy hash on an older approval, whose decision hash did not cover it. The verifier marks such approvals `grant:unbound`.

## When the gate refuses a request

The gate refuses a request if data is missing, the scorer does not respond, or the policy is unsigned, revoked, or empty.

Just before approval, the gate checks again: the criteria that the policy marks as volatile, and whether the policy has been revoked. If either check fails, it refuses. A policy can also be set to shadow: its requests are scored and recorded, and never approved.

The gate approves nothing until you give the scorer facts. A fact is a number that the scorer compares with the threshold of one of the policy's criteria. The scorer ships with none. For what a criterion cannot check, see [Limits of the adapters](#limits-of-the-adapters). If you start the server with `INTENT_UNSAFE_FORCE_SCORES=1`, a request can bring its own scores, and a criterion it leaves out passes. That setting is for tests.

### Repeat requests

To recognize a repeat, the declarant makes an *idempotency key* from the action, its scope, and the agent's run. If the LangChain adapter cannot make one, it refuses the call before it reaches the gate.

Once the gate has approved a request, it approves no other with the same idempotency key, even after a restart. If one of its two files is damaged or missing, it takes the used keys from the other, or it does not start and says what to do. This holds for one gate process with its own data folder, not across gates, and not if both files have lost the same key, for example after a restore from an older backup.

The key of a regulatory report is made from what identifies the report, such as its entity, trade, and action type, and not from its numbers. The same report with new numbers is a repeat in the same run.

The same action can run again under a new run ID. One action can also produce two idempotency keys and run twice. `CONTRACT.md` §2.7 lists the cases found so far.

See the [full list](docs/overview.md#what-it-refuses) for the limits of each check.

## Connect a tool or client

No route requires authentication. The team running the gate restricts access.

| To gate | Use |
|---|---|
| A LangChain tool with a pydantic argument schema | `gate_tool` in `declarant/pydeclarant/langchain_adapter.py` |
| A coded tool of a neuro-san network | `gate_coded_tool` in `neuro_san_adapter.py` |
| A regulatory report | `gate_submission` in `reporting_adapter.py` |
| A CDM `WorkflowStep` as a Python dictionary | `gate_cdm_event` in `cdm_adapter.py` |
| Anything else | The Go or Python client, or `POST /v2/intents` |

The Python client and adapters are not published as a package. Copy the `declarant/pydeclarant/` tree with `LICENSE` and `NOTICE`. See the [integration guide](docs/integration.md).

### Limits of the adapters

- **Which LangChain tools work.** Only tools with a pydantic argument schema and a body that works, sync or async, and not all of those; `CONTRACT.md` §2.7 lists the exceptions. Tools from an MCP server through LangChain's MCP adapter and the tools that neuro-san makes itself do not work: `gate_tool` refuses them. A neuro-san tool that you write yourself can be [gated from inside](docs/integration.md#neuro-san-gate-a-coded-tool), if each request brings an ID for its operation. A tool whose body always fails can be approved, and then fails.
- **What a criterion can check.** For LangChain tools, and neuro-san tools gated from inside, the code behind a criterion can read a call's arguments, if you [switch it on](docs/integration.md#rules-on-a-calls-arguments). Whether it checks them is up to that code and your policy. The same holds for [what a report or a CDM step says](docs/integration.md#rules-on-what-a-report-says); the gate does not know what was sent afterwards, and the approval record shows only whether the scorer says that it gave the code a text. With the Go or Python client you can hand the bytes over yourself, as the [two-firm demo](https://github.com/hossainpazooki/cross-firm-mandate-check) does.
- **Whoever can read the feed can test guesses.** The feed holds the keys of approved and shadow calls. The adapters end a key in a plain hash of the call's arguments or of the report's identifiers, so simple values can be found by trying. Reading the feed needs no authentication.

## Status

**Built, test-grade:** the gate, policy signing, the Go and Python verifiers and clients, the four adapters, and unit records. All keys are test keys. Every signature made with a key generated here includes `key_authority: "test"`. The gate reads its trusted keys once, when it starts, and any of them can sign or revoke any policy. Whoever can write to the policy store's folder can remove a revocation. Once every gate and command is [newer than v0.1.1](#updating-from-v011-or-earlier), revoking with one key does not take away another key's revocation.

**Not built:** signing the feed, separating roles by workload identity, and exporting traces. The [assurance map](docs/assurance.md) gives each claim with the test or limit behind it.

### Unit records

A unit is a set of policies under one name and version. Its record is signed, lists the policies, and names the key that answers for them. It does not show who holds that key.

With that key, one `stop` command revokes the listed policies one after another. It succeeds only when that key's own files hold its revocation of every one of them. Another command starts from a CDM step that the bridge returned on approval. It names the unit record that the approval was made under and says whether the store still holds that record.

The claims and their limits are in `CONTRACT.md` §2.6 and §5.4, claims 22, 24 and 25, and in [`docs/unit-record-probes.md`](docs/unit-record-probes.md). The idea of a unit, and of naming who answers for it, is from "The Unit of Governance: Mapping Accountability for Agentic AI" (World Economic Forum, December 2026, p. 5). No conformance with it is claimed.

### Updating from v0.1.1 or earlier

For each policy, each key's revocation now has a file of its own in the policy store, beside the one file that all keys share. Older gates and commands know only the shared file, so the order matters.

**Update every gate that uses the store before you rely on the new `stop` or `revoke`.** The new `control show` writes nothing, so you can run it before. Even if every command is new and a `stop` succeeds, a gate of v0.1.1 or earlier can still approve under the stopped policy. It reads only the shared file, which can hold a revocation by a key that this gate does not trust.

1. Update every gate.
2. Update the commands.
3. Repeat each `stop` at once, and each `revoke` with the key that made it. Do not wait until the old commands are gone: until you repeat a stop, an old command with another key can still replace it, and a gate that does not trust that key then approves again.

If a command says that a policy's shared file cannot be read, leave that file where it is and repeat each revocation of that policy with the new command. [The guide](docs/integration.md#when-a-policys-shared-revocation-file-cannot-be-read) says why, and how to clear it.

If you go back to an older gate, it can approve requests under a policy that was stopped, because it does not read the new files.

## Run the tests

In Bash, with Go 1.26 and Python 3.11 or later. First [create the virtual environment](core/scorer/README.md) at `core/scorer/.venv`. The paths are for Windows; elsewhere use `.venv/bin/python`.

```bash
go build ./... && go vet ./... && go test ./... -count=1
(cd core/scorer && .venv/Scripts/python -m pytest)
core/scorer/.venv/Scripts/python -m pytest verifier/pyverifier declarant/pydeclarant
```

Some tests are skipped: LangChain's without `langchain-core`, neuro-san's without `neuro-san`, the comparison with CDM's own types, and the scorer's tests that need a separate package. No test runs the Python client or the Python scorer against the gate as a program of its own. The repository has no CI.

## Repository guide

`core/` holds the gate and the scorer, `plane/` the policy store, `planetable/` the tools to draft, sign, and revoke policies, `declarant/` the clients and adapters, and `verifier/` the verifiers. [CONTRACT.md](CONTRACT.md) has the rules the code must meet. The [overview](docs/overview.md), [architecture](docs/architecture.md), and [assurance](docs/assurance.md) pages go further.

## License

Apache-2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
