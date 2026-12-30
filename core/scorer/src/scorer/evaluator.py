"""Criterion evaluation (CONTRACT.md §8).

fact >= threshold => PASS; fact < threshold => FAIL; fact None => UNEVALUABLE.
Deterministic given the same fact: fixed 2-decimal basis rendering, no
wallclock, no randomness.
"""

from .models import EvalRequest, EvalResponse


def decide(req: EvalRequest, fact: float | None) -> str:
    """The result alone. It writes no number out: a Decimal of a caller's, such as
    1e999999999, would be a text of a billion digits."""
    if fact is None:
        return "UNEVALUABLE"
    return "PASS" if fact >= req.threshold else "FAIL"


def evaluate(req: EvalRequest, fact: float | None) -> EvalResponse:
    result = decide(req, fact)
    if result == "UNEVALUABLE":
        return EvalResponse(result=result, basis=f"unknown criterion: {req.criterion}")
    sign = ">=" if result == "PASS" else "<"
    return EvalResponse(
        result=result, basis=f"{req.criterion}={fact:.2f} {sign} {req.threshold:.2f}"
    )
