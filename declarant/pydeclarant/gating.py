"""Framework-neutral refusal core shared by the pydeclarant adapters
(CONTRACT.md section 2.7). It is shared by section 5.4 claims 16 (the
LangChain adapter) and 18 (the reporting adapter), so a change here moves
BOTH claims. Stdlib-only: no adapter's framework dependency
(langchain_core, ...) may ever appear here.
"""

from __future__ import annotations

import dataclasses
import functools
import inspect
import typing

from client import NotTaken
from declare import PROCEED


# Adapter-level refusal (CONTRACT.md section 2.7, framework-adapter
# paragraph): a Proceed read back from the 500-edge feed consult. The action
# was authorized; whether it ran is not known from here, and this call did not
# run it. Layered on top of declare.py's closed class table, not part of it.
ALREADY_ACHIEVED = "ALREADY_ACHIEVED"

# Adapter-level refusal: the caller of this call, or of a gated call around it, has
# left, so nothing begins any more. The terminal says whether the gate had approved.
CALLER_LEFT = "CALLER_LEFT"

# Adapter-level refusal: what the rule code is to read could not be handed on to the scorer, so nothing
# was declared. The reason names the kind of the error, whose text could hold them.
NOT_HANDED_OVER = "NOT_HANDED_OVER"

# Adapter-level refusal: after the gate's approval the arguments were no longer the ones that
# were keyed, since the calling program changed an object of its own. The action did not begin.
ARGUMENTS_CHANGED = "ARGUMENTS_CHANGED"


class IntentRefused(Exception):
    """The gate did not authorize this invocation. Carries the classified
    outcome and the same-key retry position (section 2.7 table) so callers
    can distinguish "retry permitted" from "never with intent to execute"
    mechanically, not by parsing prose."""

    def __init__(self, class_: str, terminal: str, reason: str,
                 same_key_retry_safe: bool, retry_guidance: str):
        self.class_ = class_
        self.terminal = terminal
        self.reason = reason
        self.same_key_retry_safe = same_key_retry_safe
        self.retry_guidance = retry_guidance
        super().__init__(
            "intent refused: class=%s terminal=%s reason=%s retry_safe=%s -- %s"
            % (class_, terminal, reason, same_key_retry_safe, retry_guidance)
        )


# Caller guidance per class (section 2.7 retry column, prose layered on top
# of the same_key_retry_safe position the exception also carries).
RETRY_GUIDANCE = {
    "SHADOW_RECORDED": "recorded, NOT authorized; promotion to enforce is a new attestation",
    "POLICY_DENIED": "criteria bound and failed; retry permitted after facts change",
    "SDK_BUG": "declaration defect; fix the caller, never auto-retry",
    "SPEC_UNATTESTED": "retry after the spec is attested",
    "SPEC_DEFECT": "route to the spec owner; never retry unchanged",
    "HUMAN_JUDGMENT": "a human must resolve the entry via a new attestation",
    "UNEVALUABLE": "backoff retry; never treat as pass",
    "REVOKED": "only after a fresh attestation",
    "FACT_DRIFT": "retry permitted; the key was not reserved",
    "ALREADY_RESERVED": "NEVER retry with intent to execute; reconcile from the feed by key",
    ALREADY_ACHIEVED: "the gate authorized this action, but its answer did not come back with this call, so this call did not execute it -- establish from your own records whether the action ran, never re-execute on this refusal",
    CALLER_LEFT: "the caller has left, so the action did not begin; with the terminal ACHIEVED its key is spent all the same",
    ARGUMENTS_CHANGED: "the arguments were changed while the gate was asked, so the action did not begin; its key is spent",
    NOT_HANDED_OVER: "the text for the rule code was not taken by the scorer, so nothing was declared and the key is free; retry permitted",
    "INDETERMINATE": "no terminal observed and the feed decided nothing; investigate before retry",
    "UNKNOWN": "outside the closed vocabulary; surface, no auto-retry",
}


def only_begins(function) -> bool:
    """Whether calling it runs nothing yet: an async function or a generator, also behind a `partial` or
    as an object's `__call__`."""
    while isinstance(function, functools.partial):
        function = function.func
    return any(test(f) for f in (function, getattr(type(function), "__call__", None))
               for test in (inspect.iscoroutinefunction, inspect.isasyncgenfunction, inspect.isgeneratorfunction))


def refuse_a_hand_over_that_is_none(hand_over) -> None:
    if not callable(hand_over) or only_begins(hand_over):
        raise TypeError("hand_over is a function of the name and the text, and neither an async one nor a generator: nobody would await it")


def refuse_what_has_not_run(function: str, answer) -> None:
    """For a plain function around an async one or a generator: it has done nothing yet, or not all."""
    if inspect.isawaitable(answer) or inspect.isgenerator(answer) or inspect.isasyncgen(answer):
        try:
            getattr(answer, "close", lambda: None)()
        except Exception:  # an error of its own cleaning up, which must not stand in place of this one
            pass
        raise TypeError("%s gave back something that may not have run yet, and nobody waits for it" % function)


def hand_on(hand_over, name: str, text: bytes) -> None:
    """Hands a text on before its declaration, or refuses the call (section 2.7)."""
    try:
        refuse_what_has_not_run("hand_over", hand_over(name, text))
    except Exception as why:
        reason = type(why).__name__ + (" %d" % why.status if isinstance(why, NotTaken) else "")
        raise IntentRefused(NOT_HANDED_OVER, "", reason, True, RETRY_GUIDANCE[NOT_HANDED_OVER]) from None  # a traceback would print its text


def require_fresh_proceed(res) -> None:
    """Return normally iff `res` is a FRESH SYNCHRONOUS authorization to
    execute; otherwise raise IntentRefused. Execution requires a Proceed
    that arrived on THIS call's own synchronous response (HTTP 200 with a
    decoded terminal). A Proceed read back from the 500-edge feed consult
    says that the action was authorized, not that it ran: the answer was
    lost on its way to the call that asked, and that call executed nothing.
    Executing on a record read back could run one action twice."""
    if res.class_ == PROCEED:
        if res.http_status == 200 and res.terminal is not None:
            # A fresh synchronous authorization: execute, once.
            return
        # Read back from the feed: authorized, and not executed by this call.
        raise IntentRefused(
            ALREADY_ACHIEVED, "ACHIEVED", "",
            False, RETRY_GUIDANCE[ALREADY_ACHIEVED],
        )
    terminal = res.terminal or {}
    raise IntentRefused(
        res.class_,
        terminal.get("terminal", ""),
        terminal.get("reason", ""),
        res.same_key_retry_safe,
        RETRY_GUIDANCE.get(res.class_, RETRY_GUIDANCE["UNKNOWN"]),
    )


# --- for a framework adapter: a default that may be new each time ---

# The default factories that give the same value on every call.
PLAIN_FACTORIES = (list, dict, set, tuple, frozenset)


def _of(given, *names):
    """What the caller gave under one of `names`; None where that cannot be
    followed, two of them given at once included."""
    if not isinstance(given, dict):
        return None
    under = {name for name in names if isinstance(name, (str, int)) and name in given}
    return given[under.pop()] if len(under) == 1 else None


def _made_from(default, value) -> bool:
    """Whether a left-out field's value was made from its default, as a model is
    from `{}` where pydantic validates defaults. A default that is handed over
    as it stands is the same each time, a ready-made model too."""
    try:
        return type(value) is not type(default) or bool(value != default)
    except Exception:
        return True  # a type that does not compare: look into it


def _annotated_factory(kind, name):
    """The default_factory in the annotation of a dataclass's field, which
    pydantic obeys and the dataclass does not know; None where there is none or
    the annotations cannot be read."""
    try:
        hint = typing.get_type_hints(kind, include_extras=True)[name]
    except Exception:
        return None
    found = [getattr(mark, "default_factory", None) for mark in getattr(hint, "__metadata__", ())]
    return next((factory for factory in reversed(found) if factory is not None), None)


def fresh_default_left_out(value, given=None, path=""):
    """The first field, nested ones included, that the caller left out and
    whose default_factory may give another value on the next call; None when
    there is none. `value` is a parsed pydantic model, v1 or v2, read by its
    own attributes so that this module imports no pydantic; `given` is the raw
    input it was parsed from. A dataclass does not say what it was given, so
    that is read there, and one whose raw input cannot be followed counts as
    left out. A model made from a left-out field's default is looked into as if
    that default had been given. No factory is judged by calling it. Beside those,
    a list, a tuple, a set and a dict are looked into, and a container of another
    kind is not."""
    kind = type(value)
    fields = getattr(kind, "model_fields", None)
    if fields is None:
        fields = getattr(kind, "__fields__", None)  # pydantic v1
    if isinstance(fields, dict):
        given = vars(given) if type(given) is kind else given  # handed over ready made
        named = getattr(value, "model_fields_set", None)
        if named is None:
            named = value.__fields_set__  # pydantic v1
        for name, field in fields.items():
            if name in named:
                found = fresh_default_left_out(getattr(value, name), _of(
                    given, name, getattr(field, "validation_alias", None), field.alias), path + name + ".")
                if found:
                    return found
                continue
            if field.default_factory is not None and field.default_factory not in PLAIN_FACTORIES:
                return path + name
            if _made_from(field.default, getattr(value, name)):
                found = fresh_default_left_out(getattr(value, name), field.default, path + name + ".")
                if found:
                    return found
        return None
    if dataclasses.is_dataclass(value):
        ready = type(given) is type(value)  # handed over ready made: all of it is given
        parts = []
        for part in dataclasses.fields(value):
            if ready or (isinstance(given, dict) and part.name in given):
                raw = getattr(given, part.name, None) if ready else given[part.name]
                parts.append((getattr(value, part.name, None), raw, path + part.name + "."))
                continue
            factory = getattr(part.default, "default_factory", None)  # pydantic's own Field()
            if part.default_factory is not dataclasses.MISSING:
                factory = part.default_factory
            elif part.default is dataclasses.MISSING:
                factory = _annotated_factory(kind, part.name)
            if factory is not None and factory not in PLAIN_FACTORIES:
                return path + part.name
            if getattr(value, part.name, None) is not part.default:
                # Given in a way that cannot be followed, by an alias for one.
                parts.append((getattr(value, part.name, None), None, path + part.name + "."))
    elif isinstance(value, dict):
        parts = [(item, _of(given, key, str(key)), path) for key, item in value.items()]
    elif isinstance(value, (list, tuple, set, frozenset)):
        raws = given if isinstance(given, (list, tuple)) and len(given) == len(value) else [None] * len(value)
        parts = [(item, raw, path) for item, raw in zip(value, raws)]
    else:
        return None
    for item, raw, at in parts:
        found = fresh_default_left_out(item, raw, at)
        if found:
            return found
    return None
