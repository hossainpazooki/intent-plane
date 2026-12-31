"""The Python twin of the Go verifier (CONTRACT.md section 9.1).

Re-derives the durable feed's commitments from the record bytes alone,
importing nothing from the gate: a genuinely second implementation of the
section 6 hash encoding and the section 2.3 record shape. Both twins must
produce BYTE-IDENTICAL reports on the same feed - same check order, same
closed reason vocabulary, same rendering - or the feed fixtures go red.

Usage: python verify.py <path/to/events.jsonl>
Prints the canonical report to stdout; exits 0 ONLY on VERIFIED.

The one named trap (consumer-research memo section 2b): field lengths in the
hash encoding are UTF-8 BYTE lengths, never len(str) character counts.
"""

from __future__ import annotations

import codecs
import hashlib
import json
import re
import sys

VERIFIED = "VERIFIED"
REFUTED = "REFUTED"
UNVERIFIABLE = "UNVERIFIABLE"

KNOWN_TYPES = {
    "DECLARED", "RESOLVING", "ACTIVE", "VERIFYING", "SCORED", "RECHECK",
    "UNEVALUABLE", "REVOKED", "IDEMPOTENCY_RESERVED", "BOUND", "ACHIEVED",
    "FAILED", "FAILED_AT_DISPATCH", "SHADOW_RECORDED",
}
TERMINAL_TYPES = {
    "ACHIEVED", "SHADOW_RECORDED", "FAILED", "FAILED_AT_DISPATCH",
    "UNEVALUABLE", "REVOKED",
}
TRACE_TYPES = {"ACHIEVED", "SHADOW_RECORDED"}

# The one form of a BOUND record's detail (CONTRACT.md section 2.3), character
# by character: the same text as in the Go twin's binding.go, but for (?!). The
# repeat of a character is possessive (*+, ++), which matches the same and keeps no
# state for each one: a text can be some megabytes long. Before Python 3.11.5 such a
# repeat ends where its last try broke off, inside an escape too; (?!), a last choice
# that never matches, brings it back to where that try began.
_CHAR = (
    r'(?:[ !#-\[\]-~]|\\["\\]|\\u(?:00(?:[01][0-9a-f]|7f|[89a-f][0-9a-f])|0[1-9a-f][0-9a-f]{2}|'
    r"[1-9abcef][0-9a-f]{3}|d[0-7][0-9a-f]{2}|d[89ab][0-9a-f]{2}\\ud[c-f][0-9a-f]{2})|(?!))"
)
# One entry of scorer_says_given: a name, and the words of the two phases.
_ENTRY_FORM = r'\["(' + _CHAR + r'++)","(yes|no|unsaid|forced)","((?:yes|no|unsaid|forced)?)"\]'
_ENTRY = re.compile(_ENTRY_FORM)
_BOUND_FORM = re.compile(
    r'\{"binding_version":([12])'
    r',"intent_spec_hash":"(' + _CHAR + r'*+)"'
    r',"rule_artifact_hash":"(' + _CHAR + r'*+)"'
    r',"approving_keyid":"' + _CHAR + r'*+"'
    r',(?:"unit":"","unit_version":0,"unit_record":"","owner_keyid":""'
    r'|"unit":"[a-z0-9][a-z0-9-]{0,62}","unit_version":([1-9][0-9]{0,9}),"unit_record":"[0-9a-f]{64}","owner_keyid":"' + _CHAR + r'++")'
    r',"action_digest":"((?:[0-9a-f]{64})?)"'
    # Version 1 ends here.
    r'(?:,"trust_root":"[0-9a-f]{64}","scorer_says_given":(\[' + _ENTRY_FORM + "(?:," + _ENTRY_FORM + r')*\]))?\}'
)
# A version above 2, told by its digits: the Go twin's numbers have an end.
_LATER_VERSION = re.compile(r'\{"binding_version":(?:[3-9]|[1-9][0-9]+),')
MAX_UNIT_VERSION = 2147483647  # section 2.6


def trajectory_hash(recs: list[dict]) -> str:
    """Recompute the section 6 canonical encoding: for each record, fields
    (intent_seq, type, detail) each written as <byte-len>:<bytes>\\n."""
    h = hashlib.sha256()
    def write_field(s: str) -> None:
        b = s.encode("utf-8")
        h.update(str(len(b)).encode("ascii"))
        h.update(b":")
        h.update(b)
        h.update(b"\n")
    for r in recs:
        write_field(str(r["intent_seq"]))
        write_field(r["type"])
        write_field(r.get("detail", ""))
    return h.hexdigest()


_OPTIONAL_STR_FIELDS = (
    "detail", "scorer_id", "idempotency_key", "rule_artifact_hash",
    "intent_spec_hash", "trajectory_hash",
)
# The names of section 2.3. One that is added there is added here and in the
# twin, and is none of the others in other letters.
KNOWN_MEMBERS = {"seq", "intent_seq", "intent_id", "type", *_OPTIONAL_STR_FIELDS}
# The letters of a name that section 9.1 takes for one another, and no others:
# lower() leaves U+017F as it is, and casefold() folds more.
_FOLD = str.maketrans(
    "ABCDEFGHIJKLMNOPQRSTUVWXYZ\u017f\u212a", "abcdefghijklmnopqrstuvwxyzsk"
)


def _one_reading(names: list[str]) -> bool:
    """Whether every reader takes these names alike: none is a known one in
    other letters, and no two are the same but for their letters."""
    folded = [name.translate(_FOLD) for name in names]
    return len(set(folded)) == len(folded) and not any(
        f in KNOWN_MEMBERS and f != name for f, name in zip(folded, names)
    )


def _shape_ok(r: dict) -> bool:
    return (
        isinstance(r.get("seq"), int) and not isinstance(r.get("seq"), bool)
        and r["seq"] >= 1
        and isinstance(r.get("intent_seq"), int) and not isinstance(r.get("intent_seq"), bool)
        and r["intent_seq"] >= 0
        and isinstance(r.get("intent_id"), str) and r["intent_id"] != ""
        and isinstance(r.get("type"), str) and r["type"] != ""
        and all(isinstance(r[f], str) for f in _OPTIONAL_STR_FIELDS if f in r)
    )


# Odd text is read as Go's decoder reads it, or the twins would disagree: each
# byte that is no UTF-8, and each half of a surrogate pair, is one U+FFFD.
codecs.register_error("each-byte", lambda e: ("\ufffd" * (e.end - e.start), e.end))
_HALF = re.compile("[\ud800-\udfff]")


def _no_constant(name: str) -> None:
    raise ValueError(name)  # NaN and the infinities are no JSON


def _number(digits: str) -> object:
    # One that Go's int64 does not hold is no number here either.
    n = int(digits) if len(digits) < 25 else 2**63
    return n if -(2**63) <= n < 2**63 else None


MAX_DEPTH = 100  # section 9.1: how deep a line may be nested
_TEXT = re.compile(r'"(?:[^"\\]|\\.)*+"?', re.S)


def _too_deep(line: str) -> bool:
    depth = 0
    for c in _TEXT.sub("", line):
        if c in "{[":
            depth += 1
            if depth > MAX_DEPTH:
                return True
        elif c in "}]":
            depth -= 1
    return False


def _no_half(v: object) -> object:
    return _HALF.sub("\ufffd", v) if isinstance(v, str) else v


def _load(line: str) -> list[tuple[str, object]]:
    """The members of a line as they stand: a dict would not show a name that
    stands twice."""
    # Each object becomes a tuple; an array is a list.
    r = json.loads(line, parse_constant=_no_constant, parse_int=_number, object_pairs_hook=tuple)
    if not isinstance(r, tuple):
        raise ValueError("no object")
    return [(_no_half(k), _no_half(v)) for k, v in r]


def parse_feed(raw: bytes) -> tuple[list[dict], list[tuple[str, str, str]]]:
    """Split raw events.jsonl bytes, reproducing the section 2.3 read
    tolerance: blank lines skipped, a torn TRAILING line tolerated, an
    unparseable line anywhere else, and any line with an odd name or of a wrong
    shape, is a feed finding."""
    recs: list[dict] = []
    findings: list[tuple[str, str, str]] = []
    lines = raw.decode("utf-8", errors="each-byte").split("\n")
    for idx, line in enumerate(lines):
        trimmed = line.rstrip("\r\n")
        if trimmed == "":
            continue
        lineno = idx + 1
        torn_tail = idx == len(lines) - 1  # no final newline: torn last write
        deep = _too_deep(trimmed)
        try:
            if deep:
                raise ValueError("nested too deep")
            members = _load(trimmed)
        except ValueError:
            if torn_tail and not deep:
                continue
            findings.append(("feed", UNVERIFIABLE, f"unparseable-line:{lineno}"))
            continue
        if not _one_reading([name for name, _ in members]):
            findings.append(("feed", REFUTED, f"member-name:{lineno}"))
            continue
        r = dict(members)
        if not _shape_ok(r):
            findings.append(("feed", REFUTED, f"bad-record:{lineno}"))
            continue
        recs.append(r)
    return recs, findings


def _quoted(s: str) -> str:
    """s as the form of section 2.3 writes it between its quotation marks."""
    out = []
    for c in s:
        n = ord(c)
        if c in '"\\':
            out.append("\\" + c)
        elif 0x20 <= n < 0x7F:
            out.append(c)
        else:
            b = c.encode("utf-16-be")
            out.extend(f"\\u{b[k]:02x}{b[k + 1]:02x}" for k in range(0, len(b), 2))
    return "".join(out)


def _words(entries: list[tuple[str, str, str]]) -> set[str]:
    return {word for _, *both in entries for word in both if word}


def _entries_ok(entries: list[tuple[str, str, str]]) -> bool:
    """What the form of an entry does not show: a name with a colon or twice,
    and forced beside another word."""
    names = {name for name, _, _ in entries}
    words = _words(entries)
    return (
        len(names) == len(entries)
        and not any(":" in name for name in names)
        and ("forced" not in words or len(words) == 1)
    )


def _entries_fault(entries: list[tuple[str, str, str]], srt: list[dict]) -> str:
    """Why the intent's records contradict the entries, or ""."""
    dispatched = [e for e in entries if e[2]]
    for kind, asked in (("SCORED", entries), ("RECHECK", dispatched)):
        details = [_quoted(r.get("detail", "")) for r in srt if r["type"] == kind]
        if details != [name + ":PASS" for name, _, _ in asked]:
            return "bound-criteria-mismatch"
    label = "forced" if "forced" in _words(entries) else "live"
    if any(r["type"] in ("SCORED", "RECHECK") and r.get("scorer_id") != label for r in srt):
        return "bound-scorer-id"
    return ""


def _scorer_says(words: set[str]) -> str:
    """What the scorer said of the action's bytes, for the grant's line."""
    if "forced" in words:
        return "scorer-says:forced"
    if "yes" in words:
        return "scorer-says:given" if len(words) == 1 else "scorer-says:part-given"
    return "scorer-says:not-given" if "no" in words else "scorer-says:nothing"


def check_binding(intent_id: str, srt: list[dict]) -> tuple[str, str, str]:
    """What an intent's records say of each other (section 9.1), once its hash
    recomputed. A verified grant's line has a word that says how much of it its
    BOUND record covers, and for version 2 one on what the scorer said."""
    last = srt[-1]
    for i, r in enumerate(srt):
        if r["type"] == "BOUND" and (last["type"] != "ACHIEVED" or i != len(srt) - 2):
            return (intent_id, REFUTED, "bound-misplaced")
    if last["type"] != "ACHIEVED":
        return (intent_id, VERIFIED, "")
    bound = srt[-2]["type"] == "BOUND"
    reserved = srt[-3] if bound else srt[-2]  # DECLARED is first, so there is one
    key = last["idempotency_key"]
    if reserved["type"] != "IDEMPOTENCY_RESERVED" or reserved.get("detail", "") != key:
        return (intent_id, REFUTED, "key-not-reserved")
    if not bound:
        return (intent_id, VERIFIED, "grant:unbound")

    text = srt[-2].get("detail", "")
    if _LATER_VERSION.match(text):
        return (intent_id, UNVERIFIABLE, "bound-version")
    m = _BOUND_FORM.fullmatch(text)
    if not m or int(m[4] or 0) > MAX_UNIT_VERSION or (m[1] == "2") != (m[6] is not None):
        return (intent_id, REFUTED, "bound-form")
    entries = _ENTRY.findall(m[6] or "")
    if not _entries_ok(entries):
        return (intent_id, REFUTED, "bound-form")
    if m[2] != _quoted(last["intent_spec_hash"]):
        return (intent_id, REFUTED, "bound-spec-mismatch")
    if m[3] != _quoted(last.get("rule_artifact_hash", "")):
        return (intent_id, REFUTED, "bound-rule-mismatch")
    if m[5] and not key.endswith(":" + m[5]):
        return (intent_id, REFUTED, "bound-digest-mismatch")
    covers = "grant:bound-action" if m[5] else "grant:bound"
    if not entries:
        return (intent_id, VERIFIED, covers)
    fault = _entries_fault(entries, srt)
    if fault:
        return (intent_id, REFUTED, fault)
    return (intent_id, VERIFIED, f"{covers} {_scorer_says(_words(entries))}")


def verify_intent(intent_id: str, recs: list[dict]) -> tuple[str, str, str]:
    """Per-intent checks in the twins' FIXED order; first finding wins."""
    srt = sorted(recs, key=lambda r: r["intent_seq"])

    # 1. intent_seq contiguity: gap-free 0..n, no duplicates.
    for i, r in enumerate(srt):
        if r["intent_seq"] != i:
            if i > 0 and r["intent_seq"] == srt[i - 1]["intent_seq"]:
                return (intent_id, REFUTED, f"intent-seq-dup:{r['intent_seq']}")
            return (intent_id, REFUTED, f"intent-seq-gap:{r['intent_seq']}:{i}")
    # 1b. The file holds them in that order.
    for i, r in enumerate(recs):
        if r["intent_seq"] != i:
            return (intent_id, REFUTED, f"intent-seq-order:{i}")
    # 2. DECLARED first, detail = intent id.
    if srt[0]["type"] != "DECLARED":
        return (intent_id, REFUTED, "missing-declared")
    if srt[0].get("detail", "") != intent_id:
        return (intent_id, REFUTED, "declared-detail-mismatch")
    # 3. Closed event-type set.
    for r in srt:
        if r["type"] not in KNOWN_TYPES:
            return (intent_id, UNVERIFIABLE, f"unknown-event-type:{_shown(r['type'])}")
    # 4. Hash placement: only the terminal-position record may carry one.
    last = srt[-1]
    for r in srt[:-1]:
        if r.get("trajectory_hash", ""):
            return (intent_id, REFUTED, f"hash-on-nonterminal:{r['intent_seq']}")
    # 5. Terminal hash present; abstain (never pass) when absent, but an
    # approval without its hash is no torn intent.
    if not last.get("trajectory_hash", ""):
        if any(r["type"] == "ACHIEVED" for r in srt):
            return (intent_id, REFUTED, "achieved-without-hash")
        return (intent_id, UNVERIFIABLE, "no-terminal-hash")
    if last["type"] not in TERMINAL_TYPES:
        return (intent_id, REFUTED, f"terminal-type:{last['type']}")
    # 6. ACHIEVED discipline + provenance fields.
    achieved = sum(1 for r in srt if r["type"] == "ACHIEVED")
    if achieved > 1:
        return (intent_id, REFUTED, "duplicate-achieved")
    if achieved == 1 and last["type"] != "ACHIEVED":
        return (intent_id, REFUTED, "achieved-not-terminal")
    if last["type"] in TRACE_TYPES:
        # Only the structurally guaranteed fields; rule_artifact_hash is an
        # optional artifact-plane passthrough (see the Go twin's comment).
        for field in ("idempotency_key", "intent_spec_hash"):
            if not last.get(field, ""):
                return (intent_id, REFUTED, f"trace-field-missing:{last['type']}:{field}")
    # 7. The commitment itself.
    if trajectory_hash(srt) != last["trajectory_hash"]:
        return (intent_id, REFUTED, "hash-mismatch")
    # 8. What the committed records say of each other.
    return check_binding(intent_id, srt)


def verify(raw: bytes) -> dict:
    recs, feed_findings = parse_feed(raw)
    feed = list(feed_findings)

    if not recs:
        feed.append(("feed", UNVERIFIABLE, "empty"))

    # Global seq: strictly ascending, gap-free from 1, in file order.
    for i, r in enumerate(recs):
        if r["seq"] != i + 1:
            feed.append(("feed", REFUTED, f"seq-gap:{r['seq']}:{i + 1}"))
            break  # one report; everything after the first gap is suspect
    # Exactly-one-ACHIEVED per idempotency key, feed-wide.
    seen_keys: set[str] = set()
    for r in recs:
        if r["type"] != "ACHIEVED" or not r.get("idempotency_key", ""):
            continue
        key = r["idempotency_key"]
        if key in seen_keys:
            feed.append(("feed", REFUTED, f"duplicate-achieved-key:{_shown(key)}"))
        seen_keys.add(key)

    # Per-intent checks, first-appearance order.
    by_intent: dict[str, list[dict]] = {}
    for r in recs:
        by_intent.setdefault(r["intent_id"], []).append(r)
    intents = [verify_intent(i, rs) for i, rs in by_intent.items()]

    overall = VERIFIED
    for _, verdict, _ in feed + intents:
        if verdict == REFUTED:
            overall = REFUTED
        elif verdict == UNVERIFIABLE and overall != REFUTED:
            overall = UNVERIFIABLE
    return {"feed": feed, "intents": intents, "overall": overall}


def _shown(text: str) -> str:
    """A text of the feed in printed signs alone: see the Go twin's shown."""
    out = []
    for c in text:
        if c == "\\":
            out.append("\\\\")
        elif "!" <= c <= "~":
            out.append(c)
        else:
            halves = c.encode("utf-16-be")
            out += [f"\\u{halves[n:n + 2].hex()}" for n in range(0, len(halves), 2)]
    return "".join(out)


def render(rep: dict) -> str:
    """The canonical report - the byte surface the twins are held to."""
    out: list[str] = []
    for scope, verdict, reason in rep["feed"]:
        out.append(" ".join(filter(None, (scope, verdict, reason))))
    for intent_id, verdict, reason in rep["intents"]:
        out.append(" ".join(filter(None, ("intent", _shown(intent_id), verdict, reason))))
    v = sum(1 for _, x, _ in rep["intents"] if x == VERIFIED)
    r = sum(1 for _, x, _ in rep["intents"] if x == REFUTED)
    u = sum(1 for _, x, _ in rep["intents"] if x == UNVERIFIABLE)
    out.append(
        f"RESULT: {rep['overall']} intents={len(rep['intents'])} "
        f"verified={v} refuted={r} unverifiable={u}"
    )
    return "\n".join(out) + "\n"


def main(argv: list[str]) -> int:
    if len(argv) != 2:
        print("usage: verify.py <events.jsonl>", file=sys.stderr)
        return 2
    try:
        with open(argv[1], "rb") as f:
            raw = f.read()
    except OSError as exc:
        print(f"verify.py: {exc}", file=sys.stderr)
        return 2
    rep = verify(raw)
    # Bytes, not text: Windows text-mode stdout would CRLF the report and
    # break the twins' byte-identity.
    sys.stdout.buffer.write(render(rep).encode("utf-8"))
    return 0 if rep["overall"] == VERIFIED else 1


if __name__ == "__main__":
    raise SystemExit(main(sys.argv))
