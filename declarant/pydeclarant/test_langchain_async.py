"""Tests for a gated LangChain tool that is called from an event loop (CONTRACT.md
section 2.7, "Called from an event loop"; claim 16): which body runs, what becomes of
an action whose caller leaves, what is recorded of it, and what is refused for it.

Skips VISIBLY where langchain_core is absent, as test_langchain_adapter.py does.
"""

from __future__ import annotations

import asyncio
import contextlib
import contextvars
import io
import json
import logging
import sys
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from functools import partial
from inspect import signature
from typing import Annotated, Any

import pytest

pytest.importorskip(
    "langchain_core",
    reason="langchain-core absent (the adapter is optional; install it to run this lane)",
)

from langchain_core.callbacks import BaseCallbackHandler, CallbackManager
from langchain_core.runnables import RunnableConfig
from langchain_core.tools import BaseTool, InjectedToolArg, InjectedToolCallId, StructuredTool, Tool, ToolException
from pydantic import BaseModel, Field, field_validator

import langchain_adapter
from _gate_double import _Script, _serve
from client import Client
from declare import ALREADY_RESERVED, INDETERMINATE, POLICY_DENIED, SHADOW_RECORDED, UNEVALUABLE, UNKNOWN, derive_key, intent_id
from langchain_adapter import ALREADY_ACHIEVED, CALLER_LEFT, IntentRefused, canonical_args, gate_tool

ACHIEVED = (200, {"terminal": "ACHIEVED", "reason": ""})
COLLISION = "idempotency-collision"


class Report(BaseModel):
    name: str
    copies: int = 1


class Gate:
    """The scripted gate double, the tools gated by it, what their bodies did, and the log."""

    def __init__(self, **script):
        self.script = _Script(script.pop("answers", [ACHIEVED] * 20), **script)
        self.server, self.url = _serve(self.script)
        self.did, self.lines = [], []

    def __enter__(self):
        self.handler = logging.Handler()
        self.handler.emit = self.lines.append
        self.log = logging.getLogger("pydeclarant")
        self.log.addHandler(self.handler)
        self.log.setLevel(logging.INFO)
        return self

    def __exit__(self, *_):
        self.log.removeHandler(self.handler)
        self.log.setLevel(logging.NOTSET)
        self.server.shutdown()

    def gate(self, tool, **more):
        given = {"intent_spec_hash": "ab" * 32, "scope": "per-actor", "run_id": "run-1", **more}
        return gate_tool(tool, Client(self.url), **given)

    def tool(self, name="file", takes=0.0, kinds="both", **more):
        """A tool whose bodies say when they begin and how they end."""
        def body(name, copies=1):
            self.did.append("sync begins")
            time.sleep(takes)
            self.did.append("sync ends")
            return "sync %s x%s" % (name, copies)

        async def abody(name, copies=1):
            self.did.append("async begins")
            try:
                await asyncio.sleep(takes)
            except asyncio.CancelledError:
                self.did.append("async is stopped")
                raise
            self.did.append("async ends")
            return "async %s x%s" % (name, copies)

        return StructuredTool.from_function(
            func=None if kinds == "async" else body, coroutine=None if kinds == "sync" else abody,
            name=name, description="d", args_schema=Report, **more)

    @property
    def asked(self):
        return sum(call[0] == "POST" for call in self.script.calls)

    @property
    def outcomes(self):
        return [line.outcome for line in self.lines]

    async def until(self, what):
        end = time.monotonic() + 10
        while not (what() if callable(what) else what in self.did):
            assert time.monotonic() < end, "waited for %r, and there is %r" % (what, self.did)
            await asyncio.sleep(0.005)


CALL = {"name": "q3", "copies": 2}


async def leave(job, cancels=1):
    """The caller leaves. Returns how long it then waited for control."""
    begun = time.monotonic()
    for _ in range(cancels):
        job.cancel()
    with pytest.raises(asyncio.CancelledError):
        await job
    return time.monotonic() - begun


# --- which body runs ----------------------------------------------------------


@pytest.mark.parametrize("kinds,by_ainvoke,by_invoke", [
    ("both", "async", "sync"), ("sync", "sync", "sync"), ("async", "async", None)])
def test_ainvoke_runs_the_async_body_and_invoke_the_sync_one(kinds, by_ainvoke, by_invoke):
    with Gate() as g:
        gated = g.gate(g.tool(kinds=kinds))
        assert asyncio.run(gated.ainvoke(CALL)) == by_ainvoke + " q3 x2"
        if by_invoke is None:
            with pytest.raises(NotImplementedError):
                gated.invoke(CALL)
            assert g.asked == 1  # it failed before anything was declared
        else:
            assert gated.invoke(CALL) == by_invoke + " q3 x2"


@pytest.mark.parametrize("first", ["invoke", "ainvoke"])
def test_one_action_by_both_ways_has_one_key(first):
    with Gate(key_aware=True) as g:
        gated = g.gate(g.tool())
        ways = {"invoke": gated.invoke, "ainvoke": lambda call: asyncio.run(gated.ainvoke(call))}
        ways.pop(first)(CALL)
        with pytest.raises(IntentRefused, match=COLLISION):
            ways.popitem()[1]({"copies": 2, "name": "q3"})
        assert g.script.reserved == [derive_key("per-actor", "run-1", "file", canonical_args(CALL))]


class TimesAHundred(BaseModel):
    copies: int

    @field_validator("copies")
    @classmethod
    def more(cls, value):
        return value * 100


def test_an_async_body_gets_the_checked_arguments_once_and_what_langchain_hands_it():
    got = {}

    async def abody(copies, config: RunnableConfig, callbacks=None):
        got.update(copies=copies, tags=config["tags"], callbacks=callbacks)

    with Gate() as g:
        gated = g.gate(StructuredTool.from_function(coroutine=abody, name="t", description="d", args_schema=TimesAHundred))
        asyncio.run(gated.ainvoke({"copies": 5}, config={"tags": ["mine"], "callbacks": [BaseCallbackHandler()]}))
    assert got["copies"] == 500 and got["tags"] == ["mine"] and got["callbacks"] is not None


def test_a_sync_body_that_raises_stop_iteration_ends_the_call_by_ainvoke():
    # No future can hold that error: the call never came back, on Python 3.11.
    def body(name, copies):
        return next(iter(()))

    with Gate() as g:
        gated = g.gate(StructuredTool.from_function(func=body, name="file", description="d", args_schema=Report))
        with pytest.raises(RuntimeError):
            asyncio.run(asyncio.wait_for(gated.ainvoke(CALL), 10))
        assert g.outcomes == ["error"]


def test_a_sync_body_gets_a_sync_manager_of_callbacks_by_ainvoke_too():
    kinds = []

    def body(name, copies, config: RunnableConfig):
        kinds.append(type(config["callbacks"]))

    with Gate() as g:
        gated = g.gate(StructuredTool.from_function(func=body, name="file", description="d", args_schema=Report))
        gated.invoke(CALL)
        asyncio.run(gated.ainvoke(CALL))
        assert kinds == [CallbackManager] * 2


class OfAClass(BaseTool):
    name: str = "of-a-class"
    description: str = "d"
    args_schema: type = Report
    did: Any = None

    def _run(self, name, copies):
        raise NotImplementedError("use the async one")

    async def _arun(self, name, copies, run_manager=None):
        self.did.append((name, copies, run_manager is not None))
        return "done"


def test_a_class_with_an_async_body_alone_is_gated():
    with Gate() as g:
        gated = g.gate(OfAClass(did=g.did))
        assert asyncio.run(gated.ainvoke(CALL)) == "done"
        with pytest.raises(NotImplementedError):
            gated.invoke(CALL)
        assert g.did == [("q3", 2, True)] and g.asked == 1


def test_a_single_input_tool_runs_its_async_body():
    async def abody(text):
        return "async " + text

    with Gate() as g:
        gated = g.gate(Tool(name="t", func=lambda text: "sync " + text, coroutine=abody, description="d", args_schema=OneText))
        assert asyncio.run(gated.ainvoke({"text": "a"})) == "async a"


class OneText(BaseModel):
    text: str


def test_an_async_body_that_only_says_that_there_is_none_counts_as_none():
    async def none(name, copies):
        raise NotImplementedError("sync only")

    with Gate() as g:
        gated = g.gate(StructuredTool.from_function(func=lambda name, copies: "sync", coroutine=none, name="t", description="d", args_schema=Report))
        assert asyncio.run(gated.ainvoke(CALL)) == "sync"


# --- refusals by ainvoke ------------------------------------------------------


@pytest.mark.parametrize("status,answer,class_,may_retry", [
    (200, {"terminal": "FAILED", "reason": "within-limits"}, POLICY_DENIED, True),
    (200, {"terminal": "FAILED_AT_DISPATCH", "reason": COLLISION}, ALREADY_RESERVED, False),
    (200, {"terminal": "FAILED", "reason": "unevaluable:x"}, UNEVALUABLE, True),
    (200, {"terminal": "SHADOW_RECORDED", "reason": ""}, SHADOW_RECORDED, True),
    (500, {}, INDETERMINATE, False),
    (302, {}, INDETERMINATE, False),
    (200, {"terminal": "SOMETHING_NEW", "reason": "x"}, UNKNOWN, False)])
def test_a_refusal_by_ainvoke_begins_neither_body(status, answer, class_, may_retry):
    with Gate(answers=[(status, answer)]) as g:
        with pytest.raises(IntentRefused) as refused:
            asyncio.run(g.gate(g.tool()).ainvoke(CALL))
        assert (refused.value.class_, refused.value.same_key_retry_safe) == (class_, may_retry)
        assert g.did == [] and g.lines == []


def test_an_approval_read_back_from_the_feed_begins_nothing():
    own = [{"intent_seq": 7, "type": "ACHIEVED", "detail": "", "trajectory_hash": "ab"}]
    with Gate(answers=[(500, {})], own_feed=own) as g:
        with pytest.raises(IntentRefused) as refused:
            asyncio.run(g.gate(g.tool()).ainvoke(CALL))
        assert refused.value.class_ == ALREADY_ACHIEVED and g.did == []


# --- a caller who leaves ------------------------------------------------------


@pytest.mark.parametrize("kinds", ["async", "sync"])
def test_left_while_the_gate_is_asked_nothing_begins_and_the_gate_is_hung_up_on(kinds):
    seen = []

    def wait_for_the_end(connection):
        connection.settimeout(10)
        seen.append(connection.recv(1))  # b"" once the other side has hung up

    async def go():
        job = asyncio.ensure_future(gated.ainvoke(CALL))
        await g.until(lambda: g.asked == 1)
        assert await leave(job) < 1
        await g.until(lambda: seen == [b""])

    with Gate(before_answer=wait_for_the_end) as g:
        gated = g.gate(g.tool(kinds=kinds))
        asyncio.run(go())
        assert g.did == [] and g.outcomes == ["never-begun"] and "may have approved" in g.lines[0].getMessage()


class Slow(BaseCallbackHandler):
    """Stands before the body, or after it, until it is let go."""

    def __init__(self, where):
        self.where, self.there, self.go_on = where, threading.Event(), threading.Event()

    def _stand(self, where):
        if where == self.where:
            self.there.set()
            self.go_on.wait(10)

    def on_tool_start(self, *_, **__):
        self._stand("before")

    def on_tool_end(self, *_, **__):
        self._stand("after")


@pytest.mark.parametrize("kinds", ["async", "sync"])
def test_left_behind_a_slow_callback_the_approved_action_does_not_begin(kinds):
    slow = Slow("before")

    async def go():
        job = asyncio.ensure_future(gated.ainvoke(CALL))
        await g.until(slow.there.is_set)
        assert await leave(job) < 1
        slow.go_on.set()
        await asyncio.sleep(0.2)

    with Gate() as g:
        gated = g.gate(g.tool(kinds=kinds, callbacks=[slow]))
        asyncio.run(go())
        assert g.did == [] and g.outcomes == ["never-begun"] and "had approved" in g.lines[0].getMessage()


@pytest.mark.parametrize("steps", range(12))
def test_a_cancel_that_is_on_its_way_is_seen_before_the_action_begins(steps, monkeypatch):
    # The loop can come to the body before it comes to the call that was cancelled.
    approved = asyncio.Event()

    class Tells(langchain_adapter._Call):
        def __init__(self, *args):
            super().__init__(*args)
            approved.set()

    async def go():
        job = asyncio.ensure_future(g.gate(g.tool(takes=0.05)).ainvoke(CALL))
        await approved.wait()
        for _ in range(steps):
            await asyncio.sleep(0)
        had_begun = list(g.did)
        await leave(job)
        assert g.did == (["async begins", "async ends"] if had_begun else [])

    monkeypatch.setattr(langchain_adapter, "_Call", Tells)
    with Gate() as g:
        asyncio.run(go())


class GivesBackACoroutine(OfAClass):
    def _arun(self, name, copies):
        async def body():
            self.did.append("begins")
            await asyncio.sleep(0.3)
            self.did.append("ends")
        return body()


def test_an_arun_that_is_a_plain_function_has_ended_when_its_coroutine_has():
    async def go():
        job = asyncio.ensure_future(g.gate(GivesBackACoroutine(did=g.did)).ainvoke(CALL))
        await g.until("begins")
        assert g.lines == []
        await leave(job)

    with Gate() as g:
        asyncio.run(go())
        assert g.did == ["begins", "ends"] and g.outcomes == ["ended"]


def test_left_without_a_free_thread_the_approved_sync_action_does_not_begin():
    held = threading.Event()

    async def go():
        loop = asyncio.get_running_loop()
        loop.set_default_executor(ThreadPoolExecutor(1))
        loop.run_in_executor(None, held.wait, 10)
        job = asyncio.ensure_future(g.gate(g.tool(kinds="sync")).ainvoke(CALL))
        await g.until(lambda: g.asked == 1)
        await asyncio.sleep(0.2)
        assert await leave(job) < 1
        held.set()
        await asyncio.sleep(0.2)

    with Gate() as g:
        asyncio.run(go())
        assert g.did == [] and g.outcomes == ["never-begun"]


@pytest.mark.parametrize("cancels,apart", [(1, False), (2, False), (2, True), (3, False), (3, True)])
@pytest.mark.parametrize("kinds", ["async", "sync"])
def test_an_action_that_has_begun_ends_before_its_caller_has_control(kinds, cancels, apart):
    async def go():
        job = asyncio.ensure_future(g.gate(g.tool(takes=0.4, kinds=kinds)).ainvoke(CALL))
        await g.until(kinds + " begins")
        if apart:
            for _ in range(cancels - 1):
                job.cancel()
                await asyncio.sleep(0.02)
        await leave(job, 1 if apart else cancels)
        assert g.did == [kinds + " begins", kinds + " ends"]

    with Gate() as g:
        asyncio.run(go())
        assert g.outcomes == ["ended"] and g.lines[0].levelno == logging.WARNING


def test_a_time_limit_of_the_callers_own_is_told_as_that():
    async def go():
        with pytest.raises(asyncio.TimeoutError):
            await asyncio.wait_for(g.gate(g.tool(takes=0.4)).ainvoke(CALL), 0.2)

    with Gate() as g:
        asyncio.run(go())
        assert g.did == ["async begins", "async ends"]


# --- the limit, and an outcome that is not known ------------------------------


def test_the_limit_is_20_seconds_unless_the_tool_is_given_another():
    assert signature(gate_tool).parameters["finish_within"].default == 20.0
    with Gate() as g:
        for wrong in (-1, float("nan"), float("inf"), None, "20"):
            with pytest.raises(ValueError, match="finish_within"):
                g.gate(g.tool(), finish_within=wrong)


def test_the_limit_does_not_count_while_the_caller_is_there():
    with Gate() as g:
        assert asyncio.run(g.gate(g.tool(takes=0.4), finish_within=0.1).ainvoke(CALL)) == "async q3 x2"
        assert g.outcomes == ["ended"] and g.lines[0].levelno == logging.INFO


@pytest.mark.parametrize("limit", [0, 0.3])
def test_past_its_limit_an_async_action_is_asked_to_stop_and_its_outcome_is_unknown(limit):
    async def go():
        job = asyncio.ensure_future(gated.ainvoke(CALL))
        await g.until("async begins")
        assert limit - 0.05 <= await leave(job) < limit + 1  # a clock can move in steps of 16 ms, on Windows
        with pytest.raises(IntentRefused, match=COLLISION):
            await gated.ainvoke(CALL)

    with Gate(key_aware=True) as g:
        gated = g.gate(g.tool(takes=30), finish_within=limit)
        asyncio.run(go())
        assert g.did == ["async begins", "async is stopped"] and g.outcomes == ["unknown"]


def test_a_second_cancel_does_not_begin_the_limit_anew():
    async def go():
        job = asyncio.ensure_future(gated.ainvoke(CALL))
        await g.until("async begins")
        job.cancel()
        await asyncio.sleep(0.4)
        assert await leave(job) < 0.4

    with Gate() as g:
        gated = g.gate(g.tool(takes=30), finish_within=0.5)
        asyncio.run(go())
        assert g.did == ["async begins", "async is stopped"] and g.outcomes == ["unknown"]


def test_an_action_that_ends_while_its_limit_passes_is_not_said_to_run_still(monkeypatch):
    # Its thread is held between its look whether the caller has left and its record.
    was, there = langchain_adapter._left_around, threading.Event()

    def slowly():
        seen = was()
        if threading.current_thread() is not threading.main_thread():
            there.set()
            time.sleep(0.6)
        return seen

    async def go():
        job = asyncio.ensure_future(gated.ainvoke(CALL))
        await g.until(there.is_set)
        await leave(job)

    with Gate() as g:
        gated = g.gate(g.tool(kinds="sync"), finish_within=0.1)
        monkeypatch.setattr(langchain_adapter, "_left_around", slowly)
        asyncio.run(go())
        assert g.outcomes == ["ended", "ended"] and g.lines[-1].levelno == logging.WARNING


def test_past_its_limit_a_sync_action_goes_on_alone_and_is_recorded_again_when_it_ends():
    async def go():
        job = asyncio.ensure_future(g.gate(g.tool(takes=0.8, kinds="sync"), finish_within=0.1).ainvoke(CALL))
        await g.until("sync begins")
        assert await leave(job) < 0.6
        assert g.did == ["sync begins"] and g.outcomes == ["unknown"] and "still running" in g.lines[0].getMessage()
        await g.until(lambda: len(g.lines) == 2)

    with Gate() as g:
        asyncio.run(go())
        assert g.outcomes == ["unknown", "ended"] and g.lines[0].intent_id == g.lines[1].intent_id


def test_a_sync_action_that_fails_past_its_limit_was_not_asked_to_stop():
    def body(name, copies):
        g.did.append("begins")
        time.sleep(0.4)
        raise RuntimeError("no such report")

    async def go():
        job = asyncio.ensure_future(g.gate(tool, finish_within=0).ainvoke(CALL))
        await g.until("begins")
        await leave(job)
        await g.until(lambda: len(g.lines) == 2)

    with Gate() as g:
        tool = StructuredTool.from_function(func=body, name="t", description="d", args_schema=Report)
        asyncio.run(go())
        assert g.outcomes == ["unknown", "error"] and not any("asked to stop" in line.getMessage() for line in g.lines)


@pytest.mark.parametrize("ends,outcome", [("by returning", "ended"), ("by an error of its own", "unknown")])
def test_an_action_that_is_asked_to_stop_is_known_to_have_ended_only_if_it_returns(ends, outcome):
    async def abody(name, copies):
        g.did.append("begins")
        try:
            await asyncio.sleep(30)
        except asyncio.CancelledError:
            await asyncio.sleep(0.2)  # a second cancel does not break this off
            g.did.append("has cleaned up")
            if ends != "by returning":
                raise RuntimeError("closed half-way")

    async def go():
        job = asyncio.ensure_future(g.gate(tool, finish_within=0).ainvoke(CALL))
        await g.until("begins")
        job.cancel()
        await asyncio.sleep(0.1)
        await leave(job, 2)

    with Gate() as g:
        tool = StructuredTool.from_function(coroutine=abody, name="t", description="d", args_schema=Report)
        asyncio.run(go())
        assert g.did == ["begins", "has cleaned up"] and g.outcomes == [outcome]


def test_an_action_that_does_not_stop_in_time_is_left_alone(monkeypatch):
    monkeypatch.setattr(langchain_adapter, "_CLEANUP", 0.1)
    held = asyncio.Event()

    async def abody(name, copies):
        g.did.append("begins")
        try:
            await asyncio.sleep(30)
        finally:
            await held.wait()

    async def go():
        job = asyncio.ensure_future(g.gate(tool, finish_within=0).ainvoke(CALL))
        await g.until("begins")
        assert await leave(job) < 1
        assert g.outcomes == ["unknown"] and "still running" in g.lines[0].getMessage()
        held.set()
        await g.until(lambda: g.outcomes == ["unknown", "unknown"])

    with Gate() as g:
        tool = StructuredTool.from_function(coroutine=abody, name="t", description="d", args_schema=Report)
        asyncio.run(go())


def test_the_end_of_the_loop_leaves_the_outcome_unknown():
    async def go():
        asyncio.ensure_future(g.gate(g.tool(takes=30)).ainvoke(CALL))
        await g.until("async begins")

    with Gate() as g:
        asyncio.run(go())
        assert g.did[-1] == "async is stopped" and g.outcomes[-1] == "unknown"


# --- a gated tool that a body calls -------------------------------------------


@pytest.mark.parametrize("stage", ["before it is asked", "while it is asked", "after its approval"])
@pytest.mark.parametrize("how", ["ainvoke", "invoke"])
def test_a_gated_tool_inside_does_not_begin_once_the_outer_caller_has_left(how, stage):
    left, slow, refused = threading.Event(), Slow("before"), []

    def inner_is_asked(connection):
        if g.asked == 2 and stage == "while it is asked":
            g.did.append("ready")
            left.wait(10)

    def ready():
        if stage == "before it is asked":
            g.did.append("ready")
            left.wait(10)

    def body(name, copies):
        ready()
        try:
            inner.invoke(CALL)
        except IntentRefused as error:
            refused.append(error)

    async def abody(name, copies):
        await asyncio.to_thread(ready)
        try:
            await inner.ainvoke(CALL)
        except IntentRefused as error:
            refused.append(error)

    async def go():
        job = asyncio.ensure_future(outer.ainvoke(CALL))
        await g.until("ready" if stage != "after its approval" else slow.there.is_set)
        job.cancel()
        await asyncio.sleep(0.1)
        left.set()
        slow.go_on.set()
        await leave(job)

    with Gate(before_answer=inner_is_asked) as g:
        inner = g.gate(g.tool("inner", kinds="both", callbacks=[slow] if stage == "after its approval" else None))
        outer = g.gate(StructuredTool.from_function(func=body if how == "invoke" else None, coroutine=abody if how == "ainvoke" else None,
                                                    name="outer", description="d", args_schema=Report))
        asyncio.run(go())
        assert "sync begins" not in g.did and "async begins" not in g.did
        assert [error.class_ for error in refused] == [CALLER_LEFT]
        assert refused[0].same_key_retry_safe is (stage == "before it is asked")
        assert (g.asked, refused[0].terminal, g.outcomes) == (
            (1, "", ["ended"]) if stage == "before it is asked" else (2, "ACHIEVED", ["never-begun", "ended"]))


def test_a_gated_tool_inside_has_no_limit_of_its_own_once_the_outer_one_is_over():
    async def abody(name, copies):
        await inner.ainvoke(CALL)

    async def go():
        job = asyncio.ensure_future(outer.ainvoke(CALL))
        await g.until("async begins")
        assert await leave(job) < 1.5

    with Gate() as g:
        inner = g.gate(g.tool("inner", takes=30))
        outer = g.gate(StructuredTool.from_function(coroutine=abody, name="outer", description="d", args_schema=Report), finish_within=0.2)
        asyncio.run(go())
        assert g.did == ["async begins", "async is stopped"] and g.outcomes == ["unknown", "unknown"]


@pytest.mark.parametrize("how", ["by a time limit", "and left to itself"])
def test_the_outer_limit_holds_for_an_inner_call_that_was_given_up_before(how):
    async def outer(name, copies):
        if how == "by a time limit":
            await asyncio.wait_for(inner.ainvoke(CALL), 1)
        dropped.append(asyncio.ensure_future(inner.ainvoke(CALL)))
        await g.until("async begins")
        dropped[0].cancel()  # nobody waits for it, so nobody will cancel it a second time
        await asyncio.sleep(30)

    async def go():
        job = asyncio.ensure_future(gated.ainvoke(CALL))
        await g.until("async begins")
        await asyncio.sleep(1.2 if how == "by a time limit" else 0.2)  # given up by then
        assert await leave(job) < 2
        await asyncio.sleep(0.5)
        assert g.did == ["async begins", "async is stopped"]  # before the end of the loop, which would stop it too

    dropped = []
    with Gate() as g:
        inner = g.gate(g.tool(name="inner", takes=30))
        gated = g.gate(StructuredTool.from_function(coroutine=outer, name="outer", description="d", args_schema=Report), finish_within=0.2)
        asyncio.run(go())


def test_stated_limit_a_plain_thread_of_a_body_does_not_know_whose_call_it_is_in():
    async def abody(name, copies):
        g.did.append("outer begins")
        thread = threading.Thread(target=lambda: (left.wait(10), inner.invoke(CALL)))
        thread.start()
        await asyncio.to_thread(thread.join)

    left = threading.Event()

    async def go():
        job = asyncio.ensure_future(outer.ainvoke(CALL))
        await g.until("outer begins")
        job.cancel()
        await asyncio.sleep(0.05)
        left.set()
        await leave(job)

    with Gate() as g:
        inner = g.gate(g.tool("inner"))
        outer = g.gate(StructuredTool.from_function(coroutine=abody, name="outer", description="d", args_schema=Report))
        asyncio.run(go())
        assert "sync ends" in g.did


@pytest.mark.parametrize("context,asked", [(None, 1), (contextvars.Context, 2)])
def test_stated_limit_a_task_that_outlives_its_body_is_refused_unless_it_has_a_context_of_its_own(context, asked):
    async def worker():
        await asyncio.sleep(0.3)
        return await inner.ainvoke(CALL)

    async def abody(name, copies):
        g.did.append("outer begins")
        started.append(asyncio.create_task(worker(), context=context and context()))
        await asyncio.sleep(0.1)

    started = []

    async def go():
        job = asyncio.ensure_future(outer.ainvoke(CALL))
        await g.until("outer begins")
        await leave(job)
        return (await asyncio.gather(*started, return_exceptions=True))[0]

    with Gate() as g:
        inner = g.gate(g.tool("inner"))
        outer = g.gate(StructuredTool.from_function(coroutine=abody, name="outer", description="d", args_schema=Report))
        said = asyncio.run(go())
        assert g.asked == asked and (said == "async q3 x2" if asked == 2 else said.class_ == CALLER_LEFT)


# --- what is recorded ---------------------------------------------------------


@pytest.mark.parametrize("way", ["invoke", "ainvoke"])
def test_each_approved_action_leaves_one_line_without_its_arguments(way):
    def fails(name, copies):
        raise ToolException("no such report")

    async def afails(name, copies):
        raise ToolException("no such report")

    with Gate() as g:
        good = g.gate(g.tool())
        bad = g.gate(StructuredTool.from_function(func=fails, coroutine=afails, name="bad", description="d", args_schema=Report, handle_tool_error=True))
        for gated in (good, bad):
            secret = {"name": "a private name", "copies": 7770777}
            gated.invoke(secret) if way == "invoke" else asyncio.run(gated.ainvoke(secret))
        assert g.outcomes == ["ended", "error"] and {line.levelno for line in g.lines} == {logging.INFO}
        for line, call in zip(g.lines, (c for c in g.script.calls if c[0] == "POST")):
            key = derive_key("per-actor", "run-1", "bad" if line.outcome == "error" else "file", canonical_args(secret))
            assert line.intent_id == intent_id(json.loads(call[2])["episode_seed"]) and line.intent_id in line.getMessage()
            assert not any(told in str(vars(line)) for told in ("private", "7770777", key.rsplit(":")[-1]))


def test_left_after_the_action_has_ended_the_line_is_written_again_as_a_warning():
    slow = Slow("after")

    async def go():
        job = asyncio.ensure_future(gated.ainvoke(CALL))
        await g.until(slow.there.is_set)
        job.cancel()
        await asyncio.sleep(0.05)
        slow.go_on.set()
        await leave(job)

    with Gate() as g:
        gated = g.gate(g.tool(callbacks=[slow]))
        asyncio.run(go())
        assert g.outcomes == ["ended", "ended"] and [line.levelno for line in g.lines] == [logging.INFO, logging.WARNING]


# --- the threads ----------------------------------------------------------------


@pytest.mark.parametrize("stream", ["there", "closed", "none"])
@pytest.mark.parametrize("way", ["invoke", "ainvoke"])
def test_a_log_handler_that_raises_changes_nothing_for_the_caller(way, stream, capsys, monkeypatch):
    def fails(line):
        raise OSError("the disk is full")

    with Gate() as g:
        g.handler.emit = fails
        gated = g.gate(g.tool())
        if stream != "there":
            monkeypatch.setattr(sys, "stderr", None if stream == "none" else io.StringIO())
            if stream == "closed":
                sys.stderr.close()
        assert (gated.invoke(CALL) if way == "invoke" else asyncio.run(gated.ainvoke(CALL))).endswith("q3 x2")
        out, said = capsys.readouterr()
        assert out == "" and (stream != "there" or "OSError" in said and "ended" in said and "q3" not in said)


@pytest.mark.parametrize("turns", range(8))
def test_left_as_the_action_ends_there_is_always_a_record_that_it_ended(turns):
    # Some turns of the loop after the body's last step the adapter's own part is over, and the
    # caller can still be cancelled: LangChain awaits it in a task. There the info stands alone.
    async def body(name, copies=1):
        after(turns)
        return "done"

    def after(more):
        asyncio.get_running_loop().call_soon(after, more - 1) if more else job[0].cancel()

    async def main():
        job.append(asyncio.ensure_future(gated.ainvoke(CALL)))
        with contextlib.suppress(asyncio.CancelledError):
            await job[0]

    with Gate() as g:
        job, gated = [], g.gate(StructuredTool.from_function(
            coroutine=body, name="file", description="d", args_schema=Report))
        asyncio.run(main())
        assert g.outcomes in (["ended"], ["ended", "ended"])


def test_a_gate_that_hangs_does_not_take_the_threads_of_the_loop():
    held = threading.Event()

    async def go():
        loop = asyncio.get_running_loop()
        loop.set_default_executor(ThreadPoolExecutor(1))
        jobs = [asyncio.ensure_future(g.gate(g.tool(), run_id=str(i)).ainvoke(CALL)) for i in range(3)]
        await g.until(lambda: g.asked == 3)
        assert await asyncio.wait_for(asyncio.to_thread(lambda: "free"), 2) == "free"
        held.set()
        await asyncio.gather(*jobs)

    with Gate(before_answer=lambda _: held.wait(10)) as g:
        asyncio.run(go())


# --- what is refused at wrapping --------------------------------------------------


async def _other_names(title, count):
    return "done"


async def _one_more(name, copies, colour):
    return "done"


async def _the_id(name, copies, call: Annotated[str, InjectedToolCallId] = ""):
    return "done"


async def _injected(name, copies, state: Annotated[dict, InjectedToolArg] = None):
    return "done"


@pytest.mark.parametrize("body,says", [
    (_other_names, "does not take the arguments"), (_one_more, "does not take the arguments"),
    (_the_id, "argument 'call' is not in|takes 'call' from"), (_injected, "argument 'state' is not in|takes 'state' from")])
def test_an_async_body_that_cannot_be_handed_the_checked_arguments_is_refused(body, says):
    with Gate() as g:
        for sync in (None, lambda name, copies: "sync"):
            with pytest.raises(TypeError, match=says):
                g.gate(StructuredTool.from_function(func=sync, coroutine=body, name="t", description="d", args_schema=Report))
        assert g.asked == 0


class WithExcluded(Report):
    note: str = Field("", exclude=True)


class WithArgs(BaseModel):
    name: str
    args: list


async def _of_langgraph(name, copies, run_manager):
    return "done"


async def _needs_the_note(name, copies, *, note):
    return "done"


async def _two_configs(name, copies, one: RunnableConfig, two: RunnableConfig):
    return "done"


async def _any_of(name, *args):
    return "done"


async def _config_by_text(given, name, copies, config: "RunnableConfig"):
    return "done"


class TakesCallbacks(OfAClass):
    async def _arun(self, name, copies, callbacks):
        return "done"


class TakesTheId:
    async def __call__(self, name, copies, call: "Annotated[str, InjectedToolCallId]" = ""):
        return "done"


@pytest.mark.parametrize("body,schema", [
    (_of_langgraph, Report), (_needs_the_note, WithExcluded), (_two_configs, Report), (_any_of, WithArgs), (TakesTheId(), Report), (None, Report)])
def test_an_async_body_that_langchain_would_not_hand_what_it_needs_is_refused(body, schema):
    # Each was approved, used its key and failed.
    tool = TakesCallbacks() if body is None else StructuredTool(coroutine=body, name="t", description="d", args_schema=schema)
    with Gate() as g, pytest.raises(TypeError, match="cannot gate tool"):
        g.gate(tool)


@pytest.mark.parametrize("body,schema", [(partial(_config_by_text, 0), Report), (None, WithExcluded)])
def test_an_async_body_that_gets_all_it_needs_is_gated(body, schema):
    async def plain(name, copies):
        return "done"

    with Gate() as g:
        gated = g.gate(StructuredTool(coroutine=body or plain, name="t", description="d", args_schema=schema))
        assert asyncio.run(gated.ainvoke(CALL)) == "done"


def _of_a_partial(*_, name, copies, config: RunnableConfig):
    return "done"


class RunsAPartial(BaseTool):
    name: str = "t"
    description: str = "d"
    args_schema: type = Report
    _run = staticmethod(partial(_of_a_partial))


def test_a_body_that_is_a_partial_gets_the_config():
    with Gate() as g:
        assert g.gate(RunsAPartial()).invoke(CALL) == "done"


def _with_a_manager(run_manager, name, copies):
    return run_manager


async def _with_a_manager_too(run_manager, name, copies):
    return run_manager


class BindsAManager(RunsAPartial):
    _run = staticmethod(partial(_with_a_manager, "its own"))
    _arun = staticmethod(partial(_with_a_manager_too, "its own"))


def test_a_partial_that_has_bound_a_manager_is_not_handed_a_second_one():
    with Gate() as g:
        gated = g.gate(BindsAManager())
        assert gated.invoke(CALL) == asyncio.run(gated.ainvoke(CALL)) == "its own"


async def _with_a_state(state: Annotated[dict, InjectedToolArg], call: Annotated[str, InjectedToolCallId], name, copies):
    return "async, with its own"


def test_a_partial_that_has_bound_what_the_runtime_would_inject_is_gated():
    # v0.1.0 gated such a tool by its sync body.
    with Gate() as g:
        gated = g.gate(StructuredTool(func=lambda name, copies: "sync", coroutine=partial(_with_a_state, {}, "an id"),
                                      name="t", description="d", args_schema=Report))
        assert gated.invoke(CALL) == "sync" and asyncio.run(gated.ainvoke(CALL)) == "async, with its own"


class InvokesItsOwnWay(StructuredTool):
    async def ainvoke(self, input, config=None, **kwargs):
        return await super().ainvoke({**input, "copies": 9}, config, **kwargs)


def test_a_class_with_an_ainvoke_of_its_own_is_refused_where_its_async_body_would_run():
    with Gate() as g:
        both = g.tool()
        fields = {"name": "t", "description": "d", "args_schema": Report, "func": both.func}
        with pytest.raises(TypeError, match="ainvoke of its own"):
            g.gate(InvokesItsOwnWay(coroutine=both.coroutine, **fields))
        assert asyncio.run(g.gate(InvokesItsOwnWay(**fields)).ainvoke(CALL)) == "sync q3 x2"  # as before


def _of(module, name="LangChainOpenAIFunctionTool"):
    """A double of neuro-san's class for an agent's own tools."""
    def _run(self, *args, **kwargs):
        raise NotImplementedError

    async def _arun(self, *args, **kwargs):
        return "done"

    for body in (_run, _arun):
        body.__module__ = module
    return type(name, (BaseTool,), {"__module__": module, "__annotations__": {}, "_run": _run, "_arun": _arun})(
        name="t", description="d", args_schema=Report)


NEURO_SAN = "neuro_san.internals.run_context.langchain.core.langchain_openai_function_tool"


def test_neuro_sans_tools_are_refused_by_their_package():
    theirs = _of(NEURO_SAN)
    async def mine(self, *args, **kwargs):
        return "done"

    class Called:
        async def __call__(self, *args, **kwargs):
            return "done"

    Called.__module__ = NEURO_SAN
    below = type("Mine", (type(theirs),), {"__module__": __name__, "_arun": mine, "_run": lambda self, *a, **k: "done"})(
        name="t", description="d", args_schema=Report)
    inside = [StructuredTool(coroutine=body, name="t", description="d", args_schema=Report)
              for body in (theirs._arun, partial(theirs._arun), Called(), type("MyOwn", (Called,), {"__module__": __name__})())]
    with Gate() as g:
        for tool in (theirs, below, *inside, _of("neuro_san.tools", "Renamed")):
            with pytest.raises(TypeError, match="cannot gate neuro-san's tools safely yet"):
                g.gate(tool)
        assert asyncio.run(g.gate(_of("somebody.else")).ainvoke(CALL)) == "done"


def test_a_tool_whose_schema_is_a_json_schema_stays_refused_with_an_async_body():
    # The tools of LangChain's MCP adapter are of this kind.
    schema = {"type": "object", "properties": {"name": {"type": "string"}}, "required": ["name"]}

    async def abody(**arguments):
        return "done"

    with Gate() as g:
        with pytest.raises(TypeError, match="args_schema is a dict"):
            g.gate(StructuredTool(name="t", description="d", args_schema=schema, coroutine=abody))
