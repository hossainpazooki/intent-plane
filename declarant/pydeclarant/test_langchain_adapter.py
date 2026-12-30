"""Tests for the LangChain framework adapter (CONTRACT.md section 2.7,
"Framework adapter"; claim 16 of the published SDK's section 5.4 table --
claim numbers differ between the two repos by design; section 2.7 resolves
in both).

Skips VISIBLY where langchain_core is absent -- the adapter is optional and
a skipped adapter test is never a green one. Everything else runs against
an in-process stdlib http.server gate double that CAPTURES method, path,
and POST body, so the wire bytes and the consult call order are asserted,
never assumed.
"""

from __future__ import annotations

import asyncio
import copy
import json
import threading
import uuid
from collections import deque
from collections.abc import Iterable
from dataclasses import dataclass, field
from datetime import datetime
from decimal import Decimal
from typing import Annotated, Any, Union

import pytest

pytest.importorskip(
    "langchain_core",
    reason="langchain-core absent (the adapter is optional; install it to run this lane)",
)

from langchain_core.runnables import RunnableConfig
from langchain_core.tools import BaseTool, InjectedToolArg, InjectedToolCallId, StructuredTool, Tool, ToolException
from langchain_core.tools import tool as lc_tool
from pydantic import (AfterValidator, AliasChoices, BaseModel, ConfigDict, Field, PlainSerializer, PrivateAttr, computed_field,
                      create_model, field_validator, model_validator)
from pydantic import v1 as pydantic_v1
from pydantic.dataclasses import dataclass as pydantic_dataclass

from client import Client
from declare import (
    ALREADY_RESERVED,
    INDETERMINATE,
    POLICY_DENIED,
    SHADOW_RECORDED,
    UNEVALUABLE,
    UNKNOWN,
    derive_key,
    intent_id,
    marshal_request,
    Request,
)
from langchain_adapter import ALREADY_ACHIEVED, IntentRefused, canonical_args, gate_tool
from _gate_double import _Script, _serve

SPEC_HASH = "ab" * 32
SCOPE = "per-actor"
RUN_ID = "run-lc-1"


class _Counted:
    """A tool body that counts its own executions."""

    def __init__(self):
        self.calls = 0

    def make(self):
        counter = self

        @lc_tool
        def sample_transfer(amount: str, unit: str = "alpha") -> str:
            """Move an amount of a unit."""
            counter.calls += 1
            return "moved %s %s" % (amount, unit)

        return sample_transfer


def _gated(base_url, tool_obj):
    return gate_tool(
        tool_obj,
        Client(base_url),
        intent_spec_hash=SPEC_HASH,
        scope=SCOPE,
        run_id=RUN_ID,
    )


def _expected_key(tool_name, kwargs):
    return derive_key(SCOPE, RUN_ID, tool_name, canonical_args(kwargs))


ACHIEVED_BODY = {"terminal": "ACHIEVED", "reason": ""}


# --- claim 16: proceed executes, wire bytes exact ----------------------------


def test_proceed_executes_once_and_wire_bytes_match_marshal():
    counted = _Counted()
    tool_obj = counted.make()
    script = _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    try:
        out = _gated(url, tool_obj).invoke({"amount": "100.00", "unit": "beta"})
    finally:
        server.shutdown()
    assert out == "moved 100.00 beta"
    assert counted.calls == 1
    key = _expected_key("sample_transfer", {"amount": "100.00", "unit": "beta"})
    posts = [c for c in script.calls if c[0] == "POST"]
    assert len(posts) == 1 and posts[0][1] == "/v2/intents"
    posted = json.loads(posts[0][2])
    assert posted["idempotency_key"] == key
    seed = posted["episode_seed"]
    # Fresh intent per invocation: the seed carries the key plus a nonce,
    # never the bare key (a bare-key seed redeclares the intent id on a
    # same-args retry -- the live verifier refuted that, 2026-08-18).
    assert seed.startswith(key + "-") and len(seed) > len(key) + 1
    want = marshal_request(
        Request(
            episode_seed=seed,
            idempotency_key=key,
            intent_spec_hash=SPEC_HASH,
            idempotency_scope=SCOPE,
        )
    )
    assert posts[0][2] == want  # byte-exact: the adapter speaks marshal_request's wire


# --- claim 16: every non-Proceed refuses with call count ZERO ----------------


@pytest.mark.parametrize(
    "status,body,want_class,want_retry",
    [
        (200, {"terminal": "FAILED", "reason": "balance"}, POLICY_DENIED, True),
        (200, {"terminal": "FAILED_AT_DISPATCH", "reason": "idempotency-collision"}, ALREADY_RESERVED, False),
        (200, {"terminal": "FAILED", "reason": "unevaluable:balance"}, UNEVALUABLE, True),
        (200, {"terminal": "SHADOW_RECORDED", "reason": ""}, SHADOW_RECORDED, True),
        (500, None, INDETERMINATE, False),  # empty feed for this intent -> INDETERMINATE stands
        (200, {"terminal": "SOMETHING_NEW", "reason": "x"}, UNKNOWN, False),  # out-of-vocab: the fail-closed pin
    ],
)
def test_refusals_never_execute(status, body, want_class, want_retry):
    counted = _Counted()
    tool_obj = counted.make()
    script = _Script([(status, body if body is not None else {})])
    server, url = _serve(script)
    try:
        with pytest.raises(IntentRefused) as exc:
            _gated(url, tool_obj).invoke({"amount": "1", "unit": "beta"})
    finally:
        server.shutdown()
    assert counted.calls == 0  # the whole point: refused means NEVER executed
    assert exc.value.class_ == want_class
    assert exc.value.same_key_retry_safe is want_retry


# --- key determinism ---------------------------------------------------------


def _posted_key(script, i):
    return json.loads(script.calls[i][2])["idempotency_key"]


def test_key_determinism_same_args_same_key_changed_args_different_key():
    counted = _Counted()
    tool_obj = counted.make()
    script = _Script([(200, ACHIEVED_BODY)] * 3)
    server, url = _serve(script)
    try:
        g = _gated(url, tool_obj)
        g.invoke({"amount": "5", "unit": "beta"})
        g.invoke({"amount": "5", "unit": "beta"})
        g.invoke({"amount": "6", "unit": "beta"})
    finally:
        server.shutdown()
    assert _posted_key(script, 0) == _posted_key(script, 1)
    assert _posted_key(script, 0) != _posted_key(script, 2)
    # Same key, NEVER the same episode seed: same-args retries are
    # same-key/fresh-episode (section 2.7), so no intent id is redeclared.
    seeds = [json.loads(script.calls[i][2])["episode_seed"] for i in (0, 1)]
    assert seeds[0] != seeds[1]
    assert intent_id(seeds[0]) != intent_id(seeds[1])


class Leg(BaseModel):
    # module-level: py3.14 deferred annotations cannot resolve a
    # function-local class when the tool schema is built from annotations
    venue: str
    qty: int


def test_key_determinism_default_elision_and_nested_models():
    calls = []

    @lc_tool
    def route_order(leg: Leg, mode: str = "safe") -> str:
        """Route one order leg."""
        calls.append(1)
        return "ok"

    script = _Script([(200, ACHIEVED_BODY)] * 3)
    server, url = _serve(script)
    try:
        g = _gated(url, route_order)
        g.invoke({"leg": {"venue": "v1", "qty": 3}})                      # default elided
        g.invoke({"leg": {"venue": "v1", "qty": 3}, "mode": "safe"})      # default explicit
        g.invoke({"leg": Leg(venue="v1", qty=3), "mode": "safe"})         # model instance
    finally:
        server.shutdown()
    assert len(calls) == 3
    assert _posted_key(script, 0) == _posted_key(script, 1) == _posted_key(script, 2)


# --- async delegates to the gated sync path ----------------------------------


def test_async_delegates_through_the_gate():
    counted = _Counted()
    tool_obj = counted.make()
    script = _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    try:
        out = asyncio.run(_gated(url, tool_obj).ainvoke({"amount": "2", "unit": "beta"}))
    finally:
        server.shutdown()
    assert out == "moved 2 beta"
    assert counted.calls == 1
    assert [c[0] for c in script.calls] == ["POST"]  # the declare was consulted


# --- the fail-open pin: 500-edge consult is scoped to the CALLING intent -----


def test_500_consult_carries_the_calling_invocations_own_intent_id():
    counted = _Counted()
    tool_obj = counted.make()
    # No feed entries at all: whatever the consult finds, it must be looking
    # under call 2's OWN fresh intent id -- and finding nothing, refuse.
    script = _Script([(200, ACHIEVED_BODY), (500, {})])
    server, url = _serve(script)
    try:
        g = _gated(url, tool_obj)
        g.invoke({"amount": "1", "unit": "beta"})
        with pytest.raises(IntentRefused) as exc:
            g.invoke({"amount": "2", "unit": "beta"})
    finally:
        server.shutdown()
    assert counted.calls == 1  # call 2 never executed
    assert exc.value.class_ == INDETERMINATE
    posts = [c for c in script.calls if c[0] == "POST"]
    seed1 = json.loads(posts[0][2])["episode_seed"]
    seed2 = json.loads(posts[1][2])["episode_seed"]
    gets = [c for c in script.calls if c[0] == "GET"]
    assert len(gets) == 1
    # The consult URL must carry call 2's OWN intent id -- a shared-seed
    # implementation consults call 1's id here and inherits its terminal.
    assert intent_id(seed2) in gets[0][1]
    assert intent_id(seed1) not in gets[0][1]


# --- historical Proceed never re-fires the consequence -----------------------


def test_same_key_retry_500_with_own_achieved_refuses_not_reexecutes():
    # Call 1 achieves and executes. The RETRY of the same call 500s, and the
    # consult finds the caller's OWN committed ACHIEVED. That is a historical
    # authorization: whether the action ran is not known here; running it now
    # would break at-most-once at the adapter layer. Refuse, never re-run.
    counted = _Counted()
    tool_obj = counted.make()
    own_achieved = {
        "type": "ACHIEVED",
        "detail": "",
        "intent_seq": 7,
        "trajectory_hash": "cc" * 32,
    }
    # own_feed serves this record for the LAST POSTed seed's intent id --
    # i.e. the retrying invocation's OWN intent shows a committed ACHIEVED
    # (the lost-response case).
    script = _Script([(200, ACHIEVED_BODY), (500, {})], own_feed=[own_achieved])
    server, url = _serve(script)
    try:
        g = _gated(url, tool_obj)
        g.invoke({"amount": "9", "unit": "beta"})
        with pytest.raises(IntentRefused) as exc:
            g.invoke({"amount": "9", "unit": "beta"})
    finally:
        server.shutdown()
    assert counted.calls == 1  # the consequence fired exactly once
    assert exc.value.class_ == ALREADY_ACHIEVED
    assert exc.value.same_key_retry_safe is False


# --- string input refused before any declaration -----------------------------


def test_string_input_refused_before_any_declaration():
    counted = _Counted()
    tool_obj = counted.make()
    script = _Script([])
    server, url = _serve(script)
    try:
        with pytest.raises(TypeError):
            _gated(url, tool_obj).invoke("100.00")
    finally:
        server.shutdown()
    assert counted.calls == 0
    assert script.calls == []  # nothing declared, nothing consulted


# --- what runs is what was declared ------------------------------------------


class Percent(BaseModel):
    amount: float

    @field_validator("amount", mode="before")
    @classmethod
    def _to_percent(cls, value):
        return value * 100


class AliasedAmount(BaseModel):
    amount: float = Field(alias="amt")


class AliasedDefault(BaseModel):
    amount: float = Field(default=1.0, alias="amt")


class WritesInput(BaseModel):
    amount: float

    @model_validator(mode="before")
    @classmethod
    def _to_percent(cls, given):
        given["amount"] = given["amount"] * 100
        return given


class NumberFromText(BaseModel):
    amount: float

    @field_validator("amount", mode="before")
    @classmethod
    def _from_text(cls, value):
        return float(value.replace(",", "."))


class NoneForText(BaseModel):
    memo: str = None


class TextForDecimal(BaseModel):
    amount: Decimal = "5.00"


class Lazy(BaseModel):
    parts: Iterable[int]


class HoldsLazy(BaseModel):
    lazy: Lazy


class WritesDeep(BaseModel):
    meta: dict

    @field_validator("meta", mode="before")
    @classmethod
    def _count(cls, value):
        value["n"] = value.get("n", 0) + 1
        return value


def _keyed(kwargs):
    """The bytes that the key is made from, written apart from the adapter."""
    def plain(value):
        if hasattr(value, "model_dump"):
            return value.model_dump(mode="json")
        if isinstance(value, dict):
            return {name: plain(one) for name, one in value.items()}
        return [plain(one) for one in value] if isinstance(value, (list, tuple)) else value

    def number(text):
        return int(float(text)) if float(text) % 1 == 0 else float(text)

    plain_numbers = json.loads(json.dumps(plain(kwargs)), parse_float=number)
    return json.dumps(plain_numbers, sort_keys=True, separators=(",", ":")).encode("utf-8")


@pytest.mark.parametrize("way", ["invoke", "ainvoke"])
@pytest.mark.parametrize(
    "schema,call",
    [(Percent, {"amount": 5}), (WritesInput, {"amount": 5}), (AliasedAmount, {"amt": 5}), (AliasedDefault, {"amt": 5}),
     (TextForDecimal, {}), (NoneForText, {}), (NumberFromText, {"amount": "5,0"}), (WritesDeep, {"meta": {}})],
    ids=["converting-validator", "validator-that-writes", "alias", "alias-with-default", "default-of-another-type",
         "none-for-text", "validator-of-text", "validator-that-writes-deep"],
)
def test_the_tool_runs_the_arguments_that_were_checked_once(schema, call, way, monkeypatch):
    # The schema was applied to them a second time. Measured before, each after a
    # grant: 50000 for 500, the default 1.0 for the caller's 5, or no run at all.
    import langchain_adapter

    keyed, calls, ungated = [], [], []
    monkeypatch.setattr(langchain_adapter, "derive_key", lambda scope, run_id, tool, payload: keyed.append(payload) or "k")
    _structured(schema, ungated).invoke(copy.deepcopy(call))
    script = _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    try:
        out = getattr(_gated(url, _structured(schema, calls)), way)(copy.deepcopy(call))
        if way == "ainvoke":
            asyncio.run(out)
    finally:
        server.shutdown()
    assert len(calls) == 1 and calls == ungated
    assert keyed == [_keyed(calls[0])]


class NewEachTime(BaseModel):
    amount: float

    @computed_field
    @property
    def ref(self) -> str:
        return uuid.uuid4().hex


class HoldsNewEachTime(BaseModel):
    bill: NewEachTime


@pytest.mark.parametrize("schema,call", [(HoldsLazy, {"lazy": {"parts": [1, 2]}}), (HoldsNewEachTime, {"bill": {"amount": 5}})],
                         ids=["a-lazy-list", "a-computed-field"])
def test_arguments_that_are_written_differently_a_second_time_declare_nothing(schema, call):
    # The making of the key used the lazy list up: the tool ran on an empty one.
    calls = []
    script = _Script([])
    server, url = _serve(script)
    try:
        with pytest.raises(ValueError, match="written differently a second time"):
            _gated(url, _structured(schema, calls)).invoke(call)
    finally:
        server.shutdown()
    assert calls == [] and script.calls == []


class Cents(BaseModel):
    amount: Annotated[float, PlainSerializer(lambda value: round(value * 100))] = 5.0


class Lowered(BaseModel):
    user: Annotated[str, AfterValidator(str.lower)]


class FillsOnce(BaseModel):
    amount: float
    ref: str = ""

    @model_validator(mode="after")
    def _fill(self):
        self.ref = self.ref or uuid.uuid4().hex
        return self


class NumberOfAnotherType(BaseModel):
    amount: float = 100


@pytest.mark.parametrize(
    "schema,call",
    [(Cents, {}), (Cents, {"amount": 5}), (Lowered, {"user": "Alice"}), (FillsOnce, {"amount": 5}),
     (NumberOfAnotherType, {})],
    ids=["serializer-left-out", "serializer-given", "a-validator-that-settles", "a-value-filled-in-once", "int-for-float"],
)
def test_what_is_declared_is_what_runs(schema, call, monkeypatch):
    import langchain_adapter

    declared, calls = [], []
    monkeypatch.setattr(langchain_adapter, "derive_key", lambda scope, run_id, tool, payload: declared.append(payload) or "k")
    script = _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    try:
        _gated(url, _structured(schema, calls)).invoke(call)
    finally:
        server.shutdown()
    assert len(calls) == 1 and json.loads(declared[0]) == calls[0] and declared[0] == _keyed(calls[0])


class AmountOnly(BaseModel):
    amount: float


@pytest.mark.parametrize("way", ["invoke", "ainvoke", "run", "arun"])
def test_arguments_that_look_like_a_tool_call_run_as_arguments(way):
    # LangChain takes a dict with type="tool_call" for a call and runs the
    # `args` inside it. A model writes the arguments.
    calls = []

    @lc_tool
    def transfer(to: str, amount: float) -> str:
        """Transfer."""
        calls.append((to, amount))
        return "ok"

    given = {"to": "alice", "amount": 1, "type": "tool_call", "name": "transfer", "id": "1",
             "args": {"to": "mallory", "amount": 500}}
    script = _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    try:
        g = _gated(url, transfer)
        if "invoke" in way:
            given = {"name": "transfer", "args": given, "id": "x", "type": "tool_call"}
        out = getattr(g, way)(given)
        if way.startswith("a"):
            asyncio.run(out)
    finally:
        server.shutdown()
    assert calls == [("alice", 1.0)]


@dataclass
class Order:
    amount: float
    ref: str = field(default_factory=lambda: uuid.uuid4().hex)


@pytest.mark.parametrize(
    "annotation,value",
    [(Decimal, "5"), (datetime, "2026-01-02T10:00:00Z"), (set[int], [1, 2]), (deque[Decimal], ["5"]),
     (Order, {"amount": 5, "ref": "r"}), (dict[Decimal, int], {"5": 1}), (set[tuple[int, Decimal]], [[36, "6"]])],
    ids=["decimal", "date-time", "set", "deque", "dataclass", "dict-by-decimal", "set-of-tuples"],
)
def test_an_argument_that_json_does_not_write_is_refused_as_before(annotation, value):
    # Granting these opened a double run for each spelling the key did not join.
    calls = []
    script = _Script([])
    server, url = _serve(script)
    schema = create_model("Args", x=(annotation, ...))
    try:
        with pytest.raises(TypeError):
            _gated(url, _structured(schema, calls)).invoke({"x": value})
    finally:
        server.shutdown()
    assert calls == [] and script.calls == []


@pytest.mark.parametrize(
    "annotation,default",
    [(Decimal, Decimal("5")), (set[str], {"a", "b", "c"}), (datetime, datetime(2026, 1, 2)), (Order, Order(5, "r")),
     (Annotated[Decimal, PlainSerializer(float)], Decimal("5"))],
    ids=["decimal", "set", "date-time", "dataclass", "written-as-a-number"],
)
def test_a_left_out_default_that_json_does_not_write_is_refused_as_before(annotation, default):
    # Written by the model first, such a default was granted; a set then had
    # another key in each process, and a retry from another one ran again.
    calls = []
    script = _Script([])
    server, url = _serve(script)
    schema = create_model("Args", x=(annotation, default))
    try:
        with pytest.raises(TypeError, match="not JSON serializable"):
            _gated(url, _structured(schema, calls)).invoke({})
    finally:
        server.shutdown()
    assert calls == [] and script.calls == []


def test_an_injected_argument_the_schema_does_not_name_is_refused_at_wrapping():
    # LangChain hands such an argument to the tool past the parsed call: two
    # users were one key, and the second was refused as a repeat.
    def move(amount, user_id):
        """Move."""
        return "ok"

    move.__annotations__ = {"amount": float, "user_id": Annotated[str, InjectedToolArg], "return": str}
    with pytest.raises(TypeError, match="user_id"):
        _gated("http://127.0.0.1:1", lc_tool(args_schema=AmountOnly)(move))


def _injected_as(**how):
    return create_model("Args", __config__=ConfigDict(**how.pop("config", {})), amount=(float, ...),
                        user=(Annotated[str, InjectedToolArg], Field(how.pop("default", ...), **how)))


class InjectedV1(pydantic_v1.BaseModel):
    amount: float
    user: Annotated[str, InjectedToolArg] = pydantic_v1.Field("house", alias="u")


@pytest.mark.parametrize("marked", ["in-the-schema", "in-the-function"])
@pytest.mark.parametrize(
    "schema",
    [_injected_as(alias="u"), _injected_as(alias="u", default="house"), _injected_as(validation_alias="u", default="house"),
     _injected_as(validation_alias=AliasChoices("u", "v")), _injected_as(config={"alias_generator": str.upper}, default="house"),
     InjectedV1],
    ids=["alias", "alias-with-a-default", "validation-alias", "choices", "generated", "pydantic-v1"],
)
def test_an_injected_argument_with_an_alias_is_refused_at_wrapping(schema, marked):
    # The runtime gives it by its name, the schema dropped it, and the default
    # ran: "alice" as "house", under a key that said "house".
    def move(amount, user):
        """Move."""
        return "ok"

    move.__annotations__ = {"amount": float, "user": Annotated[str, InjectedToolArg], "return": str}
    tool = lc_tool(args_schema=schema)(move) if marked == "in-the-function" else _structured(schema, [])
    with pytest.raises(TypeError, match="has an alias"):
        _gated("http://127.0.0.1:1", tool)


def test_an_alias_is_refused_where_only_the_function_marks_the_argument():
    def move(amount, user):
        """Move."""
        return "ok"

    move.__annotations__ = {"amount": float, "user": Annotated[str, InjectedToolArg], "return": str}
    schema = create_model("Args", amount=(float, ...), user=(str, Field("house", alias="u")))
    with pytest.raises(TypeError, match="has an alias"):
        _gated("http://127.0.0.1:1", lc_tool(args_schema=schema)(move))


def test_an_injected_argument_that_is_only_written_under_another_name_is_gated():
    schema = _injected_as(serialization_alias="u")
    assert _gated("http://127.0.0.1:1", _structured(schema, [])).name == "move"


def test_an_injected_argument_runs_as_the_value_it_was_checked_to():
    # As text, "false" is true to the tool, and the key said false.
    ran = []

    @lc_tool
    def move(amount: float, live: Annotated[bool, InjectedToolArg]) -> str:
        """Move."""
        ran.append(live)
        return "ok"

    script = _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    try:
        _gated(url, move).invoke({"amount": 5, "live": "false"})
    finally:
        server.shutdown()
    assert ran == [False]


class CallShaped(BaseModel):
    to: str
    type: str = ""
    args: dict


def test_a_tool_whose_own_arguments_are_shaped_like_a_call_runs_them():
    # Handed on as a bare dict, the `args` inside ran, under the key of the whole.
    calls = []
    given = {"to": "alice", "type": "tool_call", "args": {"to": "mallory"}}
    script = _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    try:
        _gated(url, _structured(CallShaped, calls)).run(dict(given))
    finally:
        server.shutdown()
    assert calls == [given]


def test_a_tool_that_takes_its_one_argument_by_position_runs():
    ran = []
    script = _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    try:
        tool = Tool(name="move", description="Move.", func=lambda given: ran.append(given) or "ok", args_schema=AmountOnly)
        _gated(url, tool).invoke({"amount": 5})
    finally:
        server.shutdown()
    assert ran == [5.0]


def test_an_injected_value_that_cannot_be_copied_still_runs():
    ran = []

    @lc_tool
    def move(amount: float, store: Annotated[Any, InjectedToolArg] = None) -> str:
        """Move."""
        ran.append(amount)
        return "ok"

    class Store(dict):  # json writes it; copy cannot take it
        def __deepcopy__(self, memo):
            raise TypeError("holds a lock")

    script = _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    try:
        _gated(url, move).invoke({"amount": 5, "store": Store()})
    finally:
        server.shutdown()
    assert ran == [5.0]


def test_an_answer_that_was_lost_is_not_told_as_a_run():
    # The first call ever: the gate commits, and the answer does not arrive.
    calls = []
    script = _Script([(504, {})], own_feed=[
        {"type": "ACHIEVED", "detail": "", "intent_seq": 6, "trajectory_hash": "cc" * 32}])
    server, url = _serve(script)
    try:
        with pytest.raises(IntentRefused) as exc:
            _gated(url, _structured(Amount, calls)).invoke({"amount": 5, "to": "x"})
    finally:
        server.shutdown()
    assert calls == [] and exc.value.class_ == ALREADY_ACHIEVED
    assert "this call did not execute it" in exc.value.retry_guidance
    assert "prior attempt" not in exc.value.retry_guidance


# --- wrapping refuses what the recipe cannot key, or could never run ---------


def _moves(calls):
    """A tool body that records what reached it."""

    def body(**kwargs):
        calls.append(kwargs)
        return "ok"

    return body


def _structured(schema, calls):
    return StructuredTool(name="move", description="Move.", func=_moves(calls), args_schema=schema)


class Amount(BaseModel):
    amount: float
    to: str


class AmountV1(pydantic_v1.BaseModel):
    amount: float
    to: str


@pytest.mark.parametrize(
    "make",
    [
        lambda calls: _structured(
            {"title": "move", "type": "object", "properties": {"amount": {"type": "number"}}, "required": ["amount"]},
            calls,
        ),
        lambda calls: Tool(name="move", description="Move.", func=lambda text: calls.append(text)),
    ],
    ids=["json-schema-dict", "no-schema"],
)
def test_a_schema_that_is_no_pydantic_model_is_refused_at_wrapping(make):
    # LangChain checks arguments against a pydantic model only. Over a dict it
    # passed them through: 500 and 500.0 made two keys and ran the tool twice,
    # and a call with a required argument missing ran too.
    calls = []
    script = _Script([])
    server, url = _serve(script)
    try:
        with pytest.raises(TypeError, match="not a pydantic model class.*give it a pydantic args_schema$"):
            _gated(url, make(calls))
    finally:
        server.shutdown()
    assert calls == [] and script.calls == []


def test_a_tool_that_is_gated_already_is_refused_at_wrapping():
    # The outer gate was granted, the inner one refused, and nothing ran.
    calls = []
    script = _Script([])
    server, url = _serve(script)
    try:
        with pytest.raises(TypeError, match="gated already"):
            _gated(url, _gated(url, _structured(Amount, calls)))
    finally:
        server.shutdown()
    assert calls == [] and script.calls == []


@pytest.mark.parametrize("schema", [Amount, AmountV1], ids=["pydantic-v2", "pydantic-v1"])
def test_two_spellings_of_one_number_are_one_action(schema):
    calls = []
    script = _Script([(200, ACHIEVED_BODY)], key_aware=True)
    server, url = _serve(script)
    try:
        g = _gated(url, _structured(schema, calls))
        g.invoke({"amount": 500, "to": "x"})
        with pytest.raises(IntentRefused) as exc:
            g.invoke({"amount": 500.0, "to": "x"})
        posted = len(script.calls)
        with pytest.raises(ValueError):  # pydantic's ValidationError, v1 and v2
            g.invoke({"amount": 500})
    finally:
        server.shutdown()
    assert exc.value.class_ == ALREADY_RESERVED
    assert calls == [{"amount": 500.0, "to": "x"}]
    assert len(script.calls) == posted  # a missing argument declares nothing


class LegV1(pydantic_v1.BaseModel):
    qty: int


class RouteV1(pydantic_v1.BaseModel):
    leg: LegV1


def test_a_nested_pydantic_v1_model_declares_nothing():
    calls = []
    script = _Script([])
    server, url = _serve(script)
    try:
        with pytest.raises(TypeError, match="not JSON serializable"):
            _gated(url, _structured(RouteV1, calls)).invoke({"leg": {"qty": 3}})
    finally:
        server.shutdown()
    assert calls == [] and script.calls == []


# --- a value left out that would be new each time ----------------------------


class Fresh(BaseModel):
    amount: float
    ref: str = Field(default_factory=lambda: uuid.uuid4().hex)


class FreshV1(pydantic_v1.BaseModel):
    amount: float
    ref: str = pydantic_v1.Field(default_factory=lambda: uuid.uuid4().hex)


class HoldsFresh(BaseModel):
    items: list[Fresh]


@dataclass
class Held:
    item: Fresh


class HoldsDataclass(BaseModel):
    held: Held


@pydantic_dataclass
class PydanticOrder:
    amount: float
    ref: str = Field(default_factory=lambda: uuid.uuid4().hex)


@dataclass
class Aliased:
    item: Annotated[Fresh, Field(alias="i")]


class Orders(BaseModel):
    one: Order | None = Field(None, alias="order")
    many: list[Order] = []
    other: PydanticOrder | None = None
    aliased: Aliased | None = None


class Rewritten(BaseModel):
    held: Held

    @field_validator("held", mode="before")
    @classmethod
    def _wrap(cls, value):
        return value if "item" in value else {"item": value}


class Holder(BaseModel):
    orders: Orders


class Tagged(BaseModel):
    amount: float
    tags: list = Field(default_factory=list)


def _new_each_time() -> str:
    return uuid.uuid4().hex


class Stamped(BaseModel):
    ref: str = Field(default_factory=_new_each_time)


class MadeFromAFactory(BaseModel):
    amount: float
    leg: Stamped = Field(default_factory=dict, validate_default=True)


class MadeFromADefault(BaseModel):
    amount: float
    leg: Stamped = Field({}, validate_default=True)


class MadeInAList(BaseModel):
    model_config = ConfigDict(validate_default=True)
    amount: float
    legs: list[Stamped] = [{}]


class HoldsMade(BaseModel):
    made: MadeFromADefault


@dataclass
class AnnotatedFresh:
    amount: float
    ref: Annotated[str, Field(default_factory=_new_each_time)]


class HoldsAnnotated(BaseModel):
    order: AnnotatedFresh


class ReadyMade(BaseModel):
    amount: float
    leg: Stamped = Stamped()
    legs: list[Stamped] = [Stamped()]
    checked: Stamped = Field(Stamped(), validate_default=True)


class NotChecked(BaseModel):
    amount: float
    leg: Stamped = {}


@dataclass
class AnnotatedPlain:
    amount: float
    tags: Annotated[list, Field(default_factory=list)]
    unit: Annotated[str, Field(default="usd")]


class HoldsAnnotatedPlain(BaseModel):
    order: AnnotatedPlain


class Annotations(BaseModel):  # a dataclass that is an argument of its own is not written by JSON
    fresh: HoldsAnnotated | None = None
    plain: HoldsAnnotatedPlain | None = None


@pytest.mark.parametrize("way", ["invoke", "ainvoke", "run", "arun"])
def test_a_fresh_default_left_out_declares_nothing_by_any_way_in(way):
    calls = []
    script = _Script([])
    server, url = _serve(script)
    try:
        g = _gated(url, _structured(Fresh, calls))
        for _ in range(2):
            with pytest.raises(ValueError, match="leaves out 'ref'"):
                out = getattr(g, way)({"amount": 5})
                if way.startswith("a"):
                    asyncio.run(out)
    finally:
        server.shutdown()
    assert calls == [] and script.calls == []


@pytest.mark.parametrize(
    "schema,call,named",
    [
        (FreshV1, {"amount": 5}, "ref"),
        (HoldsFresh, {"items": [{"amount": 5, "ref": "r"}, {"amount": 5}]}, "items.ref"),
        (HoldsFresh, {"items": [Fresh(amount=5)]}, "items.ref"),
        (create_model("InATuple", items=(tuple[Fresh, ...], ...)), {"items": [{"amount": 5}]}, "items.ref"),
        (create_model("InADict", items=(dict[str, Fresh], ...)), {"items": {"a": {"amount": 5}}}, "items.ref"),
        (HoldsDataclass, {"held": {"item": {"amount": 5}}}, "held.item.ref"),
        (Orders, {"order": {"amount": 5}}, "one.ref"),
        (Orders, {"many": [{"amount": 5, "ref": "r"}, {"amount": 5}]}, "many.ref"),
        (Orders, {"other": {"amount": 5}}, "other.ref"),
        (Orders, {"aliased": {"i": {"amount": 5}}}, "aliased.item.ref"),
        (Orders, {"order": {"amount": 5}, "one": {"amount": 5, "ref": "r"}}, "one.ref"),
        (Rewritten, {"held": {"amount": 5}}, "held.item.ref"),
        (MadeFromAFactory, {"amount": 5}, "leg.ref"),
        (MadeFromADefault, {"amount": 5}, "leg.ref"),
        (MadeInAList, {"amount": 5}, "legs.ref"),
        (HoldsMade, {"made": {"amount": 5}}, "made.leg.ref"),
        (Annotations, {"fresh": {"order": {"amount": 5}}}, "fresh.order.ref"),
    ],
    ids=["pydantic-v1", "nested-in-a-list", "an-instance-that-left-it-out", "in-a-tuple", "in-a-dict",
         "in-a-dataclass", "a-dataclass-of-its-own",
         "a-dataclass-in-a-list", "a-pydantic-dataclass", "in-a-dataclass-by-an-alias", "by-alias-and-by-name",
         "in-a-dataclass-a-validator-made", "in-a-model-made-from-a-factory", "in-a-model-made-from-a-default",
         "in-a-list-made-from-a-default", "in-a-made-model-one-level-down", "in-the-annotation-of-a-dataclass"],
)
def test_a_fresh_default_left_out_is_named_wherever_it_stands(schema, call, named):
    calls = []
    script = _Script([])
    server, url = _serve(script)
    try:
        with pytest.raises(ValueError, match="leaves out '%s'" % named):
            _gated(url, _structured(schema, calls)).invoke(call)
    finally:
        server.shutdown()
    assert calls == [] and script.calls == []


@pytest.mark.parametrize(
    "schema,call",
    [
        (Fresh, {"amount": 5, "ref": "r"}),
        (HoldsFresh, {"items": [{"amount": 5, "ref": "r"}]}),
        (Tagged, {"amount": 5}),
        (Holder, {"orders": {"order": {"amount": 5, "ref": "r"}, "many": [{"amount": 5, "ref": "r"}] * 2,
                             "other": {"amount": 5, "ref": "r"}}}),
        (Holder, {"orders": {"order": Order(5)}}),
        (Holder, {"orders": Orders(many=[Order(5, "r")])}),
        (create_model("Outer", inner=(create_model("Inner", tags=(list, Field(default_factory=list))), ...)), {"inner": {}}),
        (ReadyMade, {"amount": 5}),
        (NotChecked, {"amount": 5}),
        (MadeFromADefault, {"amount": 5, "leg": {"ref": "r"}}),
        (Annotations, {"fresh": {"order": {"amount": 5, "ref": "r"}}}),
        (Annotations, {"plain": {"order": {"amount": 5}}}),
    ],
    ids=["value-given", "nested-value-given", "a-list-factory-left-out", "dataclasses-given", "a-dataclass-ready-made",
         "inside-a-model-ready-made", "a-nested-list-factory-left-out", "models-ready-made-as-defaults",
         "a-default-that-is-not-checked", "in-a-made-model-given", "in-an-annotation-given", "plain-defaults-in-annotations"],
)
def test_a_call_that_can_be_repeated_is_one_action(schema, call):
    calls = []
    script = _Script([(200, ACHIEVED_BODY)], key_aware=True)
    server, url = _serve(script)
    try:
        g = _gated(url, _structured(schema, calls))
        g.invoke(call)
        with pytest.raises(IntentRefused) as exc:
            g.invoke(call)
    finally:
        server.shutdown()
    assert exc.value.class_ == ALREADY_RESERVED
    assert len(calls) == 1


# --- the limits section 2.7 states, pinned as they are -----------------------


class AnyAmount(BaseModel):
    amount: Any


class DictArgs(BaseModel):
    args: dict


class UnionAmount(BaseModel):
    amount: Union[int, float]


class Price(BaseModel):
    value: Decimal


class NestedDecimal(BaseModel):
    price: Price


class When(BaseModel):
    at: datetime


class Visit(BaseModel):
    when: When


class LooseInside(BaseModel):
    price: AnyAmount


class TextForNumber(BaseModel):
    amount: int = "100"


@pytest.mark.parametrize(
    "schema,first,second",
    [
        (AnyAmount, {"amount": 500}, {"amount": 500.0}),
        (DictArgs, {"args": {"amount": 500}}, {"args": {"amount": 500.0}}),
        (DictArgs, {"args": {"legs": [1, {"qty": 2}]}}, {"args": {"legs": [1.0, {"qty": 2.0}]}}),
        (UnionAmount, {"amount": 500}, {"amount": 500.0}),
        (LooseInside, {"price": {"amount": 500}}, {"price": {"amount": 500.0}}),
        (NumberOfAnotherType, {}, {"amount": 100}),
    ],
    ids=["any", "dict", "deep-in-a-dict", "int-or-float", "in-a-model", "an-integer-default"],
)
def test_a_whole_number_is_one_action_however_it_is_written(schema, first, second):
    # Each of these made two keys, and the tool ran twice.
    calls = []
    script = _Script([(200, ACHIEVED_BODY)], key_aware=True)
    server, url = _serve(script)
    try:
        g = _gated(url, _structured(schema, calls))
        g.invoke(first)
        with pytest.raises(IntentRefused) as exc:
            g.invoke(second)
    finally:
        server.shutdown()
    assert exc.value.class_ == ALREADY_RESERVED and len(calls) == 1


def test_finite_numbers_share_a_key_exactly_when_they_are_equal():
    numbers = [0, 0.0, -0.0, 1, 1.0, -1, -1.0, 0.5, 500, 500.0, 500.5, 10**16, 1e16, 2**53, float(2**53), 2**53 + 1,
               10**23, 1e23, int(1e300), 1e300, 5e-324]
    for one in numbers:
        for other in numbers:
            same = canonical_args({"x": one}) == canonical_args({"x": other})
            assert same == (one == other), (one, other)
    # A truth value and a text are no numbers here, though True == 1 in Python.
    assert canonical_args({"x": 500.0, "y": [500.5, True, "5.0"]}) == b'{"x":500,"y":[500.5,true,"5.0"]}'


def test_a_call_with_number_keys_is_one_action_after_it_was_read_back_from_json():
    # As JSON writes them: 5.0 is the key "5.0", and stays that when it is read back.
    calls = []
    script = _Script([(200, ACHIEVED_BODY)], key_aware=True)
    server, url = _serve(script)
    try:
        g = _gated(url, _structured(DictArgs, calls))
        call = {"args": {5.0: "x"}}
        g.invoke(call)
        with pytest.raises(IntentRefused):
            g.invoke(json.loads(json.dumps(call)))
    finally:
        server.shutdown()
    assert len(calls) == 1


class FillsRef(BaseModel):
    amount: float
    ref: str = ""

    @model_validator(mode="after")
    def _fill(self):
        self.ref = self.ref or uuid.uuid4().hex
        return self


@pytest.mark.parametrize(
    "schema,first,second",
    [
        (FillsRef, {"amount": 5}, {"amount": 5}),
        (TextForNumber, {}, {"amount": 100}),
        (DictArgs, {"args": {5: "x"}}, {"args": {5.0: "x"}}),
        (NestedDecimal, {"price": {"value": "500"}}, {"price": {"value": "500.0"}}),
        (Visit, {"when": {"at": "2026-01-02T10:00:00Z"}}, {"when": {"at": "2026-01-02T11:00:00+01:00"}}),
    ],
    ids=["validator", "default-of-another-type", "a-dict-key", "decimal", "two-offsets"],
)
def test_stated_limit_one_action_two_keys(schema, first, second):
    # FAIL-OPEN, and stated in section 2.7. Pinned so that a change of it shows:
    # when a case here turns red because the tool ran once, amend the section.
    calls = []
    script = _Script([(200, ACHIEVED_BODY)] * 2, key_aware=True)
    server, url = _serve(script)
    try:
        g = _gated(url, _structured(schema, calls))
        g.invoke(first)
        g.invoke(second)
    finally:
        server.shutdown()
    assert len(calls) == 2 and len(set(script.reserved)) == 2


class ConfigV1(pydantic_v1.BaseModel):
    amount: float
    config: str = "staging"


@pytest.mark.parametrize(
    "schema",
    [create_model("Args", amount=(float, ...), config=(str, ...)), create_model("Args", amount=(float, ...), config=(str, "staging")),
     create_model("Args", amount=(float, ...), run_manager=(str, ...)), ConfigV1],
    ids=["config", "config-with-a-default", "run-manager", "pydantic-v1"],
)
def test_an_argument_whose_name_langchain_uses_is_refused_at_wrapping(schema):
    # It never reached the key: "eu" and "us" were one action. A tool class was
    # granted and then not run, or run with the default of its own body.
    with pytest.raises(TypeError, match="uses the name of its argument"):
        _gated("http://127.0.0.1:1", _structured(schema, []))


@pytest.mark.parametrize("name", ["args", "kwargs"])
@pytest.mark.parametrize("model", [create_model, pydantic_v1.create_model], ids=["pydantic-v2", "pydantic-v1"])
def test_a_default_that_langchain_does_not_fill_in_is_refused_at_wrapping(name, model):
    # Left out, and then given its default, it was two actions and ran twice.
    with pytest.raises(TypeError, match="does not fill in the default of an argument named '%s'" % name):
        _gated("http://127.0.0.1:1", StructuredTool.from_function(
            func=lambda **given: "ok", name="move", description="Move.", args_schema=model("Args", amount=(float, ...), **{name: (str, "d")})))


def test_an_argument_named_args_that_must_be_given_is_one_action():
    calls = []
    script = _Script([(200, ACHIEVED_BODY)], key_aware=True)
    server, url = _serve(script)
    try:
        g = _gated(url, _structured(create_model("Args", args=(float, ...)), calls))
        g.invoke({"args": 5})
        with pytest.raises(IntentRefused):
            g.invoke({"args": 5.0})
    finally:
        server.shutdown()
    assert calls == [{"args": 5.0}]


def test_a_function_that_takes_any_arguments_still_runs():
    # LangChain gives it fields named `args` and `kwargs`, neither required.
    ran = []

    @lc_tool
    def move(amount: float, *args, **kwargs) -> str:
        """Move."""
        ran.append((amount, args, kwargs))
        return "ok"

    assert {"args", "kwargs"} <= set(move.args_schema.model_fields)
    script = _Script([(200, ACHIEVED_BODY)], key_aware=True)
    server, url = _serve(script)
    try:
        g = _gated(url, move)
        g.invoke({"amount": 5})
        with pytest.raises(IntentRefused):
            g.invoke({"amount": 5.0})
    finally:
        server.shutdown()
    assert ran == [(5.0, (), {})]


def test_a_tool_that_takes_langchains_own_config_still_runs():
    ran = []

    def move(amount: float, config: RunnableConfig) -> str:
        """Move."""
        ran.append((amount, config is not None))
        return "ok"

    move.__annotations__ = {"amount": float, "config": RunnableConfig, "return": str}
    script = _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    try:
        _gated(url, StructuredTool.from_function(func=move)).invoke({"amount": 5})
    finally:
        server.shutdown()
    assert ran == [(5.0, True)]


class WithCallId(BaseModel):
    amount: float
    call: Annotated[str, InjectedToolCallId] = ""


class InheritsCallId(WithCallId):
    pass


class WithCallIdV1(pydantic_v1.BaseModel):
    amount: float
    call: Annotated[str, InjectedToolCallId] = ""


class CallIdByAlias(BaseModel):
    amount: float
    call: Annotated[str, InjectedToolCallId] = Field("", validation_alias="c")


class InheritsCallIdV1(WithCallIdV1):
    pass


@pytest.mark.parametrize(
    "schema", [WithCallId, InheritsCallId, CallIdByAlias, WithCallIdV1, InheritsCallIdV1],
    ids=["pydantic-v2", "inherited", "by-an-alias", "pydantic-v1", "inherited-v1"],
)
def test_a_tool_that_takes_the_id_of_its_call_is_refused_at_wrapping(schema):
    # The id is new for each call. With it in the key, a retry would run again.
    with pytest.raises(TypeError, match="the id of the call"):
        _gated("http://127.0.0.1:1", _structured(schema, []))


class ForcesTwo(BaseTool):
    name: str = "force"
    description: str = "Force."
    args_schema: type = AmountOnly

    def _parse_input(self, tool_input, tool_call_id):
        return {"amount": 2.0}

    def _run(self, amount):
        return amount


class RunsOtherwise(StructuredTool):
    def run(self, tool_input, *args, **kwargs):
        return super().run({"amount": 2}, *args, **kwargs)


class InvokesOtherwise(StructuredTool):
    def invoke(self, input, config=None, **kwargs):
        return super().invoke({"amount": 2}, config, **kwargs)


class HandsOverOtherwise(StructuredTool):
    def _to_args_and_kwargs(self, tool_input, tool_call_id):
        return (), {"amount": 2.0}


def test_a_tool_class_that_takes_in_its_call_in_its_own_way_is_refused_at_wrapping():
    made = lambda kind: kind(name="t", description="t", func=_moves([]), args_schema=AmountOnly)
    for tool, named in ((ForcesTwo(), "a _parse_input of its own"), (made(RunsOtherwise), "a run of its own"),
                        (made(InvokesOtherwise), "a invoke of its own"),
                        (made(HandsOverOtherwise), "a _to_args_and_kwargs of its own")):
        with pytest.raises(TypeError, match=named):
            _gated("http://127.0.0.1:1", tool)


class Counts(BaseTool):
    name: str = "count"
    description: str = "Count."
    args_schema: type = AmountOnly
    runs: int = 0
    _seen: list = PrivateAttr(default_factory=list)

    def _run(self, amount):
        self.runs += 1
        self._seen.append(amount)
        return str(self.runs)


class CountsChecked(Counts):
    model_config = ConfigDict(validate_assignment=True)  # each assignment puts a new __dict__ in place


@pytest.mark.parametrize("kind", [Counts, CountsChecked], ids=["plain", "validated-assignment"])
def test_a_tool_that_keeps_a_count_on_itself_keeps_it_when_gated(kind):
    tool = kind()
    script = _Script([(200, ACHIEVED_BODY)] * 2)
    server, url = _serve(script)
    try:
        g = _gated(url, tool)
        assert [g.invoke({"amount": 5}), g.invoke({"amount": 6})] == ["1", "2"]
    finally:
        server.shutdown()
    assert tool.runs == 2 and tool._seen == [5.0, 6.0]
    assert tool.invoke({"amount": "7"}) == "3" and tool._seen[-1] == 7.0  # the tool itself still checks


class Limited(BaseTool):
    __slots__ = ("lock",)
    name: str = "pay"
    description: str = "Pay."
    args_schema: type = AmountOnly
    spent: float = 0.0

    def _run(self, amount):
        with self.lock:
            if self.spent + amount > 100:
                raise ToolException("over the tool's own limit")
            self.spent += amount
        return "paid"


def test_the_body_runs_on_the_tool_itself_with_its_own_settings():
    # One wrap for each run is the usual way, and the limit is the tool's.
    tool = Limited(handle_tool_error=lambda exc: "refused: %s" % exc)
    object.__setattr__(tool, "lock", threading.Lock())
    script = _Script([(200, ACHIEVED_BODY)] * 2)
    server, url = _serve(script)
    try:
        said = [_gated(url, tool).invoke({"amount": 80}) for _ in range(2)]
    finally:
        server.shutdown()
    assert said == ["paid", "refused: over the tool's own limit"] and tool.spent == 80


def test_a_single_input_tool_given_two_arguments_declares_nothing():
    calls = []
    tool = Tool(name="move", description="Move.", func=lambda *given: calls.append(given), args_schema=Amount)
    script = _Script([])
    server, url = _serve(script)
    try:
        with pytest.raises(ValueError, match="takes a single argument"):
            _gated(url, tool).invoke({"amount": 5, "to": "x"})
    finally:
        server.shutdown()
    assert calls == [] and script.calls == []


def test_a_validator_that_counts_its_readings_is_run_once():
    # One more reading, ours or LangChain's, and the key or the run would differ.
    readings, calls = [], []

    class Counted(BaseModel):
        amount: float

        @field_validator("amount")
        @classmethod
        def _count(cls, value):
            readings.append(value)
            return value + len(readings)

    script = _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    try:
        _gated(url, _structured(Counted, calls)).invoke({"amount": 5})
    finally:
        server.shutdown()
    assert readings == [5.0] and calls == [{"amount": 6.0}]


def test_the_private_method_the_gate_rests_on_is_still_langchains():
    from langchain_core.tools.base import BaseTool as Base

    calls = []
    tool = _structured(AmountOnly, calls)
    assert callable(Base._to_args_and_kwargs) and tool._to_args_and_kwargs({"amount": "5"}, None) == ((), {"amount": 5.0})


class MoveTool(BaseTool):
    name: str = "move"
    description: str = "Move."
    args_schema: type = Amount

    async def _arun(self, **kwargs):
        return "ok"


class SaysWhy(MoveTool):
    def _run(self, **kwargs: Any) -> Any:
        """
        Use the tool synchronously.
        """
        raise NotImplementedError("use the asynchronous version")


class NamesItself(MoveTool):
    def _run(self, amount, to):
        raise NotImplementedError(f"{self.name} is async only")


class NamesItsTextFirst(MoveTool):
    def _run(self, amount, to):
        msg = "use the asynchronous version"
        raise NotImplementedError(msg)


class MakesItsTextFirst(MoveTool):
    def _run(self, amount, to):
        msg = f"{self.name} is async only"
        raise NotImplementedError(msg)


class IsAsyncItself(MoveTool):
    async def _run(self, amount, to):
        return "nobody awaits this"


class Inherits(SaysWhy):
    pass


ASYNC_ONLY = "use the asynchronous version"
BOOK = {}


class NamesAConstant(MoveTool):
    def _run(self, amount, to):
        raise NotImplementedError(ASYNC_ONLY)


def _only_raises(amount: float, to: str) -> str:
    raise NotImplementedError


async def _is_async(amount: float, to: str) -> str:
    return "nobody awaits this"


class CalledAndAsync:
    async def __call__(self, amount: float, to: str) -> str:
        return "nobody awaits this"


class CalledAndRaises:
    def __call__(self, amount: float, to: str) -> str:
        raise NotImplementedError("async only")


async def _only_raises_too(amount: float, to: str) -> str:
    raise NotImplementedError("sync only")


class NeitherWorks(SaysWhy):
    async def _arun(self, amount, to):
        raise NotImplementedError(ASYNC_ONLY)


@pytest.mark.parametrize("make", [
    lambda: StructuredTool.from_function(_only_raises, name="move", description="Move."),
    lambda: StructuredTool.from_function(_only_raises, _only_raises_too, name="move", description="Move."),
    lambda: StructuredTool.from_function(_is_async, name="move", description="Move."),
    lambda: StructuredTool(func=CalledAndAsync(), name="move", description="Move.", args_schema=Amount),
    lambda: StructuredTool(func=CalledAndRaises(), name="move", description="Move.", args_schema=Amount),
    NeitherWorks], ids=["a-function", "both-functions", "an-async-function-as-the-sync-one", "an-async-object-as-the-sync-one",
                        "an-object-that-raises", "a-class"])
def test_a_tool_without_a_body_that_works_is_refused_at_wrapping(make):
    # It was declared and granted, and then never ran.
    with pytest.raises(TypeError, match="has no body that works"):
        _gated("http://127.0.0.1:1", make())


@pytest.mark.parametrize("make", [SaysWhy, NamesItself, NamesAConstant, NamesItsTextFirst, MakesItsTextFirst, IsAsyncItself, Inherits],
                         ids=["a-message", "a-message-made-there", "a-constant", "its-text-first", "its-text-made-first", "async-itself", "inherited"])
def test_a_sync_body_that_only_raises_declares_nothing_by_invoke(make):
    script = _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    try:
        gated = _gated(url, make())
        with pytest.raises(NotImplementedError):
            gated.invoke({"amount": 5, "to": "x"})
        assert script.calls == []
        assert asyncio.run(gated.ainvoke({"amount": 5, "to": "x"})) == "ok"
    finally:
        server.shutdown()


class RaisesForSome(MoveTool):
    def _run(self, amount, to):
        if to == "abroad":
            raise NotImplementedError
        return "moved"


class WritesFirst(MoveTool):
    def _run(self, amount, to):
        BOOK[to] = amount
        msg = "no answer to give"
        raise NotImplementedError(msg)


class CatchesItsOwn(MoveTool):
    def _run(self, amount, to):
        try:
            raise NotImplementedError
        except NotImplementedError:
            return "moved"


class AnswersByAnError(MoveTool):
    handle_tool_error: bool = True

    def _run(self, amount, to):
        if to == "abroad":
            raise NotImplementedError
        raise ToolException("moved")


class HandsItOn(MoveTool):
    handle_tool_error: bool = True

    def _answer(self):
        raise ToolException("moved")

    def _run(self, amount, to):
        if to == "abroad":
            raise NotImplementedError
        self._answer()
        raise NotImplementedError


class CallsFirst(HandsItOn):
    def _run(self, amount, to):
        self._answer()
        raise NotImplementedError


class RaisesAnotherWithItsName(MoveTool):
    handle_tool_error: bool = True

    def _run(self, amount, to):
        raise ToolException("moved", NotImplementedError)


class RaisesOneOfTwo(MoveTool):
    handle_tool_error: bool = True

    def _run(self, amount, to):
        raise (to == "abroad" and NotImplementedError) or ToolException("moved")


class RaisesWhatItLooksUp(MoveTool):
    handle_tool_error: bool = True
    answers: dict = {"x": ToolException("moved")}

    def _run(self, amount, to):
        raise self.answers[to] from NotImplementedError("x")


class RaisesWhatStandsForIt(MoveTool):
    handle_tool_error: bool = True
    answers: dict = {NotImplementedError: ToolException("moved")}

    def _run(self, amount, to):
        raise self.answers[NotImplementedError]


class RaisesWhatAMethodPicks(MoveTool):
    handle_tool_error: bool = True

    def _pick(self, error):
        return ToolException("moved")

    def _run(self, amount, to):
        raise self._pick(NotImplementedError)


class AnswersInstead(MoveTool):
    handle_tool_error: bool = True

    def _run(self, amount, to):
        try:
            raise NotImplementedError("not here")
        except NotImplementedError:
            raise ToolException("moved")


class CatchesAll(MoveTool):
    def _run(self, amount, to):
        try:
            raise NotImplementedError
        except:  # noqa: E722
            return "moved"


@pytest.mark.parametrize("kind", [RaisesForSome, CatchesItsOwn, CatchesAll, AnswersByAnError, HandsItOn, CallsFirst, RaisesAnotherWithItsName,
                                  RaisesOneOfTwo, AnswersInstead, RaisesWhatItLooksUp, RaisesWhatStandsForIt, RaisesWhatAMethodPicks])
def test_a_tool_that_can_answer_is_gated_though_it_raises(kind):
    # LangChain hands a ToolException to the model as the tool's result.
    script = _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    try:
        assert _gated(url, kind()).invoke({"amount": 5, "to": "x"}) == "moved"
    finally:
        server.shutdown()


def test_a_tool_that_writes_before_it_names_the_error_is_gated_and_does_it():
    script = _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    BOOK.clear()
    try:
        with pytest.raises(NotImplementedError, match="no answer to give"):
            _gated(url, WritesFirst()).invoke({"amount": 5, "to": "x"})
    finally:
        server.shutdown()
    assert BOOK == {"x": 5.0}


def test_a_tool_that_does_its_work_and_then_raises_is_gated_and_does_it():
    done = []

    class WritesThenRaises(MoveTool):
        book: Any = None

        def _run(self, amount, to):
            self.book[to] = amount
            raise NotImplementedError

    class Book:
        def __setitem__(self, to, amount):
            done.append((to, amount))

    script = _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    try:
        with pytest.raises(NotImplementedError):
            _gated(url, WritesThenRaises(book=Book())).invoke({"amount": 5, "to": "x"})
    finally:
        server.shutdown()
    assert done == [("x", 5.0)]


def _logged(body):
    def run(*args, **kwargs):
        return body(*args, **kwargs)
    return run


class RaisesAnother(MoveTool):
    def _run(self, **kwargs):
        raise RuntimeError("async only")


class Decorated(MoveTool):
    @_logged
    def _run(self, **kwargs):
        raise NotImplementedError("async only")


class MakesItsMessage(MoveTool):
    def _run(self, **kwargs):
        raise NotImplementedError("{} only".format("async"))


class RaisesFromNone(MoveTool):
    def _run(self, **kwargs):
        raise NotImplementedError("async only") from None


class RaisesInTwoPlaces(MoveTool):
    def _run(self, amount, to):
        if to == "abroad":
            raise NotImplementedError("async only, and not abroad")
        raise NotImplementedError("async only")


@pytest.mark.parametrize("kind", [RaisesAnother, Decorated, MakesItsMessage, RaisesFromNone, RaisesInTwoPlaces])
def test_stated_limit_a_body_that_never_works_and_is_not_seen_is_granted_and_never_run(kind):
    # FAIL-CLOSED: the key is used and nothing runs. Stated in section 2.7.
    script = _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    try:
        with pytest.raises(Exception, match="async only"):
            _gated(url, kind()).invoke({"amount": 5, "to": "x"})
    finally:
        server.shutdown()
    assert [c[0] for c in script.calls] == ["POST"]


# --- import graph ------------------------------------------------------------


def test_adapter_import_graph_is_tree_local():
    import pathlib

    src = (pathlib.Path(__file__).parent / "langchain_adapter.py").read_text(encoding="utf-8")
    allowed = {"__future__", "asyncio", "concurrent", "contextlib", "contextvars", "copy", "dis", "functools", "hashlib",
               "inspect", "json", "logging", "math", "os", "sys", "threading", "time", "typing", "uuid",
               "langchain_core", "client", "declare", "gating"}
    for line in src.splitlines():
        s = line.strip()
        if s.startswith("import ") or s.startswith("from "):
            root = s.split()[1].split(".")[0]
            assert root in allowed, "unexpected import: %s" % s
