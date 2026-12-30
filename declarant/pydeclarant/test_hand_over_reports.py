"""Tests for handing a report or a CDM step on to the scorer (CONTRACT.md section 2.7,
"Handing a report on"; claim 18): what is sent and under which name, what is refused
before anything is declared, and that without a hand-over all is as before."""

from __future__ import annotations

import copy
import datetime
import decimal
import enum
import hashlib
import json
import pathlib
import re
import traceback
from functools import lru_cache, partial, wraps

import pytest

from _gate_double import _Script, _serve
from cdm_adapter import gate_cdm_event, identity_from_workflow_step
from client import Client, to_scorer
from gating import NOT_HANDED_OVER, IntentRefused
from reporting_adapter import ReportIdentity, ReportUnkeyable, SpecMappingError, canonical_identity, gate_batch, gate_submission, report_key
from test_cdm_adapter import LEI, RULES, TS, UTI, _step

ACHIEVED = (200, {"terminal": "ACHIEVED", "reason": ""})
DENIED = (200, {"terminal": "FAILED", "reason": "report_minus_size"})
REPORT = b'{"uti": "UTI-1", "value": 4000000.00}\n<not only json \xff>'
HOW = {"intent_spec_hash": "ab" * 32, "scope": "s", "run_id": "r"}


def valu(uti="UTI-1", **more):
    return ReportIdentity(**{"reporting_entity": LEI, "uti": uti, "action_type": "VALU", "rule_set": RULES, "as_of": "2026-08-21", **more})


class Desk:
    """A gate's double that knows its keys, and what was handed over and submitted, in order."""

    def __init__(self, *answers):
        self.script, self.did = _Script(answers or [ACHIEVED] * 9, key_aware=True), []

    def __enter__(self):
        self.server, url = _serve(self.script)
        self.client = Client(url)
        return self

    def __exit__(self, *_):
        self.server.shutdown()

    def hand_over(self, name, text):
        self.did.append(("handed", name, text, len(self.declared)))

    def submit(self, content):
        self.did.append(("submitted", content))
        return "the repository's answer"

    def gate(self, identity=None, submit=None, content=REPORT, **more):
        return gate_submission(identity or valu(), submit or self.submit, self.client, **{"content": content, "hand_over": self.hand_over, **HOW, **more})

    def cdm(self, step, submit=None, **more):
        return gate_cdm_event(step, submit or self.submit, self.client, reporting_entity=LEI, rule_set=RULES, timestamp_utc=TS,
                              **{"hand_over": self.hand_over, **HOW, **more})

    @property
    def declared(self):
        return [json.loads(body) for method, _, body in self.script.calls if method == "POST"]


@pytest.fixture
def desk():
    with Desk() as d:
        yield d


def gates_id(seed: str) -> str:
    return hashlib.sha256(seed.encode()).hexdigest()[:16]


# --- what is handed over -----------------------------------------------------------


def test_the_text_holds_the_identity_and_the_content_and_the_gates_id_is_made_from_it(desk):
    done = desk.gate()
    (_, name, text, before), submitted = desk.did
    (declared,) = desk.declared
    head, _, content = text.partition(b"\n")
    assert content == REPORT and submitted == ("submitted", REPORT) and done.result == "the repository's answer"
    assert re.fullmatch(rb'\{"identity":(.*),"salt":"([0-9a-f]{64})"\}', head)[1] == canonical_identity(valu())
    assert declared["episode_seed"] == hashlib.sha256(text).hexdigest() and name == done.intent_id == gates_id(declared["episode_seed"])
    assert before == 0  # handed over before anything was declared
    assert done.key == declared["idempotency_key"] == report_key(valu(), scope="s", run_id="r") and "action_digest" not in declared


def test_the_salt_is_new_for_each_call_and_the_key_is_not():
    with Desk(DENIED, ACHIEVED) as desk:
        desk.script.key_aware = False  # it would reserve the key of a refused one too
        with pytest.raises(IntentRefused):
            desk.gate()
        desk.gate()  # the same report again: the key was free
        (_, one, first, _), (_, two, second, _), submitted = desk.did
        assert one != two and first != second and first.partition(b"\n")[2] == second.partition(b"\n")[2]
        assert len({d["idempotency_key"] for d in desk.declared}) == 1 and submitted[0] == "submitted"


def test_other_content_for_a_granted_report_is_refused_and_not_submitted(desk):
    desk.gate()
    with pytest.raises(IntentRefused) as why:
        desk.gate(content=b"another value")
    assert why.value.class_ == "ALREADY_RESERVED" and [d for d in desk.did if d[0] == "submitted"] == [("submitted", REPORT)]


def test_what_is_declared_tells_nothing_of_the_content(desk):
    desk.gate(content=b"4000000")
    said = json.dumps(desk.declared)
    assert "4000000" not in said and hashlib.sha256(b"4000000").hexdigest() not in said


def test_without_a_hand_over_all_is_as_before(desk):
    ran = []
    done = gate_submission(valu(), lambda *given: ran.append(given), desk.client, **HOW)
    step = _step()
    gate_cdm_event(step, lambda *given: ran.append(given), desk.client, reporting_entity=LEI, rule_set=RULES, timestamp_utc=TS, **HOW)
    gate_batch([(valu("UTI-2"), lambda *given: ran.append(given))], desk.client, **HOW)
    assert ran == [(), (), ()] and desk.did == []
    for declared in desk.declared:
        assert list(declared) == ["episode_seed", "idempotency_key", "intent_spec_hash", "spec"]
        assert re.fullmatch(re.escape(declared["idempotency_key"]) + "-[0-9a-f]{32}", declared["episode_seed"])
    assert done.intent_id == gates_id(desk.declared[0]["episode_seed"])


# --- what is refused before anything is declared -----------------------------------


def nothing(desk, error, call, match=None):
    with pytest.raises(error, match=match) as why:
        call()
    assert desk.declared == [] and not [d for d in desk.did if d[0] == "submitted"]
    return why.value


class _Async:
    async def __call__(self, content):
        pass


class _Method:
    def with_default(self, content=None):
        pass

    def two(self, content, other):
        pass


async def _async(content):
    pass


async def _gives(content):
    yield content


def _generates(content):
    yield content


def _keyword(*, content):
    pass


@wraps(_Method().two)
def _shows_another(content):
    return "sent"


@wraps(lambda content: None)
def _hides_that_it_takes_none():
    pass


@wraps(lambda content: None)
def _passes_on(*args, **kwargs):
    return "sent" if args else None


@wraps(_keyword)
def _passes_on_to_a_keyword(*args, **kwargs):
    return _keyword(*args, **kwargs)


TAKES_NONE = [_passes_on_to_a_keyword, _shows_another, _hides_that_it_takes_none, lambda: None, lambda r=b"x": None, lambda content, other: None, lambda content, *, other: None, _keyword, lambda *content: None,
              partial(lambda url, content=None: None, "url"), partial(lambda content: None, b"x"), _Method().with_default, _Method().two,
              _async, _Async(), partial(_async), partial(_Async()), _gives, _generates, partial(_generates), "submit", None]


@pytest.mark.parametrize("submit", TAKES_NONE)
def test_a_submit_that_does_not_take_the_content_is_refused(desk, submit):
    call = {**HOW, "hand_over": desk.hand_over}
    nothing(desk, TypeError, lambda: gate_submission(valu(), submit, desk.client, content=REPORT, **call), "one parameter by position")
    nothing(desk, TypeError, lambda: gate_batch([(valu(), desk.submit, REPORT), (valu("UTI-2"), submit, REPORT)], desk.client, **call), "one parameter by position")
    nothing(desk, TypeError, lambda: gate_cdm_event(_step(), submit, desk.client, reporting_entity=LEI, rule_set=RULES, timestamp_utc=TS, **call), "one parameter by position")
    assert desk.did == []


@pytest.mark.parametrize("submit", [lambda content: "sent", lambda content, tries=3: "sent", lambda content, *more, **others: "sent",
                                    partial(lambda url, content: "sent", "url"), partial(lambda content, url: "sent", url="url"), _passes_on, lru_cache(lambda content: "sent")])
def test_a_submit_that_takes_it_is_not(desk, submit):
    assert desk.gate(submit=submit).result == "sent"


@pytest.mark.parametrize("inside", [_async, _gives, _generates])
def test_a_plain_function_around_one_that_only_begins_does_not_count_as_sent(desk, inside):
    for call in (lambda: desk.gate(submit=lambda content: inside(content)), lambda: desk.cdm(_step(), lambda content: inside(content))):
        with pytest.raises(TypeError, match="submit gave back something that may not have run yet"):
            call()
    awaited = gate_submission(valu("UTI-7"), lambda: _async(b""), desk.client, **HOW).result  # without a hand-over as before
    awaited.close()


def test_an_error_in_the_closing_of_what_submit_gave_back_does_not_hide_that_and_ends_the_batch(desk):
    def lines(content):
        try:
            yield desk.submit(content)
            yield "a second line"
        finally:
            raise OSError("the line was closed")

    def sends(content):
        answer = lines(content)
        next(answer)
        return answer

    items = [(valu(), desk.submit, REPORT), (valu("UTI-2"), sends, REPORT), (valu("UTI-3"), desk.submit, REPORT)]
    with pytest.raises(TypeError, match="submit gave back something that may not have run yet") as why:
        gate_batch(items, desk.client, hand_over=desk.hand_over, **HOW)
    assert why.value.__context__ is None and len(desk.declared) == 2 and [did[0] for did in desk.did] == ["handed", "submitted"] * 2


@pytest.mark.parametrize("more", [{"hand_over": None}, {"content": None}, {"content": "text"}, {"content": bytearray(b"x")},
                                  {"hand_over": "http://127.0.0.1:8000"}, {"hand_over": _async}, {"hand_over": _Async()}])
def test_half_a_hand_over_and_one_that_nobody_can_call_are_refused(desk, more):
    nothing(desk, TypeError, lambda: desk.gate(**more))


def test_what_the_adapter_refuses_itself_is_not_handed_on(desk):
    nothing(desk, ReportUnkeyable, lambda: desk.gate(valu(as_of="")))
    nothing(desk, SpecMappingError, lambda: desk.gate(intent_spec_hash={"NEWT": "ab" * 32}))
    assert desk.did == []


def test_a_text_that_was_not_taken_refuses_and_its_words_are_not_told(desk):
    def fails(name, text):
        raise OSError("no room for " + repr(text))

    why = nothing(desk, IntentRefused, lambda: desk.gate(hand_over=fails))
    assert (why.class_, why.terminal, why.reason, why.same_key_retry_safe) == (NOT_HANDED_OVER, "", "OSError", True)
    assert "4000000" not in str(why) + "".join(traceback.format_exception(why)) and isinstance(why.__context__, OSError)
    why = nothing(desk, IntentRefused, lambda: desk.gate(hand_over=lambda name, text: _async(text)))
    assert (why.class_, why.reason) == (NOT_HANDED_OVER, "TypeError")
    why = nothing(desk, IntentRefused, lambda: desk.gate(hand_over=to_scorer("http://127.0.0.1:1")))
    assert why.class_ == NOT_HANDED_OVER
    desk.gate()  # and the key is free


# --- a CDM step --------------------------------------------------------------------


def test_the_step_that_is_handed_over_is_the_one_that_submit_gets(desk):
    step = _step(where="proposedEvent")
    back = desk.cdm(step)
    (_, _, text, _), (_, content) = desk.did
    head, _, handed = text.partition(b"\n")
    assert handed == content and json.loads(content) == step and back["previousWorkflowStep"] == step and "businessEvent" in back
    assert json.loads(head)["identity"]["uti"] == UTI
    assert canonical_identity(identity_from_workflow_step(step, reporting_entity=LEI, rule_set=RULES)) in head


def test_what_changes_the_step_afterwards_changes_nothing(desk):
    step, was = _step(), copy.deepcopy(_step())

    def changes(given):
        given["businessEvent"]["after"].clear()
        step["changed"] = True

    desk.cdm(step, qualifier=lambda given: changes(given) or str(was["businessEvent"].get("intent")))
    (_, _, text, _), (_, content) = desk.did
    assert step != was and json.loads(content) == json.loads(text.partition(b"\n")[2]) == was


class _Text(str, enum.Enum):
    A = "a"


@pytest.mark.parametrize("odd", [decimal.Decimal("1.0"), datetime.date(2026, 8, 21), float("nan"), float("inf"), (1, 2), {1: "a"}, {1: "a", "1": "b"},
                                 {None: 1}, {"x"}, b"x", "\ud800", pytest.param(10**5000, id="a number of 5000 digits")])
def test_a_step_that_json_would_change_is_refused(desk, odd):
    nothing(desk, ReportUnkeyable, lambda: desk.cdm({**_step(), "more": [odd]}), "cannot be handed on as JSON")
    assert desk.did == []


@pytest.mark.parametrize("fine", [1.0, 100.10, 2**70, True, None, "ü\n\u2028", {"@data": "x"}, _Text.A, []])
def test_a_step_that_json_keeps_is_not(desk, fine):
    desk.cdm({**_step(), "more": [fine]})
    assert json.loads(desk.did[1][1])["more"] == [fine] and desk.did[1][1].count(b"\n") == 0


def test_what_was_not_handed_over_or_not_granted_comes_back_as_a_rejected_step():
    def full(name, text):
        raise OSError

    with Desk(DENIED) as desk:
        for more, comment in (({"hand_over": full}, "NOT_HANDED_OVER:OSError"), ({}, "POLICY_DENIED:report_minus_size")):
            back = desk.cdm(_step(), **more)
            assert back["rejected"] is True and back["workflowState"]["comment"] == comment
        assert len(desk.declared) == 1 and not [d for d in desk.did if d[0] == "submitted"]


def test_what_submit_raises_goes_through(desk):
    def refuses(content):
        raise IntentRefused("SOMEBODY_ELSES", "", "", False, "")

    with pytest.raises(IntentRefused, match="SOMEBODY_ELSES"):
        desk.cdm(_step(), refuses)


# --- a batch -----------------------------------------------------------------------


def test_each_record_of_a_batch_is_on_its_own():
    with Desk(ACHIEVED, DENIED, ACHIEVED) as desk:
        def hand_over(name, text):
            if b"too large" in text:
                raise OSError
            desk.hand_over(name, text)

        items = [(valu("UTI-1"), desk.submit, b"one"), (valu("UTI-2"), desk.submit, b"too large"), (valu(""), desk.submit, b"no trade"),
                 (valu("UTI-4"), desk.submit, b"denied"), (valu("UTI-5"), desk.submit, b"five")]
        out = gate_batch(items, desk.client, hand_over=hand_over, **HOW)
        assert [getattr(o.refused, "class_", type(o.refused).__name__) for o in out] == ["NoneType", NOT_HANDED_OVER, "ReportUnkeyable", "POLICY_DENIED", "NoneType"]
        assert [d[1] for d in desk.did if d[0] == "submitted"] == [b"one", b"five"]
        assert [d["idempotency_key"] for d in desk.declared] == [report_key(items[i][0], scope="s", run_id="r") for i in (0, 3, 4)]


# --- the guide ----------------------------------------------------------------------


def the_guides(name):
    guide = pathlib.Path(__file__).resolve().parents[2] / "docs" / "integration.md"
    if not guide.is_file():
        pytest.skip("the guide is not at %s; this skip is NOT a pass" % guide)
    (block,) = [b for b in re.findall(r"```python\n(.*?)```", guide.read_text(encoding="utf-8"), re.S) if name in b]
    return block


def test_the_guides_hand_over_keeps_first_and_what_it_kept_shows_the_grant(desk, tmp_path):
    names = {"KEPT": tmp_path}
    exec(the_guides("def hand_over(name, text)").split("done = ")[0], names)
    exec(the_guides("def belongs(grant, text)"), names)
    names["send"] = lambda name, text: desk.did.append(((tmp_path / name).read_bytes() == text, name))
    done = desk.gate(hand_over=names["hand_over"])
    text, grant = (tmp_path / done.intent_id).read_bytes(), {"intent_id": done.intent_id, "idempotency_key": done.key}
    assert desk.did[0] == (True, done.intent_id) and names["belongs"](grant, text)
    assert not names["belongs"](grant, text.replace(b"4000000", b"4000001")) and not names["belongs"](grant, text.replace(b"UTI-1", b"UTI-2"))
    other = report_key(valu("UTI-2"), scope="s", run_id="r")  # a client of one's own: the key of another report, declared with this text
    assert not names["belongs"]({**grant, "idempotency_key": other}, text)
