"""Service fail-closed matrix (CONTRACT.md §2.4) via TestClient — no network.

Every row for a well-formed request answers 200 with UNEVALUABLE; non-2xx is
reserved for malformed requests. An outage or bug may only ever make the gate
refuse — never grant.
"""

import pytest
from fastapi.testclient import TestClient

from scorer.app import create_app
from scorer.facts import StaticFactSource
from scorer.models import EvalResponse
from scorer.resolver import NullResolver


def body(**over) -> dict:
    b = {
        "intent_id": "itx-test-0001",
        "criterion": "alpha",
        "threshold": 100.0,
        "phase": "declaration",
        "volatility": "stable",
    }
    b.update(over)
    return b


def client(facts=None, resolver=None) -> TestClient:
    src = StaticFactSource({"alpha": 250.0}) if facts is None else facts
    return TestClient(create_app(facts=src, resolver=resolver))


class RaisingFacts:
    """FactSource whose get() raises — the 'evaluator raises' matrix row."""

    def get(self, criterion: str, intent_id: str):
        raise RuntimeError("boom")


class NoneFacts:
    """FactSource that knows nothing — the 'no fact' matrix row."""

    def get(self, criterion: str, intent_id: str):
        return None


class FalseResolver:
    """ArtifactResolver whose verify always fails — the 'verify fails' row."""

    def verify(self, rule_artifact_hash, intent_spec_hash) -> bool:
        return False


class TrueResolver:
    """ArtifactResolver whose verify succeeds — scoring then proceeds."""

    def verify(self, rule_artifact_hash, intent_spec_hash) -> bool:
        return True


def test_healthz():
    r = client().get("/healthz")
    assert r.status_code == 200
    assert r.text == "ok"


def test_happy_path_pass():
    r = client().post("/ml/evaluate", json=body())
    assert r.status_code == 200
    assert r.json() == {"result": "PASS", "basis": "alpha=250.00 >= 100.00", "action_given": "no"}


def test_unknown_criterion_is_200_unevaluable():
    r = client().post("/ml/evaluate", json=body(criterion="nonexistent"))
    assert r.status_code == 200
    assert r.json() == {"result": "UNEVALUABLE", "basis": "unknown criterion: nonexistent"}


def test_fact_source_without_fact_is_200_unevaluable():
    r = client(facts=NoneFacts()).post("/ml/evaluate", json=body())
    assert r.status_code == 200
    assert r.json()["result"] == "UNEVALUABLE"


def test_evaluator_exception_is_200_unevaluable():
    r = client(facts=RaisingFacts()).post("/ml/evaluate", json=body())
    assert r.status_code == 200
    assert r.json()["result"] == "UNEVALUABLE"


def test_resolver_verify_failure_is_200_unevaluable():
    r = client(resolver=FalseResolver()).post(
        "/ml/evaluate",
        json=body(rule_artifact_hash="rh-1", intent_spec_hash="sh-1"),
    )
    assert r.status_code == 200
    assert r.json()["result"] == "UNEVALUABLE"


def test_resolver_verify_success_scores_from_facts():
    r = client(resolver=TrueResolver()).post(
        "/ml/evaluate",
        json=body(rule_artifact_hash="rh-1", intent_spec_hash="sh-1"),
    )
    assert r.status_code == 200
    assert r.json()["result"] == "PASS"


def test_null_resolver_skips_with_visible_basis_note():
    # Hashes present but no real resolver on this host: skip verification,
    # RECORD the skip (implemented-vs-planned stays visible in basis).
    r = client(resolver=NullResolver()).post(
        "/ml/evaluate",
        json=body(rule_artifact_hash="rh-1", intent_spec_hash="sh-1"),
    )
    assert r.status_code == 200
    got = r.json()
    assert got["result"] == "PASS"
    assert got["basis"].startswith("resolver=null: verification skipped; ")


def test_hashes_absent_means_no_resolver_involvement():
    r = client(resolver=FalseResolver()).post("/ml/evaluate", json=body())
    assert r.status_code == 200
    assert r.json()["result"] == "PASS"  # FalseResolver never consulted


def test_malformed_request_is_4xx():
    r = client().post("/ml/evaluate", json={"criterion": "alpha"})
    assert r.status_code in (400, 422)


def test_non_json_body_is_4xx():
    r = client().post(
        "/ml/evaluate",
        content=b"not json",
        headers={"Content-Type": "application/json"},
    )
    assert r.status_code in (400, 422)


def test_unknown_request_fields_are_ignored():
    # Forward compatibility (CONTRACT.md §2.4): unknown fields must not fail the request.
    r = client().post("/ml/evaluate", json=body(some_future_field="x"))
    assert r.status_code == 200
    assert r.json()["result"] == "PASS"


def test_basis_absent_key_when_none():
    # If basis is ever None it must be OMITTED, not serialized as null.
    r = client().post("/ml/evaluate", json=body())
    assert "basis" not in r.json() or r.json()["basis"] is not None


def test_default_facts_are_empty_fail_closed() -> None:
    """A scorer booted with no facts knows nothing: every criterion is
    UNEVALUABLE. Facts are the deployment's own, injected via
    SCORER_FACTS_JSON — never baked into core."""
    from fastapi.testclient import TestClient

    app = create_app()  # no facts argument
    client = TestClient(app)
    resp = client.post("/ml/evaluate", json=body())
    assert resp.status_code == 200
    assert resp.json()["result"] == "UNEVALUABLE"


# --- SCORER_VERIFY_HASHES (CONTRACT.md §2.4 / §8, 2026-11-03) -------------------


class RecordingResolver:
    """ArtifactResolver that records what it was handed and verifies everything."""

    def __init__(self):
        self.calls = []

    def verify(self, rule_artifact_hash, intent_spec_hash) -> bool:
        self.calls.append((rule_artifact_hash, intent_spec_hash))
        return True


class CountingFacts:
    def __init__(self):
        self.calls = 0

    def get(self, criterion: str, intent_id: str):
        self.calls += 1
        return 250.0


RULE_HASH = "aa" * 32
SPEC_HASH = "bb" * 32


def test_rule_mode_hands_the_resolver_only_the_rule_hash():
    res = RecordingResolver()
    c = TestClient(create_app(facts=StaticFactSource({"alpha": 250.0}), resolver=res, verify_hashes="rule"))
    r = c.post("/ml/evaluate", json=body(rule_artifact_hash=RULE_HASH, intent_spec_hash=SPEC_HASH))
    assert r.json() == {"result": "PASS", "basis": "alpha=250.00 >= 100.00", "action_given": "no"}
    assert res.calls == [(RULE_HASH, None)]


def test_rule_mode_without_a_rule_hash_is_unbound_and_scores():
    res = RecordingResolver()
    c = TestClient(create_app(facts=StaticFactSource({"alpha": 250.0}), resolver=res, verify_hashes="rule"))
    r = c.post("/ml/evaluate", json=body(intent_spec_hash=SPEC_HASH))
    assert r.json() == {"result": "PASS", "basis": "rule-artifact: unbound; alpha=250.00 >= 100.00", "action_given": "no"}
    assert res.calls == []


def test_rule_mode_failed_verification_never_reaches_the_fact_source():
    facts = CountingFacts()
    c = TestClient(create_app(facts=facts, resolver=FalseResolver(), verify_hashes="rule"))
    r = c.post("/ml/evaluate", json=body(rule_artifact_hash=RULE_HASH))
    assert r.json() == {"result": "UNEVALUABLE", "basis": "artifact verification failed"}
    assert facts.calls == 0


def test_all_mode_is_the_default_and_hands_over_both_hashes():
    res = RecordingResolver()
    c = TestClient(create_app(facts=StaticFactSource({"alpha": 250.0}), resolver=res))
    c.post("/ml/evaluate", json=body(rule_artifact_hash=RULE_HASH, intent_spec_hash=SPEC_HASH))
    assert res.calls == [(RULE_HASH, SPEC_HASH)]


def test_the_answers_word_is_yes_or_no():
    for word in ("yes", "no", None):
        assert EvalResponse(result="PASS", action_given=word).action_given == word
    for word in ("unsaid", "forced", "YES", ""):
        with pytest.raises(ValueError):
            EvalResponse(result="PASS", action_given=word)


def test_unknown_verify_mode_refuses_to_build_the_app():
    with pytest.raises(ValueError):
        create_app(verify_hashes="some")
