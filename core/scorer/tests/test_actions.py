"""The bytes of an action, and rule code that reads them (CONTRACT.md §2.4, §8, claim 21)."""

import asyncio
import gc
import hashlib
import json
import logging
import re
import time
from pathlib import Path

import pytest
from fastapi.testclient import TestClient

from scorer import actions as actions_module
from scorer import __main__ as main_module
from scorer.__main__ import keep_seconds_from_env
from scorer.actions import DIGEST
from scorer.app import create_app
from scorer.facts import StaticFactSource

SECRET = "a private name"


def text(rows=10, **more) -> bytes:
    return json.dumps({"rows": rows, "to": "a@example.org", "why": SECRET, **more}, sort_keys=True, separators=(",", ":")).encode()


def digest(body: bytes) -> str:
    return hashlib.sha256(body).hexdigest()


def intent(body: bytes) -> str:
    """The id that the gate makes from a seed which is the body's digest."""
    return hashlib.sha256(digest(body).encode()).hexdigest()[:16]


class Rows:
    """Rule code that reads the action, and remembers what it was given."""

    def __init__(self):
        self.given = []

    def get_for(self, criterion, intent_id, action):
        self.given.append(action)
        return -json.loads(action)["rows"] if criterion == "minus_rows" else None


def question(**more) -> dict:
    return {"intent_id": "i-1", "criterion": "minus_rows", "threshold": -500, "phase": "declaration", "volatility": "volatile", **more}


@pytest.fixture
def rows():
    return Rows()


@pytest.fixture
def service(rows):
    with TestClient(create_app(facts=rows)) as client:  # one event loop for all of it, as when it serves
        yield client


def hand_over(client, body: bytes, name=None) -> int:
    answer = client.put("/actions/" + (name or digest(body)), content=body)
    assert answer.content == b""
    return answer.status_code


def ask(client, body=None, **more) -> dict:
    if body is not None:
        more["action_digest"] = digest(body)
    answer = client.post("/ml/evaluate", json=question(**more))
    assert answer.status_code == 200
    return answer.json()


# --- held, and read --------------------------------------------------------------


def test_the_rule_code_is_given_the_bytes_and_the_threshold_decides(service, rows):
    few, many = text(10), text(1_000_000)
    assert hand_over(service, few) == hand_over(service, many) == 204
    assert ask(service, few) == {"result": "PASS", "basis": "minus_rows", "action_given": "yes"}
    assert ask(service, few, phase="dispatch")["result"] == "PASS"  # the gate asks twice about a volatile criterion
    assert ask(service, many) == {"result": "FAIL", "basis": "minus_rows", "action_given": "yes"}
    assert rows.given == [few, few, many]


def test_the_answer_is_the_same_whether_the_bytes_were_held(service):
    assert [hand_over(service, text()) for _ in range(3)] == [204] * 3


@pytest.mark.parametrize("name,body,status", [
    (digest(text()), text() + b" ", 400), ("0" * 64, text(), 400), (digest(text()).upper(), text(), 400), ("x", text(), 400),
    (digest(text()) + "0", text(), 400)])
def test_bytes_under_another_digest_are_not_taken(service, rows, name, body, status):
    assert hand_over(service, body, name) == status
    assert ask(service, action_digest=name)["result"] == ask(service, body)["result"] == "UNEVALUABLE" and rows.given == []


def test_there_is_no_way_to_read_them_back(service):
    hand_over(service, text())
    for name in (digest(text()), "0" * 64):
        for way in ("GET", "HEAD", "POST", "DELETE", "PATCH"):
            answer = service.request(way, "/actions/" + name)
            assert answer.status_code == 405 and SECRET not in answer.text


# --- under an intent's id ----------------------------------------------------------


def test_a_question_without_a_digest_is_answered_from_what_is_held_under_its_intents_id(service, rows):
    few, many = text(10), text(1_000_000)
    assert hand_over(service, few, intent(few)) == hand_over(service, many, intent(many)) == 204
    assert ask(service, intent_id=intent(few))["result"] == "PASS" and ask(service, intent_id=intent(many))["result"] == "FAIL"
    assert ask(service, intent_id=intent(few), phase="dispatch")["result"] == "PASS" and rows.given == [few, many, few]


def test_a_name_of_the_one_kind_finds_nothing_of_the_other(service, rows):
    body = text()
    hand_over(service, body, intent(body))
    assert ask(service, body)["result"] == "UNEVALUABLE"  # its digest, under which it is not held
    assert ask(service, action_digest=intent(body))["result"] == "UNEVALUABLE"
    assert ask(service, body, intent_id=intent(body))["result"] == "UNEVALUABLE"  # with a digest the id is not looked at
    hand_over(service, body)
    assert ask(service, intent_id=digest(body))["result"] == "UNEVALUABLE" and rows.given == []


@pytest.mark.parametrize("name", [intent(text(11)), "0" * 16, intent(text()).upper(), intent(text())[:15], intent(text()) + "0"])
def test_a_text_under_an_id_that_is_not_its_own_is_not_taken_and_nothing_is_held_there(service, rows, name):
    assert hand_over(service, text(), name) == 400
    assert ask(service, intent_id=name)["result"] == "UNEVALUABLE" and rows.given == []


def test_another_text_under_a_held_id_is_not_taken_and_the_first_stays(service, rows, monkeypatch):
    first, second = text(10), text(11)  # to find two that have one id takes about 2**32 tries, so they are given one
    monkeypatch.setattr(actions_module, "names", lambda body: (digest(body), "ab" * 8))
    assert [hand_over(service, body, "ab" * 8) for body in (first, second)] == [204, 409]
    assert ask(service, intent_id="ab" * 8)["result"] == "PASS" and rows.given == [first]
    assert hand_over(service, first, "ab" * 8) == 204


# --- not held --------------------------------------------------------------------


def test_bytes_that_are_not_held_are_unevaluable_and_the_rule_code_is_not_asked(service, rows):
    assert ask(service, text())["result"] == "UNEVALUABLE" and rows.given == []


@pytest.mark.parametrize("odd", ["", "x", 5, ["a"], {"a": 1}, True])
def test_a_digest_of_another_form_is_unevaluable(service, rows, odd):
    assert ask(service, action_digest=odd)["result"] == "UNEVALUABLE" and rows.given == []
    with TestClient(create_app(facts=NothingToObjectTo())) as client:  # it is a digest all the same, and not none
        assert ask(client, action_digest=odd, criterion="desk_open", threshold=1)["result"] == "UNEVALUABLE"
    hand_over(service, text(), intent(text()))  # and a text that is held under the question's id does not answer
    assert ask(service, action_digest=odd, intent_id=intent(text()))["result"] == "UNEVALUABLE" and rows.given == []


class NothingToObjectTo:
    """Rule code whose author let a missing text pass."""

    without_action = {"desk_open"}

    def get_for(self, criterion, intent_id, action):
        return 1.0 if action is None else 0.0


@pytest.mark.parametrize("held,criterion,result", [
    ("no digest", "minus_rows", "UNEVALUABLE"), ("no digest", "desk", "UNEVALUABLE"), ("no digest", "desk_open", "PASS"),
    ("not held", "minus_rows", "UNEVALUABLE"), ("not held", "desk_open", "UNEVALUABLE"),
    ("held", "minus_rows", "FAIL"), ("held", "desk_open", "FAIL")])
def test_a_missing_text_does_not_reach_the_rule_code_unless_it_names_the_criterion(held, criterion, result):
    with TestClient(create_app(facts=NothingToObjectTo())) as client:
        if held == "held":
            hand_over(client, text())
        assert ask(client, None if held == "no digest" else text(), criterion=criterion, threshold=1)["result"] == result


@pytest.mark.parametrize("names", ["desk_open", b"desk_open", None, 5, {"desk_open": 1}, ["desk_open", 5]])
def test_names_in_any_other_form_do_not_start(names):
    rule = NothingToObjectTo()
    rule.without_action = names
    with pytest.raises(ValueError, match="without_action"):
        create_app(facts=rule)


@pytest.mark.parametrize("names", [{"desk_open"}, frozenset(["desk_open"]), ["desk_open"], ("desk_open",)])
def test_a_set_a_list_and_a_tuple_will_do(names):
    rule = NothingToObjectTo()
    rule.without_action = names
    with TestClient(create_app(facts=rule)) as client:
        assert ask(client, criterion="desk_open", threshold=1)["result"] == "PASS"
        assert ask(client, criterion="desk_opem", threshold=1)["result"] == "UNEVALUABLE"


def test_the_time_begins_again_when_they_are_sent_again_and_then_they_are_gone_by_themselves(rows):
    app = create_app(facts=rows, keep_seconds=0.6)
    with TestClient(app) as client:
        hand_over(client, text())
        time.sleep(0.4)
        hand_over(client, text())
        time.sleep(0.4)
        assert ask(client, text())["result"] == "PASS"
        time.sleep(0.4)
        rows.given.clear()
        gc.collect()
        holders = [o for o in gc.get_objects() if type(o) is actions_module.Actions]
        assert [(o._held, o._size) for o in holders if o._keep == 0.6] == [({}, 0)]  # no request was needed for that
        assert ask(client, text())["result"] == "UNEVALUABLE"


def test_a_loop_that_runs_its_timers_late_does_not_keep_them_longer():
    async def go():
        held = actions_module.Actions(0.1)
        assert held.put(digest(b"x"), b"x") == 204 and held.get(digest(b"x"), DIGEST) == b"x"
        time.sleep(0.2)  # the loop is blocked
        assert held.get(digest(b"x"), DIGEST) is None

    asyncio.run(go())


# --- too large, and full ----------------------------------------------------------


def test_a_body_above_1_mib_is_not_taken(service, rows):
    assert hand_over(service, b"x" * (1 << 20)) == 204
    assert hand_over(service, b"x" * ((1 << 20) + 1)) == 413
    assert ask(service, b"x" * ((1 << 20) + 1))["result"] == "UNEVALUABLE" and rows.given == []


def test_the_limits_are_the_contracts():
    assert (actions_module.KEEP_SECONDS, actions_module.ONE_AT_MOST, actions_module.ALL_AT_MOST, actions_module.BESIDE_EACH) == (120, 1 << 20, 64 << 20, 1024)


def test_a_body_that_does_not_end_is_not_read_to_its_end(rows):
    came, answered = [], []

    async def receive():
        came.append(1)
        assert len(came) < 100
        return {"type": "http.request", "body": b"x" * 100_000, "more_body": True}

    async def send(message):
        answered.append(message.get("status"))

    path = "/actions/" + "0" * 64
    asyncio.run(create_app(facts=rows)({"type": "http", "method": "PUT", "path": path, "raw_path": path.encode(), "query_string": b"", "headers": [], "http_version": "1.1"}, receive, send))
    assert answered[0] == 413 and len(came) == 11


def test_a_full_service_takes_nothing_and_keeps_what_it_holds(rows, monkeypatch):
    one, other = text(1), text(2)
    monkeypatch.setattr(actions_module, "ALL_AT_MOST", 2 * len(one) + 2 * actions_module.BESIDE_EACH - 1)
    with TestClient(create_app(facts=rows)) as client:
        assert hand_over(client, one) == 204
        assert hand_over(client, other) == hand_over(client, one) == 503  # so the answer does not tell which it holds
        assert ask(client, one)["result"] == "PASS" and ask(client, other)["result"] == "UNEVALUABLE"


def test_room_comes_back(rows, monkeypatch):
    monkeypatch.setattr(actions_module, "ALL_AT_MOST", len(text(1)) + actions_module.BESIDE_EACH)
    with TestClient(create_app(facts=rows, keep_seconds=0.2)) as client:
        assert [hand_over(client, text(1)), hand_over(client, text(2))] == [204, 503]
        time.sleep(0.4)
        assert hand_over(client, text(2)) == 204


# --- what the answer says of them ---------------------------------------------------

RULE, SPEC = "ab" * 32, "cd" * 32
NOT_HELD = "the action's bytes are not held"
NOTHING = b""  # an action of no bytes is an action


class Verifies:
    """A resolver that is there, and finds every hash in order."""

    def verify(self, rule_artifact_hash, intent_spec_hash):
        return True


# Each question as a gate sends it, with the hashes of its declaration, and without
# them. Where there is a hash the service may write a note, and its answer anew.
HASHES = [{}, {"intent_spec_hash": SPEC}, {"rule_artifact_hash": RULE, "intent_spec_hash": SPEC}]
SERVICES = [{}, {"resolver": Verifies()}, {"resolver": Verifies(), "verify_hashes": "rule"}]


@pytest.fixture(params=SERVICES, ids=["no resolver", "a resolver", "a resolver of rules"])
def set_up(request):
    return request.param


@pytest.fixture(params=HASHES, ids=["no hash", "the policy's", "both"])
def hashes(request):
    return request.param


class Reads:
    """Rule code that reads what it is given, but for one criterion."""

    without_action = {"desk_open"}

    def __init__(self):
        self.given = []

    def get_for(self, criterion, intent_id, action):
        self.given.append(action)
        return {"size_ok": 1.0, "desk_open": 1.0, "too_large": 0.0}.get(criterion)


@pytest.mark.parametrize("body", [text(), NOTHING], ids=["some bytes", "no bytes"])
@pytest.mark.parametrize("held,criterion,given", [
    ("by its digest", "size_ok", "yes"), ("by its digest", "too_large", "yes"), ("by its digest", "desk_open", "yes"),
    ("a digest, and nothing held", "size_ok", None), ("a digest, and nothing held", "desk_open", None),
    ("a digest, held by the intent's id alone", "desk_open", None),
    ("by the intent's id", "size_ok", "yes"), ("by the intent's id", "desk_open", "yes"),
    ("no digest, and nothing held", "size_ok", None), ("no digest, and nothing held", "desk_open", "no"),
    ("no digest, held by its digest alone", "desk_open", "no")])
def test_the_answer_says_what_was_passed(set_up, hashes, body, held, criterion, given):
    rule = Reads()
    with TestClient(create_app(facts=rule, **set_up)) as client:
        if held in ("by its digest", "no digest, held by its digest alone"):
            assert hand_over(client, body) == 204
        if held in ("by the intent's id", "a digest, held by the intent's id alone"):
            assert hand_over(client, body, intent(body)) == 204
        declares = held == "by its digest" or held.startswith("a digest")
        for phase in ("declaration", "dispatch"):
            rule.given.clear()
            answer = ask(client, body if declares else None, criterion=criterion, threshold=1, intent_id=intent(body), phase=phase, **hashes)
            assert answer.get("action_given") == given
            # The word is right by what the rule code got, and not by what was declared.
            assert rule.given == {"yes": [body], "no": [None], None: []}[given]
            if given is None:
                assert answer["result"] == "UNEVALUABLE" and answer["basis"].endswith(NOT_HELD)
            else:
                assert answer["result"] == ("FAIL" if criterion == "too_large" else "PASS") and answer["basis"].endswith(criterion)
            assert set(answer) <= {"result", "basis", "action_given"} and None not in answer.values()


@pytest.mark.parametrize("more", [{}, {"action_digest": digest(text())}, {"action_digest": None}])
@pytest.mark.parametrize("threshold,result", [(-500, "PASS"), (500, "FAIL")])
def test_rule_code_with_get_was_given_nothing_whatever_was_declared(set_up, hashes, more, threshold, result):
    with TestClient(create_app(facts=StaticFactSource({"minus_rows": -10.0}), **set_up)) as client:
        answer = ask(client, threshold=threshold, **more, **hashes)
        assert (answer["result"], answer["action_given"]) == (result, "no")
        assert "action_given" not in ask(client, criterion="unknown", **more, **hashes)


class NoAnswer:
    """Rule code that is asked and has no answer: none for this criterion, or it raises."""

    without_action = {"none", "raises", "ends"}

    def get_for(self, criterion, intent_id, action):
        if criterion == "raises":
            raise RuntimeError("why")
        if criterion == "ends":
            raise SystemExit(1)
        return None


@pytest.mark.parametrize("criterion", ["none", "raises", "ends"])
@pytest.mark.parametrize("held", [True, False])
def test_an_answer_that_no_rule_gave_says_nothing(set_up, hashes, held, criterion):
    class Before:
        def get(self, name, intent_id):
            return NoAnswer().get_for(name, intent_id, None)

    for rule in (NoAnswer(), Before()):
        with TestClient(create_app(facts=rule, **set_up)) as client:
            if held:
                client.put("/actions/" + digest(text()), content=text())
            answer = ask(client, text() if held else None, criterion=criterion, **hashes)
            assert answer["result"] == "UNEVALUABLE" and "action_given" not in answer


def test_an_answer_that_was_refused_for_its_hash_says_nothing(rows):
    class Refuses:
        def verify(self, rule_artifact_hash, intent_spec_hash):
            return False

    with TestClient(create_app(facts=rows, resolver=Refuses())) as client:
        hand_over(client, text())
        assert ask(client, text(), rule_artifact_hash=RULE) == {"result": "UNEVALUABLE", "basis": "artifact verification failed"}


# --- nothing of them is said -------------------------------------------------------


def test_no_answer_and_no_log_holds_what_was_sent(service, caplog, capfd):
    caplog.set_level(logging.DEBUG)
    body, said = text(7770777), []
    hand_over(service, body)
    for more in ({}, {"criterion": "unknown"}, {"threshold": -5}):
        said.append(service.post("/ml/evaluate", json=question(action_digest=digest(body), **more)).text)
    said.append(service.put("/actions/x", content=body).text)
    said.append(service.put("/actions/" + digest(body) + "?" + "a" * 9, content=body, headers={"Content-Type": "application/json"}).text)
    said.append(service.put("/actions/" + digest(body), content=body[:-1] + b"\xff", headers={"Content-Type": "application/json"}).text)
    assert not [s for s in (*said, caplog.text, *capfd.readouterr()) if SECRET in s or "7770777" in s]


def test_a_caller_that_leaves_while_it_sends_leaves_nothing_behind(rows, caplog):
    body = text()
    parts = [{"type": "http.request", "body": body, "more_body": True}, {"type": "http.disconnect"}]
    path = "/actions/" + digest(body)

    async def receive():
        return parts.pop(0)

    async def send(message):
        pass

    app = create_app(facts=rows)
    asyncio.run(app({"type": "http", "method": "PUT", "path": path, "raw_path": path.encode(), "query_string": b"", "headers": [], "http_version": "1.1"}, receive, send))
    assert parts == [] and caplog.text == ""
    with TestClient(app) as client:
        assert ask(client, body)["result"] == "UNEVALUABLE" and rows.given == []


def test_rule_code_that_raises_is_unevaluable_and_its_text_is_not_repeated():
    class Raises:
        def get_for(self, criterion, intent_id, action):
            raise ValueError(action.decode())

    with TestClient(create_app(facts=Raises())) as client:
        hand_over(client, text())
        assert ask(client, text()) == {"result": "UNEVALUABLE", "basis": "internal error: ValueError"}


def test_rule_code_that_ends_the_program_is_unevaluable_too(capfd):
    class Ends:
        def get_for(self, criterion, intent_id, action):
            raise SystemExit(action.decode())

    with TestClient(create_app(facts=Ends())) as client:
        hand_over(client, text())
        assert ask(client, text()) == {"result": "UNEVALUABLE", "basis": "internal error: SystemExit"}
        assert SECRET not in "".join(capfd.readouterr())


def test_a_verification_that_was_skipped_is_said_here_too(service):
    hand_over(service, text())
    for body in (text(), text(11)):  # the one held, the other not
        assert ask(service, body, rule_artifact_hash="ab" * 32)["basis"].startswith("resolver=null: verification skipped; ")


# --- rule code from before, and the boot -------------------------------------------


@pytest.mark.parametrize("more", [{}, {"action_digest": digest(text())}, {"action_digest": 5}, {"action_digest": None}])
def test_a_source_with_get_is_asked_as_before(more):
    asked = []

    class Before:
        def get(self, criterion, intent_id):
            asked.append((criterion, intent_id))
            return -10.0

    with TestClient(create_app(facts=Before())) as client:
        assert client.put("/actions/" + digest(text()), content=text()).status_code == 404
        assert ask(client, **more) == {"result": "PASS", "basis": "minus_rows=-10.00 >= -500.00", "action_given": "no"}
        assert asked == [("minus_rows", "i-1")]


def test_a_source_with_both_methods_or_with_neither_does_not_start():
    class Both(Rows):
        def get(self, criterion, intent_id):
            return 0.0

    class Inherits(StaticFactSource):
        def get_for(self, criterion, intent_id, action):
            return 0.0

    for source in (Both(), Inherits({}), object()):
        with pytest.raises(ValueError, match="either get or get_for"):
            create_app(facts=source)


def test_the_service_starts_with_the_time_from_the_environment(monkeypatch):
    started = []
    monkeypatch.setattr(main_module, "create_app", lambda **more: started.append(more["keep_seconds"]))
    monkeypatch.setattr(main_module.uvicorn, "run", lambda app, **_: None)
    monkeypatch.setenv("SCORER_ACTIONS_KEEP_SECONDS", "7")
    main_module.main()
    assert started == [7]


def test_the_time_is_read_from_the_environment(monkeypatch):
    monkeypatch.delenv("SCORER_ACTIONS_KEEP_SECONDS", raising=False)
    assert keep_seconds_from_env() == 120
    monkeypatch.setenv("SCORER_ACTIONS_KEEP_SECONDS", "300.5")
    assert keep_seconds_from_env() == 300.5
    for wrong in ("", "x", "0", "-1", "nan", "inf"):
        monkeypatch.setenv("SCORER_ACTIONS_KEEP_SECONDS", wrong)
        with pytest.raises(SystemExit):
            keep_seconds_from_env()


# --- the guide's example ------------------------------------------------------------


def the_guides_example(criterion):
    guide = Path(__file__).resolve().parents[3] / "docs" / "integration.md"
    if not guide.is_file():
        pytest.skip(f"the guide is not at {guide}; this skip is NOT a pass")
    block = [b for b in re.findall(r"```python\n(.*?)```", guide.read_text(encoding="utf-8"), re.S) if "def get_for" in b and criterion in b]
    assert len(block) == 1
    names = {}
    exec(compile(block[0], str(guide), "exec"), names)
    return names["fact_source_from_env"](None)


@pytest.mark.parametrize("call,result", [
    ({"rows": 10}, "PASS"), ({"rows": 500}, "PASS"), ({"rows": 0}, "PASS"),
    ({"rows": 501}, "FAIL"), ({"rows": 1_000_000}, "FAIL"), ({"rows": 10**400}, "FAIL"),
    ({"rows": -1}, "UNEVALUABLE"), ({"rows": -1_000_000}, "UNEVALUABLE"), ({"rows": True}, "UNEVALUABLE"),
    ({"rows": "5"}, "UNEVALUABLE"), ({"rows": 5.5}, "UNEVALUABLE"), ({"rows": None}, "UNEVALUABLE"), ({}, "UNEVALUABLE")])
def test_the_guides_example_refuses_the_calls_that_it_has_to(call, result):
    body = json.dumps({"table": "clients", "to": "audit@example.org", **call}).encode()
    with TestClient(create_app(facts=the_guides_example("minus_rows"))) as client:
        hand_over(client, body)
        assert ask(client, body)["result"] == result


@pytest.mark.parametrize("to,result", [("audit@example.org", "PASS"), ("me@example.com", "FAIL"), (None, "FAIL")])
def test_the_guides_list_refuses_a_recipient_that_is_not_on_it(to, result):
    body = json.dumps({"table": "clients", "rows": 5, "to": to}).encode()
    with TestClient(create_app(facts=the_guides_example("minus_rows"))) as client:
        hand_over(client, body)
        assert ask(client, body, criterion="to_is_listed", threshold=1)["result"] == result


def report(content: bytes, uti="UTI-1") -> bytes:
    return b'{"identity":{"action_type":"VALU","uti":"%b"},"salt":"00"}\n%b' % (uti.encode(), content)


@pytest.mark.parametrize("content,result", [
    (b'{"uti":"UTI-1","value":4000000}', "PASS"), (b'{"uti":"UTI-1","value":-4000000.5}', "PASS"), (b'{"uti":"UTI-1","value":50000000}', "PASS"), (b'{"uti":"UTI-1","value":50000000.000000000000000000001}', "FAIL"),
    (b'{"uti":"UTI-1","value":50000001}', "FAIL"), (b'{"uti":"UTI-1","value":-90000000}', "FAIL"), (b'{"uti":"UTI-1","value":NaN}', "UNEVALUABLE"),
    (b'{"uti":"UTI-1","value":-Infinity}', "UNEVALUABLE"), (b'{"uti":"UTI-1","value":1e999}', "FAIL"), (b'{"uti":"UTI-1","value":1e999999999}', "FAIL"), (b'{"uti":"UTI-1","value":-1e999999999999}', "FAIL"), (b'{"uti":"UTI-1","value":true}', "UNEVALUABLE"), (b'{"uti":"UTI-1","value":"4"}', "UNEVALUABLE"),
    (b'{"uti":"UTI-1"}', "UNEVALUABLE"), (b'{"uti":"UTI-1","value":90000000,"value":4}', "UNEVALUABLE"), (b'{"uti":"UTI-1","value":4,"Value":90000000}', "UNEVALUABLE"), (b'{"uti":"UTI-1","value":4,"table":{"ABC":1,"abc":2}}', "UNEVALUABLE"), (b"", "UNEVALUABLE"), (b"<report/>", "UNEVALUABLE")])
def test_the_guides_example_for_reports_refuses_what_it_has_to(content, result):
    body = report(content)
    with TestClient(create_app(facts=the_guides_example("report_minus_size"))) as client:
        assert ask(client, intent_id=intent(body), criterion="report_minus_size", threshold=-50_000_000)["result"] == "UNEVALUABLE"  # not handed over
        hand_over(client, body, intent(body))
        assert ask(client, intent_id=intent(body), criterion="report_minus_size", threshold=-50_000_000)["result"] == result


def test_the_guides_example_for_reports_refuses_another_trade_and_asks_the_old_criterion_without_a_report():
    with TestClient(create_app(facts=the_guides_example("report_minus_size"))) as client:
        for uti, action, result in (("UTI-1", b"VALU", "PASS"), ("UTI-2", b"VALU", "FAIL"), ("UTI-1", b"EROR", "FAIL")):
            body = report(b'{"uti":"UTI-1","action_type":"%b","value":4}' % action, uti)
            hand_over(client, body, intent(body))
            assert ask(client, intent_id=intent(body), criterion="report_is_of_its_trade", threshold=1)["result"] == result
        assert ask(client, criterion="desk_open", threshold=1)["result"] == "PASS"
