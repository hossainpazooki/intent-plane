"""Tests for handing a call's arguments on to the scorer (CONTRACT.md sections 2.4 and
2.7, "Handing the arguments on"; claim 16): what is sent and when, what a scorer that does
not take it leaves behind, and that without a hand-over all is as before.

Skips VISIBLY where langchain_core is absent, as test_langchain_adapter.py does.
"""

from __future__ import annotations

import asyncio
import contextvars
import gc
import hashlib
import json
import os
import pathlib
import subprocess
import sys
import threading
import time
import traceback
import weakref
from functools import partial
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any

import pytest

pytest.importorskip(
    "langchain_core",
    reason="langchain-core absent (the adapter is optional; install it to run this lane)",
)

from langchain_core.tools import StructuredTool
from pydantic import BaseModel, ConfigDict, Field, computed_field, create_model, field_validator

from _gate_double import _Script, _serve
from client import Client, to_scorer
from gating import ARGUMENTS_CHANGED, CALLER_LEFT, NOT_HANDED_OVER, IntentRefused
from langchain_adapter import canonical_args, gate_tool

ACHIEVED = (200, {"terminal": "ACHIEVED", "reason": ""})
SECRET = "a private name"
CALL = {"rows": 7770777, "why": SECRET}
WAYS = pytest.mark.parametrize("way", ["invoke", "ainvoke"])


class Export(BaseModel):
    rows: int
    why: str = ""


class Scorer:
    """A scorer's double: keeps what it is sent, and answers with a status of the test's."""

    def __init__(self, status=204, waits=0.0):
        self.status, self.waits, self.got, self.there, self.left = status, waits, [], threading.Event(), threading.Event()
        double = self

        class Handler(BaseHTTPRequestHandler):
            def do_PUT(self):
                double.got.append((self.path, self.rfile.read(int(self.headers["Content-Length"]))))
                double.there.set()
                try:
                    if double.waits:
                        self.connection.settimeout(double.waits)
                        double.left.set() if self.connection.recv(1) == b"" else None
                except TimeoutError:
                    pass
                except OSError:
                    double.left.set()
                try:
                    self.send_response(double.status)
                    self.send_header("Content-Length", "0")
                    self.send_header("Location", "http://127.0.0.1:1/")
                    self.end_headers()
                except OSError:
                    pass

            def log_message(self, *_):
                pass

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.server.daemon_threads = True
        self.url = "http://127.0.0.1:%d" % self.server.server_address[1]

    def __enter__(self):
        threading.Thread(target=self.server.serve_forever, args=(0.02,), daemon=True).start()
        self.gate = _Script([ACHIEVED] * 5)
        self.gate_server, self.gate_url = _serve(self.gate)
        self.ran = []
        return self

    def __exit__(self, *_):
        self.server.shutdown()
        self.gate_server.shutdown()

    def tool(self, hand_over="the scorer", client=None):
        def body(rows, why):
            self.ran.append(rows)
            return "exported"

        async def abody(rows, why):
            return body(rows, why)

        more = {} if hand_over is None else {"hand_over": to_scorer(self.url) if hand_over == "the scorer" else hand_over}
        return gate_tool(StructuredTool.from_function(func=body, coroutine=abody, name="export", description="d", args_schema=Export),
                         client or Client(self.gate_url), intent_spec_hash="ab" * 32, scope="s", run_id="r", **more)

    @property
    def declared(self):
        return [json.loads(call[2]) for call in self.gate.calls if call[0] == "POST"]


def run(tool, way, call=CALL):
    return tool.invoke(call) if way == "invoke" else asyncio.run(tool.ainvoke(call))


# --- what is sent ----------------------------------------------------------------


@WAYS
def test_the_scorer_gets_the_text_that_the_key_is_made_from_and_the_gate_its_digest(way):
    with Scorer() as s:
        assert run(s.tool(), way) == "exported"
        (path, text), (declared,) = s.got[0], s.declared
        assert text == canonical_args(CALL) and path == "/actions/" + hashlib.sha256(text).hexdigest()
        assert declared["action_digest"] == path.rsplit("/")[-1] and declared["idempotency_key"].endswith(":" + declared["action_digest"])
        assert len(s.got) == 1 and SECRET not in json.dumps(declared)


@WAYS
def test_it_is_sent_before_the_declaration(way):
    with Scorer() as s:
        seen = []
        assert run(s.tool(lambda digest, text: seen.append(len(s.declared))), way) == "exported"
        assert seen == [0] and len(s.declared) == 1


@WAYS
def test_without_a_hand_over_the_declaration_is_as_before_and_with_one_the_key_is_the_same(way):
    with Scorer() as s:
        run(s.tool(None), way)
        run(s.tool(), way)
        before, now = s.declared
        assert list(before) == ["episode_seed", "idempotency_key", "intent_spec_hash", "spec"] and len(s.got) == 1
        assert {**now, "episode_seed": ""} == {**before, "episode_seed": "", "action_digest": now["idempotency_key"][-64:]}


@WAYS
def test_a_call_that_the_adapter_refuses_itself_is_not_handed_on(way):
    with Scorer() as s:
        for wrong in ({"why": "x"}, {"rows": "many"}):
            with pytest.raises(Exception):
                run(s.tool(), way, wrong)
        with pytest.raises(TypeError, match="requires keyword"):
            run(s.tool(), way, "5")
        assert s.got == [] and s.declared == []


# --- not taken --------------------------------------------------------------------


def refused(s, tool, way, reason):
    with pytest.raises(IntentRefused) as why:
        run(tool, way)
    assert (why.value.class_, why.value.terminal, why.value.same_key_retry_safe) == (NOT_HANDED_OVER, "", True)
    assert why.value.reason.startswith(reason) and s.declared == [] and s.ran == []
    told = str(why.value) + repr(why.value) + "".join(traceback.format_exception(why.value))
    assert SECRET not in told and "7770777" not in told
    return why.value


@WAYS
@pytest.mark.parametrize("status", [200, 201, 302, 307, 400, 404, 413, 500, 503])
def test_anything_but_a_204_refuses_and_nothing_is_declared(way, status):
    with Scorer(status) as s:
        refused(s, s.tool(), way, "NotTaken %d" % status)
        s.status = 204
        assert run(s.tool(), way) == "exported"  # the same call, a moment later


@WAYS
def test_a_scorer_that_is_down_refuses(way):
    with Scorer() as s:
        refused(s, s.tool(to_scorer("http://127.0.0.1:1")), way, "URLError")


@WAYS
def test_a_scorer_that_stands_still_refuses_at_the_time_limit(way):
    with Scorer(waits=3) as s:
        begun = time.monotonic()
        refused(s, s.tool(to_scorer(s.url, timeout=0.3)), way, "TimeoutError")
        assert s.there.is_set() and 0.29 < time.monotonic() - begun < 2


@WAYS
def test_a_function_of_ones_own_refuses_by_raising_and_its_text_is_not_told(way):
    def fails(digest, text):
        raise LookupError("no room for " + text.decode())

    with Scorer() as s:
        why = refused(s, s.tool(fails), way, "LookupError")
        assert isinstance(why.__context__, LookupError)


@WAYS
@pytest.mark.parametrize("inside", ["_async", "_gives", "_agives"])
def test_a_function_that_gives_back_something_that_has_not_run_is_one_that_raised(way, inside):
    with Scorer() as s:
        refused(s, s.tool(lambda digest, text: globals()[inside](digest, text)), way, "TypeError")


def test_no_proxy_of_the_environment_gets_the_arguments():
    code = "import sys; sys.path.insert(0, sys.argv[1]); from client import to_scorer; to_scorer(sys.argv[2])('0' * 64, b'private')"
    with Scorer() as s, Scorer() as proxy:
        # with a no_proxy that names another host, Python does not ask the system which hosts need none
        env = {**{k: v for k, v in os.environ.items() if k.lower() != "no_proxy"}, "HTTP_PROXY": proxy.url, "http_proxy": proxy.url, "no_proxy": "x.invalid"}
        subprocess.run([sys.executable, "-c", code, str(pathlib.Path(__file__).parent), s.url], env=env, check=True, timeout=60)
        assert proxy.got == [] and [text for _, text in s.got] == [b"private"]


class _Async:
    async def __call__(self, digest, text):
        pass


async def _async(digest, text):
    pass


def _gives(digest, text):
    yield text


async def _agives(digest, text):
    yield text


@pytest.mark.parametrize("wrong", ["http://127.0.0.1:8000", _async, partial(_async), _Async(), _gives, _agives, partial(_agives), 5])
def test_what_nobody_could_call_or_would_await_is_refused_at_wrapping(wrong):
    with Scorer() as s, pytest.raises(TypeError, match="hand_over is a function"):
        s.tool(wrong)


# --- the arguments change on the way ------------------------------------------------


class Order(BaseModel):
    rows: int


class Takes(BaseModel):
    order: Order


@WAYS
@pytest.mark.parametrize("to", [1_000_000, object()])
@pytest.mark.parametrize("with_one", [True, False])
def test_an_object_that_the_program_changes_while_the_gate_is_asked_does_not_run(way, to, with_one):
    order, ran = Order(rows=10), []

    def change(*_):
        order.rows = to

    async def body(order):
        ran.append(order)

    with Scorer() as s:
        if not with_one:
            s.gate.before_answer = change
        tool = gate_tool(StructuredTool.from_function(func=lambda order: ran.append(order), coroutine=body, name="x", description="d", args_schema=Takes),
                         Client(s.gate_url), intent_spec_hash="ab" * 32, scope="s", run_id="r", **({"hand_over": change} if with_one else {}))
        with pytest.raises(IntentRefused) as why:
            run(tool, way, {"order": order})
        assert (why.value.class_, why.value.terminal, why.value.same_key_retry_safe) == (ARGUMENTS_CHANGED, "ACHIEVED", False) and ran == []


# --- two values under one name --------------------------------------------------------


class Open(BaseModel):
    model_config = ConfigDict(extra="allow")
    rows: int = Field(alias="n")


class TakesOpen(BaseModel):
    order: Open


class Limits(BaseModel):
    limits: dict[Any, int]


class TakesLimits(BaseModel):
    order: Limits


class TakesNumbers(BaseModel):
    order: dict[float, int]


@WAYS
@pytest.mark.parametrize("with_one", [True, False])
@pytest.mark.parametrize("schema,twice,once", [
    (TakesOpen, {"n": 1_000_000, "rows": 10}, {"n": 10, "note": "x"}), (TakesLimits, {"limits": {1: 1_000_000, "1": 10}}, {"limits": {1: 10, "2": 10}}),
    (TakesNumbers, {"nan": 1_000_000, "NaN": 10}, {"nan": 10, "1": 10})], ids=["an extra field", "a dict in a model", "a dict"])
def test_a_call_whose_text_would_hold_one_value_and_the_tool_get_another_is_refused(way, with_one, schema, twice, once):
    ran, sent = [], []

    async def body(order):
        ran.append(order)

    with Scorer() as s:
        tool = gate_tool(StructuredTool.from_function(func=lambda order: ran.append(order), coroutine=body, name="x", description="d", args_schema=schema),
                         Client(s.gate_url), intent_spec_hash="ab" * 32, scope="s", run_id="r", hand_over=(lambda digest, text: sent.append(text)) if with_one else None)
        with pytest.raises(ValueError, match="two values under one name") as why:
            run(tool, way, {"order": twice})
        assert ran == [] and sent == [] and s.declared == [] and "1000000" not in str(why.value)
        run(tool, way, {"order": once})
        assert len(ran) == 1 and len(sent) == with_one and len(s.declared) == 1


class Priced(BaseModel):
    model_config = ConfigDict(extra="allow")
    price: int

    @computed_field
    @property
    def total(self) -> float:
        return self.price * 2


class TakesPriced(BaseModel):
    order: Priced


@WAYS
@pytest.mark.parametrize("schema,given,text", [
    (TakesPriced, {"price": 5, "total": 10}, b'{"order":{"price":5,"total":10}}'), (TakesOpen, {"n": 10, "rows": 10}, b'{"order":{"rows":10}}')])
def test_a_name_that_stands_twice_with_one_value_does_not_refuse(way, schema, given, text):
    """A model that sends back an object that it was shown sends the computed field too."""
    with Scorer() as s:
        tool = gate_tool(StructuredTool.from_function(func=lambda order: s.ran.append(order), name="x", description="d", args_schema=schema),
                         Client(s.gate_url), intent_spec_hash="ab" * 32, scope="s", run_id="r", hand_over=to_scorer(s.url))
        run(tool, way, {"order": given})
        assert [sent for _, sent in s.got] == [text] and len(s.ran) == 1


class Rows(BaseModel):
    rows: int


class MoreRows(Rows):
    include_private: bool = False
    rate: float = 0


class TaggedRows(Rows):
    include_private: bool = False
    tags: list[str]

    @field_validator("tags")
    @classmethod
    def each_once(cls, tags):
        return set(tags)


class PlainRows(Rows):
    include_private: bool = False


@pytest.mark.parametrize("kind,more,text", [
    (MoreRows, {}, b'{"order":{"what":{"rows":5}}}'), (TaggedRows, {"tags": ["q"]}, b'{"order":{"what":{"rows":5}}}'),
    (PlainRows, {}, b'{"order":{"what":{"include_private":true,"rows":5}}}')], ids=["a default of another type", "a validator's set for a list", "neither"])
def test_stated_limit_what_a_subclass_adds_can_be_missing_in_the_text(kind, more, text):
    what = create_model("What", what=(Rows | kind, ...))
    with Scorer() as s:
        tool = gate_tool(StructuredTool.from_function(func=lambda order: s.ran.append(order.what.include_private), name="x", description="d", args_schema=create_model("Takes", order=(what, ...))),
                         Client(s.gate_url), intent_spec_hash="ab" * 32, scope="s", run_id="r", hand_over=to_scorer(s.url))
        run(tool, "invoke", {"order": {"what": {"rows": 5, "include_private": True, **more}}})
        assert s.got[0][1] == text and s.ran == [True]


class Kept:
    def __init__(self):
        self.rows = 10

    def model_dump(self, mode):
        return {"rows": self.rows}

    def model_dump_json(self):
        return '{"rows": %d}' % self.rows


@WAYS
def test_what_the_body_leaves_running_does_not_keep_the_arguments(way):
    class TakesAny(BaseModel):
        order: Any

    seen = []

    def body(order):
        seen.append((weakref.ref(order), contextvars.copy_context()))

    async def abody(order):
        body(order)

    with Scorer() as s:
        tool = gate_tool(StructuredTool.from_function(func=body, coroutine=abody, name="x", description="d", args_schema=TakesAny),
                         Client(s.gate_url), intent_spec_hash="ab" * 32, scope="s", run_id="r", hand_over=lambda digest, text: None)
        run(tool, way, {"order": Kept()})
        gc.collect()
        assert seen[0][0]() is None


# --- the caller leaves ------------------------------------------------------------


class NotOnTheLine:
    """A client of somebody's own, which cannot be hung up on."""

    def __init__(self):
        self.asked = []

    def declare(self, request):
        self.asked.append(request)
        raise ConnectionError("a double")


@pytest.mark.parametrize("own_client", [False, True])
@pytest.mark.parametrize("own_function", [False, True])
def test_left_while_the_text_is_sent_nothing_is_declared(own_client, own_function):
    async def go(s, tool, there):
        job = asyncio.ensure_future(tool.ainvoke(CALL))
        while not there.is_set():
            await asyncio.sleep(0.005)
        begun = time.monotonic()
        job.cancel()
        with pytest.raises(asyncio.CancelledError):
            await job
        assert time.monotonic() - begun < 0.3
        await asyncio.sleep(1)  # by now the text was taken, and nobody goes on from there
        assert s.declared == [] and s.ran == []

    there = threading.Event()

    def slowly(digest, text):
        there.set()
        time.sleep(0.5)

    with Scorer(waits=0.5) as s:
        client = NotOnTheLine() if own_client else None
        asyncio.run(go(s, s.tool(slowly if own_function else "the scorer", client), there if own_function else s.there))
        assert client is None or client.asked == []


def test_who_leaves_hangs_up_on_the_scorer_too():
    async def go(s, tool):
        job = asyncio.ensure_future(tool.ainvoke(CALL))
        while not s.there.is_set():
            await asyncio.sleep(0.005)
        job.cancel()
        await asyncio.gather(job, return_exceptions=True)
        assert await asyncio.to_thread(s.left.wait, 1)

    with Scorer(waits=3) as s:
        asyncio.run(go(s, s.tool()))


@WAYS
def test_the_caller_of_an_outer_call_leaves_while_the_inner_text_is_sent_and_nothing_is_declared(way):
    there, said = threading.Event(), []

    def slowly(digest, text):
        there.set()
        time.sleep(0.4)

    with Scorer() as s:
        inner = s.tool(slowly)

        async def body(rows, why):
            try:
                await (asyncio.to_thread(inner.invoke, CALL) if way == "invoke" else inner.ainvoke(CALL))
            except IntentRefused as refusal:
                said.append((refusal.class_, refusal.terminal, refusal.same_key_retry_safe))

        outer = gate_tool(StructuredTool.from_function(coroutine=body, name="outer", description="d", args_schema=Export),
                          Client(s.gate_url), intent_spec_hash="ab" * 32, scope="s", run_id="r")

        async def go():
            job = asyncio.ensure_future(outer.ainvoke(CALL))
            while not there.is_set():
                await asyncio.sleep(0.005)
            job.cancel()
            await asyncio.gather(job, return_exceptions=True)

        asyncio.run(go())
        assert said == [(CALLER_LEFT, "", True)] and s.ran == []
        assert [d["idempotency_key"].split(":")[2] for d in s.declared] == ["outer"]
