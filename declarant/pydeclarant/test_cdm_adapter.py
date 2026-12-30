"""Tests for the CDM bridge (CONTRACT.md section 2.7, "CDM bridge"). Two
lanes: the pure lane (dict in, dict out; nothing skips) and the
CDM-VALIDATED lane, which imports finos.cdm as an ORACLE for the emitted
shape and skips VISIBLY where the package is absent or cannot construct a
WorkflowStep (the 2026-08-21 learning). A skipped oracle is never a green one.
"""

from __future__ import annotations

import copy
import json
import pathlib
import re
import traceback

import pytest

from cdm_adapter import (
    ACTION_FOR_CDM,
    CDM_ACTION_FOR,
    CDM_VERSION,
    identity_from_workflow_step,
    workflow_step_for,
)
from reporting_adapter import ACTION_TYPES, ReportIdentity, ReportUnkeyable, gate_batch, report_key

LEI = "5493001KJTIIGC8Y1R12"
UTI = "1030E2F8BB0C4D6A8B9F1E2D3C4B5A69"
RULES = "ESMA-EMIR-REFIT-VR-1.4.0"
SCOPE, RUN_ID = "per-actor", "run-cdm-1"
TS = "2026-08-21T09:00:00Z"


def _step(action="New", uti=UTI, event_ref="evt-1", prior_ref="", where="businessEvent"):
    trade_state = {"trade": {"tradeIdentifier": [
        {"identifierType": "UniqueTransactionIdentifier", "assignedIdentifier": [{"identifier": uti}]}]}}
    step = {
        "action": action,
        "timestamp": [{"dateTime": TS, "qualification": "eventCreationDateTime"}],
        "eventIdentifier": [{"assignedIdentifier": [{"identifier": event_ref}]}],
    }
    if where == "businessEvent":
        step["businessEvent"] = {"intent": "CashFlow", "eventDate": "2026-08-21", "after": [trade_state]}
    else:
        step["proposedEvent"] = {"intent": "CashFlow", "eventDate": "2026-08-21",
                                 "instruction": [{"before": trade_state}]}
    if prior_ref:
        step["previousWorkflowStep"] = {"eventIdentifier": [{"assignedIdentifier": [{"identifier": prior_ref}]}]}
    return step


def test_version_and_default_mappings():
    assert CDM_VERSION == "7.1.0"
    assert ACTION_FOR_CDM == {"New": "NEWT", "Correct": "CORR", "Cancel": "EROR"}
    assert CDM_ACTION_FOR == {"NEWT": "New", "MODI": "New", "REVI": "New", "TERM": "New", "VALU": "New",
                              "COLU": "New", "POSC": "New", "MARU": "New", "CORR": "Correct", "EROR": "Cancel"}


def test_identity_from_new_step_is_a_newt_keyed_on_the_uti():
    ident = identity_from_workflow_step(_step(), reporting_entity=LEI, rule_set=RULES)
    assert ident == ReportIdentity(reporting_entity=LEI, uti=UTI, action_type="NEWT", rule_set=RULES)


def test_identity_from_correct_step_carries_event_and_prior_refs():
    ident = identity_from_workflow_step(_step(action="Correct", prior_ref="evt-0"), reporting_entity=LEI, rule_set=RULES)
    assert ident.action_type == "CORR" and ident.event_ref == "evt-1" and ident.prior_ref == "evt-0"


def test_identity_from_cancel_step_is_an_eror_on_the_prior_ref():
    ident = identity_from_workflow_step(_step(action="Cancel", prior_ref="evt-0"), reporting_entity=LEI, rule_set=RULES)
    assert ident.action_type == "EROR" and ident.prior_ref == "evt-0" and ident.event_ref == ""


def test_explicit_action_type_overrides_the_default_mapping_and_keys_correctly():
    ident = identity_from_workflow_step(_step(action="New"), reporting_entity=LEI, rule_set=RULES, action_type="MODI")
    assert ident.action_type == "MODI" and ident.event_ref == "evt-1"
    report_key(ident, scope=SCOPE, run_id=RUN_ID)  # keyable: MODI keys on event_ref


def test_uti_is_found_on_the_proposed_event_path_too():
    ident = identity_from_workflow_step(_step(where="proposedEvent"), reporting_entity=LEI, rule_set=RULES)
    assert ident.uti == UTI


@pytest.mark.parametrize(
    "mutate,needle",
    [
        (lambda s: s["businessEvent"]["after"][0]["trade"].__setitem__("tradeIdentifier", []), "no UTI"),
        (lambda s: s["businessEvent"]["after"].append({"trade": {"tradeIdentifier": [
            {"identifierType": "UniqueTransactionIdentifier", "assignedIdentifier": [{"identifier": "OTHER"}]}]}}), "two different UTIs"),
        (lambda s: s.__setitem__("action", "Amend"), "unknown CDM action"),
        (lambda s: s.__setitem__("eventIdentifier", []), "no eventIdentifier"),
    ],
)
def test_unreadable_steps_are_unkeyable(mutate, needle):
    step = _step()
    mutate(step)
    with pytest.raises(ReportUnkeyable) as exc:
        identity_from_workflow_step(step, reporting_entity=LEI, rule_set=RULES)
    assert needle in str(exc.value)


def test_cancel_with_no_previous_workflow_step_is_unkeyable_at_the_bridge():
    # action="Cancel" defaults to EROR, which keys on prior_ref; no
    # previousWorkflowStep means the bridge cannot extract prior_ref, and
    # must refuse here rather than build an identity canonical_identity
    # would only refuse later.
    step = _step(action="Cancel")  # prior_ref="" (default)
    with pytest.raises(ReportUnkeyable) as exc:
        identity_from_workflow_step(step, reporting_entity=LEI, rule_set=RULES)
    assert "previousWorkflowStep" in str(exc.value)


def test_correct_with_no_previous_workflow_step_is_unkeyable_at_the_bridge():
    step = _step(action="Correct")  # prior_ref="" (default)
    with pytest.raises(ReportUnkeyable) as exc:
        identity_from_workflow_step(step, reporting_entity=LEI, rule_set=RULES)
    assert "previousWorkflowStep" in str(exc.value)


def test_valu_override_with_no_event_date_is_unkeyable_at_the_bridge():
    # action_type="VALU" overridden explicitly; the step's businessEvent
    # carries no eventDate, so the bridge cannot extract as_of.
    step = _step(action="New")
    del step["businessEvent"]["eventDate"]
    with pytest.raises(ReportUnkeyable) as exc:
        identity_from_workflow_step(step, reporting_entity=LEI, rule_set=RULES, action_type="VALU")
    assert "eventDate" in str(exc.value) and "carries none" in str(exc.value)


def test_bogus_explicit_action_type_is_unkeyable_at_the_bridge():
    step = _step(action="New")
    with pytest.raises(ReportUnkeyable) as exc:
        identity_from_workflow_step(step, reporting_entity=LEI, rule_set=RULES, action_type="BOGUS")
    assert "action_type" in str(exc.value) and "BOGUS" in str(exc.value)


def test_workflow_step_for_refuses_out_of_table_action_type():
    ident = ReportIdentity(reporting_entity=LEI, uti=UTI, action_type="BOGUS", rule_set=RULES)
    with pytest.raises(ReportUnkeyable) as exc:
        workflow_step_for(ident, step=_step(), key="k", outcome="ACHIEVED", timestamp_utc=TS)
    assert "BOGUS" in str(exc.value)


# --- the step that comes back ----------------------------------------------------------

_SHADOW = "HUMAN_JUDGMENT", "unevaluable:human-judgment:erasure-approval"


def _full(where):
    """A step with more in it than the bridge reads, an event that names every
    field an instruction can have, and a trade on the side where CDM has it."""
    step = _step(where=where, prior_ref="evt-0", uti={"@scheme": "http://x/uti", "@data": UTI})
    trade = step["businessEvent"]["after"][0] if where == "businessEvent" else step["proposedEvent"]["instruction"][0]["before"]
    trade["trade"].update(tradeDate={"value": "2026-08-20"}, party=[{"meta": {"globalKey": "p1"}}])
    instruction = [{"primitiveInstruction": {"quantityChange": {}}, "before": copy.deepcopy(trade)}]
    step[where].update(eventTime={"hourMinuteTime": "09:00"}, effectiveDate="2026-08-22", effectiveTime={}, corporateActionIntent="CashDividend",
                       packageInformation={"listId": {}}, instruction=instruction, meta={"globalKey": "e1"}, eventQualifier="Q")
    step.update(party=[{"partyId": []}], messageInformation={"messageId": {"@data": "m1"}}, meta={"globalKey": "s1"}, rejected=False,
                nextEvent={"eventDate": "2026-09-01"}, approval=[{"approved": True}], account=[{}], workflowState={"workflowStatus": "Pending"})
    return step


def _back(step, outcome="ACHIEVED", reason="", kind="NEWT"):
    ident = identity_from_workflow_step(step, reporting_entity=LEI, rule_set=RULES, action_type=kind)
    return workflow_step_for(ident, step=step, key="the-key", outcome=outcome, reason=reason, timestamp_utc=TS)


CARRIED = ["intent", "corporateActionIntent", "eventDate", "eventTime", "effectiveDate", "effectiveTime", "packageInformation", "instruction"]


def test_a_granted_proposal_comes_back_as_an_event_with_no_trade_after_it():
    # A copy of the trade before the event, written as the trade after it, would
    # say that a termination left the trade as it was.
    step = _full("proposedEvent")
    out = _back(step)
    assert out["businessEvent"] == {name: step["proposedEvent"][name] for name in CARRIED}
    assert "after" not in out["businessEvent"] and "proposedEvent" not in out and "rejected" not in out and "workflowState" not in out


def test_a_refused_proposal_comes_back_as_it_came():
    step = _full("proposedEvent")
    out = _back(step, *_SHADOW)
    assert out["proposedEvent"] == step["proposedEvent"] and "businessEvent" not in out


def test_a_granted_event_comes_back_as_it_came():
    step = _full("businessEvent")
    out = _back(step)
    assert out["businessEvent"] == step["businessEvent"] and "proposedEvent" not in out and "rejected" not in out


def test_a_refused_event_comes_back_as_a_proposal_and_its_trade_is_not_moved():
    step = _full("businessEvent")
    out = _back(step, *_SHADOW)
    assert out["proposedEvent"] == {name: step["businessEvent"][name] for name in CARRIED}
    assert "after" not in out["proposedEvent"] and "businessEvent" not in out


@pytest.mark.parametrize("where", ["businessEvent", "proposedEvent"])
@pytest.mark.parametrize("outcome", [("ACHIEVED", ""), _SHADOW], ids=["granted", "refused"])
def test_what_the_bridge_writes_itself(where, outcome):
    step = _full(where)
    out = _back(step, *outcome)
    assert out["previousWorkflowStep"] == step  # the step it answers, whole
    assert out["eventIdentifier"] == [{"issuer": {"@data": LEI}, "assignedIdentifier": [{"identifier": {"@data": "the-key"}}]}]
    assert out["timestamp"] == [{"dateTime": TS, "qualification": "eventCreationDateTime"}]
    own = {"action", "timestamp", "eventIdentifier", "previousWorkflowStep"}  # nothing else of the step that came is carried beside it
    if outcome[0] == "ACHIEVED":
        assert set(out) == own | {"businessEvent"}
    else:
        assert set(out) == own | {"proposedEvent", "rejected", "workflowState"}
        assert out["rejected"] is True
        assert out["workflowState"] == {"workflowStatus": "Rejected", "comment": "HUMAN_JUDGMENT:unevaluable:human-judgment:erasure-approval"}


def test_a_refusal_with_no_reason_is_the_class_alone():
    assert _back(_step(), "ALREADY_ACHIEVED")["workflowState"]["comment"] == "ALREADY_ACHIEVED"


@pytest.mark.parametrize("outcome", ["SHADOW_RECORDED", "POLICY_DENIED", "SDK_BUG", "SPEC_UNATTESTED", "SPEC_DEFECT", "HUMAN_JUDGMENT", "UNEVALUABLE",
                                     "REVOKED", "FACT_DRIFT", "ALREADY_RESERVED", "ALREADY_ACHIEVED", "INDETERMINATE", "UNKNOWN", "PROCEED", "achieved", ""])
def test_only_achieved_comes_back_as_a_business_event(outcome):
    reason = "r" * 5000
    for where in ("businessEvent", "proposedEvent"):
        out = _back(_step(where=where), outcome, reason)
        assert "businessEvent" not in out and out["rejected"] is True and out["workflowState"]["comment"] == outcome + ":" + reason


def test_a_step_with_two_events_is_refused_and_an_empty_one_is_none():
    # CDM allows one. Of two, the bridge could answer the one that it did not read.
    both = _step(where="proposedEvent")
    both["businessEvent"] = {"intent": "Other", "eventDate": "2020-01-01"}
    with pytest.raises(ReportUnkeyable, match="both"):
        _back(both)
    for where in ("businessEvent", "proposedEvent"):  # CDM's third kind, an event of a position
        three = _step(where=where)
        three["counterpartyPositionBusinessEvent"] = {"eventDate": "2020-01-01"}
        with pytest.raises(ReportUnkeyable, match="both"):
            _back(three)
    for none in (None, {}):
        one = _step(where="proposedEvent")
        one["businessEvent"] = none
        assert _back(one)["businessEvent"]["instruction"] == one["proposedEvent"]["instruction"]
        one = _step()
        one["proposedEvent"] = none
        assert _back(one)["businessEvent"] == one["businessEvent"]


@pytest.mark.parametrize("kind,action", sorted(CDM_ACTION_FOR.items()))
def test_the_action_is_the_report_types(kind, action):
    assert _back(_step(prior_ref="evt-0"), kind=kind)["action"] == action


@pytest.mark.parametrize("where", ["businessEvent", "proposedEvent"])
@pytest.mark.parametrize("outcome", [("ACHIEVED", ""), _SHADOW], ids=["granted", "refused"])
def test_nothing_that_comes_back_is_shared_with_what_came_in(where, outcome):
    step = _full(where)
    before = copy.deepcopy(step)
    out = _back(step, *outcome)
    kept = copy.deepcopy(out)
    step[where]["instruction"][0]["primitiveInstruction"]["quantityChange"]["changed"] = 1
    assert out == kept
    next(out[name] for name in ("businessEvent", "proposedEvent") if name in out)["instruction"][0]["before"]["changed"] = 1
    assert out["previousWorkflowStep"] == before


# The facts of CDM's own model files, made by scripts/cdm_types.py.
MODEL = json.loads((pathlib.Path(__file__).parent.parent / "testdata" / "cdm-types.json").read_text(encoding="utf-8"))
COPIED = {"businessEvent", "proposedEvent", "previousWorkflowStep"}  # as complete as what came in


def _fields(kind):
    of = MODEL["types"][kind]
    return {**(_fields(of["extends"]) if of["extends"] else {}), **of["fields"]}


def _meets(kind, value, where):
    """Holds what the bridge wrote to the model: no field that the type lacks,
    each as often as it may be there, each of its kind."""
    fields = _fields(kind)
    assert isinstance(value, dict) and set(value) <= set(fields), "%s: %s" % (where, sorted(set(value) - set(fields)))
    for name, field in fields.items():
        given = value.get(name)
        if field["most"] == 1:
            found = [] if given is None else [given]
        else:
            found = given or []
            assert isinstance(found, list), "%s.%s is no list" % (where, name)
        assert field["least"] <= len(found), "%s.%s is missing" % (where, name)
        for one in found:
            if name in COPIED:
                continue
            if field["scheme"]:
                assert set(one) <= {"@data", "@scheme"}, "%s.%s" % (where, name)
                one = one["@data"]
            if field["type"] in MODEL["types"]:
                _meets(field["type"], one, "%s.%s" % (where, name))
            elif field["type"] in MODEL["enums"]:
                assert one in MODEL["enums"][field["type"]], "%s.%s is %r" % (where, name, one)
            elif field["type"] == "zonedDateTime":
                assert re.fullmatch(r"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]\d\d:\d\d)", one), "%s.%s" % (where, name)
            else:
                assert isinstance(one, {"string": str, "boolean": bool, "int": int}[field["type"]]) and one != "", "%s.%s is %r" % (where, name, one)


def test_the_table_is_of_the_version_that_the_bridge_reads():
    assert MODEL["tag"] == CDM_VERSION
    assert CARRIED == list(MODEL["types"]["EventInstruction"]["fields"]) and MODEL["types"]["BusinessEvent"]["extends"] == "EventInstruction"


@pytest.mark.parametrize("where", ["businessEvent", "proposedEvent"])
@pytest.mark.parametrize("outcome", [("ACHIEVED", ""), _SHADOW], ids=["granted", "refused"])
@pytest.mark.parametrize("make", [_step, _full], ids=["little", "much"])
def test_what_the_bridge_writes_itself_meets_the_model(where, outcome, make):
    out = _back(make(where=where), *outcome)
    _meets("WorkflowStep", out, "step")
    # Four of the model's conditions, which no count shows.
    for one in out["eventIdentifier"]:
        assert ("issuer" in one) + ("issuerReference" in one) == 1  # Identifier, IssuerChoice
    event = "businessEvent" in out
    assert event + ("proposedEvent" in out) + ("counterpartyPositionBusinessEvent" in out) == 1  # WorkflowStep, the choice of event
    assert "nextEvent" not in out and (event if "rejected" not in out else not event)  # WorkflowStepStatus
    if event:
        assert out["businessEvent"]["eventDate"]  # BusinessEvent, EventDate
    assert set(out["businessEvent" if event else "proposedEvent"]) <= set(_fields("BusinessEvent" if event else "EventInstruction")) | {"meta", "eventQualifier"}


@pytest.mark.parametrize("spoiled,needle", [
    (lambda s: s.__setitem__("messageId", "x"), "messageId"),
    (lambda s: s.pop("timestamp"), "timestamp is missing"),
    (lambda s: s["eventIdentifier"][0].pop("assignedIdentifier"), "assignedIdentifier is missing"),
    (lambda s: s["eventIdentifier"][0]["assignedIdentifier"][0].__setitem__("identifier", {"value": "k"}), "identifier"),
    (lambda s: s.__setitem__("action", "Amend"), "action is"),
    (lambda s: s["timestamp"][0].__setitem__("dateTime", "2026-08-21"), "dateTime"),
    (lambda s: s["workflowState"].pop("workflowStatus"), "workflowStatus is missing"),
    (lambda s: s.__setitem__("rejected", "true"), "rejected is"),
])
def test_the_check_against_the_model_sees_a_spoiled_step(spoiled, needle):
    out = _back(_step(), *_SHADOW)
    spoiled(out)
    with pytest.raises(AssertionError, match=re.escape(needle)):
        _meets("WorkflowStep", out, "step")


@pytest.mark.parametrize("stamp", [None, 5, "", "2026-08-21", "2026-08-21T09:00:00", "2026-08-21 09:00:00Z", "2026-13-21T09:00:00Z", "2026-02-29T09:00:00Z", "now",
                                   "2026-08-21T09:00:00Z\n", "2026-08-21T09:00:00+0000", "2026-08-21T09:00:00+02", "20260821T090000Z", "2026-08-21t09:00:00z", "2026-08-21t09:00:00Z",
                                   "2026-08-21T24:00:00Z", "2026-08-21T23:59:60Z", "2026-08-21T09:00:00+20:00", "2026-08-21T09:00:00+18:01",
                                   "2026-08-21T09:00:00.1234567890Z", "2026-08-21T09:00:00.Z", "\u0662026-08-21T09:00:00Z"])
def test_a_time_with_no_zone_or_in_another_form_is_refused(stamp):
    ident = identity_from_workflow_step(_step(), reporting_entity=LEI, rule_set=RULES)
    with pytest.raises(ReportUnkeyable, match="timestamp_utc"):
        workflow_step_for(ident, step=_step(), key="k", outcome="ACHIEVED", timestamp_utc=stamp)


@pytest.mark.parametrize("stamp", [TS, "2026-08-21T09:00Z", "2026-08-21T09:00:00.123456Z", "2026-08-21T09:00:00.123456789Z", "2026-08-21T11:00:00+02:00", "2026-08-21T04:00:00-05:00",
                                   "2028-02-29T03:00:00-18:00"])
def test_a_time_with_a_zone_is_taken_as_it_is(stamp):
    ident = identity_from_workflow_step(_step(), reporting_entity=LEI, rule_set=RULES)
    assert workflow_step_for(ident, step=_step(), key="k", outcome="ACHIEVED", timestamp_utc=stamp)["timestamp"][0]["dateTime"] == stamp


def test_adapter_import_graph_is_stdlib_and_tree_local():
    src = (pathlib.Path(__file__).parent / "cdm_adapter.py").read_text(encoding="utf-8")
    allowed = {"__future__", "copy", "datetime", "json", "re", "uuid", "dataclasses", "typing", "client", "declare", "gating", "reporting_adapter"}
    for line in src.splitlines():
        s = line.strip()
        if s.startswith("import ") or s.startswith("from "):
            assert s.split()[1].split(".")[0] in allowed, "unexpected import: %s" % s


# --- the CDM-validated lane: finos.cdm as an ORACLE, skipping visibly -----------------


def _cdm_workflow_step_or_skip():
    pytest.importorskip(
        "finos.cdm",
        reason=(
            "finos-cdm not installed (test-time oracle only). NOTE: installing it does NOT "
            "make this lane run -- 7.1.0 cannot construct a WorkflowStep carrying an "
            "eventIdentifier, measured on BOTH Linux (3.12.3) and Windows (3.14.2) with "
            "byte-identical errors, so the guard below skips too."
        ),
    )
    import finos._bundle  # noqa: F401  bundle-first: direct leaf import hits a circular import
    from finos.cdm.event.workflow.WorkflowStep import WorkflowStep
    try:
        WorkflowStep.model_validate({"action": "New",
                                     "timestamp": [{"dateTime": TS, "qualification": "eventCreationDateTime"}],
                                     "eventIdentifier": [{"assignedIdentifier": [{"identifier": "probe"}]}]})
    except Exception as exc:  # noqa: BLE001
        pytest.skip("finos-cdm %s cannot construct a WorkflowStep with an eventIdentifier here: %r" % (CDM_VERSION, exc))
    return WorkflowStep


def test_emitted_achieved_step_validates_against_cdm():
    WorkflowStep = _cdm_workflow_step_or_skip()
    ws = WorkflowStep.model_validate(_back(_step(), kind="VALU"))
    ws.validate_model()


def test_emitted_refused_step_validates_against_cdm():
    WorkflowStep = _cdm_workflow_step_or_skip()
    ws = WorkflowStep.model_validate(_back(_step(action="Cancel", prior_ref="evt-0"), *_SHADOW, kind="EROR"))
    ws.validate_model()


# --- gate_cdm_event --------------------------------------------------------------------

from client import Client  # noqa: E402
from cdm_adapter import gate_cdm_event  # noqa: E402
from _gate_double import _Script, _serve  # noqa: E402

SPEC_HASH = "ab" * 32
ACHIEVED_BODY = {"terminal": "ACHIEVED", "reason": ""}


class _Counter:
    def __init__(self):
        self.n = 0

    def submit(self):
        self.n += 1
        return "ack"


def test_gate_cdm_event_submits_once_and_returns_an_achieved_step():
    c = _Counter()
    script = _Script([(200, ACHIEVED_BODY)], key_aware=True)
    server, url = _serve(script)
    try:
        out = gate_cdm_event(_step(), c.submit, Client(url), reporting_entity=LEI, rule_set=RULES,
                             intent_spec_hash=SPEC_HASH, scope=SCOPE, run_id=RUN_ID, timestamp_utc=TS)
        again = gate_cdm_event(_step(), c.submit, Client(url), reporting_entity=LEI, rule_set=RULES,
                               intent_spec_hash=SPEC_HASH, scope=SCOPE, run_id=RUN_ID, timestamp_utc=TS)
    finally:
        server.shutdown()
    assert c.n == 1
    assert "businessEvent" in out and "rejected" not in out
    assert again["rejected"] is True and again["workflowState"]["comment"].startswith("ALREADY_RESERVED:")
    assert out["eventIdentifier"] == again["eventIdentifier"]  # same key, two steps: the record of the refusal


SCHEME = "http://www.fpml.org/coding-scheme/external/unique-transaction-identifier"


@pytest.mark.parametrize("where", ["businessEvent", "proposedEvent"])
def test_one_trade_is_one_report_however_its_identifiers_are_written(where):
    # CDM's JSON writes an identifier as an object. The key held the text of that
    # Python dictionary, so each of these spellings submitted the report again.
    c = _Counter()
    script = _Script([(200, ACHIEVED_BODY)], key_aware=True)
    server, url = _serve(script)
    outs = []
    try:
        for uti in (UTI, {"@scheme": SCHEME, "@data": UTI}, {"@data": UTI, "@scheme": SCHEME}, {"@data": UTI}):
            outs.append(gate_cdm_event(_step(uti=uti, event_ref={"@data": "evt-1"}, where=where), c.submit, Client(url),
                                       reporting_entity=LEI, rule_set=RULES, intent_spec_hash=SPEC_HASH, scope=SCOPE,
                                       run_id=RUN_ID, timestamp_utc=TS))
    finally:
        server.shutdown()
    assert c.n == 1 and len(set(script.reserved)) == 1
    event = outs[0]["businessEvent"]  # a proposal comes back with its trade where it stood, before the event
    trade = (event["after"][0] if where == "businessEvent" else event["instruction"][0]["before"])["trade"]
    assert trade["tradeIdentifier"][0]["assignedIdentifier"][0]["identifier"] == UTI
    assert all(out["rejected"] is True for out in outs[1:])


@pytest.mark.parametrize("kind", ["NEWT", "CORR", "EROR", "VALU"])
def test_every_part_of_the_key_is_the_same_however_it_is_written(kind):
    # The event's own identifier, the previous step's and the date, beside the UTI.
    keys = set()
    for write in (lambda text: text, lambda text: {"@data": text}, lambda text: {"@scheme": SCHEME, "@data": text}):
        step = _step(uti=write(UTI), event_ref=write("evt-1"), prior_ref=write("evt-0"))
        step["businessEvent"]["eventDate"] = write("2026-08-21")
        ident = identity_from_workflow_step(step, reporting_entity=LEI, rule_set=RULES, action_type=kind)
        keys.add(report_key(ident, scope=SCOPE, run_id=RUN_ID))
    assert len(keys) == 1


def _uti(written):
    return {"identifierType": "UniqueTransactionIdentifier", "assignedIdentifier": [{"identifier": written}]}


def _beside(more):
    """A step with a UTI that reads well, and more beside it."""
    step = _step()
    step["businessEvent"]["after"][0]["trade"]["tradeIdentifier"].append(more)
    return step


@pytest.mark.parametrize("written", [{"value": UTI}, {"@data": 5}, {"@data": None}, 5, 0, 5.5, True, False, None, [UTI], {}, []],
                         ids=["another-form", "a-number-inside", "nothing-inside", "a-number", "zero", "a-decimal", "true", "false",
                              "null", "a-list", "an-empty-object", "an-empty-list"])
def test_an_identifier_written_in_any_other_way_is_refused_before_declaring(written):
    c = _Counter()
    script = _Script([])
    server, url = _serve(script)
    try:
        prior = _step(prior_ref="evt-0")
        prior["previousWorkflowStep"]["eventIdentifier"][0]["assignedIdentifier"][0]["identifier"] = written
        dated = _step()
        dated["businessEvent"]["eventDate"] = [None] if written is None else written  # no date at all is allowed
        for step, kind, field in ((_step(uti=written), "NEWT", "tradeIdentifier"), (_beside(_uti(written)), "NEWT", "tradeIdentifier"),
                                  (_step(event_ref=written), "NEWT", "eventIdentifier"),
                                  (prior, "CORR", "previousWorkflowStep eventIdentifier"), (dated, "VALU", "eventDate")):
            with pytest.raises(ReportUnkeyable, match="CDM step's %s holds .*@data" % field):
                gate_cdm_event(step, c.submit, Client(url), reporting_entity=LEI, rule_set=RULES, action_type=kind,
                               intent_spec_hash=SPEC_HASH, scope=SCOPE, run_id=RUN_ID, timestamp_utc=TS)
    finally:
        server.shutdown()
    assert script.calls == [] and c.n == 0


@pytest.mark.parametrize("more", [
    {"identifierType": "UniqueTransactionIdentifier"},
    {"identifierType": "UniqueTransactionIdentifier", "assignedIdentifier": []},
    _uti(""),
    _uti({"@data": ""}),
], ids=["no-list", "an-empty-list", "empty", "empty-inside"])
def test_a_uti_with_no_text_beside_a_good_one_is_refused(more):
    with pytest.raises(ReportUnkeyable, match="tradeIdentifier holds (an identifier with no text|.* list of objects)"):
        identity_from_workflow_step(_beside(more), reporting_entity=LEI, rule_set=RULES)


@pytest.mark.parametrize("given", [{"identifier": UTI}, UTI, [UTI], 5, [None]],
                         ids=["an-object", "text", "a-list-of-text", "a-number", "a-list-of-null"])
def test_a_uti_whose_list_is_no_list_of_objects_is_refused(given):
    more = {"identifierType": "UniqueTransactionIdentifier", "assignedIdentifier": given}
    with pytest.raises(ReportUnkeyable, match="tradeIdentifier .* list of objects"):
        identity_from_workflow_step(_beside(more), reporting_entity=LEI, rule_set=RULES)


@pytest.mark.parametrize("member,written", [("previousWorkflowStep", ["evt-0"]), ("previousWorkflowStep", "evt-0"), ("action", {"@data": "New"}),
                                            ("eventIdentifier", {"assignedIdentifier": [{"identifier": "evt-1"}]}), ("eventIdentifier", "evt-1")])
def test_another_member_of_the_wrong_kind_is_refused(member, written):
    step = _step()
    step[member] = written
    kind = None if member == "action" else "CORR"
    with pytest.raises(ReportUnkeyable, match="previousWorkflowStep|unknown CDM action|eventIdentifier holds .*want a list"):
        identity_from_workflow_step(step, reporting_entity=LEI, rule_set=RULES, action_type=kind)


def _key(step, kind):
    ident = identity_from_workflow_step(step, reporting_entity=LEI, rule_set=RULES, action_type=kind)
    return report_key(ident, scope=SCOPE, run_id=RUN_ID)


def _events(*refs):
    return [{"assignedIdentifier": [{"identifier": ref}]} for ref in refs]


ON_THE_EVENT, ON_THE_PRIOR = ["MODI", "REVI", "TERM", "CORR"], ["CORR", "EROR"]


def test_the_lists_of_types_above_are_the_reporting_adapters():
    assert {k for k, on in ACTION_TYPES.items() if "event_ref" in on} == set(ON_THE_EVENT)
    assert {k for k, on in ACTION_TYPES.items() if "prior_ref" in on} == set(ON_THE_PRIOR)


@pytest.mark.parametrize("kind", sorted(ACTION_TYPES))
def test_two_different_event_identifiers_are_refused_where_the_type_is_keyed_on_them(kind):
    # CDM lets each party add its own, in any order. The first of them was taken,
    # so another order made another key, and the report could be submitted twice.
    under_one = [{"assignedIdentifier": [{"identifier": "evt-A"}, {"identifier": "evt-B"}]}]
    for refs in (_events("evt-A", "evt-B"), _events("evt-B", "evt-A"), _events("evt-A", "evt-B", "evt-C"), under_one):
        own, prior = _step(prior_ref="evt-0"), _step(prior_ref="evt-0")
        own["eventIdentifier"], prior["previousWorkflowStep"]["eventIdentifier"] = refs, refs
        for step, keyed in ((own, ON_THE_EVENT), (prior, ON_THE_PRIOR)):
            if kind in keyed:
                with pytest.raises(ReportUnkeyable, match="two different ones .*evt-A.*evt-B.* the one that your firm keys on"):
                    _key(step, kind)
            else:
                assert _key(step, kind) == _key(_step(prior_ref="evt-0"), kind)


@pytest.mark.parametrize("kind", ON_THE_EVENT)
def test_one_event_identifier_given_twice_is_one(kind):
    step = _step(prior_ref="evt-0")
    step["eventIdentifier"] = _events("evt-1", {"@data": "evt-1"})
    assert _key(step, kind) == _key(_step(prior_ref="evt-0"), kind)


@pytest.mark.parametrize("bad", [_events(5)[0], {}, {"issuer": "ISSUER1"}, "evt-2"], ids=["a-number", "empty", "an-issuer-alone", "text"])
def test_an_event_identifier_that_cannot_be_read_beside_a_good_one_is_refused_where_it_is_keyed(bad):
    step = _step()
    step["eventIdentifier"] = _events("evt-1") + [bad]
    assert _key(step, "NEWT") == _key(_step(), "NEWT")
    with pytest.raises(ReportUnkeyable, match="eventIdentifier holds "):
        _key(step, "MODI")


@pytest.mark.parametrize("prior", ["evt-0", {"eventIdentifier": "evt-0"}, {"eventIdentifier": _events(5)}],
                         ids=["text", "a-text-inside", "a-number-inside"])
def test_a_previous_step_that_cannot_be_read_stops_only_a_type_that_is_keyed_on_it(prior):
    step = _step()
    step["previousWorkflowStep"] = prior
    assert _key(step, "NEWT") == _key(_step(), "NEWT")
    with pytest.raises(ReportUnkeyable, match="previousWorkflowStep"):
        _key(step, "CORR")


def test_an_event_date_that_cannot_be_read_stops_only_a_type_that_is_keyed_on_it():
    step = _step()
    step["businessEvent"]["eventDate"] = 20260821
    assert _key(step, "NEWT") == _key(_step(), "NEWT")
    with pytest.raises(ReportUnkeyable, match="eventDate holds int; want text"):
        _key(step, "VALU")


_THERE = "what-stands-there"
_MISREAD = {
    "a-uti": (lambda s: _trade_id(s).__setitem__("assignedIdentifier", [{"identifier": [_THERE]}]), "NEWT", "tradeIdentifier holds list; want text"),
    "a-utis-list": (lambda s: _trade_id(s).update(assignedIdentifier=_THERE, issuer=_THERE), "NEWT", "tradeIdentifier holds no assignedIdentifier that is a list"),
    "an-event": (lambda s: s.__setitem__("eventIdentifier", [_THERE]), "NEWT", "eventIdentifier holds no assignedIdentifier that is a list"),
    "the-events": (lambda s: s.__setitem__("eventIdentifier", {_THERE: _THERE}), "NEWT", "eventIdentifier holds dict; want a list"),
    "the-previous-events": (lambda s: s["previousWorkflowStep"].__setitem__("eventIdentifier", _THERE), "CORR", "previousWorkflowStep eventIdentifier holds str; want a list"),
    "the-previous-step": (lambda s: s.__setitem__("previousWorkflowStep", [{"proposedEvent": _THERE}]), "CORR", "previousWorkflowStep holds list; want an object"),
    "a-date-that-is-no-text": (lambda s: s["businessEvent"].__setitem__("eventDate", {"value": _THERE}), "VALU", "eventDate holds dict; want text"),
    "a-date-that-is-no-date": (lambda s: s["businessEvent"].__setitem__("eventDate", _THERE), "VALU", "eventDate is not a date"),
    "an-action": (lambda s: s.__setitem__("action", _THERE), None, "unknown CDM action"),
    "an-action-that-is-no-text": (lambda s: s.__setitem__("action", {"@data": _THERE}), None, "unknown CDM action"),
}


def _trade_id(step):
    return step["businessEvent"]["after"][0]["trade"]["tradeIdentifier"][0]


@pytest.mark.parametrize("spoil,kind,says", _MISREAD.values(), ids=_MISREAD)
def test_a_refusal_names_the_field_and_does_not_repeat_what_stands_there(spoil, kind, says):
    # It repeated it, a whole previous step too, into whatever log or answer took the error.
    c, script, step = _Counter(), _Script([]), _step(prior_ref="evt-0")
    spoil(step)
    server, url = _serve(script)
    try:
        with pytest.raises(ReportUnkeyable) as exc:
            gate_cdm_event(step, c.submit, Client(url), reporting_entity=LEI, rule_set=RULES, action_type=kind,
                           intent_spec_hash=SPEC_HASH, scope=SCOPE, run_id=RUN_ID, timestamp_utc=TS)
    finally:
        server.shutdown()
    assert says in str(exc.value) and _THERE not in "".join(traceback.format_exception(exc.value))
    assert script.calls == [] and c.n == 0


def test_a_bad_date_is_one_refused_outcome_in_a_batch_made_from_steps():
    # So the bridge reads such a date as it stands: refused there, it would stop the reports beside it.
    sent, items = [], []
    for uti, date in (("T-1", "2026-08-21"), ("T-2", "21/08/2026"), ("T-3", "2026-08-21")):
        step = _step(uti=uti)
        step["businessEvent"]["eventDate"] = date
        items.append((identity_from_workflow_step(step, reporting_entity=LEI, rule_set=RULES, action_type="VALU"), lambda uti=uti: sent.append(uti)))
    server, url = _serve(_Script([(200, ACHIEVED_BODY)] * 2))
    try:
        out = gate_batch(items, Client(url), intent_spec_hash=SPEC_HASH, scope=SCOPE, run_id=RUN_ID)
    finally:
        server.shutdown()
    assert sent == ["T-1", "T-3"] and [one.ok for one in out] == [True, False, True]
    assert isinstance(out[1].refused, ReportUnkeyable)


def test_a_third_member_of_an_identifiers_object_is_not_in_the_key():
    # CDM's samples write "@key:scoped" and "@type" beside "@data".
    assert _key(_step(uti={"@scheme": SCHEME, "@key:scoped": "k", "@data": UTI}), "NEWT") == _key(_step(), "NEWT")


def test_every_instruction_of_a_proposed_event_is_read():
    step = _step(where="proposedEvent")
    step["proposedEvent"]["instruction"].append({"before": {"trade": {"tradeIdentifier": [_uti("OTHER")]}}})
    with pytest.raises(ReportUnkeyable, match="two different UTIs"):
        _key(step, "NEWT")


def test_a_step_with_no_event_date_is_read_where_the_type_does_not_key_on_it():
    step = _step()
    del step["businessEvent"]["eventDate"]
    assert identity_from_workflow_step(step, reporting_entity=LEI, rule_set=RULES).as_of == ""


def test_stated_limits_of_what_the_key_leaves_out():
    # Each of these shares its key with the plain step, so the second report is
    # refused. Section 2.7 says so.
    versioned, untyped, elsewhere = _step(), _step(), _step()
    versioned["eventIdentifier"][0]["assignedIdentifier"][0]["version"] = 2
    other = {"trade": {"tradeIdentifier": [{"assignedIdentifier": [{"identifier": "OTHER"}]}]}}
    untyped["businessEvent"]["after"].append(other)
    elsewhere["businessEvent"]["instruction"] = [{"before": {"trade": {"tradeIdentifier": [_uti("OTHER")]}}}]
    assert _key(versioned, "MODI") == _key(untyped, "MODI") == _key(elsewhere, "MODI") == _key(_step(), "MODI")


def test_stated_limit_another_text_for_the_same_thing_is_another_key():
    # FAIL-OPEN, and stated in section 2.7: the bridge compares texts. Pinned so
    # that a change of it shows: when this turns red, amend the section.
    whole, split = _step(uti="ISSUER1T1"), _step(uti="T1")
    for step in (whole, split):
        step["businessEvent"]["after"][0]["trade"]["tradeIdentifier"][0]["issuer"] = "ISSUER1"
    assert _key(whole, "NEWT") != _key(split, "NEWT")
    for kind in ON_THE_EVENT:  # a message sent again under a new identifier
        assert _key(_step(event_ref="msg-1", prior_ref="evt-0"), kind) != _key(_step(event_ref="msg-2", prior_ref="evt-0"), kind)


def test_white_space_around_an_identifier_is_refused_where_it_is_in_the_key():
    # One of CDM's own samples has a line break in it.
    assert _key(_step(event_ref=" evt-1"), "NEWT") == _key(_step(), "NEWT")
    with pytest.raises(ReportUnkeyable):
        _key(_step(event_ref=" evt-1"), "MODI")
    for uti in (UTI + "\n", {"@data": "\n" + UTI}):
        ident = identity_from_workflow_step(_step(uti=uti), reporting_entity=LEI, rule_set=RULES)
        with pytest.raises(ReportUnkeyable):
            report_key(ident, scope=SCOPE, run_id=RUN_ID)


def test_two_different_utis_under_one_identifier_are_refused():
    step = _step()
    step["businessEvent"]["after"][0]["trade"]["tradeIdentifier"][0]["assignedIdentifier"].append({"identifier": {"@data": "OTHER"}})
    with pytest.raises(ReportUnkeyable, match="two different UTIs"):
        identity_from_workflow_step(step, reporting_entity=LEI, rule_set=RULES)


def test_a_previous_step_that_is_only_a_reference_is_refused():
    # CDM's JSON can write it so, and the reference holds no identifier.
    step = _step(action="Correct")
    step["previousWorkflowStep"] = {"@ref": "6ee92f6c"}
    with pytest.raises(ReportUnkeyable, match="previousWorkflowStep"):
        identity_from_workflow_step(step, reporting_entity=LEI, rule_set=RULES)


def test_qualifier_mismatch_is_refused_before_declaring():
    c = _Counter()
    script = _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    step = _step()
    step["businessEvent"]["intent"] = "Novation"
    try:
        with pytest.raises(ReportUnkeyable) as exc:
            gate_cdm_event(step, c.submit, Client(url), reporting_entity=LEI, rule_set=RULES,
                           intent_spec_hash=SPEC_HASH, scope=SCOPE, run_id=RUN_ID, timestamp_utc=TS,
                           qualifier=lambda s: "PartialTermination")
    finally:
        server.shutdown()
    assert "declared intent 'Novation'" in str(exc.value) and "qualifies as 'PartialTermination'" in str(exc.value)
    assert script.calls == [] and c.n == 0


def test_qualifier_agreement_proceeds_and_qualifier_none_is_refused():
    c = _Counter()
    script = _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    step = _step()
    step["businessEvent"]["intent"] = "CashFlow"
    try:
        out = gate_cdm_event(step, c.submit, Client(url), reporting_entity=LEI, rule_set=RULES,
                             intent_spec_hash=SPEC_HASH, scope=SCOPE, run_id=RUN_ID, timestamp_utc=TS,
                             qualifier=lambda s: "CashFlow")
        with pytest.raises(ReportUnkeyable) as exc:
            gate_cdm_event(_step(uti="OTHER1"), c.submit, Client(url), reporting_entity=LEI, rule_set=RULES,
                           intent_spec_hash=SPEC_HASH, scope=SCOPE, run_id=RUN_ID, timestamp_utc=TS,
                           qualifier=lambda s: None)
    finally:
        server.shutdown()
    assert c.n == 1 and "businessEvent" in out
    assert "qualifies as nothing" in str(exc.value)


def test_gate_cdm_event_carries_the_rule_artifact_hash():
    c = _Counter()
    script = _Script([(200, ACHIEVED_BODY)], key_aware=True)
    server, url = _serve(script)
    try:
        out = gate_cdm_event(_step(), c.submit, Client(url), reporting_entity=LEI, rule_set=RULES,
                             intent_spec_hash=SPEC_HASH, scope=SCOPE, run_id=RUN_ID, timestamp_utc=TS,
                             rule_artifact_hash="cd" * 32)
    finally:
        server.shutdown()
    assert "businessEvent" in out
    posted = [json.loads(call[2]) for call in script.calls if call[0] == "POST"]
    assert posted[0]["rule_artifact_hash"] == "cd" * 32


def test_gate_cdm_event_without_a_rule_artifact_hash_posts_no_field():
    c = _Counter()
    script = _Script([(200, ACHIEVED_BODY)], key_aware=True)
    server, url = _serve(script)
    try:
        out = gate_cdm_event(_step(), c.submit, Client(url), reporting_entity=LEI, rule_set=RULES,
                             intent_spec_hash=SPEC_HASH, scope=SCOPE, run_id=RUN_ID, timestamp_utc=TS)
    finally:
        server.shutdown()
    assert "businessEvent" in out
    posted = [json.loads(call[2]) for call in script.calls if call[0] == "POST"]
    assert posted and "rule_artifact_hash" not in posted[0]


# --- a refusal that names a unit record, and a grant read back from the feed ------------


def test_a_revoked_reason_reaches_the_step_unchanged_and_nothing_is_submitted():
    # A tombstone whose reference is a unit record's address (CONTRACT.md
    # section 2.6) arrives as revoked:<64 hex>, at declaration or at the edge.
    reason = "revoked:" + "0123456789abcdef" * 4
    for terminal in ("FAILED", "FAILED_AT_DISPATCH"):
        c = _Counter()
        script = _Script([(200, {"terminal": terminal, "reason": reason})])
        server, url = _serve(script)
        try:
            out = gate_cdm_event(_step(), c.submit, Client(url), reporting_entity=LEI, rule_set=RULES,
                                 intent_spec_hash=SPEC_HASH, scope=SCOPE, run_id=RUN_ID, timestamp_utc=TS)
        finally:
            server.shutdown()
        assert c.n == 0
        assert out["rejected"] is True and "businessEvent" not in out
        assert out["workflowState"]["comment"] == "REVOKED:" + reason


def test_a_grant_read_back_from_the_feed_is_already_achieved_and_nothing_is_submitted():
    # The declare answers 500 and the intent's own feed holds a committed
    # ACHIEVED record: the grant happened once, so the step says so and this
    # call submits nothing. Its eventIdentifier still leads to that record.
    c = _Counter()
    achieved = {"intent_seq": 4, "type": "ACHIEVED", "detail": "", "trajectory_hash": "ab" * 32}
    script = _Script([(500, {})], own_feed=[achieved])
    server, url = _serve(script)
    try:
        out = gate_cdm_event(_step(), c.submit, Client(url), reporting_entity=LEI, rule_set=RULES,
                             intent_spec_hash=SPEC_HASH, scope=SCOPE, run_id=RUN_ID, timestamp_utc=TS)
    finally:
        server.shutdown()
    assert c.n == 0
    assert out["rejected"] is True and "businessEvent" not in out
    assert out["workflowState"]["comment"] == "ALREADY_ACHIEVED"
    posted = [json.loads(call[2]) for call in script.calls if call[0] == "POST"]
    assert out["eventIdentifier"][0]["assignedIdentifier"] == [{"identifier": {"@data": posted[0]["idempotency_key"]}}]


# --- what the returned step needs is asked before anything is declared ------------------


def _gate(step, submit, url, **more):
    return gate_cdm_event(step, submit, Client(url), reporting_entity=LEI, rule_set=RULES, intent_spec_hash=SPEC_HASH,
                          scope=SCOPE, run_id=RUN_ID, **{"timestamp_utc": TS, **more})


def test_a_step_with_no_event_date_is_refused_for_every_type_before_declaring():
    c, script = _Counter(), _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    try:
        for where in ("businessEvent", "proposedEvent"):
            for kind in sorted(ACTION_TYPES):
                for date in ("absent", None, "", {}, {"@data": ""}):
                    step = _step(where=where, prior_ref="evt-0")
                    del step[where]["eventDate"]
                    if date != "absent":
                        step[where]["eventDate"] = date
                    with pytest.raises(ReportUnkeyable, match="eventDate"):
                        _gate(step, c.submit, url, action_type=kind)
    finally:
        server.shutdown()
    assert script.calls == [] and c.n == 0


def test_a_date_that_is_not_keyed_is_carried_as_it_came():
    # It has to be there. Where the key does not hold it, it need not be read.
    import datetime
    for date in (datetime.date(2026, 8, 21), {"value": "2026-08-21"}, {"@data": "2026-08-21"}, 20260821):
        step = _step()
        step["businessEvent"]["eventDate"] = date
        assert _back(step)["businessEvent"]["eventDate"] == date


def test_nothing_is_raised_once_the_submission_has_run():
    # The answers are made before the declaration. So a step that is nested too
    # deep to copy raises before anything is declared, and never after.
    import sys

    script = _Script([(200, ACHIEVED_BODY)] * 60)
    server, url = _serve(script)

    def through(deep):
        step = _step()
        inner = step["businessEvent"]
        for _ in range(deep):
            inner["x"] = {}
            inner = inner["x"]
        c, asked = _Counter(), len(script.calls)
        try:
            assert "businessEvent" in _gate(step, c.submit, url) and c.n == 1
            return True
        except RecursionError:
            assert c.n == 0 and len(script.calls) == asked, "nested %d deep" % deep
            return False

    try:
        low, high = 10, sys.getrecursionlimit()
        assert through(low) and not through(high)
        while high - low > 1:  # to the edge, where one copy more or less decides
            middle = (low + high) // 2
            low, high = (middle, high) if through(middle) else (low, middle)
        for deep in range(low - 8, high + 8):
            through(deep)
    finally:
        server.shutdown()


def test_a_refusal_that_submit_itself_raises_is_not_the_gates():
    # The gate granted. A step that said "rejected" would say what did not happen.
    from gating import IntentRefused

    def submit():
        raise IntentRefused("REVOKED", "FAILED", "revoked:inner", True, "")

    server, url = _serve(_Script([(200, ACHIEVED_BODY)]))
    try:
        with pytest.raises(IntentRefused, match="inner"):
            _gate(_step(), submit, url)
    finally:
        server.shutdown()


@pytest.mark.parametrize("error", [ValueError, TimeoutError, ReportUnkeyable, KeyboardInterrupt])
def test_what_submit_raises_passes_through(error):
    def submit():
        raise error("from submit")

    server, url = _serve(_Script([(200, ACHIEVED_BODY)]))
    try:
        with pytest.raises(error, match="from submit"):
            _gate(_step(), submit, url)
    finally:
        server.shutdown()


@pytest.mark.parametrize("where", ["businessEvent", "proposedEvent"])
def test_every_answer_but_a_grant_comes_back_rejected_with_its_class_and_reason(where):
    refusals = [("SHADOW_RECORDED", "SHADOW_RECORDED", ""), ("POLICY_DENIED", "FAILED", "alpha"), ("SDK_BUG", "FAILED", "unevaluable:absent-key"),
                ("SPEC_UNATTESTED", "FAILED", "unevaluable:unattested-spec"), ("SPEC_DEFECT", "FAILED", "unevaluable:empty-criteria"),
                ("HUMAN_JUDGMENT", "FAILED", "unevaluable:human-judgment:a"), ("UNEVALUABLE", "FAILED", "unevaluable:a"), ("REVOKED", "FAILED", "revoked:r"),
                ("FACT_DRIFT", "FAILED_AT_DISPATCH", "volatile-recheck:a"), ("ALREADY_RESERVED", "FAILED_AT_DISPATCH", "idempotency-collision"),
                ("UNKNOWN", "GRANTED", "x"), ("INDETERMINATE", None, "")]
    c = _Counter()
    server, url = _serve(_Script([(500, {}) if terminal is None else (200, {"terminal": terminal, "reason": reason}) for _, terminal, reason in refusals]))
    try:
        for class_, _, reason in refusals:
            step = _step(where=where)
            out = _gate(step, c.submit, url)
            assert "businessEvent" not in out and out["rejected"] is True and out["previousWorkflowStep"] == step, class_
            assert out["workflowState"] == {"workflowStatus": "Rejected", "comment": class_ + ":" + reason if reason else class_}
    finally:
        server.shutdown()
    assert c.n == 0


def test_the_intent_that_is_declared_is_read_before_the_qualifier_runs():
    step = _step()

    def qualifier(given):
        given["businessEvent"]["intent"] = "Novation"
        return "Novation"

    script = _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    try:
        with pytest.raises(ReportUnkeyable, match="declared intent 'CashFlow'"):
            _gate(step, lambda: None, url, qualifier=qualifier)
    finally:
        server.shutdown()
    assert script.calls == []


def test_a_time_with_no_zone_is_refused_before_declaring():
    c, script = _Counter(), _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    try:
        for stamp in (None, "2026-08-21T09:00:00"):
            with pytest.raises(ReportUnkeyable, match="timestamp_utc"):
                _gate(_step(), c.submit, url, timestamp_utc=stamp)
    finally:
        server.shutdown()
    assert script.calls == [] and c.n == 0


@pytest.mark.parametrize("where", ["businessEvent", "proposedEvent"])
def test_a_submit_that_changes_the_step_changes_nothing_that_comes_back(where):
    step = _full(where)
    before = copy.deepcopy(step)

    def submit():
        step[where]["eventDate"] = "1999-01-01"
        step[where]["instruction"].clear()
        step["eventIdentifier"].clear()

    server, url = _serve(_Script([(200, ACHIEVED_BODY)]))
    try:
        out = _gate(step, submit, url)
    finally:
        server.shutdown()
    assert out["previousWorkflowStep"] == before and out["businessEvent"]["instruction"] == before[where]["instruction"]
    assert out["businessEvent"]["eventDate"] == before[where]["eventDate"]


@pytest.mark.parametrize("where", ["businessEvent", "proposedEvent"])
def test_a_qualifier_that_changes_the_step_changes_nothing_that_is_declared_or_comes_back(where):
    step = _full(where)
    before = copy.deepcopy(step)

    def qualifier(given):
        given[where]["eventDate"] = "1999-01-01"
        given["eventIdentifier"][0]["assignedIdentifier"][0]["identifier"] = "another"
        return "CashFlow"

    script = _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    try:
        out = _gate(step, lambda: None, url, qualifier=qualifier, action_type="MODI")
    finally:
        server.shutdown()
    assert out["previousWorkflowStep"] == before
    assert json.loads(script.calls[0][2])["idempotency_key"] == _key(before, "MODI")


def test_no_trade_data_goes_to_the_gate():
    # The bytes of the declaration, as they were before the step came back whole.
    script = _Script([(200, ACHIEVED_BODY)])
    server, url = _serve(script)
    try:
        _gate(_full("businessEvent"), lambda: None, url)
    finally:
        server.shutdown()
    posted = json.loads(script.calls[0][2])
    assert posted.pop("episode_seed").startswith(_key(_step(), "NEWT"))
    assert posted == {"idempotency_key": _key(_step(), "NEWT"), "intent_spec_hash": SPEC_HASH, "spec": {"idempotency_scope": SCOPE}}


def test_a_step_that_came_back_for_a_proposal_carries_no_trade_to_read_again():
    # The bridge does not compute the trade after the event, so the step has no
    # UTI of its own. Section 2.7 says so.
    with pytest.raises(ReportUnkeyable, match="no UTI"):
        identity_from_workflow_step(_back(_step(where="proposedEvent")), reporting_entity=LEI, rule_set=RULES)
    again = identity_from_workflow_step(_back(_step()), reporting_entity=LEI, rule_set=RULES, action_type="MODI")
    assert again.uti == UTI and again.event_ref == "the-key"
