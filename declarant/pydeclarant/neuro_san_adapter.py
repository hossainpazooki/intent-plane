"""The neuro-san adapter (CONTRACT.md section 2.7, "Coded tools of neuro-san"; claim 16).

`gate_coded_tool` makes, from a LangChain tool, a class for a neuro-san network to name as a
tool's `class`. Each call asks the gate by way of `gate_tool`, with the arguments that hold
after the network has fixed its own, and under the caller's operation id.

Optional: it imports neuro_san's public interface, and its tests skip visibly without that.
"""

from __future__ import annotations

from langchain_core.tools import BaseTool
from neuro_san.interfaces.coded_tool import CodedTool
from pydantic import ValidationError
from pydantic.v1 import ValidationError as ValidationErrorV1

from langchain_adapter import _as_a_call, _copied, gate_tool, get_fields

# neuro-san fills these in where a call leaves them out, with another number after a
# restart. This list refuses a tool; which arguments are the tool's, its schema says.
_FILLED_IN = ("origin", "origin_str")


def _names(tool) -> set:
    """The names under which a call can give the tool's arguments: those of the schema's
    fields and all their aliases."""
    names = set()
    for name, field in get_fields(tool.args_schema).items():
        for alias in (name, field.alias, getattr(field, "validation_alias", None)):
            names |= {getattr(one, "path", [one])[0] for one in getattr(alias, "choices", [alias])}
    return names - {None}


def _run_of(sly_data) -> str:
    """The caller's operation id, which stands in the key. The error goes to the
    model, and does not repeat what was sent."""
    found = (sly_data or {}).get("operation_id")
    if not isinstance(found, str) or not found.strip() or not found.isprintable() or ":" in found:
        raise ValueError(
            "nothing was declared and nothing ran: the caller has to send with the request, in sly_data, an "
            "operation_id that is a text of printable characters, not blank and without a colon")
    return found


def gate_coded_tool(tool, client, **options) -> type:
    """Make a class that a neuro-san network can name as a tool's `class`, so that every
    call of it is gated.

    `tool`, `client` and `options` are those of `gate_tool`, without `run_id`: the run is
    the `operation_id` that the caller sends in `sly_data`. The same id with the same
    arguments is one action, so a call that neuro-san repeats after a model's failure is
    refused. Without an id nothing is declared and nothing runs.

    The tool gets the arguments that its schema has a field for, by name or alias. Others
    are dropped without a word, a misspelt one of the network's included.

    Raises at once what `gate_tool` raises at wrapping, and TypeError for `run_id`, for what
    is no LangChain tool, a coded tool included, for an argument named `origin` or
    `origin_str`, and for a subclass that has an `async_invoke` or `invoke` of its own.
    Section 2.7 lists what this does not hold off.
    """
    if "run_id" in options:
        raise TypeError("gate_coded_tool takes no run_id: the run is the operation_id that the caller sends in "
                        "sly_data, and one that is fixed here would make equal calls of two requests one action")
    if not isinstance(tool, BaseTool):
        raise TypeError("gate_coded_tool takes the action as a LangChain tool, and not %r" % (tool,))
    gate_tool(tool, client, run_id="", **options)  # what it refuses is refused here, and not at the first call
    names = _names(tool)
    for name in _FILLED_IN:
        if name in names:
            raise TypeError("cannot gate tool %r: neuro-san fills in an argument named %r itself, and anew after a "
                            "restart, so one action could run twice -- rename it" % (tool.name, name))

    class GatedCodedTool(CodedTool):
        def __init_subclass__(cls, **kwargs):
            super().__init_subclass__(**kwargs)
            for name in ("async_invoke", "invoke"):
                if getattr(cls, name) is not getattr(GatedCodedTool, name):
                    raise TypeError("%s has an %s of its own, which would go round the gate of tool %r"
                                    % (cls.__name__, name, tool.name))

        async def async_invoke(self, args, sly_data):
            try:
                gated = gate_tool(tool, client, run_id=_run_of(sly_data), **options)
                # Copied, since the calls of one request share what the network fixes.
                call = _copied({name: args[name] for name in names if name in args})
                return await gated.ainvoke(_as_a_call(tool, call))
            except NotImplementedError as why:
                # neuro-san takes this error for "there is no async_invoke" and calls `invoke`.
                raise RuntimeError("tool %r raised NotImplementedError, and is not run in another way" % tool.name) from why
            except (ValidationError, ValidationErrorV1) as why:
                # Its text quotes the values, and the model may not know what the network fixed. A
                # place that is no argument's name can be a key of the action's own data.
                places = [((*one["loc"], None)[0], one["type"]) for one in why.errors()]
                wrong = ["%s (%s)" % (place if place in names else "the call", kind) for place, kind in places]
                raise ValueError("ValidationError in tool %r: %s" % (tool.name, ", ".join(wrong))) from None

        def invoke(self, args, sly_data):
            raise RuntimeError("tool %r runs by async_invoke alone" % tool.name)

    return GatedCodedTool
