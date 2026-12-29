"""Tests for the CDM bridge (CONTRACT.md section 2.7, "CDM bridge"). Two
lanes: the pure lane (dict in, dict out; nothing skips) and the
CDM-VALIDATED lane, which imports finos.cdm as an ORACLE for the emitted
shape and skips VISIBLY where the package is absent or cannot construct a
WorkflowStep (the 2026-08-21 learning). A skipped oracle is never a green one.
"""

from __future__ import annotations

import json

import pytest

from cdm_adapter import (
    ACTION_FOR_CDM,
    CDM_ACTION_FOR,
    CDM_VERSION,
    identity_from_workflow_step,
    workflow_step_for,
)
from reporting_adapter import ACTION_TYPES, ReportIdentity, ReportUnkeyable, report_key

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
        workflow_step_for(ident, key="k", outcome="ACHIEVED", timestamp_utc=TS)
    assert "BOGUS" in str(exc.value)


def test_achieved_outcome_emits_business_event_with_key_as_event_identifier():
    ident = ReportIdentity(reporting_entity=LEI, uti=UTI, action_type="VALU", rule_set=RULES, as_of="2026-08-21")
    key = report_key(ident, scope=SCOPE, run_id=RUN_ID)
    step = workflow_step_for(ident, key=key, outcome="ACHIEVED", timestamp_utc=TS)
    assert step["action"] == "New"
    assert step["eventIdentifier"] == [{"assignedIdentifier": [{"identifier": key}]}]
    assert step["timestamp"] == [{"dateTime": TS, "qualification": "eventCreationDateTime"}]
    assert "rejected" not in step
    assert step["businessEvent"]["eventDate"] == "2026-08-21"
    assert step["businessEvent"]["after"][0]["trade"]["tradeIdentifier"][0]["assignedIdentifier"][0]["identifier"] == UTI
    assert "proposedEvent" not in step  # CDM: businessEvent and proposedEvent are mutually exclusive


def test_refused_outcome_emits_rejected_proposed_event_and_no_business_event():
    ident = ReportIdentity(reporting_entity=LEI, uti=UTI, action_type="EROR", rule_set=RULES, prior_ref="evt-0")
    key = report_key(ident, scope=SCOPE, run_id=RUN_ID)
    step = workflow_step_for(ident, key=key, outcome="HUMAN_JUDGMENT",
                             reason="unevaluable:human-judgment:erasure-approval", timestamp_utc=TS,
                             previous_event_ref="evt-0")
    assert step["action"] == "Cancel"
    assert step["rejected"] is True
    assert "businessEvent" not in step and "proposedEvent" in step
    assert step["previousWorkflowStep"] == {"eventIdentifier": [{"assignedIdentifier": [{"identifier": "evt-0"}]}]}
    assert step["messageInformation"]["messageId"] == "HUMAN_JUDGMENT:unevaluable:human-judgment:erasure-approval"


def test_roundtrip_identity_through_emitted_step():
    ident = ReportIdentity(reporting_entity=LEI, uti=UTI, action_type="CORR", rule_set=RULES, event_ref="evt-1", prior_ref="evt-0")
    key = report_key(ident, scope=SCOPE, run_id=RUN_ID)
    step = workflow_step_for(ident, key=key, outcome="ACHIEVED", timestamp_utc=TS, previous_event_ref="evt-0")
    back = identity_from_workflow_step(step, reporting_entity=LEI, rule_set=RULES, action_type="CORR")
    # event_ref on the emitted step IS the key (so a CDM consumer recomputes by it); everything else round-trips
    assert back.uti == UTI and back.action_type == "CORR" and back.prior_ref == "evt-0" and back.event_ref == key


def test_adapter_import_graph_is_stdlib_and_tree_local():
    import pathlib
    src = (pathlib.Path(__file__).parent / "cdm_adapter.py").read_text(encoding="utf-8")
    allowed = {"__future__", "json", "uuid", "dataclasses", "typing", "client", "declare", "gating", "reporting_adapter"}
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
    ident = ReportIdentity(reporting_entity=LEI, uti=UTI, action_type="VALU", rule_set=RULES, as_of="2026-08-21")
    step = workflow_step_for(ident, key=report_key(ident, scope=SCOPE, run_id=RUN_ID), outcome="ACHIEVED", timestamp_utc=TS)
    ws = WorkflowStep.model_validate(step)
    ws.validate_model()


def test_emitted_refused_step_validates_against_cdm():
    WorkflowStep = _cdm_workflow_step_or_skip()
    ident = ReportIdentity(reporting_entity=LEI, uti=UTI, action_type="EROR", rule_set=RULES, prior_ref="evt-0")
    step = workflow_step_for(ident, key=report_key(ident, scope=SCOPE, run_id=RUN_ID), outcome="HUMAN_JUDGMENT",
                             reason="unevaluable:human-judgment:erasure-approval", timestamp_utc=TS, previous_event_ref="evt-0")
    ws = WorkflowStep.model_validate(step)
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
    assert again["rejected"] is True and again["messageInformation"]["messageId"].startswith("ALREADY_RESERVED:")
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
    trade = outs[0]["businessEvent"]["after"][0]["trade"]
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
    with pytest.raises(ReportUnkeyable, match="eventDate holds 20260821"):
        _key(step, "VALU")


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
        assert out["messageInformation"]["messageId"] == "REVOKED:" + reason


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
    assert out["messageInformation"]["messageId"] == "ALREADY_ACHIEVED"
    posted = [json.loads(call[2]) for call in script.calls if call[0] == "POST"]
    assert out["eventIdentifier"] == [{"assignedIdentifier": [{"identifier": posted[0]["idempotency_key"]}]}]
