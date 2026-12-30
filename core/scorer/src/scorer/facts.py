"""Fact sources (CONTRACT.md §8).

StaticFactSource is both the test double and the static configuration. A live
fact source is loaded at boot through SCORER_FACTS_MODULE (see __main__) and
receives the static map as its fallback, or None where SCORER_FACTS_JSON is not
set; the service itself ships none.
"""

from typing import Protocol


class FactSource(Protocol):
    def get(self, criterion: str, intent_id: str) -> float | None: ...


class ActionFactSource(Protocol):
    """Rule code that reads the action. `action` is the bytes that the caller handed over
    for the declaration, under its digest or its intent's id. Without them it is not asked, but for
    the criteria that it names in `without_action`: those are asked with None where the
    declaration carried no digest."""

    def get_for(self, criterion: str, intent_id: str, action: bytes | None) -> float | None: ...


def reads_the_action(source: object) -> bool:
    """Whether a source is asked with `get_for`. Refuses one with both methods: a scorer
    from before 2026-12-30 would ask `get`, and could pass a call whose bytes it never had."""
    old, new = (callable(getattr(source, name, None)) for name in ("get", "get_for"))
    if old == new:
        raise ValueError("a fact source has either get or get_for, and this one has %s" % ("both" if old else "neither"))
    return new


def asked_without_action(source: object) -> frozenset[str]:
    """The criteria that a source says need no action. Not a single text: `in` finds its parts."""
    names = getattr(source, "without_action", ())
    if not isinstance(names, (set, frozenset, list, tuple)) or not all(isinstance(n, str) for n in names):
        raise ValueError("without_action is a set, a list or a tuple of criteria's names, and not %r" % (names,))
    return frozenset(names)


class StaticFactSource:
    """Immutable criterion -> fact map; unknown criterion yields None."""

    def __init__(self, facts: dict[str, float]) -> None:
        self._facts = dict(facts)

    def get(self, criterion: str, intent_id: str) -> float | None:
        return self._facts.get(criterion)
