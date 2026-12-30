"""The bytes of actions, held for rule code that reads them (CONTRACT.md §2.4, §8).

In the memory of this process and in no file, each for a short time after it was
last sent. Nothing here says or logs what the bytes are.
"""

import asyncio
import hashlib
import time

KEEP_SECONDS = 120.0
ONE_AT_MOST = 1 << 20
ALL_AT_MOST = 64 << 20
BESIDE_EACH = 1024  # more than holding a body costs beside its own size
DIGEST, INTENT_ID = 64, 16  # the two kinds of name, by their length


def names(body: bytes) -> tuple[str, str]:
    """What a body can be held under: its digest, and the id of the intent whose seed is this digest."""
    digest = hashlib.sha256(body).hexdigest()
    return digest, hashlib.sha256(digest.encode()).hexdigest()[:INTENT_ID]


class Actions:
    """Used from the event loop alone, so it needs no lock."""

    def __init__(self, keep_seconds: float = KEEP_SECONDS) -> None:
        self._keep = keep_seconds
        self._held: dict[str, tuple[bytes, float, asyncio.TimerHandle]] = {}
        self._size = 0

    def put(self, name: str, body: bytes) -> int:
        """Holds the body, and returns the HTTP status that says whether it does. The
        order of the questions keeps the answer the same for a body that is held already."""
        if name not in names(body):
            return 400
        if name in self._held and self._held[name][0] != body:
            return 409
        if self._size + len(body) + BESIDE_EACH > ALL_AT_MOST:
            return 503
        self._drop(name)
        timer = asyncio.get_running_loop().call_later(self._keep, self._drop, name)
        self._held[name] = (body, time.monotonic() + self._keep, timer)
        self._size += len(body) + BESIDE_EACH
        return 204

    def get(self, name: object, kind: int) -> bytes | None:
        held = self._held.get(name) if isinstance(name, str) and len(name) == kind else None
        # The timer drops it, and a loop that is busy runs its timers late.
        return held[0] if held and time.monotonic() < held[1] else None

    def _drop(self, name: str) -> None:
        if name in self._held:
            body, _, timer = self._held.pop(name)
            timer.cancel()
            self._size -= len(body) + BESIDE_EACH
