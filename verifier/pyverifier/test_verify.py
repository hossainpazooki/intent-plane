"""Conformance tests for the Python verifier twin (CONTRACT.md section 9.1).

The fixture tests byte-compare this lane's report against the SAME frozen
files the Go lane is held to. If the fixture directory is absent they skip
VISIBLY - a skipped fixture test is never a green one (the hard witness
against deletion is the Go generator test, which fails on absence).
"""

import hashlib
import json
import subprocess
import sys
import tracemalloc
from pathlib import Path

import pytest

from verify import (
    REFUTED,
    UNVERIFIABLE,
    VERIFIED,
    render,
    trajectory_hash,
    verify,
)

FIXTURE_DIR = Path(__file__).resolve().parent.parent.parent / "core" / "contract" / "feed"


def _fixture(name: str) -> bytes:
    p = FIXTURE_DIR / name
    if not p.exists():
        pytest.skip(f"feed fixture {name} absent - a skipped fixture test is never a green one")
    return p.read_bytes()


def test_fixture_good_verifies():
    rep = verify(_fixture("events-good.jsonl"))
    assert rep["overall"] == VERIFIED
    assert render(rep).encode("utf-8") == _fixture("report-good.txt")


def test_fixture_tampered_refutes():
    rep = verify(_fixture("events-tampered.jsonl"))
    assert rep["overall"] == REFUTED
    assert render(rep).encode("utf-8") == _fixture("report-tampered.txt")


@pytest.mark.parametrize("name, code", [("good", 0), ("tampered", 1), ("odd-text", 1)])
def test_the_command_writes_the_report_byte_for_byte(name, code):
    # Its own output: in text mode Windows would write another line end than the Go twin.
    want = _fixture(f"report-{name}.txt")
    script = Path(__file__).with_name("verify.py")
    r = subprocess.run([sys.executable, "-B", str(script), str(FIXTURE_DIR / f"events-{name}.jsonl")], capture_output=True)
    assert (r.stdout, r.stderr, r.returncode) == (want, b"", code)


def test_fixture_from_before_binding_verifies():
    rep = verify(_fixture("events-before-binding.jsonl"))
    assert rep["overall"] == VERIFIED
    assert render(rep).encode("utf-8") == _fixture("report-before-binding.txt")


def test_fixture_binding_faults_refute():
    rep = verify(_fixture("events-binding-faults.jsonl"))
    assert rep["overall"] == REFUTED
    assert render(rep).encode("utf-8") == _fixture("report-binding-faults.txt")


def test_fixture_odd_text_is_read_alike():
    rep = verify(_fixture("events-odd-text.jsonl"))
    assert rep["overall"] == REFUTED
    assert render(rep).encode("utf-8") == _fixture("report-odd-text.txt")


def test_fixture_member_names_refute():
    rep = verify(_fixture("events-member-names.jsonl"))
    assert rep["overall"] == REFUTED
    assert render(rep).encode("utf-8") == _fixture("report-member-names.txt")


def test_member_name_on_a_last_line_without_its_end():
    # Only a line that broke off is passed over at the end of a file.
    rep = verify(b'{"seq":1,"intent_seq":0,"intent_id":"i","type":"DECLARED","detail":"i","TYPE":"ACHIEVED"}')
    assert rep["feed"][:1] == [("feed", REFUTED, "member-name:1")]


@pytest.mark.parametrize("line", [
    b'{"seq":1,"intent_seq":0,"intent_id":"i","type":"DECLARED","detail":7}',
    # A whole number has one form.
    b'{"seq":1.0,"intent_seq":0,"intent_id":"i","type":"DECLARED","detail":"i"}',
    b'{"seq":1e0,"intent_seq":0,"intent_id":"i","type":"DECLARED","detail":"i"}',
])
def test_bad_record_on_a_last_line_without_its_end(line):
    assert verify(line)["feed"][:1] == [("feed", REFUTED, "bad-record:1")]


def test_a_line_nested_too_deep_is_not_read():
    # Past the depth at which Python's JSON reader gives up, and does not crash.
    raw = b'{"seq":1,"more":' + b"[" * 500_000 + b"]" * 500_000 + b"}\n"
    assert verify(raw)["overall"] != VERIFIED


@pytest.mark.parametrize("opened, closed, inside", [
    ("[", "]", "1"),
    ('{"a":', "}", "1"),
    ("[", "]", '"[[{{"'),
    ("[", "]", '"\\\\\\"[[","\\\\\\\\",1'),
])
def test_a_line_is_read_to_a_hundred_levels(opened, closed, inside):
    # The gate has the same rows, and gives out nothing from a line that is too deep.
    for levels, want in ((100, []), (101, [("feed", UNVERIFIABLE, "unparseable-line:1")])):
        for end in ("\n", ""):
            more = opened * (levels - 1) + inside + closed * (levels - 1)
            line = '{"seq":1,"intent_seq":0,"intent_id":"i","type":"DECLARED","detail":"i","less":[[],{"a":[]}],"more":' + more + "}" + end
            assert verify(line.encode())["feed"][:1] == want


def test_brackets_in_a_text_are_no_nesting():
    record = '{"seq":1,"intent_seq":0,"intent_id":"i","type":"DECLARED","detail":%s}\n'
    inside = verify((record % ('"\\\\\\"' + "[" * 200 + '"')).encode())
    assert inside["feed"] == []
    behind = verify((record % ('"\\\\","more":' + "[" * 200 + "]" * 200)).encode())
    assert behind["feed"][0] == ("feed", UNVERIFIABLE, "unparseable-line:1")


@pytest.mark.parametrize("long", ["spec", "rule", "approver", "owner"])
def test_a_long_text_costs_a_few_copies_of_itself(long):
    # The gate sets no limit to a text, and one that it granted has to verify.
    text, key = {"spec": "s", "rule": "r", "approver": "a", "owner": "o"} | {long: 'a"' * 300_000}, "k"
    bound = (
        '{"binding_version":1,"intent_spec_hash":%s,"rule_artifact_hash":%s,"approving_keyid":%s,"unit":"u",'
        '"unit_version":1,"unit_record":"%s","owner_keyid":%s,"action_digest":""}'
        % (*(json.dumps(text[k]) for k in ("spec", "rule", "approver")), "22" * 32, json.dumps(text["owner"]))
    )
    steps = [("DECLARED", "i"), ("IDEMPOTENCY_RESERVED", key), ("BOUND", bound), ("ACHIEVED", "i")]
    recs = [{"seq": n + 1, "intent_seq": n, "intent_id": "i", "type": t, "detail": d} for n, (t, d) in enumerate(steps)]
    recs[-1] |= {"idempotency_key": key, "intent_spec_hash": text["spec"], "rule_artifact_hash": text["rule"], "trajectory_hash": trajectory_hash(recs)}
    raw = "".join(json.dumps(r) + "\n" for r in recs).encode()
    tracemalloc.start()
    try:
        rep = verify(raw)
        peak = tracemalloc.get_traced_memory()[1]
    finally:
        tracemalloc.stop()
    assert rep["overall"] == VERIFIED
    assert peak < 20 * len(raw)


# A BOUND text that breaks off inside an escape has not the form, also where the hash
# fits. The Go lane has the same rows. No Python since 3.11.5 can tell whether (?!) stands
# in _CHAR: without it 3.11.4 takes the first three.
@pytest.mark.parametrize("broken", ["approver", "owner"])
@pytest.mark.parametrize("text", [r"a\ud8", r"a\u01", r"a\u1", r"a\u", "a\\", r"a\u0001"])
def test_a_broken_escape_is_no_bound_form(text, broken):
    ids = {"approver": "k", "owner": "o"} | {broken: text}
    bound = (
        '{"binding_version":1,"intent_spec_hash":"h","rule_artifact_hash":"","approving_keyid":"%s","unit":"u",'
        '"unit_version":1,"unit_record":"%s","owner_keyid":"%s","action_digest":""}' % (ids["approver"], "2" * 64, ids["owner"])
    )
    steps = [("DECLARED", "i"), ("IDEMPOTENCY_RESERVED", "k"), ("BOUND", bound), ("ACHIEVED", "i")]
    recs = [{"seq": n + 1, "intent_seq": n, "intent_id": "i", "type": t, "detail": d} for n, (t, d) in enumerate(steps)]
    recs[-1] |= {"idempotency_key": "k", "intent_spec_hash": "h", "trajectory_hash": trajectory_hash(recs)}
    want = "VERIFIED grant:bound" if text == r"a\u0001" else "REFUTED bound-form"
    assert render(verify("".join(json.dumps(r) + "\n" for r in recs).encode())).startswith(f"intent i {want}\n")


def test_hash_uses_byte_lengths_not_char_counts():
    # The named encoding trap (consumer-research memo section 2b): a detail
    # carrying non-ASCII has len(str) != len(bytes). The expected value is
    # built here by explicit byte concatenation, so a len(str) implementation
    # cannot pass.
    detail = "montant:€100"  # euro sign: 1 char, 3 UTF-8 bytes
    recs = [{"intent_seq": 0, "type": "DECLARED", "detail": detail}]
    encoded = b""
    for field in ("0", "DECLARED", detail):
        b = field.encode("utf-8")
        encoded += str(len(b)).encode("ascii") + b":" + b + b"\n"
    assert trajectory_hash(recs) == hashlib.sha256(encoded).hexdigest()


def test_torn_trailing_line_tolerated():
    raw = _fixture("events-good.jsonl") + b'{"seq":99,"intent_'
    assert verify(raw)["overall"] == VERIFIED


def test_unparseable_midfile_abstains():
    raw = _fixture("events-good.jsonl") + b'{"seq":99,"intent_\n'
    rep = verify(raw)
    assert rep["overall"] == UNVERIFIABLE
    assert any(r.startswith("unparseable-line:") for _, _, r in rep["feed"])


_APPROVAL = '"type":"ACHIEVED","idempotency_key":"k","intent_spec_hash":"h"'
_REFUTED = (REFUTED, "achieved-without-hash")
_TORN = (UNVERIFIABLE, "no-terminal-hash")


@pytest.mark.parametrize("rest, want", [
    (['"type":"SCORED"', _APPROVAL], _REFUTED),
    ([_APPROVAL], _REFUTED),
    ([_APPROVAL, '"type":"SCORED"', '"type":"FAILED","detail":"d"'], _REFUTED),
    ([_APPROVAL.replace("ACHIEVED", r"\u0041CHIEVE\u0044")], _REFUTED),
    ([_APPROVAL, _APPROVAL], _REFUTED),
    (['"type":"ACHIEVED"'], _REFUTED),
    ([_APPROVAL + ',"trajectory_hash":""'], _REFUTED),
    ([_APPROVAL + ',"trajectory_hash":"  "'], (REFUTED, "hash-mismatch")),
    ([_APPROVAL, *['"type":"SCORED"'] * 5], _REFUTED),
    ([*['"type":"SCORED"'] * 4, _APPROVAL, '"type":"SCORED"'], _REFUTED),
    ([_APPROVAL, '"type":"OTHER"'], (UNVERIFIABLE, "unknown-event-type:OTHER")),
    (['"type":"SCORED","trajectory_hash":"x"', _APPROVAL], (REFUTED, "hash-on-nonterminal:1")),
    (['"type":"OTHER"', _APPROVAL], (UNVERIFIABLE, "unknown-event-type:OTHER")),
    (['"type":"SCORED"', '"type":"BOUND","detail":"k"'], _TORN),
    (['"type":"SCORED","detail":"ACHIEVED"'], _TORN),
    (['"type":"SHADOW_RECORDED","idempotency_key":"k","intent_spec_hash":"h"'], _TORN),
])
def test_an_approval_without_a_hash_refutes(rest, want):
    # The Go lane has the same rows.
    records = ['"type":"DECLARED","detail":"aa"', *rest]
    feed = "".join(f'{{"seq":{i + 1},"intent_seq":{i},"intent_id":"aa",{r}}}\n' for i, r in enumerate(records))
    rep = verify(feed.encode())
    assert rep["intents"] == [("aa", *want)]
    assert rep["overall"] == want[0]


def test_the_approval_of_one_intent_says_nothing_of_another():
    rep = verify((
        '{"seq":1,"intent_seq":0,"intent_id":"aa","type":"DECLARED","detail":"aa"}\n'
        '{"seq":2,"intent_seq":0,"intent_id":"bb","type":"DECLARED","detail":"bb"}\n'
        '{"seq":3,"intent_seq":1,"intent_id":"bb",' + _APPROVAL + "}\n").encode())
    assert rep["intents"] == [("aa", *_TORN), ("bb", *_REFUTED)]


@pytest.mark.parametrize("text, shown", [
    (r"\r", r"\u000d"),  # a carriage return
    (r"\n", r"\u000a"),  # a line end
    (r"\u001b[2K", r"\u001b[2K"),  # an escape sign
    (r"\u0000", r"\u0000"),  # a NUL
    (r"\u007f", r"\u007f"),  # a DEL
    (r"\u0085", r"\u0085"),  # a next line sign
    (r"\u2028", r"\u2028"),  # a line separator
    (r"\u202e", r"\u202e"),  # a change of direction
    (r"\ud83d", r"\ufffd"),  # half a pair
    (r"\ud83d\udd11", r"\ud83d\udd11"),  # a character of two halves
    (r"\u00e9", r"\u00e9"),  # a letter outside ASCII
    (r" ", r"\u0020"),  # a space
    (r"\\", r"\\"),  # a backslash
    (r"\\u000d", r"\\u000d"),  # a backslash before a letter
    (r"!~", r"!~"),  # the first and the last printed sign
    (r"\t", r"\u0009"),  # a tab
    (r'\"', '"'),  # a quotation mark
    (r"\u200b", r"\u200b"),  # a sign that shows nothing
    ("a" * 5000, "a" * 5000),  # a long text
])
def test_a_report_shows_what_the_feed_holds(text, shown):
    # A text as JSON writes it, and as the report shows it. The Go lane has the same rows.
    feed = (
        '{"seq":1,"intent_seq":0,"intent_id":"a%sb","type":"DECLARED","detail":"a%sb"}\n'
        '{"seq":2,"intent_seq":0,"intent_id":"c","type":"DECLARED","detail":"c"}\n'
        '{"seq":3,"intent_seq":1,"intent_id":"c","type":"X%sY"}\n'
        '{"seq":4,"intent_seq":0,"intent_id":"d","type":"ACHIEVED","idempotency_key":"k%sl"}\n'
        '{"seq":5,"intent_seq":0,"intent_id":"e","type":"ACHIEVED","idempotency_key":"k%sl"}\n'
    ) % ((text,) * 5)
    assert render(verify(feed.encode())) == (
        f"feed REFUTED duplicate-achieved-key:k{shown}l\n"
        f"intent a{shown}b UNVERIFIABLE no-terminal-hash\n"
        f"intent c UNVERIFIABLE unknown-event-type:X{shown}Y\n"
        "intent d REFUTED missing-declared\n"
        "intent e REFUTED missing-declared\n"
        "RESULT: REFUTED intents=4 verified=0 refuted=2 unverifiable=2\n")


def test_empty_feed_unverifiable():
    rep = verify(b"")
    assert rep["overall"] == UNVERIFIABLE
    assert rep["feed"] == [("feed", UNVERIFIABLE, "empty")]
