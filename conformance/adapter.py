"""The adapter interface between the conformance runner and an implementation."""
from __future__ import annotations

from typing import Callable, Protocol

PROFILE = 'aavanam/base/v1'


class Adapter(Protocol):
    """Connect one implementation to the runner.

    A vector has three stores: `writer`, `device` and `output`
    (conformance/README.md). The runner calls `reset` before each vector,
    and `reset` empties all three stores. A call request is a JSON object in
    the form that conformance/README.md gives. `call` sends it to the given
    store and returns the result envelope of STS-ENV-1 as a JSON object.
    `fingerprint` returns a text that changes if the content of the given
    store changes. `accept`
    registers an acceptance policy (PUB-RCP-1): a validator of a candidate
    identity, a receipt reference, an activation reference or None, and the
    condition of the candidate or None. It returns False, True, or the heads
    that it read, a dict (PUB-RCP-5). The validator raises TimeoutError if it does not answer before its deadline
    (PUB-RCP-4).
    `gate` declares a collection as gated
    (PUB-GAT-1). `require_heads` declares the required names of the condition
    of a target collection (PUB-REQ-1). `section` declares the storage section of a collection
    (PUB-SEC-1). `declare` makes each of the three stores declare the given
    profiles, for example the layer profile (LYR-PRF-1). The runner calls it
    after `reset`, only for a vector whose profile is not the base profile.
    After `reset`, a store declares no profile. If the `bundle` of an
    `import` request is a byte sequence, `call` gives it to the
    implementation as a raw bundle in place of the request (BUN-RAW-4).
    `raw_bundle` returns the raw form that the implementation of the given
    store makes from a bundle (BUN-RAW-3). `advance` moves the clock of each
    store forward by a number of seconds (CTX-LIF-2). After `reset`, each store
    clock is the system clock again. `damage` changes one byte of a stored
    descriptor and keeps its reference (conformance/README.md, "Vector file").
    The store then has no copy of a descriptor in memory (CTX-CHK-1).
    An adapter can have the method `restore`
    (conformance/README.md, "Release stores"). It makes each store from the
    stored form that a release wrote (MIG-VER-1), and it returns the read
    context identities of each store that it made, by the handles of the
    release. The runner calls it after `reset`, only for a vector with a
    release store. An adapter with no such method gets each step of the release
    as a call.
    """

    def reset(self) -> None: ...

    def call(self, operation: str, request: dict, store: str = 'writer') -> dict: ...

    def fingerprint(self, store: str = 'writer') -> str: ...

    def accept(self, policy: str, validate: Callable[..., bool | dict]) -> None: ...

    def gate(self, collection: str) -> None: ...

    def require_heads(self, collection: str, names: list[str]) -> None: ...

    def section(self, collection: str, section: str) -> None: ...

    def declare(self, profiles: list[str]) -> None: ...

    def advance(self, seconds: int) -> None: ...

    def damage(self, ref: str, store: str = 'writer') -> None: ...

    def raw_bundle(self, bundle: dict, store: str = 'writer') -> bytes: ...


def envelope(operation: str, status: str, codes: list[str], items: list[dict] | None = None) -> dict:
    """Return a result envelope with one reason for each code in `codes`."""
    result = {
        'status': status,
        'reasons': [{'code': c, 'refs': [], 'capabilities': []} for c in codes],
        'operation': operation,
        'operation_profile': PROFILE,
        'context': None,
    }
    if items is not None:
        result['items'] = items
    return result
