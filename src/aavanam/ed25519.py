"""The Ed25519 signature check of SGN-SIG-2 and the public key check of SGN-SIG-3 (RFC 8032, section 5.1).

This module only checks. It has no private key, and it makes no signature. Each input is public data, so
the arithmetic does not have to take the same time for each value. The module uses only the standard
library (constitution, principle 9).
"""
from __future__ import annotations

import hashlib

P = 2**255 - 19  # the prime of the field
L = 2**252 + 27742317777372353535851937790883648493  # the order of the base point
D = -121665 * pow(121666, -1, P) % P  # the constant of the curve -x^2 + y^2 = 1 + d x^2 y^2
ROOT_M1 = pow(2, (P - 1) // 4, P)  # a square root of -1
NEUTRAL = (0, 1, 1, 0)  # a point is (X, Y, Z, T), with x = X/Z, y = Y/Z and x y = T/Z


def decode(data: bytes) -> tuple | None:
    """Return the point of a 32-byte encoding, or None (RFC 8032, section 5.1.3).

    None is the result for a `y` that is not less than `p`, for a `y` with no `x` on the curve, and for an
    encoding with `x` equal to 0 and the sign bit 1 (SGN-SIG-3, condition 1).
    """
    if len(data) != 32:
        return None
    y = int.from_bytes(data, 'little')
    sign, y = y >> 255, y & ((1 << 255) - 1)
    if y >= P:
        return None
    u, v = (y * y - 1) % P, (D * y * y + 1) % P
    x = u * pow(v, 3, P) * pow(u * pow(v, 7, P), (P - 5) // 8, P) % P  # the candidate root of u/v
    found = v * x * x % P
    if found == (-u) % P and found != u:
        x = x * ROOT_M1 % P
    elif found != u:
        return None
    if x == 0 and sign:
        return None
    if x & 1 != sign:
        x = P - x
    return (x, y, 1, x * y % P)


def encode(point: tuple) -> bytes:
    """Return the 32-byte encoding of a point (RFC 8032, section 5.1.2)."""
    inverse = pow(point[2], -1, P)
    x, y = point[0] * inverse % P, point[1] * inverse % P
    return (y | ((x & 1) << 255)).to_bytes(32, 'little')


def double(point: tuple) -> tuple:
    """Return the point plus itself (RFC 8032, section 5.1.4)."""
    x, y, z, _ = point
    a, b, c = x * x % P, y * y % P, 2 * z * z % P
    h = a + b
    e, g = h - (x + y) * (x + y), a - b
    f = c + g
    return (e * f % P, g * h % P, f * g % P, e * h % P)


def add(first: tuple, second: tuple) -> tuple:
    """Return the sum of two points (RFC 8032, section 5.1.4)."""
    a = (first[1] - first[0]) * (second[1] - second[0]) % P
    b = (first[1] + first[0]) * (second[1] + second[0]) % P
    c, d = 2 * D * first[3] * second[3] % P, 2 * first[2] * second[2] % P
    e, f, g, h = b - a, d - c, d + c, b + a
    return (e * f % P, g * h % P, f * g % P, e * h % P)


def multiply(scalar: int, point: tuple) -> tuple:
    """Return the point times a scalar that is 0 or more, from the highest bit to the lowest bit."""
    out = NEUTRAL
    for bit in bin(scalar)[2:]:
        out = double(out)
        if bit == '1':
            out = add(out, point)
    return out


def is_neutral(point: tuple) -> bool:
    return point[0] % P == 0 and (point[1] - point[2]) % P == 0


BASE = decode(bytes.fromhex('58' + '66' * 31))  # the base point B: y = 4/5, and x has the sign bit 0


def valid_public_key(public: bytes) -> bool:
    """SGN-SIG-3: the 32 bytes decode to a point, and the point is not a point of small order."""
    point = decode(public)
    return point is not None and not is_neutral(multiply(8, point))


def verify(public: bytes, message: bytes, signature: bytes) -> bool:
    """Tell if a signature passes each condition of SGN-SIG-2 for a public key and the signed bytes.

    The check has no cofactor, and it does not decode `R`: it compares the encoding of `[S]B - [k]A` with `R`.
    """
    if len(signature) != 64:
        return False  # condition 1
    first, s = signature[:32], int.from_bytes(signature[32:], 'little')
    if s >= L:
        return False  # condition 2
    point = decode(public)
    if point is None or is_neutral(multiply(8, point)):
        return False  # condition 3: the key is a valid public key (SGN-SIG-3)
    k = int.from_bytes(hashlib.sha512(first + public + message).digest(), 'little') % L
    minus = (P - point[0], point[1], point[2], P - point[3])  # -A
    return encode(add(multiply(s, BASE), multiply(k, minus))) == first  # condition 4
