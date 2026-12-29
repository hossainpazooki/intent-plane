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

import copy
import dis
import json
import uuid
from inspect import Parameter, signature
from typing import get_args

from langchain_core.tools import BaseTool, InjectedToolArg, InjectedToolCallId, StructuredTool, Tool
from langchain_core.tools.base import get_all_basemodel_annotations
from langchain_core.utils.pydantic import get_fields, is_basemodel_subclass

from client import Client
from declare import Request, derive_key
from gating import (
    ALREADY_ACHIEVED,
    IntentRefused,
    PLAIN_FACTORIES,
    RETRY_GUIDANCE,
    fresh_default_left_out,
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
        value = value.model_dump(mode="json")
    if isinstance(value, dict):
        return {k: _jsonable(v) for k, v in value.items()}
    if isinstance(value, (list, tuple)):
        return [_jsonable(v) for v in value]
    if isinstance(value, float) and value.is_integer():
        return int(value)
    return value


def canonical_args(kwargs: dict) -> bytes:
    """The adapter's fixed canonicalization recipe (section 2.7): plain-JSON
    conversion of the schema-validated keyword args, then sorted-key compact
    JSON. Schema validation has already injected defaults, so omit-default
    and explicit-default calls canonicalize identically."""
    return json.dumps(_jsonable(dict(kwargs)), sort_keys=True,
                      separators=(",", ":")).encode("utf-8")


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


def _run_checked(tool, kwargs: dict):
    once = _Checked.model_construct(**{name: getattr(tool, name) for name in BaseTool.model_fields})
    once.__dict__.update(_run=tool._run, _injected_args_keys=tool._injected_args_keys, _by_position=isinstance(tool, Tool))
    # As the arguments of a tool call, since `invoke` takes a bare dict with an
    # entry type="tool_call" for a call and would run the `args` inside it.
    return once.invoke({"type": "tool_call", "name": tool.name, "id": None, "args": kwargs})


def _refuse_unwrappable(tool) -> None:
    """Refuse, before anything can be declared, a tool this adapter could not
    gate honestly (section 2.7).

    LangChain checks a call's arguments against a pydantic model (v1 or v2)
    and against nothing else. Over a JSON-schema dict, or no schema, they
    would reach the key and the tool as spelled: two spellings of one action
    would make two keys, which is FAIL-OPEN, and a missing argument would run.

    The wrapper runs the tool's sync body, from `ainvoke` too. A tool without
    one, or whose sync body only raises NotImplementedError to say so, would be
    granted, leaving an ACHIEVED in the feed, and never run.
    """
    if isinstance(tool, _GatedTool):
        raise TypeError(
            "tool %r is gated already: the outer gate would be granted, the "
            "inner one refused, and the tool would never run" % tool.name
        )
    if not is_basemodel_subclass(tool.args_schema):
        raise TypeError(
            "cannot gate tool %r: its args_schema is %s, not a pydantic model "
            "class, so its arguments would be neither checked nor keyed "
            "reliably -- give it a pydantic args_schema"
            % (tool.name, "absent" if tool.args_schema is None
               else "a %s" % type(tool.args_schema).__name__)
        )
    if type(tool)._run in (StructuredTool._run, Tool._run) and tool.func is None:
        raise TypeError(
            "cannot gate tool %r: it has no sync body, and the gated tool "
            "runs the sync one from ainvoke too -- give it a sync func"
            % tool.name
        )
    if _only_says_not_implemented(_body(tool)):
        raise TypeError(
            "cannot gate tool %r: its sync body only raises NotImplementedError, "
            "and the gated tool runs the sync one from ainvoke too -- give it a "
            "sync body that does the work" % tool.name
        )


def _body(tool):
    """The function of the tool's own that a grant runs."""
    return tool.func if type(tool)._run in (StructuredTool._run, Tool._run) else tool._run


def _only_says_not_implemented(body) -> bool:
    """Whether a body does nothing but `raise NotImplementedError(...)`, read from
    what Python compiled: it loads that error first, raises in one place, never
    returns, and raises at once what a call gives. Whatever else it did could be the
    tool's work, or its answer: LangChain can hand an error to the model as the
    tool's result. Section 2.7 names the forms that are not seen, and the ones that
    are refused though they work."""
    code = getattr(getattr(body, "__func__", body), "__code__", None)
    if code is None:
        return False
    steps = list(dis.get_instructions(code))
    ops = [step.opname for step in steps]
    first = next((step.argval for step in steps if step.opname.startswith("LOAD")), None)
    return (
        first == "NotImplementedError"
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


def _refuse_unfilled_names(tool) -> None:
    """LangChain gives a function with *args or **kwargs fields of those names,
    and so does not fill in the default of any field named so: left out, and
    given its default, it would be two actions. A tool that does take *args or
    **kwargs under that name stays as it is."""
    taken = {(one.name, one.kind) for one in signature(_body(tool)).parameters.values()}
    for name, field in get_fields(tool.args_schema).items():
        kind = {"args": Parameter.VAR_POSITIONAL, "kwargs": Parameter.VAR_KEYWORD}.get(name)
        needed = field.is_required() if hasattr(field, "is_required") else field.required  # pydantic v1
        if kind is not None and not needed and (name, kind) not in taken:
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


def gate_tool(tool, client: Client, *, intent_spec_hash: str,
              scope: str, run_id: str) -> StructuredTool:
    """Wrap a LangChain tool so every invocation is gated.

    Each invocation declares under its OWN, FRESH intent: the episode seed
    is the derived idempotency key plus a fresh per-invocation nonce.
    Same-key retries are same-key/fresh-episode (section 2.7) -- a REUSED
    seed is refused by the gate, which takes one declaration per intent id
    (section 2.2); before that rule it made the verifier refute the whole
    feed (found live, 2026-08-18). The fresh seed also scopes the client's 500-edge
    feed consult to this invocation's own records, never another call's.

    The tool is handed the arguments that were checked and keyed, and its
    schema is not applied to them again.

    Raises TypeError at once for a tool that is gated already, one whose
    args_schema is not a pydantic model class, one that has no sync body or one
    that only raises NotImplementedError, one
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

    def gated(*args, **kwargs):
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
        res = client.declare(Request(
            episode_seed=key + "-" + uuid.uuid4().hex,  # fresh intent per invocation, never a reused id
            idempotency_key=key,
            intent_spec_hash=intent_spec_hash,
            idempotency_scope=scope,
        ))
        require_fresh_proceed(res)
        return _run_checked(tool, kwargs)

    return _GatedTool.from_function(
        func=gated,
        name=tool.name,
        description=tool.description or ("gated: %s" % tool.name),
        args_schema=tool.args_schema,
    )
