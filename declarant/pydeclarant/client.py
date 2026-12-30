"""The Python twin of declarant/client.go (CONTRACT.md section 2.7).

The 500-edge consults the per-intent feed BEFORE deciding; an unreachable
feed decides nothing (INDETERMINATE). Redirects are never followed
(_NoRedirectHandler); a 3xx takes the same unexpected-status path.
Stdlib urllib only.
"""

from __future__ import annotations

import contextvars
import json
import socket
import threading
import urllib.error
import urllib.parse
import urllib.request
from dataclasses import dataclass, field

from declare import (
    INDETERMINATE,
    SDK_BUG,
    UNKNOWN,
    Request,
    classify,
    classify_feed_record,
    intent_id,
    marshal_request,
)


@dataclass
class Result:
    """Mirror of Go client.Result."""

    http_status: int = 0
    terminal: dict | None = None  # decoded synchronous terminal; None when none arrived (400/500)
    class_: str = ""              # a class const from declare.py  (trailing _: 'class' is a py keyword)
    same_key_retry_safe: bool = False
    feed_consulted: bool = False  # True iff the 500-edge feed consult actually RAN and returned records
    feed_records: list = field(default_factory=list)


# DEFAULT_TIMEOUT bounds each wait on the connection of one declarant HTTP
# call (section 2.7 client-timeout rule; Go's DefaultTimeout bounds the whole
# request): a gate that goes silent ends the call, and an answer that keeps
# arriving slowly can take longer. An unbounded client is an explicit caller
# opt-in (timeout=None), never the default.
DEFAULT_TIMEOUT = 30.0


class _NoRedirectHandler(urllib.request.HTTPRedirectHandler):
    """Declines every redirect (section 2.7 redirect rule, 2026-08-20).

    Returning None from redirect_request makes urllib stop instead of
    following, and the default error handler then raises HTTPError carrying
    the 3xx status - which declare() already handles like any other
    unexpected status (consult the feed, then INDETERMINATE).

    Why this exists: following a 301/302/303 answer to the declaration POST
    downgrades it to a GET and DROPS the declaration body, so the redirect
    target receives no declaration at all - and an ACHIEVED-shaped 200 from
    that origin would be read back as a fresh synchronous authorization for
    an action that was never declared. Do not "simplify" this away; the
    realistic trigger is infrastructural (https upgrade, moved path, proxy
    in front of the gate), not adversarial.
    """

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


class Line:
    """The connection that a declaration waits on, so that a caller who leaves can
    hang up from another thread (section 2.7). It holds a second handle on the socket,
    taken when the connection is made, before a proxy or TLS is spoken to. Shutting
    that down ends the connection for the gate, which then scores no further. The
    waiting thread wakes with it, but not on Windows where it waits on a plain
    connection or in the TLS handshake: there it stays until the gate closes its side
    or the client's timeout is over. Connecting itself cannot be cut short."""

    def __init__(self):
        self._lock, self._handle, self._left = threading.Lock(), None, False

    def connect(self, *args, **kwargs):
        if self._left:
            raise ConnectionAbortedError("the caller has left")
        sock = socket.create_connection(*args, **kwargs)
        with self._lock:
            if not self._left:
                self._drop()
                self._handle = socket.socket(fileno=socket.dup(sock.fileno()))
                return sock
        sock.close()
        raise ConnectionAbortedError("the caller has left")

    def has_left(self) -> bool:
        return self._left

    def hang_up(self):
        with self._lock:
            self._left = True
            self._drop()

    def _drop(self):
        if self._handle is not None:
            try:
                self._handle.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass  # it has ended already
            self._handle.close()
            self._handle = None


# Set around a declaration that may be left. A context variable, so that declare()
# keeps its one argument and a client class of the caller's own goes on working.
LINE = contextvars.ContextVar("pydeclarant_line", default=None)


class _OnTheLine:
    def do_open(self, http_class, req, **kwargs):
        def connection(*args, **more):
            made, line = http_class(*args, **more), LINE.get()
            if line is not None:
                made._create_connection = line.connect
            return made

        return super().do_open(connection, req, **kwargs)


# Module-level openers, one for the declaration POST and the feed GET, one for the arguments' PUT,
# in place of urllib.request.urlopen (whose global opener follows redirects).
# Stdlib only - build_opener drops the default HTTPRedirectHandler because
# _NoRedirectHandler subclasses it, and the two that connect in the same way.
_HANDLERS = (_NoRedirectHandler, *(
    type("_" + name, (_OnTheLine, getattr(urllib.request, name)), {})
    for name in ("HTTPHandler", "HTTPSHandler") if hasattr(urllib.request, name)))
_OPENER = urllib.request.build_opener(*_HANDLERS)
_PAST_PROXIES = urllib.request.build_opener(urllib.request.ProxyHandler({}), *_HANDLERS)


class NotTaken(Exception):
    """The scorer answered, and did not take the text."""

    def __init__(self, status: int):
        super().__init__("the scorer did not take the text: HTTP %d" % status)
        self.status = status


def to_scorer(base_url: str, timeout: float | None = DEFAULT_TIMEOUT):
    """The function that hands a call's arguments, or a report, to the scorer at `base_url`,
    such as "http://127.0.0.1:8000", for the adapters' `hand_over` (sections 2.4, 2.7). It
    raises unless the scorer says that it holds the text, keeps nothing itself, uses no proxy
    from the environment, and is hung up on with a declaration."""
    def hand_over(name: str, text: bytes) -> None:
        request = urllib.request.Request(
            base_url.rstrip("/") + "/actions/" + name, data=text, method="PUT",
            headers={"Content-Type": "application/octet-stream"})
        try:
            with _PAST_PROXIES.open(request, timeout=timeout) as answer:
                status = answer.status
        except urllib.error.HTTPError as err:
            err.close()
            status = err.code
        if status != 204:  # what answers anything else to everything is no scorer of this kind
            raise NotTaken(status)

    return hand_over


class Client:
    """Mirror of Go client.Client. declare() drops the Go ctx param - Python
    has no context.Context; the nearest thing is the Client's timeout, which
    bounds each wait on the connection (see DEFAULT_TIMEOUT)."""

    def __init__(self, base_url: str, timeout: float | None = DEFAULT_TIMEOUT):
        self.base_url = base_url        # gate origin, e.g. "http://127.0.0.1:8080"; no trailing slash
        self.timeout = timeout          # bounded by default; None = unbounded, explicit opt-in only

    def declare(self, r: Request) -> Result:
        """Mirror Go Client.Declare. No ctx param - Python has no
        context.Context; the nearest thing is the timeout configured on this
        Client, which bounds each wait on the connection.

        Order pin (the httptest mirror in test_client.py proves this): the
        POST to /v2/intents happens first; on the 500 edge, the GET to
        /v2/intents/{id}/events happens SECOND, and classification is
        decided only after that GET returns. The consult precedes the
        decision.
        """
        body = marshal_request(r)  # may raise -> propagates as the "marshal error" analogue

        req = urllib.request.Request(
            self.base_url + "/v2/intents",
            data=body,
            method="POST",
            headers={"Content-Type": "application/json"},
        )

        try:
            # _OPENER, never urlopen: redirects are declined, not followed.
            resp = _OPENER.open(req, timeout=self.timeout)
        except urllib.error.HTTPError as err:
            # Includes a declined 3xx (see _NoRedirectHandler): a redirect is
            # not an authorization, so it falls through to the unexpected-
            # status path below.
            status = err.code
            err.read()  # discard body, mirror io.Copy(io.Discard, ...)
            err.close()
        except urllib.error.URLError:
            # Transport error: re-raise, mirror Go's "return Result{}, err" -
            # the caller knows nothing and must consult the feed before retry.
            raise
        else:
            status = resp.status
            if status == 200:
                raw = resp.read()
                resp.close()
                try:
                    terminal = json.loads(raw)
                except (json.JSONDecodeError, UnicodeDecodeError):
                    return Result(http_status=200, class_=UNKNOWN)
                cls, safe = classify(terminal.get("terminal", ""), terminal.get("reason", ""))
                return Result(http_status=200, terminal=terminal, class_=cls, same_key_retry_safe=safe)
            resp.read()  # discard body, mirror io.Copy(io.Discard, ...)
            resp.close()

        if status == 400:
            return Result(http_status=400, class_=SDK_BUG, same_key_retry_safe=True)

        # THE 500 EDGE (and any other unexpected status): consult the feed
        # BEFORE deciding. An unreachable feed decides nothing.
        res = Result(http_status=status, class_=INDETERMINATE)
        try:
            recs = self.intent_events(intent_id(r.episode_seed))
        except (urllib.error.URLError, urllib.error.HTTPError, OSError, RuntimeError):
            return res  # feed_consulted stays False; INDETERMINATE stands

        res.feed_consulted = True
        res.feed_records = recs
        term, ok = terminal_position(recs)
        if ok:
            res.class_, res.same_key_retry_safe = classify_feed_record(term)
        return res

    def intent_events(self, intent_id_str: str) -> list:
        """Mirror Go Client.IntentEvents."""
        url = self.base_url + "/v2/intents/" + urllib.parse.quote(intent_id_str, safe="") + "/events"
        out = self._get_json(url)
        return out.get("events", [])

    def poll_achieved(self, since: int) -> tuple[list, int]:
        """Mirror Go Client.PollAchieved.

        Settlement discipline (CONTRACT.md S2.7): apply side effects from
        the returned records FIRST, persist next_since AFTER. On error this
        mirrors Go's (nil, since, err): let the underlying request error
        propagate.
        """
        url = self.base_url + "/v2/events?since=" + str(since) + "&type=ACHIEVED"
        out = self._get_json(url)
        return (out.get("events", []), out.get("next_since", since))

    def _get_json(self, url: str) -> dict:
        """Mirror Go client.getJSON."""
        req = urllib.request.Request(url, method="GET")
        try:
            # _OPENER, never urlopen: the feed consult declines redirects too
            # - a redirected feed read observes another origin's records, and
            # the 500 edge decides from what the consult observed.
            resp = _OPENER.open(req, timeout=self.timeout)
        except urllib.error.HTTPError as err:
            status = err.code
            err.read()
            err.close()
            raise RuntimeError("status %d" % status) from err
        with resp:
            status = resp.status
            body = resp.read()
        if status != 200:
            raise RuntimeError("status %d" % status)
        return json.loads(body)


def terminal_position(recs: list) -> tuple[dict, bool]:
    """Mirror Go terminalPosition. Picks the record with the max
    intent_seq; only a committed final record (non-empty trajectory_hash)
    decides."""
    if not recs:
        return ({}, False)
    best = recs[0]
    for rec in recs:
        if rec.get("intent_seq", float("-inf")) > best.get("intent_seq", float("-inf")):
            best = rec
    if not best.get("trajectory_hash", ""):
        return ({}, False)
    return (best, True)
