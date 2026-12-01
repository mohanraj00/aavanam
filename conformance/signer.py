"""Ed25519 signatures of the test keys of the vectors (RFC 8032, section 5.1).

The runner signs a statement or a key set with this module (SGN-SIG-1, SGN-SIG-2). It does not call an
implementation under test, and no implementation uses this module. The arithmetic follows the sample code of
RFC 8032, section 6. A test key is not a secret: its seed is a function of its name.
"""
from __future__ import annotations

import hashlib

P = 2**255 - 19
L = 2**252 + 27742317777372353535851937790883648493  # the order of the base point
D = -121665 * pow(121666, P - 2, P) % P
ROOT_M1 = pow(2, (P - 1) // 4, P)  # a square root of -1


def recover_x(y: int, sign: int) -> int | None:
    """Return the x of a point from its y and the sign bit, or None (RFC 8032, section 5.1.3)."""
    if y >= P:
        return None
    x2 = (y * y - 1) * pow(D * y * y + 1, P - 2, P) % P
    if x2 == 0:
        return None if sign else 0
    x = pow(x2, (P + 3) // 8, P)
    if (x * x - x2) % P:
        x = x * ROOT_M1 % P
    if (x * x - x2) % P:
        return None
    return P - x if x & 1 != sign else x


BASE_Y = 4 * pow(5, P - 2, P) % P
BASE_X = recover_x(BASE_Y, 0)
BASE = (BASE_X, BASE_Y, 1, BASE_X * BASE_Y % P)  # extended coordinates: (X, Y, Z, T) with x = X/Z, y = Y/Z, xy = T/Z


def add(p: tuple, q: tuple) -> tuple:
    a, b = (p[1] - p[0]) * (q[1] - q[0]) % P, (p[1] + p[0]) * (q[1] + q[0]) % P
    c, d = 2 * p[3] * q[3] * D % P, 2 * p[2] * q[2] % P
    e, f, g, h = b - a, d - c, d + c, b + a
    return (e * f % P, g * h % P, f * g % P, e * h % P)


def multiply(s: int, p: tuple) -> tuple:
    q = (0, 1, 1, 0)  # the neutral point
    while s > 0:
        if s & 1:
            q = add(q, p)
        p = add(p, p)
        s >>= 1
    return q


def encode(p: tuple) -> bytes:
    inverse = pow(p[2], P - 2, P)
    x, y = p[0] * inverse % P, p[1] * inverse % P
    return (y | ((x & 1) << 255)).to_bytes(32, 'little')


def expand(seed: bytes) -> tuple[int, bytes]:
    h = hashlib.sha512(seed).digest()
    a = int.from_bytes(h[:32], 'little')
    a &= (1 << 254) - 8
    a |= 1 << 254
    return a, h[32:]


def public_key(seed: bytes) -> bytes:
    """Return the 32 bytes of the public key of a 32-byte seed (RFC 8032, section 5.1.5)."""
    return encode(multiply(expand(seed)[0], BASE))


def sign(seed: bytes, message: bytes) -> bytes:
    """Return the 64 bytes of the signature of a message (RFC 8032, section 5.1.6)."""
    a, prefix = expand(seed)
    public = encode(multiply(a, BASE))
    r = int.from_bytes(hashlib.sha512(prefix + message).digest(), 'little') % L
    first = encode(multiply(r, BASE))
    k = int.from_bytes(hashlib.sha512(first + public + message).digest(), 'little') % L
    return first + ((r + k * a) % L).to_bytes(32, 'little')


def seed_of(name: str) -> bytes:
    """Return the seed of the test key with a name. Each run gives the same key for a name."""
    return hashlib.sha256(f'aavanam-vector key {name}'.encode()).digest()
