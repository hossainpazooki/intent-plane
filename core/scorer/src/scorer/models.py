"""Wire models for POST /ml/evaluate (CONTRACT.md §2.4).

The Go gate marshals EvalRequest; unknown fields are IGNORED for forward
compatibility. The tri-state result is the closed string set PASS | FAIL |
UNEVALUABLE. basis is observability only — free text that must never reach the
gate's audit log, durable feed, or any hash. action_given is the one word more
that does reach them, for an approved call: whether the action's bytes were passed to the
rule code that answered (§2.3).
"""

from typing import Any, Literal

from pydantic import BaseModel, ConfigDict


class EvalRequest(BaseModel):
    model_config = ConfigDict(extra="ignore")

    intent_id: str
    criterion: str
    threshold: float
    phase: str
    volatility: str
    # Opaque passthroughs (CONTRACT.md §2.4): present once Stage A lands; verification
    # failure with a configured resolver => UNEVALUABLE.
    rule_artifact_hash: str | None = None
    intent_spec_hash: str | None = None
    # Under it the caller handed the action's bytes over, for rule code that reads them. Of
    # any type, since a source that does not read them ignores it, whatever it is.
    action_digest: Any = None


class EvalResponse(BaseModel):
    result: Literal["PASS", "FAIL", "UNEVALUABLE"]
    basis: str | None = None
    action_given: Literal["yes", "no"] | None = None  # left out where no rule code answered
