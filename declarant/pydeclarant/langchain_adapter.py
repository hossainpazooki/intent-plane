"""The LangChain framework adapter (CONTRACT.md section 2.7, "Framework
adapter"; claim 16 of the published SDK's section 5.4 table -- claim numbers
differ between the two repos by design; section 2.7 resolves in both).

`gate_tool` wraps a LangChain tool so invocation becomes declare -> await
terminal -> proceed-or-refuse: the wrapped tool executes ONLY on PROCEED;
every other class raises IntentRefused and the tool function is never
called. The worst case is an action that wrongly waits, never one that
wrongly executes.

This module is the ONE exception to pydeclarant's stdlib-only rule
(CONTRACT.md section 2.7): it imports langchain_core. It is optional --
nothing else in the tree imports that, and its tests skip visibly where it
is absent.
"""

from __future__ import annotations

import asyncio
import contextlib
import contextvars
import copy
import dis
import functools
import hashlib
import json
import logging
import math
import os
import sys
import threading
import time
import uuid
from concurrent.futures import ThreadPoolExecutor
from inspect import CO_COROUTINE, Parameter, iscoroutinefunction, isfunction, signature
from typing import get_args, get_type_hints

from langchain_core.callbacks import CallbackManager
from langchain_core.runnables.config import ensure_config, run_in_executor
from langchain_core.tools import BaseTool, InjectedToolArg, InjectedToolCallId, StructuredTool, Tool
from langchain_core.tools.base import _get_runnable_config_param, _is_injected_arg_type, get_all_basemodel_annotations
from langchain_core.utils.pydantic import get_fields, is_basemodel_subclass

from client import LINE, Client, Line
from declare import Request, derive_key, intent_id
from gating import (
    ALREADY_ACHIEVED,
    ARGUMENTS_CHANGED,
    CALLER_LEFT,
    IntentRefused,
    NOT_HANDED_OVER,
    PLAIN_FACTORIES,
    RETRY_GUIDANCE,
    fresh_default_left_out,
    hand_on,
    refuse_a_hand_over_that_is_none,
    require_fresh_proceed,
)


def _jsonable(value):
    """Recursively convert schema-validated argument values to plain JSON
    data. Pydantic model instances (nested args arrive as models after
    validation) are converted via model_dump(mode="json") -- duck-typed so
    this module does not import pydantic directly. A float that is a whole
    number is written as the integer it equals, so that 500 and 500.0 in a
    loosely typed field are one action; the other way round a large integer
    would lose digits. A dict's keys stay as they are: written as text, as JSON
    has them, 5.0 is "5.0", and the same call read back from JSON holds that."""
    if hasattr(value, "model_dump"):
        model, value = value, value.model_dump(mode="json")
        if hasattr(model, "model_dump_json"):
            _refuse_a_name_twice(model.model_dump_json())  # the dump above keeps the last value alone
    if isinstance(value, dict):
        return {k: _jsonable(v) for k, v in value.items()}
    if isinstance(value, (list, tuple)):
        return [_jsonable(v) for v in value]
    if isinstance(value, float) and value.is_integer():
        return int(value)
    return value


def _refuse_a_name_twice(text: str) -> None:
    """Where two values are written under one name, the key and the rule code would hold one of them, and
    the tool can use the other: an extra field that has a field's name, or the keys 1 and "1" of a dict."""
    def once(pairs):
        read = dict(pairs)
        if len(read) != len(pairs) and any(plain(value) != plain(read[name]) for name, value in pairs):
            raise ValueError("the arguments' JSON would hold two values under one name; nothing was declared")
        return read

    def plain(value):
        return json.dumps(_jsonable(value), sort_keys=True)

    json.loads(text, object_pairs_hook=once)


def canonical_args(kwargs: dict) -> bytes:
    """The adapter's fixed canonicalization recipe (section 2.7): plain-JSON
    conversion of the schema-validated keyword args, then sorted-key compact
    JSON. Schema validation has already injected defaults, so omit-default
    and explicit-default calls canonicalize identically."""
    text = json.dumps(_jsonable(dict(kwargs)), sort_keys=True, separators=(",", ":"))
    _refuse_a_name_twice(text)
    return text.encode("utf-8")


def _copied(tool_input: dict) -> dict:
    """The call as it was given, since a validator may write into it. What the
    runtime injects may hold a lock and refuse to be copied; that stays itself."""
    out = {}
    for name, value in tool_input.items():
        try:
            out[name] = copy.deepcopy(value)
        except Exception:
            out[name] = value
    return out


class _GatedTool(StructuredTool):
    """Refuses a call that leaves out a default which may be new each time. It
    is seen here, where LangChain reads the call, since a value left out can no
    longer be told after that."""

    def _to_args_and_kwargs(self, tool_input, tool_call_id):
        given = _copied(tool_input) if isinstance(tool_input, dict) else None
        plain, read = super()._to_args_and_kwargs(tool_input, tool_call_id)
        if given is not None and self._may_hold_a_fresh_default(read):
            self._refuse_fresh_default(given)
        return plain, read

    def _may_hold_a_fresh_default(self, read: dict) -> bool:
        """Whether to look closer. That reads the call once more, which a
        validator of the caller's own may notice, so most calls are spared it."""
        fields = get_fields(self.args_schema).values()
        return any(field.default_factory not in (None, *PLAIN_FACTORIES) for field in fields) or any(
            fresh_default_left_out(value) for value in read.values())

    def _refuse_fresh_default(self, given: dict) -> None:
        schema = self.args_schema
        parsed = (getattr(schema, "model_validate", None) or schema.parse_obj)(_copied(given))
        found = fresh_default_left_out(parsed, given)
        if found:
            raise ValueError(
                "gated tool %r: the call leaves out %r, whose default_factory "
                "may give a new value each time, so a retry of this call would "
                "be a new action; nothing was declared -- give the value" % (self.name, found)
            )


class _Checked(BaseTool):
    """Takes a tool through LangChain's own run with the arguments as they are.
    Handed to the tool itself, LangChain would apply the schema to them a second
    time: a validator that multiplies by 100 ran 50000 on a grant for 500, and an
    alias without a default never ran. The body that runs is the tool's own, on
    the tool itself; only the settings that LangChain reads are taken over."""

    def _to_args_and_kwargs(self, tool_input, tool_call_id):
        if self.__dict__["_by_position"]:
            return tuple(tool_input.values()), {}
        return (), dict(tool_input)

    def _run(self, *args, **kwargs):
        raise NotImplementedError  # the tool's own stands in its place

    async def _arun(self, *args, **kwargs):
        raise NotImplementedError  # the tool's own stands in its place


def _once(tool, **bodies):
    once = _Checked.model_construct(**{name: getattr(tool, name) for name in BaseTool.model_fields})
    once.__dict__.update(bodies, _injected_args_keys=tool._injected_args_keys, _by_position=isinstance(tool, Tool))
    return once


def _as_a_call(tool, kwargs: dict) -> dict:
    # As the arguments of a tool call, since `invoke` takes a bare dict with an
    # entry type="tool_call" for a call and would run the `args` inside it.
    return {"type": "tool_call", "name": tool.name, "id": None, "args": kwargs}


def _run_checked(tool, kwargs: dict, call, config=None):
    return _once(tool, _run=call.before(tool._run)).invoke(_as_a_call(tool, kwargs), config)


async def _arun_checked(tool, kwargs: dict, call):
    if _async_body(tool) is None:
        # As LangChain does it: a sync body gets a sync manager of callbacks, and a StopIteration
        # of its becomes another error, since no future can hold that one: the call would hang.
        config = ensure_config()
        config["callbacks"] = CallbackManager.configure(config.get("callbacks"))
        return await run_in_executor(None, _run_checked, tool, kwargs, call, config)
    return await _once(tool, _arun=call.before_async(tool._arun)).ainvoke(_as_a_call(tool, kwargs))


# --- a caller who leaves (section 2.7): what has begun finishes, and nothing begins any more ---

# How long an action that has begun may go on after its caller has left, unless `gate_tool` is
# told otherwise, and how long an async one may take to clean up when it is then asked to stop.
FINISH_WITHIN = 20.0
_CLEANUP = 5.0
_LOOK = 0.2  # and how often an inner call looks whether the time of an outer one is over

# What became of an approved action, for the log: `outcome` and `intent_id` are fields of the record.
_LOG = logging.getLogger("pydeclarant")
_SAYS = {
    "never-begun": "the gate had approved it, and the action never began",
    "ended": "the action has ended",
    "error": "the action raised an error",
    "unknown": "the action was asked to stop, and its outcome is unknown",
}

# The gated calls that this one is made inside of. LangChain runs each body in a context of its own.
_AROUND = contextvars.ContextVar("pydeclarant_around", default=())


def _left_around() -> bool:
    return any(call.has_left() for call in _AROUND.get())


def _refuse_for_who_left(terminal, may_retry):
    return IntentRefused(CALLER_LEFT, terminal, "", may_retry, RETRY_GUIDANCE[CALLER_LEFT])


def _say(request, outcome, left, says=None):
    # No arguments and no key: a key ends in a plain hash of the arguments, and they can be private.
    about = intent_id(request.episode_seed)
    try:
        _LOG.log(logging.WARNING if left or outcome == "unknown" else logging.INFO, "gated call%s: %s (intent %s)",
                 " whose caller has left" if left else "", says or _SAYS[outcome], about,
                 extra={"outcome": outcome, "intent_id": about})
    except Exception as why:  # a handler that fails: an action that was done must not look like an error for that
        if sys.stderr is not None:  # with None, print would take standard output
            with contextlib.suppress(Exception):  # it can be closed
                print("pydeclarant: a log handler raised %s; intent %s: %s" % (type(why).__name__, about, outcome), file=sys.stderr)


def _looks_like(body):
    """LangChain reads from a body which arguments of its own to hand it: their kinds from the
    function behind a `partial`, and their names from the `partial` itself."""
    def dress(begin):
        begin = functools.wraps(_behind_partial(body))(begin)
        begin.__signature__ = signature(body)
        return begin
    return dress


class _Call:
    """One call that the gate has approved. Its lock decides which came first, the body's
    beginning or the caller's leaving."""

    def __init__(self, request, as_keyed, finish_within=0.0, task=None):
        self.request, self._as_keyed, self.finish_within, self._task = request, as_keyed, finish_within, task
        self._lock, self.left_at, self.begun = threading.Lock(), None, False
        self.can_be_stopped, self.asked_to_stop = False, False
        self._saying, self.outcome, self._warned = threading.Lock(), None, False

    def leave(self) -> bool:
        """The caller leaves. Returns whether the body has begun."""
        with self._lock:
            self.left_at = time.monotonic()
            return self.begun

    def has_left(self) -> bool:
        # A cancel is on its way before the task that it is for has taken a step.
        return self.left_at is not None or (self._task is not None and self._task.cancelling() > 0)

    def _begin(self):
        as_keyed, self._as_keyed = self._as_keyed, None  # what the body starts can outlive it, and would keep the arguments
        if not as_keyed():
            raise IntentRefused(ARGUMENTS_CHANGED, "ACHIEVED", "", False, RETRY_GUIDANCE[ARGUMENTS_CHANGED])
        around = (*_AROUND.get(), self)
        with contextlib.ExitStack() as locks:  # the outermost first; none of them can leave in between
            for call in around:
                locks.enter_context(call._lock)
            self.begun = not any(call.has_left() for call in around)
        if not self.begun:
            raise _refuse_for_who_left("ACHIEVED", False)
        _AROUND.set(around)

    # The last step before the tool's own body, after LangChain's own run and its callbacks. Two
    # of them, since an `_arun` can be a plain function that gives back a coroutine.
    def before(self, body):
        @_looks_like(body)
        def begin(*args, **kwargs):
            self._begin()
            with self._watched():
                return body(*args, **kwargs)
        return begin

    def before_async(self, body):
        @_looks_like(body)
        async def begin(*args, **kwargs):
            self.can_be_stopped = True
            self._begin()
            with self._watched():
                return await body(*args, **kwargs)
        return begin

    @contextlib.contextmanager
    def _watched(self):
        outcome = "ended"
        try:
            yield
        except BaseException as error:
            stopped = self.asked_to_stop or isinstance(error, asyncio.CancelledError)
            outcome = "unknown" if stopped else "error"
            raise
        finally:
            self.say(outcome)

    # One at a time: the body's thread and the event loop can both have something to say.
    def say(self, outcome):
        with self._saying:
            self._write(outcome)

    def say_if_still_running(self):
        with self._saying:
            if self.begun and self.outcome is None:
                self._write("unknown", "the action is still running, and its outcome is unknown")

    def say_again_if_left_since(self):
        with self._saying:
            if self.outcome is not None and not self._warned:
                self._write(self.outcome)

    def _write(self, outcome, says=None):
        left = self.has_left() or _left_around()
        self.outcome, self._warned = outcome, self._warned or left
        _say(self.request, outcome, left, says)


async def _finish(body, call):
    """Waits for the body. A cancel ends the wait at once where the body has not begun, and
    otherwise is held until it has ended, or its limit is over, and then passed on."""
    task, left = asyncio.ensure_future(body), None

    def rest():
        """Seconds to the first limit that is over, of this call and of those around it that were left."""
        ends = [one.left_at + one.finish_within for one in (*_AROUND.get(), call) if one.left_at is not None]
        return max(0.0, min(ends) - time.monotonic())

    while not task.done() and (left is None or rest() > 0):
        # The caller of an outer call can leave after this one's, and nobody tells this one: so it looks.
        step = None if left is None else min(rest(), _LOOK) if _AROUND.get() else rest()
        try:
            await asyncio.wait({task}, timeout=step)
        except asyncio.CancelledError as cancel:  # more than one can come: LangGraph sends two
            if left is None:
                left = cancel
                if not call.leave():
                    break
    if not task.done():
        call.asked_to_stop = call.can_be_stopped
        task.cancel()
        until = time.monotonic() + _CLEANUP
        while not task.done() and time.monotonic() < until:
            with contextlib.suppress(asyncio.CancelledError):
                await asyncio.wait({task}, timeout=max(0.0, until - time.monotonic()))
        call.say_if_still_running()
    if not call.begun:
        call.say("never-begun")
    if left is None:
        return task.result()
    call.say_again_if_left_since()
    if task.done() and not task.cancelled():
        task.exception()  # read here, or asyncio reports that nobody did
    raise left


_POOL = (None, None)


def _pool() -> ThreadPoolExecutor:
    """The threads that ask the gate. Not the ones of the event loop, which LangChain runs sync
    tools in: a gate that hangs would use them up. New after a fork, which leaves threads behind."""
    global _POOL
    if _POOL[0] != os.getpid():
        _POOL = (os.getpid(), ThreadPoolExecutor(32, "pydeclarant"))
    return _POOL[1]


def _declare(client, request, hand_over, text):
    """Asks the gate; before that, hands the arguments on where there is somebody to hand them to."""
    if hand_over is not None:
        hand_on(hand_over, request.action_digest, text)
        line = LINE.get()
        if line is not None and line.has_left():  # a client that is not on the line would go on
            raise ConnectionAbortedError("the caller has left")
        if _left_around():
            raise _refuse_for_who_left("", True)
    return client.declare(request)


async def _ask(client, request, hand_over, text):
    line, context = Line(), contextvars.copy_context()
    context.run(LINE.set, line)
    try:
        return await asyncio.get_running_loop().run_in_executor(
            _pool(), context.run, _declare, client, request, hand_over, text)
    except asyncio.CancelledError:
        _say(request, "never-begun", True, "the gate was being asked and may have approved it, and the action never began")
        raise
    finally:
        line.hang_up()


# --- what is refused at wrapping ---


def _bodies(tool) -> list:
    """The bodies of the tool's own that a grant can run: the sync one, the async one."""
    return [body for body in (_sync_body(tool), _async_body(tool)) if body is not None]


def _sync_body(tool):
    """None too where it is an async function: nobody would await what it gives back."""
    body = tool.func if type(tool)._run in (StructuredTool._run, Tool._run) else tool._run
    return None if body is None or iscoroutinefunction(_function(body)) or _only_says_not_implemented(body) else body


def _async_body(tool):
    """None too where LangChain's own stands, which runs the sync one."""
    own = type(tool)._arun
    body = tool.coroutine if own in (StructuredTool._arun, Tool._arun) else None if own is BaseTool._arun else tool._arun
    return None if body is None or _only_says_not_implemented(body) else body


def _behind_partial(body):
    while isinstance(body, functools.partial):
        body = body.func
    return body


def _function(body):
    """The function that runs when the body is called: the one behind a `partial`, and for
    an object its class's `__call__`."""
    body = _behind_partial(body)
    own = getattr(type(body), "__call__", None)
    return own if isfunction(own) else body


def _refuse_unwrappable(tool) -> None:
    """Refuse, before anything can be declared, a tool this adapter could not
    gate honestly (section 2.7).

    LangChain checks a call's arguments against a pydantic model (v1 or v2)
    and against nothing else. Over a JSON-schema dict, or no schema, they
    would reach the key and the tool as spelled: two spellings of one action
    would make two keys, which is FAIL-OPEN, and a missing argument would run.
    The tools of LangChain's MCP adapter have such a schema.

    A tool without a body, or whose bodies only raise NotImplementedError to say
    so, would be granted, leaving an ACHIEVED in the feed, and never run.
    """
    if isinstance(tool, _GatedTool):
        raise TypeError(
            "tool %r is gated already: the outer gate would be granted, the "
            "inner one refused, and the tool would never run" % tool.name
        )
    if _of_neuro_san(tool):
        raise TypeError(
            "cannot gate tool %r: this adapter cannot gate neuro-san's tools safely "
            "yet -- other arguments than the approved ones can run, and a retry can "
            "be a new action" % tool.name
        )
    if not is_basemodel_subclass(tool.args_schema):
        raise TypeError(
            "cannot gate tool %r: its args_schema is %s, not a pydantic model "
            "class, so its arguments would be neither checked nor keyed "
            "reliably -- give it a pydantic args_schema"
            % (tool.name, "absent" if tool.args_schema is None
               else "a %s" % type(tool.args_schema).__name__)
        )
    if not _bodies(tool):
        raise TypeError(
            "cannot gate tool %r: it has no body that works, a sync one or an async "
            "one -- one that only raises NotImplementedError does not count, nor an async "
            "function given as the sync one, which belongs in `coroutine`" % tool.name
        )


def _of_neuro_san(tool) -> bool:
    """By the package that its class, a class above that or a body comes from. The class's
    own name would not do: it lies under `internals` and can move with any version."""
    places = [kind.__module__ for kind in type(tool).__mro__]
    for body in map(_behind_partial, _bodies(tool)):
        places += [getattr(getattr(body, "__func__", body), "__module__", None), *(kind.__module__ for kind in type(body).__mro__)]
    return any(str(place).partition(".")[0] == "neuro_san" for place in places)


def _refuse_async_body(tool) -> None:
    """Refuse a tool whose async body cannot be handed the checked arguments, or would be
    handed others. Asked where that body runs, since each would otherwise show after the grant."""
    body = _async_body(tool)
    if body is None:
        return
    for name in ("ainvoke", "arun"):
        if getattr(type(tool), name) not in [getattr(kind, name) for kind in (BaseTool, StructuredTool, Tool)] or name in vars(tool):
            raise TypeError(
                "cannot gate tool %r: its class has a %s of its own, so it may run "
                "with other arguments than the ones that were keyed" % (tool.name, name)
            )
    parameters = signature(body).parameters
    try:
        kinds = get_type_hints(_function(body), include_extras=True)
    except Exception:
        kinds = {name: one.annotation for name, one in parameters.items()}
    fields = set(get_fields(tool.args_schema))
    for name, kind in kinds.items():
        if name not in parameters:
            continue  # a `partial` has bound it, so the runtime is not asked for it
        if _is_injected_arg_type(kind, injected_type=InjectedToolCallId) or (name not in fields and _is_injected_arg_type(kind)):
            raise TypeError(
                "cannot gate tool %r: its async body takes %r from the runtime, and its "
                "args_schema does not say so -- take it out, or name it there" % (tool.name, name)
            )
    # What LangChain hands to a body itself, beside the arguments: its config under one name, and
    # its callbacks under another in a tool made from a function than in a class with an `_arun`.
    from_a_function = type(tool)._arun in (StructuredTool._arun, Tool._arun)
    given = {_get_runnable_config_param(body), "callbacks" if from_a_function else "run_manager"} & set(parameters)
    # What it never hands on: an excluded argument, and `args` left out where the body has *args.
    fields = {name for name, field in get_fields(tool.args_schema).items()
              if not getattr(getattr(field, "field_info", field), "exclude", None)}  # pydantic v1 keeps it one level down
    any_of = {name for name in fields if not _needed(get_fields(tool.args_schema)[name])
              and name in parameters and parameters[name].kind is Parameter.VAR_POSITIONAL}
    try:
        if isinstance(tool, Tool):
            signature(body).bind(None, **dict.fromkeys(given))
        else:
            signature(body).bind(**dict.fromkeys((fields - any_of) | given))
    except TypeError as why:
        raise TypeError(
            "cannot gate tool %r: its async body does not take the arguments of its "
            "args_schema (%s), so it would be granted and fail" % (tool.name, why)
        ) from None


# What a body may do before it names the error: put the error's text into a name of its own.
_MAKES_A_TEXT = ("RESUME", "NOP", "POP_TOP", "COPY_FREE_VARS", "PUSH_NULL", "LOAD_CONST", "LOAD_FAST", "LOAD_ATTR",
                 "LOAD_DEREF", "FORMAT_", "CONVERT_VALUE", "BUILD_STRING", "STORE_FAST")


def _only_says_not_implemented(body) -> bool:
    """Whether a body does nothing but `raise NotImplementedError(...)`, read from
    what Python compiled: before it loads that error it makes a text at most, it raises
    in one place, never returns, and raises at once what a call gives. Whatever else it did could be the
    tool's work, or its answer: LangChain can hand an error to the model as the
    tool's result. Section 2.7 names the forms that are not seen, and the ones that
    are refused though they work."""
    body = _function(body)
    code = getattr(getattr(body, "__func__", body), "__code__", None)
    if code is None:
        return False
    # Python makes a coroutine first, and looks once more at what it raises.
    steps = [step for step in dis.get_instructions(code)
             if not code.co_flags & CO_COROUTINE or step.opname not in ("RETURN_GENERATOR", "CALL_INTRINSIC_1")]
    ops = [step.opname for step in steps]
    named = next((i for i, step in enumerate(steps) if step.argval == "NotImplementedError"), 0)
    return (
        named > 0
        and all(op.startswith(_MAKES_A_TEXT) for op in ops[:named])
        and (ops[named - 1] == "STORE_FAST" or not any(op.startswith("LOAD") for op in ops[:named]))
        and ops.count("RAISE_VARARGS") == 1
        and not any(op.startswith("RETURN") for op in ops)
        and all(after == "RAISE_VARARGS" for op, after in zip(ops, ops[1:]) if op.startswith("CALL"))
    )


def _refuse_own_reading(tool) -> None:
    """A tool class that takes in its call in its own way could run other values
    than the ones its schema gives, which are the ones the key holds."""
    for name in ("invoke", "run", "_parse_input", "_to_args_and_kwargs"):
        known = [getattr(kind, name) for kind in (BaseTool, StructuredTool, Tool)]
        if getattr(type(tool), name) not in known or name in vars(tool):
            raise TypeError(
                "cannot gate tool %r: its class has a %s of its own, so it may run "
                "with other arguments than the ones that were keyed" % (tool.name, name)
            )


def _marked(tool, injected) -> list:
    """The arguments that the tool's schema marks as injected by the runtime."""
    marks = {name: getattr(field, "metadata", None) for name, field in get_fields(tool.args_schema).items()}
    if None in marks.values():  # pydantic v1 keeps them in the annotation alone
        marks = {name: get_args(kind)[1:] for name, kind in get_all_basemodel_annotations(tool.args_schema).items()}
    return [name for name, found in marks.items()
            if any(isinstance(mark, injected) or (isinstance(mark, type) and issubclass(mark, injected)) for mark in found)]


def _refuse_taken_names(tool) -> None:
    """LangChain hands `config` and `run_manager` to a tool itself, under those
    names. An argument of the same name is dropped by the gated tool before the key
    is made: two calls that differ in it were one action, and the tool ran without
    it or not at all."""
    taken = {one.name for one in signature(StructuredTool._run).parameters.values() if one.kind is one.KEYWORD_ONLY}
    for name in sorted(taken & set(get_fields(tool.args_schema))):
        raise TypeError(
            "cannot gate tool %r: LangChain uses the name of its argument %r itself, so the "
            "argument would be dropped before the key is made -- rename it" % (tool.name, name)
        )


def _needed(field) -> bool:
    return field.is_required() if hasattr(field, "is_required") else field.required  # pydantic v1


def _refuse_unfilled_names(tool) -> None:
    """LangChain gives a function with *args or **kwargs fields of those names,
    and so does not fill in the default of any field named so: left out, and
    given its default, it would be two actions. A tool that does take *args or
    **kwargs under that name stays as it is."""
    bodies = [{(one.name, one.kind) for one in signature(body).parameters.values()} for body in _bodies(tool)]
    for name, field in get_fields(tool.args_schema).items():
        kind = {"args": Parameter.VAR_POSITIONAL, "kwargs": Parameter.VAR_KEYWORD}.get(name)
        if kind is not None and not _needed(field) and not all((name, kind) in taken for taken in bodies):
            raise TypeError(
                "cannot gate tool %r: LangChain does not fill in the default of an argument named %r, "
                "so leaving it out and giving it would be two actions -- rename it" % (tool.name, name)
            )


def _refuse_call_id(tool) -> None:
    """LangChain's own id of a call is new for each call, so with it in the key
    a retry would be a new action."""
    for name in _marked(tool, InjectedToolCallId):
        raise TypeError(
            "cannot gate tool %r: its argument %r is the id of the call, which is new each "
            "time, so a retry would be a new action -- take it out of the tool" % (tool.name, name)
        )


def _refuse_unnamed_injection(tool) -> None:
    """An injected argument that the schema does not take by its own name is
    dropped before the key is made, and the tool would run without it. The runtime
    gives it by that name, so under an alias a default ran in its place."""
    fields = get_fields(tool.args_schema)
    for name in sorted(set(fields) & {*tool._injected_args_keys, *_marked(tool, InjectedToolArg)}):
        for alias in (fields[name].alias, getattr(fields[name], "validation_alias", None)):
            if alias not in (None, name):
                raise TypeError(
                    "cannot gate tool %r: its injected argument %r has an alias, and the runtime "
                    "gives it by its name, so it can be dropped -- take the alias away" % (tool.name, name)
                )
    unnamed = set(tool._injected_args_keys) - set(fields)
    if unnamed:
        raise TypeError(
            "cannot gate tool %r: its injected argument %s is not in its args_schema, so "
            "the idempotency key could not hold it -- name it there"
            % (tool.name, ", ".join(repr(name) for name in sorted(unnamed)))
        )


def gate_tool(tool, client: Client, *, intent_spec_hash: str, scope: str, run_id: str,
              finish_within: float = FINISH_WITHIN, hand_over=None) -> StructuredTool:
    """Wrap a LangChain tool so every invocation is gated.

    Each invocation declares under its OWN, FRESH intent: the episode seed
    is the derived idempotency key plus a fresh per-invocation nonce.
    Same-key retries are same-key/fresh-episode (section 2.7) -- a REUSED
    seed is refused by the gate, which takes one declaration per intent id
    (section 2.2); before that rule it made the verifier refute the whole
    feed (found live, 2026-08-18). The fresh seed also scopes the client's 500-edge
    feed consult to this invocation's own records, never another call's.

    The tool is handed the arguments that were checked and keyed, and its
    schema is not applied to them again. `ainvoke` runs its async body where it has
    one, and else the sync one, as LangChain does.

    A caller of `ainvoke` can leave: its time limit passes, or its agent stops. Then
    nothing begins any more. An action that has begun goes on for `finish_within`
    seconds after that, and the caller has control when it has ended. Then an async
    one is asked to stop, and a sync one goes on alone. Unless it is known to have
    ended, its outcome is recorded as unknown, in the log "pydeclarant": a person
    looks before the action is asked for again.

    `hand_over(digest, text)`, where it is given, is called for each call before the
    declaration, with the arguments as the text that the key is made from; the scorer's
    rule code can then read them. `client.to_scorer(url)` makes one. It has to raise
    where the text was not taken: the call is refused then, and nothing is declared.

    Raises TypeError at once for a tool that is gated already, one of neuro-san's,
    one whose args_schema is not a pydantic model class (those from an MCP server
    are such), one without a body or whose bodies only raise NotImplementedError,
    one whose async body does not take the arguments of its schema, one
    whose class takes in its call in its own way, one with an argument named
    `config` or `run_manager`, or with a default on one named `args` or `kwargs`
    that is not its *args or **kwargs, one that takes LangChain's id of the call,
    and one with an injected argument that its args_schema does not name, or gives
    an alias. The gated tool raises ValueError, and declares nothing, for a
    call that is seen to leave out a field whose default_factory is not a
    plain empty constructor, and for one whose arguments cannot be written the
    same way twice. Section 2.7 lists what is not seen.
    """
    _refuse_unwrappable(tool)
    _refuse_own_reading(tool)
    _refuse_taken_names(tool)
    _refuse_unfilled_names(tool)
    _refuse_call_id(tool)
    _refuse_unnamed_injection(tool)
    _refuse_async_body(tool)
    if not (isinstance(finish_within, (int, float)) and math.isfinite(finish_within) and finish_within >= 0):
        raise ValueError("finish_within is a number of seconds, 0 or more, and not %r" % (finish_within,))
    if hand_over is not None:
        refuse_a_hand_over_that_is_none(hand_over)

    def request_for(args, kwargs):
        if _left_around():
            raise _refuse_for_who_left("", True)
        if args:
            # String/positional input reaches the func unvalidated in
            # langchain-core and would give the same logical call a second
            # idempotency key. Refuse BEFORE any declaration: nothing
            # declared, nothing executed.
            raise TypeError(
                "gated tool %r requires keyword (dict) input; positional or "
                "string input would fork the idempotency key -- pass a dict"
                % tool.name
            )
        payload = canonical_args(kwargs)
        if canonical_args(kwargs) != payload:
            # A lazy list that the first writing used up, or a computed field that
            # is new each time: the tool would not run with what the key holds.
            raise ValueError(
                "gated tool %r: its arguments are written differently a second time, so the "
                "idempotency key would not name what runs; nothing was declared" % tool.name
            )
        if isinstance(tool, Tool) and len(kwargs) != 1:
            raise ValueError(
                "gated tool %r takes a single argument, and this call gives %d; nothing was "
                "declared" % (tool.name, len(kwargs))
            )
        key = derive_key(scope, run_id, tool.name, payload)
        return Request(
            episode_seed=key + "-" + uuid.uuid4().hex,  # fresh intent per invocation, never a reused id
            idempotency_key=key,
            intent_spec_hash=intent_spec_hash,
            idempotency_scope=scope,
            action_digest="" if hand_over is None else hashlib.sha256(payload).hexdigest(),
        ), payload

    def as_keyed(kwargs, text):
        try:
            return canonical_args(kwargs) == text
        except Exception:  # changed into something that cannot be written
            return False

    def gated(*args, **kwargs):
        request, text = request_for(args, kwargs)
        require_fresh_proceed(_declare(client, request, hand_over, text))
        call = _Call(request, lambda: as_keyed(kwargs, text))
        try:
            return _run_checked(tool, kwargs, call)
        finally:
            if not call.begun:
                call.say("never-begun")

    async def agated(*args, **kwargs):
        request, text = request_for(args, kwargs)
        require_fresh_proceed(await _ask(client, request, hand_over, text))
        call = _Call(request, lambda: as_keyed(kwargs, text), finish_within, asyncio.current_task())
        return await _finish(_arun_checked(tool, kwargs, call), call)

    return _GatedTool.from_function(
        func=None if _sync_body(tool) is None else gated,
        coroutine=agated,
        name=tool.name,
        description=tool.description or ("gated: %s" % tool.name),
        args_schema=tool.args_schema,
    )
