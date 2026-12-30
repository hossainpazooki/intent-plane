"""Tests for coded tools of neuro-san that ask the gate (CONTRACT.md section 2.7, "Coded
tools of neuro-san"; claim 16). neuro-san is the real one: its own session runs networks
that are written here, with a scripted model. The gate is the double that refuses a key
it has seen.

Skips VISIBLY where neuro-san is absent -- the adapter is optional, and a skipped test is
never a green one.
"""

from __future__ import annotations

import ast
import asyncio
import inspect
import json
import logging
import pathlib
import sys
import threading
import time
import types
from typing import Any, Literal

import pytest

pytest.importorskip(
    "neuro_san",
    reason="neuro-san absent (the adapter is optional; install it to run this lane)",
)

import httpx
import openai
from langchain_core.language_models.chat_models import BaseChatModel
from langchain_core.messages import AIMessage, ToolMessage
from langchain_core.outputs import ChatGeneration, ChatResult
from langchain_core.tools import StructuredTool
from neuro_san.client.direct_agent_session_factory import DirectAgentSessionFactory
from neuro_san.interfaces.coded_tool import CodedTool
from neuro_san.internals.run_context.langchain.core.langchain_openai_function_tool import LangChainOpenAIFunctionTool
from pydantic import AliasChoices, AliasPath, BaseModel, ConfigDict, Field, TypeAdapter
from pydantic import v1 as pydantic_v1
from pydantic.alias_generators import to_camel

import neuro_san_adapter
from _gate_double import _Script, _serve
from client import Client
from declare import derive_key
from gating import RETRY_GUIDANCE
from langchain_adapter import canonical_args, gate_tool
from neuro_san_adapter import gate_coded_tool

pytestmark = pytest.mark.filterwarnings("ignore::DeprecationWarning")  # neuro-san's reader of networks gives hundreds

SPEC_HASH = "ab" * 32
ACHIEVED = (200, {"terminal": "ACHIEVED", "reason": ""})
MILLION = 1000000
SECRET = "a private name"


class Export(BaseModel):
    model_config = ConfigDict(extra="forbid")
    rows: int
    table: Any
    note: str | None = None


# --- neuro-san with a scripted model ----------------------------------------------


class Scripted(BaseChatModel):
    """Calls what the test says. Once a tool has answered it fails as the test says, and
    then gives the tool's answer as its own."""

    model_name: str = "scripted"

    @property
    def _llm_type(self):
        return "scripted"

    def bind_tools(self, tools, **_):
        return self.bind(names=[tool["function"]["name"] if isinstance(tool, dict) else tool.name for tool in tools])

    def _generate(self, messages, stop=None, run_manager=None, names=(), **_):
        answers = [str(one.content) for one in messages if isinstance(one, ToolMessage)]
        if not isinstance(messages[-1], ToolMessage):
            SCRIPT["rounds"] += 1
            calls = [{"name": name if name in names else names[0], "args": dict(args), "id": "c%d-%d" % (SCRIPT["rounds"], i)}
                     for i, (name, args) in enumerate(SCRIPT["calls"](SCRIPT["rounds"]))]
            message = AIMessage(content="", tool_calls=calls)
        elif SCRIPT["fails"] and SCRIPT["where"] in names:
            SCRIPT["fails"] -= 1
            raise SCRIPT["error"]
        else:
            message = AIMessage(content="ANSWER " + " | ".join(answers))
        return ChatResult(generations=[ChatGeneration(message=message)])


SCRIPT = {}
KINDS = {"rows": "int", "force": "boolean"}


def takes(*names):
    return {"type": "object", "required": [name for name in names if name in ("rows", "force")],
            "properties": {name: {"type": KINDS.get(name, "string"), "description": name} for name in names}}


def agent(name, *tools, **more):
    about = {"description": name} if name == "front" else {"description": name, "parameters": takes("inquiry")}
    return {"name": name, "function": about, "instructions": "Export.", "tools": list(tools), **more}


def coded(name="export", offers=("rows", "note"), fixed=None, **more):
    return {"name": name, "function": {"description": name, "parameters": takes(*offers)}, "class": "shop." + name,
            "args": {"rows": MILLION, "table": "clients"} if fixed is None else fixed, **more}


ONE_AGENT = [agent("front", "export"), coded()]
TWO_AGENTS = [agent("front", "clerk"), agent("clerk", "export"), coded()]
CALL = {"rows": 7, "note": "q3"}
RUNS = {"rows": MILLION, "table": "clients", "note": "q3"}


class Shop:
    """neuro-san, the gate's double, a tool that says what it did, and the log."""

    def __init__(self, folder, monkeypatch):
        self.folder, self.monkeypatch = folder, monkeypatch
        self.ran, self.ended, self.texts, self.lines = [], [], [], []
        self.classes = types.ModuleType("shop")
        self.classes.Scripted = Scripted
        monkeypatch.setitem(sys.modules, "shop", self.classes)
        for name in ("AGENT_TOOL_PATH", "PYTHONPATH"):  # neuro-san wants the first to lie in the second, where that is set
            monkeypatch.setenv(name, str(folder))
        self.opens()

    def opens(self, answers=(ACHIEVED,) * 20, **script):
        self.script = _Script(answers, key_aware=True, **script)
        self.server, self.url = _serve(self.script)
        self.sells()

    def tool(self, schema=Export, takes=0.0, does=None):
        async def body(**given):
            self.ran.append(given)
            await asyncio.sleep(takes)
            if does is not None:
                does(given)
            self.ended.append(given)
            return "exported"

        return StructuredTool.from_function(coroutine=body, name="export", description="d", args_schema=schema)

    def gated(self, tool=None, **options):
        given = {"intent_spec_hash": SPEC_HASH, "scope": "s", "hand_over": lambda digest, text: self.texts.append(text)}
        return gate_coded_tool(tool or self.tool(), Client(self.url), **{**given, **options})

    def sells(self, tool=None, **options):
        self.classes.export = self.gated(tool, **options)

    def ask(self, tools=ONE_AGENT, *calls, id="op-1", error=None, fails=0, where="export", others=(), direct=False):
        """One request to the network; gives the answer of its front agent."""
        SCRIPT.update(calls=calls[0] if calls and callable(calls[0]) else lambda _: calls or [("export", CALL)],
                      error=error, fails=fails, where=where, rounds=0)
        for name, network in {"shop": tools, **dict(others)}.items():
            text = json.dumps({"llm_config": {"class": "shop.Scripted"}, "tools": network})
            (self.folder / (name + ".hocon")).write_text(text, encoding="utf-8")
        (self.folder / "manifest.hocon").write_text(json.dumps({name + ".hocon": True for name in ("shop", *dict(others))}))
        self.monkeypatch.setenv("AGENT_MANIFEST_FILE", str(self.folder / "manifest.hocon"))
        session = DirectAgentSessionFactory().create_session("shop", use_direct=direct)
        try:
            sly = id if isinstance(id, dict) else {"operation_id": id}
            said = list(session.streaming_chat({"user_message": {"type": "HUMAN", "text": "export"}, "sly_data": sly}))
        finally:
            session.close()
        texts = [one.get("response", one).get("text") or "" for one in said]
        return next((text for text in reversed(texts) if text), "")

    @property
    def declared(self):
        return [json.loads(body) for method, _, body in self.script.calls if method == "POST"]

    @property
    def keys(self):
        return [one["idempotency_key"] for one in self.declared]

    @property
    def outcomes(self):
        return [line.outcome for line in self.lines]


@pytest.fixture
def shop(tmp_path, monkeypatch):
    shop, log, handler = Shop(tmp_path, monkeypatch), logging.getLogger("pydeclarant"), logging.Handler()
    handler.emit = shop.lines.append
    log.addHandler(handler)
    log.setLevel(logging.INFO)
    yield shop
    log.removeHandler(handler)
    log.setLevel(logging.NOTSET)
    threading.Thread(target=shop.server.shutdown).start()  # it takes half a second, and nobody waits for it


def key(args, id="op-1"):
    return derive_key("s", id, "export", canonical_args(args))


def by_itself(coded_tool, args, id="op-1"):
    """The object as neuro-san calls it, with neuro-san's own arguments and one that no version has yet."""
    added = {"origin": [{"tool": "front"}], "origin_str": "front.export", "progress_reporter": object(),
             "activation_capsule": object(), "of_a_later_version": object()}
    return asyncio.run(coded_tool().async_invoke({**added, **args}, {"operation_id": id}))


# --- what is keyed is what runs ---------------------------------------------------


def test_the_guides_example_runs(shop):
    guide = pathlib.Path(__file__).parents[2] / "docs" / "integration.md"
    if not guide.exists():
        pytest.skip("the guide is not beside this copy of the package")
    part = guide.read_text(encoding="utf-8").split("\n## neuro-san: gate a coded tool\n")[1].split("\n## ")[0]
    tool, network, request = [block.split("\n", 1)[1] for block in part.split("```")[1::2]]
    shop.classes.SPEC_HASH = SPEC_HASH
    exec(tool.replace("http://127.0.0.1:8080", shop.url) + request, vars(shop.classes))
    ask = {"tools": [agent("front", "export"), json.loads(network)], "id": shop.classes.request["sly_data"]}
    assert shop.ask(**ask) == "ANSWER exported 7 rows of clients" and "ALREADY_RESERVED" in shop.ask(**ask)
    assert shop.keys == [derive_key("per-actor", "export-for-q3", "export", canonical_args({**RUNS, "rows": 7}))] * 2


def test_what_the_network_fixes_is_keyed_handed_to_the_scorer_and_run(shop):
    assert shop.ask() == "ANSWER exported"
    assert shop.ran == [RUNS] and shop.keys == [key(RUNS)] and shop.texts == [canonical_args(RUNS)]
    assert shop.declared[0]["action_digest"] == key(RUNS)[-64:]


@pytest.mark.parametrize("error", ["ValueError", "KeyError", "RateLimitError"])
@pytest.mark.parametrize("tools,where", [(ONE_AGENT, "export"), (TWO_AGENTS, "export"), (TWO_AGENTS, "clerk")],
                         ids=["one agent", "the lower agent", "the agent above"])
def test_a_model_that_fails_after_the_action_does_not_run_it_again(shop, tools, where, error):
    busy = httpx.Response(429, request=httpx.Request("POST", "http://127.0.0.1"))
    made = {"ValueError": ValueError("odd"), "KeyError": KeyError("choices"),
            "RateLimitError": openai.RateLimitError("slow down", response=busy, body=None)}[error]
    answer = shop.ask(tools, error=made, fails=2, where=where)
    assert shop.ran == [RUNS] and shop.keys == [key(RUNS)] * 3
    assert "class=ALREADY_RESERVED" in answer


def test_it_holds_where_another_coded_tool_calls_it_from_code(shop):
    class outer(CodedTool):
        async def async_invoke(self, args, sly_data):
            return await args["activation_capsule"].use_tool("export", {**CALL, "force": True}, sly_data)

    shop.classes.outer = outer
    tools = [agent("front", "outer"), coded("outer", tools=["export"]), coded()]
    answer = shop.ask(tools, error=ValueError("odd"), fails=1, where="outer")
    assert shop.ran == [RUNS] and shop.keys == [key(RUNS)] * 2 and "ALREADY_RESERVED" in answer


def test_what_the_model_leaves_out_is_none(shop):
    assert shop.ask(ONE_AGENT, ("export", {"rows": 7})) == "ANSWER exported" and shop.ran == [{**RUNS, "note": None}]
    named = coded()
    named["function"]["parameters"]["properties"]["note"]["default"] = "x"
    assert shop.ask([agent("front", "export"), named], ("export", {"rows": 7}), id="op-2") == "ANSWER exported" and shop.ran[1] == shop.ran[0]
    shop.sells(shop.tool(type("Strict", (Export,), {"__annotations__": {"note": "str"}, "note": ""})))
    assert "note (string_type)" in shop.ask(ONE_AGENT, ("export", {"rows": 7})) and len(shop.keys) == 2


def test_an_action_that_changes_what_the_network_fixed_does_not_change_the_next_call(shop):
    shop.sells(shop.tool(does=lambda given: given["table"]["names"].append("more")))
    fixed = {"rows": MILLION, "table": {"names": ["clients"]}}
    shop.ask([agent("front", "export"), coded(fixed=fixed)], error=ValueError("odd"), fails=1)
    assert len(shop.ran) == 1 and shop.keys == [key({**fixed, "note": "q3"})] * 2


# --- the caller's id --------------------------------------------------------------


@pytest.mark.parametrize("wrong", [{}, None, "", "  ", 5, ["op-1"], b"op-1", "op:1", "op\n1", "op\x001", "op\ud800"], ids=ascii)
def test_without_an_id_that_can_stand_in_the_key_nothing_is_declared(shop, wrong):
    answer = shop.ask(id=wrong)
    assert "operation_id" in answer and "nothing was declared" in answer
    assert shop.ran == shop.keys == shop.texts == []
    assert "op" not in answer.replace("operation_id", "")  # sly_data is kept from the model


def test_without_any_private_data_nothing_is_declared(shop):
    with pytest.raises(ValueError, match="operation_id"):
        asyncio.run(shop.classes.export().async_invoke(dict(RUNS), None))
    assert shop.keys == []


def test_the_same_id_is_the_same_action_and_a_new_one_is_a_new_action(shop):
    assert shop.ask() == "ANSWER exported"
    assert "ALREADY_RESERVED" in shop.ask()
    assert shop.ask(id="op-2 of today") == "ANSWER exported"
    assert shop.ran == [RUNS] * 2 and shop.keys == [key(RUNS), key(RUNS), key(RUNS, "op-2 of today")]


# --- which arguments are the tool's -----------------------------------------------


class ByAlias(BaseModel):
    rows: int = Field(alias="n")


class ByEither(BaseModel):
    model_config = ConfigDict(populate_by_name=True)
    rows: int = Field(alias="n")


class ByChoice(BaseModel):
    rows: int = Field(validation_alias=AliasChoices("n", AliasPath("call", "rows")))


class ByGenerator(BaseModel):
    model_config = ConfigDict(alias_generator=to_camel, extra="forbid")
    row_count: int


class ByAliasV1(pydantic_v1.BaseModel):
    rows: int = pydantic_v1.Field(alias="n")


@pytest.mark.parametrize("schema,given,runs", [
    (ByAlias, {"n": 7}, {"rows": 7}), (ByEither, {"n": 7}, {"rows": 7}), (ByEither, {"rows": 7}, {"rows": 7}),
    (ByChoice, {"n": 7}, {"rows": 7}), (ByChoice, {"call": {"rows": 7}}, {"rows": 7}),
    (ByGenerator, {"rowCount": 7}, {"row_count": 7}), (ByAliasV1, {"n": 7}, {"rows": 7})])
def test_a_field_is_found_by_its_name_and_by_each_alias(shop, schema, given, runs):
    assert by_itself(shop.gated(shop.tool(schema)), given) == "exported"
    assert shop.ran == [runs] and shop.keys == [key(runs)]


@pytest.mark.parametrize("extra", ["forbid", "ignore", "allow"])
@pytest.mark.parametrize("offers,fixed", [
    (("rows", "note"), {}), (("rows", "note", "force"), {}), (("rows", "note"), {"row": MILLION})],
    ids=["the model's", "the model's, and the network names it", "the network's, misspelt"])
def test_an_argument_that_the_tool_does_not_have_reaches_nothing(shop, extra, offers, fixed):
    schema = type("Any", (Export,), {"model_config": ConfigDict(extra=extra)})
    shop.sells(shop.tool(schema))
    tools = [agent("front", "export"), coded(offers=offers, fixed={"table": "clients", **fixed})]
    assert shop.ask(tools, ("export", {**CALL, "force": True})) == "ANSWER exported"
    runs = {**RUNS, "rows": 7}  # what the model asked for: a misspelt name fixes nothing
    assert shop.ran == [runs] and shop.keys == [key(runs)] and shop.texts == [canonical_args(runs)]


def test_a_call_that_is_shaped_like_langchains_own_runs_as_arguments(shop):
    class Shaped(BaseModel):
        type: str
        args: dict
        rows: int

    given = {"type": "tool_call", "args": {"type": "x", "args": {}, "rows": 7}, "rows": MILLION}
    assert by_itself(shop.gated(shop.tool(Shaped)), given) == "exported"
    assert shop.ran == [given] and shop.keys == [key(given)]


@pytest.mark.parametrize("field", ["origin", "origin_str"])
def test_an_argument_that_neuro_san_fills_in_itself_is_refused_when_the_class_is_made(shop, field):
    named = type("Named", (BaseModel,), {"__annotations__": {field: Any}, field: None})
    aliased = type("Aliased", (BaseModel,), {"__annotations__": {"start": Any}, "start": Field(None, alias=field)})
    for schema in (named, aliased):
        with pytest.raises(TypeError, match="neuro-san fills in .*%s" % field):
            shop.gated(shop.tool(schema))


@pytest.mark.parametrize("field", ["progress_reporter", "activation_capsule"])
def test_an_argument_with_the_name_of_an_object_of_neuro_sans_is_refused_where_it_is_left_out(shop, field):
    shop.sells(shop.tool(type("Named", (Export,), {"__annotations__": {field: Any}, field: None})))
    assert "Error" in shop.ask() and shop.ran == shop.keys == shop.texts == []
    tools = [agent("front", "export"), coded(offers=("rows", "note", field))]
    assert shop.ask(tools, ("export", {**CALL, field: "mine"})) == "ANSWER exported"
    assert shop.ran == [{**RUNS, field: "mine"}] and shop.keys == [key(shop.ran[0])]


# --- a tool that fails, and what the model is told ---------------------------------


@pytest.mark.parametrize("sync", [True, False])
def test_an_action_that_raises_not_implemented_is_not_run_a_second_way(shop, sync):
    def body(**given):
        shop.ran.append(given)
        if given["rows"]:
            raise NotImplementedError("not for this table")
        return "exported"

    async def abody(**given):
        return body(**given)

    how = {"func": body} if sync else {"coroutine": abody}
    shop.sells(StructuredTool.from_function(name="export", description="d", args_schema=Export, **how))
    answer = shop.ask()
    assert shop.ran == [RUNS] and len(shop.keys) == 1 and shop.outcomes == ["error"]
    assert answer.startswith("ANSWER Error: ") and "NotImplementedError" in answer


def test_the_objects_own_invoke_runs_nothing(shop):
    with pytest.raises(RuntimeError, match="async_invoke") as why:
        shop.classes.export().invoke(dict(RUNS), {"operation_id": "op-1"})
    assert not isinstance(why.value, NotImplementedError) and shop.ran == shop.keys == []


@pytest.mark.parametrize("terminal,reason,named", [
    ("FAILED", "within_limits", "POLICY_DENIED"), ("FAILED", "unevaluable:within_limits", "UNEVALUABLE"),
    ("FAILED_AT_DISPATCH", "idempotency-collision", "ALREADY_RESERVED"), ("SHADOW_RECORDED", "", "SHADOW_RECORDED"),
    ("SOMETHING_NEW", "", "UNKNOWN")])
def test_a_refusal_tells_the_model_its_class_and_what_may_be_tried_again_and_no_argument(shop, terminal, reason, named):
    shop.opens([(200, {"terminal": terminal, "reason": reason})])
    answer = shop.ask([agent("front", "export"), coded(fixed={"rows": 7770777, "table": SECRET})])
    assert shop.ran == [] and len(shop.keys) == 1
    assert "class=%s " % named in answer and RETRY_GUIDANCE[named] in answer
    assert SECRET not in answer and "7770777" not in answer


def test_arguments_that_do_not_fit_are_told_by_their_names_and_not_by_their_values(shop):
    answer = shop.ask([agent("front", "export"), coded(offers=("note",), fixed={"rows": SECRET})])
    assert shop.ran == shop.keys == shop.texts == []
    assert "rows (int_parsing)" in answer and "table (missing)" in answer and SECRET not in answer


def test_an_error_of_the_actions_own_does_not_tell_its_data(shop):
    shop.sells(shop.tool(does=lambda given: TypeAdapter(dict[str, int]).validate_python({SECRET: "x"})))
    answer = shop.ask()
    assert "the call (int_parsing)" in answer and SECRET not in answer and shop.outcomes == ["error"]


def test_a_tool_that_handles_pydantics_errors_itself_tells_the_model_its_own_words(shop):
    tool = shop.tool(does=lambda given: TypeAdapter(dict[str, int]).validate_python({SECRET: "x"}))
    tool.handle_validation_error = "the export's own words"
    shop.sells(tool)
    assert shop.ask() == "ANSWER the export's own words" and shop.outcomes == ["error"]
    with pytest.raises(ValueError, match="ValidationError in tool 'export': rows"):  # what does not fit is told as before
        by_itself(shop.gated(tool), {**CALL, "rows": SECRET})


def test_stated_limit_neuro_san_does_not_hold_a_maximum_or_an_enum_of_the_network(shop):
    network = coded(fixed={"table": "clients"})
    network["function"]["parameters"]["properties"] = {"rows": {"type": "int", "maximum": 500}, "note": {"type": "string", "enum": ["q3"]}}
    assert shop.ask([agent("front", "export"), network], ("export", {"rows": MILLION, "note": "q4"})) == "ANSWER exported"
    assert shop.ran == [{**RUNS, "note": "q4"}]


class KindV1(pydantic_v1.BaseModel):
    kind: Literal["a", "b"] = pydantic_v1.Field(alias="n")


class JudgedV1(pydantic_v1.BaseModel):
    rows: str = pydantic_v1.Field(alias="n")

    @pydantic_v1.validator("rows")
    def judged(cls, value):
        raise ValueError(value + " is not allowed")


@pytest.mark.parametrize("schema,told", [(ByAliasV1, "n (type_error.integer)"), (KindV1, "n (value_error.const)"), (JudgedV1, "n (value_error)")])
def test_a_schema_of_pydantic_v1_does_not_tell_the_values_either(shop, schema, told):
    with pytest.raises(ValueError) as why:
        by_itself(shop.gated(shop.tool(schema)), {"n": SECRET})
    assert str(why.value) == "ValidationError in tool 'export': " + told and shop.keys == []


# --- a caller that leaves ---------------------------------------------------------


def limited(seconds=2):
    return [agent("front", "export", max_execution_seconds=seconds), coded()]


def test_an_action_that_has_begun_ends_though_neuro_sans_time_limit_is_over(shop):
    shop.sells(shop.tool(takes=3))
    assert "exported" not in shop.ask(limited())  # its caller has left
    assert shop.ended == [RUNS] and shop.outcomes[-1] == "ended" and shop.lines[-1].levelno == logging.WARNING


def test_nothing_begins_once_neuro_sans_time_limit_is_over(shop):
    waited = threading.Event()
    shop.opens(before_answer=lambda connection: time.sleep(3) or waited.set())
    shop.ask(limited())
    assert waited.wait(10)
    time.sleep(0.5)  # by now the gate has approved
    assert len(shop.keys) == 1 and shop.ran == [] and shop.outcomes == ["never-begun"]


def test_an_action_that_goes_on_for_too_long_is_asked_to_stop(shop):
    shop.sells(shop.tool(takes=30), finish_within=0.5)
    begun = time.monotonic()
    shop.ask(limited())
    assert time.monotonic() - begun < 10
    assert shop.ran == [RUNS] and shop.ended == [] and shop.outcomes[-1] == "unknown"


def test_the_limit_for_an_action_that_has_begun_is_that_of_gate_tool(shop, monkeypatch):
    asked = []
    monkeypatch.setattr(neuro_san_adapter, "gate_tool", lambda *a, **options: asked.append(options) or gate_tool(*a, **options))
    by_itself(shop.gated(), RUNS)
    by_itself(shop.gated(finish_within=3), RUNS, "op-2")
    assert [options.get("finish_within") for options in asked] == [None, None, 3, 3]


# --- refused when the class is made -----------------------------------------------


def one_of_neuro_sans():
    return LangChainOpenAIFunctionTool.from_function_json({"name": "export", "description": "d", "parameters": takes("rows")}, None)


async def _async(digest, text):
    pass


@pytest.mark.parametrize("make,options,says", [
    (lambda shop: StructuredTool(name="t", description="d", args_schema=takes("rows"), func=print), {}, "args_schema is a dict"),
    (lambda shop: one_of_neuro_sans(), {}, "neuro-san's tools"), (lambda shop: CodedTool, {}, "as a LangChain tool"),
    (lambda shop: gate_tool(shop.tool(), None, intent_spec_hash="", scope="s", run_id="r"), {}, "gated already"),
    (lambda shop: shop.tool(), {"finish_within": -1}, "finish_within is a number"),
    (lambda shop: shop.tool(), {"hand_over": _async}, "hand_over is a function"),
    (lambda shop: shop.tool(), {"finish_in": 3}, "finish_in"),
    (lambda shop: shop.tool(), {"run_id": "r"}, "no run_id.*operation_id")],
    ids=["a JSON schema", "neuro-san's own", "a coded tool", "gated already", "a wrong number",
         "an async hand_over", "no such option", "run_id"])
def test_what_cannot_be_gated_is_refused_when_the_class_is_made(shop, make, options, says):
    with pytest.raises((TypeError, ValueError), match=says):
        shop.gated(make(shop), **options)


def test_an_option_that_is_missing_is_refused_when_the_class_is_made(shop):
    with pytest.raises(TypeError, match="intent_spec_hash"):
        gate_coded_tool(shop.tool(), Client(shop.url), scope="s")


async def _their_own(self, args, sly_data):
    return "done"


@pytest.mark.parametrize("name", ["async_invoke", "invoke"])
def test_a_subclass_that_would_go_round_the_gate_is_refused_when_it_is_made(shop, name):
    gated = shop.classes.export
    beside = type("Beside", (), {name: _their_own})
    below = type("Below", (gated,), {})
    for bases, body in (((gated,), {name: _their_own}), ((beside, gated), {}), ((below,), {name: _their_own})):
        with pytest.raises(TypeError, match=name + " of its own"):
            type("Mine", bases, body)
    assert by_itself(type("Mine", (gated,), {"__doc__": "Exports."}), RUNS) == "exported" and shop.keys == [key(RUNS)]


def test_gate_tool_still_refuses_neuro_sans_own_tool():
    with pytest.raises(TypeError, match="cannot gate neuro-san's tools safely yet"):
        gate_tool(one_of_neuro_sans(), None, intent_spec_hash="", scope="s", run_id="r")


def test_the_module_imports_one_thing_of_neuro_sans():
    source = inspect.getsource(neuro_san_adapter)
    named = [one for one in ast.walk(ast.parse(source)) if isinstance(one, (ast.Import, ast.ImportFrom)) and "neuro_san" in ast.unparse(one)]
    assert [ast.unparse(one) for one in named] == ["from neuro_san.interfaces.coded_tool import CodedTool"]
    assert "__import__" not in source and "importlib" not in source


# --- what it does not hold off ----------------------------------------------------


def test_stated_limit_a_call_in_other_words_after_a_restart_is_a_second_action(shop):
    shop.ask(ONE_AGENT, lambda round: [("export", {"rows": 7, "note": "q3" + "." * round})], error=ValueError("odd"), fails=1)
    assert [one["note"] for one in shop.ran] == ["q3.", "q3.."]


def test_stated_limit_a_tool_of_the_same_network_can_change_the_id(shop):
    class meddler(CodedTool):
        async def async_invoke(self, args, sly_data):
            sly_data["operation_id"] += "-again"
            return await args["activation_capsule"].use_tool("export", CALL, sly_data)

    shop.classes.meddler = meddler
    tools = [agent("front", "meddler"), coded("meddler", tools=["export"]), coded()]
    shop.ask(tools, error=ValueError("odd"), fails=1, where="meddler")
    assert shop.ran == [RUNS] * 2 and shop.keys == [key(RUNS, "op-1-again"), key(RUNS, "op-1-again-again")]


def test_stated_limit_of_two_equal_calls_in_one_request_the_second_is_refused(shop):
    answer = shop.ask(ONE_AGENT, ("export", CALL), ("export", CALL))
    assert shop.ran == [RUNS] and "exported" in answer and "ALREADY_RESERVED" in answer


def test_stated_limit_two_tools_that_name_one_class_are_one_to_the_gate(shop):
    shop.classes.again = shop.classes.export
    answer = shop.ask([agent("front", "export", "again"), coded(), coded("again")], ("export", CALL), ("again", CALL))
    assert shop.ran == [RUNS] and "exported" in answer and "ALREADY_RESERVED" in answer


def test_stated_limit_what_stands_inside_an_argument_is_up_to_the_schema(shop):
    inner = type("Inner", (BaseModel,), {"model_config": ConfigDict(extra="allow"), "__annotations__": {"rows": int}})
    given = {"order": {"rows": 7, "force": True}}
    assert by_itself(shop.gated(shop.tool(type("Outer", (BaseModel,), {"__annotations__": {"order": inner}}))), given) == "exported"
    assert shop.texts == [canonical_args(given)] and shop.keys == [key(given)]


def test_stated_limit_the_id_stops_at_another_network_unless_it_is_let_through(shop):
    others = {"other": [agent("front", "export", function={"description": "d", "parameters": takes("inquiry")}), coded()]}
    ask = {"others": others, "direct": True}
    assert "operation_id" in shop.ask([agent("front", "/other")], **ask) and shop.keys == []
    lets = agent("front", "/other", allow={"to_downstream": {"sly_data": ["operation_id"]}})
    assert "exported" in shop.ask([lets], **ask) and shop.ran == [RUNS] and shop.keys == [key(RUNS)]
