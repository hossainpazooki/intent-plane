"""CDM bridge (CONTRACT.md section 2.7, "CDM bridge"): FINOS Common Domain
Model `WorkflowStep` <-> the reporting adapter's `ReportIdentity`, in both
directions, as PLAIN DICTS: read as CDM 7.1.0's JSON writes them, returned as
a step modeled on CDM's that carries the one that came in. This module imports
no CDM package: `finos-cdm` is a test-time oracle for the emitted shape
only. Stdlib-only, tree-local.

Why dict-shaped: the plane is payload-blind and the adapters are stdlib-
only by contract; a CDM desk already has the typed models. What this returns
has not been run against them (section 2.7). Why a default action mapping with an
override: CDM's ActionEnum (New / Correct / Cancel) is a MESSAGE-level
action; EMIR's action types are a different vocabulary, so the default is a
convenience the caller is expected to override for MODI / REVI / TERM / the
daily types.
"""

from __future__ import annotations

import copy
import json
import re
from datetime import datetime

from client import Client
from gating import IntentRefused
from reporting_adapter import (ACTION_TYPES, ReportIdentity, ReportUnkeyable, _is_iso_date, gate_submission,
                               refuse_a_submit_that_takes_no_content, report_key)

CDM_VERSION = "7.1.0"  # the version whose JSON this module reads; a re-map is one edit per direction

ACTION_FOR_CDM = {"New": "NEWT", "Correct": "CORR", "Cancel": "EROR"}
CDM_ACTION_FOR = {
    "NEWT": "New", "MODI": "New", "REVI": "New", "TERM": "New",
    "VALU": "New", "COLU": "New", "POSC": "New", "MARU": "New",
    "CORR": "Correct", "EROR": "Cancel",
}
_UTI_TYPE = "UniqueTransactionIdentifier"
# What an EventInstruction holds. A BusinessEvent holds the same and, beside it, the
# trade after the event and a qualifier, so these can stand on either side.
_INSTRUCTION = ("intent", "corporateActionIntent", "eventDate", "eventTime", "effectiveDate", "effectiveTime", "packageInformation", "instruction")
# A time with a zone, in the forms that this module takes, which are among the ones
# that Java's ZonedDateTime reads: seconds may be left out, a zone is Z or hours and
# minutes, 18 hours at most.
_TIME = re.compile(r"\d{4}-\d\d-\d\dT([01]\d|2[0-3]):[0-5]\d(:[0-5]\d(\.\d{1,9})?)?(Z|[+-](0\d|1[0-7]):[0-5]\d|[+-]18:00)", re.ASCII)


def _text(value, field: str) -> str:
    """The text of a CDM field. CDM's JSON writes one that can carry a scheme or a
    key as an object, {"@scheme": ..., "@data": ...}; the text alone is taken too.
    Anything else is refused: made into text, it would give one trade another key."""
    if isinstance(value, dict) and "@data" in value:
        value = value["@data"]
    if not isinstance(value, str):
        raise ReportUnkeyable("CDM step's %s holds %s; want text, plain or as an object's '@data'" % (field, type(value).__name__))
    return value


def _assigned(identifier, field: str) -> list[str]:
    """The text of every assignedIdentifier of one CDM identifier. None is passed
    over: one that cannot be read may be another's, beside the one that can."""
    given = identifier.get("assignedIdentifier") if isinstance(identifier, dict) else None
    if not isinstance(given, list) or not all(isinstance(one, dict) for one in given):
        raise ReportUnkeyable("CDM step's %s holds no assignedIdentifier that is a list of objects" % field)
    texts = [_text(one.get("identifier"), field) for one in given]
    if not texts or not all(texts):
        raise ReportUnkeyable("CDM step's %s holds an identifier with no text" % field)
    return texts


def _event_reference(identifiers, field: str, keyed: bool) -> str:
    """The event identifier, or '' if there is none. CDM allows several, in any
    order, one from each party for one. So where the key holds it all are read and
    two different ones are refused: in another order the first would be another,
    and the key with it. Where the key does not hold it, the first will do."""
    if not identifiers:
        return ""
    if not isinstance(identifiers, list):
        raise ReportUnkeyable("CDM step's %s holds %s; want a list" % (field, type(identifiers).__name__))
    if not keyed:
        return _assigned(identifiers[0], field)[0]
    texts = [text for one in identifiers for text in _assigned(one, field)]
    if len(set(texts)) > 1:
        raise ReportUnkeyable("CDM step's %s holds two different ones %s, and the report's type is keyed on one; "
                              "give the step with the one that your firm keys on" % (field, sorted(set(texts))))
    return texts[0]


def _trade_states(step: dict):
    """Every TradeState dict reachable from businessEvent.after[] or
    proposedEvent.instruction[].before."""
    out = []
    be = step.get("businessEvent") or {}
    for ts in be.get("after") or []:
        if isinstance(ts, dict):
            out.append(ts)
    pe = step.get("proposedEvent") or {}
    for instr in pe.get("instruction") or []:
        before = (instr or {}).get("before")
        if isinstance(before, dict):
            out.append(before)
    return out


def _utis(step: dict) -> set[str]:
    found = set()
    for ts in _trade_states(step):
        for tid in ((ts.get("trade") or {}).get("tradeIdentifier") or []):
            if (tid or {}).get("identifierType") == _UTI_TYPE:
                found.update(_assigned(tid, "tradeIdentifier"))
    return found


def identity_from_workflow_step(step: dict, *, reporting_entity: str, rule_set: str,
                                action_type: str | None = None, on_behalf_of: str = "") -> ReportIdentity:
    """Read a CDM WorkflowStep dict into the identity the reporting adapter
    keys on. Refuses (ReportUnkeyable) a step with no UTI, two different
    UTIs, no eventIdentifier, two different ones where the type is keyed on
    it, a UTI or a first event identifier that cannot be read, any other
    identifier or a date that cannot be read where the type is keyed on it, an
    unknown CDM action with no explicit action_type override, an explicit
    action_type not in the closed table,
    or a step missing the discriminator its resolved action type keys on
    (no previousWorkflowStep for Correct/Cancel, no eventDate for a daily
    type) -- refused HERE, in CDM vocabulary, rather than handed onward as
    an identity the reporting adapter would only refuse later in its own
    vocabulary (CONTRACT.md section 2.7)."""
    utis = _utis(step)
    if not utis:
        raise ReportUnkeyable("CDM step carries no UTI (identifierType %r) on any trade state" % _UTI_TYPE)
    if len(utis) > 1:
        raise ReportUnkeyable("CDM step carries two different UTIs %s; one report keys one UTI" % sorted(utis))
    if action_type is None:
        cdm_action = step.get("action")
        if not isinstance(cdm_action, str) or cdm_action not in ACTION_FOR_CDM:
            raise ReportUnkeyable("unknown CDM action, none of %s, and no explicit action_type given" % ", ".join(ACTION_FOR_CDM))
        action_type = ACTION_FOR_CDM[cdm_action]
    elif action_type not in ACTION_TYPES:
        raise ReportUnkeyable(
            "action_type %r is not in the closed table %s" % (action_type, sorted(ACTION_TYPES)))
    keyed = ACTION_TYPES[action_type]
    event_ref = _event_reference(step.get("eventIdentifier"), "eventIdentifier", "event_ref" in keyed)
    if not event_ref:
        raise ReportUnkeyable("CDM step carries no eventIdentifier; the event cannot be referenced")
    prior_ref = as_of = ""
    if "prior_ref" in keyed:
        prior = step.get("previousWorkflowStep") or {}
        if not isinstance(prior, dict):
            raise ReportUnkeyable("CDM step's previousWorkflowStep holds %s; want an object" % type(prior).__name__)
        prior_ref = _event_reference(prior.get("eventIdentifier"), "previousWorkflowStep eventIdentifier", True)
    if "as_of" in keyed:
        event_date = (step.get("businessEvent") or step.get("proposedEvent") or {}).get("eventDate")
        as_of = "" if event_date is None else _text(event_date, "eventDate")
    # Only the discriminators the action type keys on are read; the
    # reporting adapter refuses any other non-empty one, so an emitted
    # identity is keyable by construction or refused loudly, never both.
    # But first: refuse here, in CDM vocabulary, if a discriminator the
    # resolved action type keys on could not be extracted from the step at
    # all -- rather than build an identity canonical_identity would only
    # refuse later in reporting-adapter vocabulary (prior_ref, as_of).
    if "prior_ref" in keyed and not prior_ref:
        raise ReportUnkeyable(
            "%s requires 'previousWorkflowStep' with an eventIdentifier; "
            "the CDM step carries none" % action_type)
    if "as_of" in keyed and not as_of:
        raise ReportUnkeyable(
            "%s requires 'eventDate' on businessEvent or proposedEvent; "
            "the CDM step carries none" % action_type)
    return ReportIdentity(
        reporting_entity=reporting_entity,
        uti=next(iter(utis)),
        action_type=action_type,
        rule_set=rule_set,
        on_behalf_of=on_behalf_of,
        as_of=as_of,
        event_ref=event_ref if "event_ref" in keyed else "",
        prior_ref=prior_ref,
    )


def _event(step: dict):
    """The event of a step and the side it stands on. Its date has to be there,
    whatever the report's type is keyed on: a BusinessEvent cannot stand without one.
    It is carried and not read, so it is not asked for in a form."""
    found = [side for side in ("businessEvent", "proposedEvent", "counterpartyPositionBusinessEvent") if step.get(side)]
    if len(found) > 1:
        raise ReportUnkeyable("CDM step carries both a %s and a %s; CDM allows one, and the answer carries one" % (found[0], found[1]))
    if found not in (["businessEvent"], ["proposedEvent"]) or not isinstance(step[found[0]], dict):
        raise ReportUnkeyable("CDM step carries no businessEvent and no proposedEvent that can be read")
    side, event = found[0], step[found[0]]
    date = event.get("eventDate")
    if not (date["@data"] if isinstance(date, dict) and "@data" in date else date):
        raise ReportUnkeyable("CDM step carries no eventDate; CDM lets a proposal go without one, "
                              "and the step that the bridge returns cannot")
    return side, event


def _time(stamp) -> str:
    """A time in one of the forms above."""
    if isinstance(stamp, str) and _TIME.fullmatch(stamp):
        try:
            datetime.fromisoformat(stamp.replace("Z", "+00:00"))
            return stamp
        except ValueError:
            pass
    raise ReportUnkeyable("timestamp_utc is %r; want a time as 2026-08-21T09:00:00Z, or with +02:00 in place of Z" % (stamp,))


def workflow_step_for(identity: ReportIdentity, *, step: dict, key: str, outcome: str, reason: str = "",
                      timestamp_utc: str) -> dict:
    """The plane's outcome for one report, as a CDM step that answers `step`, the
    one that came in. What came in is carried and not rebuilt: `step` whole as
    previousWorkflowStep, and its event on the side that the outcome asks for,
    a businessEvent ONLY for ACHIEVED. No trade is moved from before the event
    to after it, or back: the bridge does not compute what an event does.
    The bridge itself writes the action, the time, the idempotency KEY as the
    eventIdentifier, under the reporting entity as its issuer, and for every
    other outcome `rejected` with the class and reason in workflowState's
    comment. Nothing that comes back is shared with `step`."""
    try:
        cdm_action = CDM_ACTION_FOR[identity.action_type]
    except KeyError:
        raise ReportUnkeyable(
            "action_type %r has no CDM action mapping (closed table: %s)"
            % (identity.action_type, sorted(CDM_ACTION_FOR))) from None
    side, event = _event(step)
    out: dict = {
        "action": cdm_action,
        "timestamp": [{"dateTime": _time(timestamp_utc), "qualification": "eventCreationDateTime"}],
        "eventIdentifier": [{"issuer": {"@data": identity.reporting_entity}, "assignedIdentifier": [{"identifier": {"@data": key}}]}],
        "previousWorkflowStep": copy.deepcopy(step),
    }
    answer = "businessEvent" if outcome == "ACHIEVED" else "proposedEvent"
    if side != answer:
        event = {name: event[name] for name in _INSTRUCTION if name in event}
    out[answer] = copy.deepcopy(event)
    if answer == "proposedEvent":
        out["rejected"] = True
        out["workflowState"] = {"workflowStatus": "Rejected", "comment": _comment(outcome, reason)}
    return out


def _comment(outcome: str, reason: str) -> str:
    return "%s:%s" % (outcome, reason) if reason else outcome


def _step_text(step: dict) -> bytes:
    """The step as compact JSON, or a refusal where a reader of it would have another step."""
    try:
        text = json.dumps(step, ensure_ascii=False, separators=(",", ":"), allow_nan=False)
        if json.loads(text) == step:
            return text.encode("utf-8")
        why = "it reads back as another step"
    except (TypeError, ValueError, RecursionError) as error:
        why = type(error).__name__
    raise ReportUnkeyable("the CDM step cannot be handed on as JSON (%s): give it as CDM's JSON holds it, without a "
                          "Decimal, a date, a NaN, a tuple or a key that is no text" % why)


def gate_cdm_event(step: dict, submit, client: Client, *, reporting_entity: str, rule_set: str, intent_spec_hash,
                   scope: str, run_id: str, action_type: str | None = None, qualifier=None,
                   timestamp_utc: str, rule_artifact_hash: str = "", hand_over=None) -> dict:
    """Gate ONE CDM step's submission and return the outcome as a step
    modeled on CDM's (ACHIEVED with a businessEvent, or rejected with the class
    and reason). Gate refusals are RETURNED as steps, not raised: the step
    is the record a CDM consumer stores. It is made before the declaration, from a
    copy taken first: a `submit` or a `qualifier` that changes `step` changes
    nothing here, and nothing is left to go wrong once the submission has run.
    What `submit` itself raises passes through, an IntentRefused of its own too:
    the gate had granted.
    Pre-declaration refusals raise ReportUnkeyable, among them a step with no
    eventDate and a timestamp_utc with no zone, which the step that comes back
    could not do with, and an intent/qualification mismatch: when a
    `qualifier(step) -> event name | None` is supplied (a CDM desk passes
    its Qualify_* dispatch), the step's declared `intent` must equal what
    the instruction QUALIFIES as, else the agent said one thing and proposed
    another and nothing is declared. The qualifier is caller-supplied so
    this module stays CDM-free; its result is compared as a string.
    A non-empty `rule_artifact_hash` is passed through to the declaration
    unchanged (section 2.4); this module never reads it.

    With `hand_over(name, text)` the scorer's rule code can read the step
    (section 2.7, "Handing a report on"), and `submit` is called with it, as the
    JSON bytes that the rule code read. A text that was not handed over comes
    back as a rejected step too.
    """
    if hand_over is not None:
        refuse_a_submit_that_takes_no_content(submit)
    came = copy.deepcopy(step)
    content = None if hand_over is None else _step_text(came)
    identity = identity_from_workflow_step(came, reporting_entity=reporting_entity, rule_set=rule_set,
                                           action_type=action_type)
    _, event = _event(came)
    if qualifier is not None:
        declared = event.get("intent")
        qualified = qualifier(step)
        if qualified is None:
            raise ReportUnkeyable("the CDM instruction qualifies as nothing; an unqualifiable event is not declared")
        if str(declared) != str(qualified):
            raise ReportUnkeyable("declared intent %r but the instruction qualifies as %r; nothing declared"
                                  % (declared, qualified))
    if identity.as_of and not _is_iso_date(identity.as_of):  # `report_key` would repeat it
        raise ReportUnkeyable("CDM step's eventDate is not a date as 2026-08-21")
    key = report_key(identity, scope=scope, run_id=run_id)
    granted, refused = (workflow_step_for(identity, step=came, key=key, outcome=outcome, timestamp_utc=timestamp_utc)
                        for outcome in ("ACHIEVED", "INDETERMINATE"))
    submitting = []

    def submit_once():
        submitting.append(True)
        return submit()

    def submit_text(content):
        submitting.append(True)
        return submit(content)

    try:
        gate_submission(identity, submit_once if hand_over is None else submit_text, client,
                        intent_spec_hash=intent_spec_hash, scope=scope, run_id=run_id,
                        rule_artifact_hash=rule_artifact_hash, content=content, hand_over=hand_over)
    except IntentRefused as why:
        if submitting:
            raise
        refused["workflowState"]["comment"] = _comment(why.class_, why.reason)
        return refused
    return granted
