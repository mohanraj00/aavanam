"""The shared cases of the signature check (SGN-SIG-1 to SGN-SIG-3).

`signature-cases.json` is the result of `build()`. A test of the reference store and a test of the Go backend
read that file, so the two signature checks agree on the same keys, the same bytes and the same signed objects.
The expected result of each case comes from RFC 8032, from the clause, or from the arithmetic of this module
and of `signer`. No case comes from an implementation under test.

Write the file again after a change: python3 -B conformance/signature_cases.py
"""
from __future__ import annotations

import base64
import hashlib
import json
from pathlib import Path

import signer
from runner import STATEMENT_FORMAT, canonical

KEYS_FORMAT = 'aavanam-statement-keys/v1'
PATH = Path(__file__).resolve().parent / 'signature-cases.json'
ALPHABET = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/'
NEUTRAL = signer.encode((0, 1, 1, 0))

# RFC 8032, section 7.1: the secret key, the public key, the message and the signature of tests 1, 2 and 3 and
# of the test SHA(abc).
RFC_8032 = (
    ('test 1', '9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60',
     'd75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a', '',
     'e5564300c360ac729086e2cc806e828a84877f1eb8e5d974d873e06522490155'
     '5fb8821590a33bacc61e39701cf9b46bd25bf5f0595bbe24655141438e7a100b'),
    ('test 2', '4ccd089b28ff96da9db6c346ec114e0f5b8a319f35aba624da8cf6ed4fb8a6fb',
     '3d4017c3e843895a92b70aa74d1b7ebc9c982ccf2ec4968cc0cd55f12af4660c', '72',
     '92a009a9f0d4cab8720e820b5f642540a2b27b5416503f8fb3762223ebdb69da'
     '085ac1e43e15996e458f3613d0f11d8c387b2eaeb4302aeeb00d291612bb0c00'),
    ('test 3', 'c5aa8df43f9f837bedb7442f31dcb7b166d38535076f094b85ce3a2e0b4458f7',
     'fc51cd8e6218a1a38da47ed00230f0580816ed13ba3303ac5deb911548908025', 'af82',
     '6291d657deec24024827e69c3abe01a30ce548a284743a445e3680d7db5ac3ac'
     '18ff9b538d16f290ae67f760984dc6594a7c15e9716ed28dc027beceea1ec40a'),
    ('test SHA(abc)', '833fe62409237b9d62ec77587520911e9a759cec1d19755b7da901b96dca3d42',
     'ec172b93ad5e563bf4932c70e1245034c35467ef2efd4d64ebf819683467e2bf',
     'ddaf35a193617abacc417349ae20413112e6fa4e89a97ea20a9eeee64b55d39a'
     '2192992a274fc1a836ba3c23a3feebbd454d4423643ce80e2a9ac94fa54ca49f',
     'dc2a4459e7369633a52b1bf277839a00201009a3efbf3ecb69bea2186c26b589'
     '09351fc9ac90b3ecfdfbc7c66431e0303dca179c138ac17ad9bef1177331a704'),
)


def b64(data: bytes) -> str:
    return base64.b64encode(data).decode()


def loose(text: str) -> str:
    """Return a base64 text of the same bytes with unused bits that are not 0."""
    last = len(text.rstrip('=')) - 1
    return text[:last] + ALPHABET[ALPHABET.index(text[last]) + 1] + text[last + 1:]


def point_of(y: int) -> tuple | None:
    x = signer.recover_x(y, 0)
    return None if x is None else (x, y, 1, x * y % signer.P)


def order_8() -> tuple:
    """Return a point of order 8: `[L]P` for the first point P with a small `y` that gives such a point."""
    y = 2
    while True:
        point = point_of(y)
        if point is not None:
            small = signer.multiply(signer.L, point)
            if signer.encode(signer.multiply(4, small)) != NEUTRAL:
                return small
        y += 1


def sign_mixed(seed: bytes, message: bytes, small: tuple) -> tuple[bytes, bytes, int]:
    """Sign with the key `[a]B + T`, where T has order 8. Return the public key, the signature and `k`.

    `[S]B - [k]A` is `R - [k]T`. Thus the signature passes condition 4 of SGN-SIG-2 only if `k` is a multiple
    of 8. A rule that multiplies by the cofactor accepts each of these signatures.
    """
    a, prefix = signer.expand(seed)
    public = signer.encode(signer.add(signer.multiply(a, signer.BASE), small))
    r = int.from_bytes(hashlib.sha512(prefix + message).digest(), 'little') % signer.L
    first = signer.encode(signer.multiply(r, signer.BASE))
    k = int.from_bytes(hashlib.sha512(first + public + message).digest(), 'little') % signer.L
    return public, first + ((r + k * a) % signer.L).to_bytes(32, 'little'), k


def plus_order(signature: bytes) -> bytes:
    """Return the signature with `S + L` in the place of `S`. `[S + L]B` is `[S]B`."""
    return signature[:32] + (int.from_bytes(signature[32:], 'little') + signer.L).to_bytes(32, 'little')


def flip(data: bytes, index: int) -> bytes:
    return data[:index] + bytes([data[index] ^ 1]) + data[index + 1:]


def with_signature(body: dict, name: str, message: bytes | None = None, change=None) -> dict:
    """Return the object with the signature of a test key. The default message is the signed bytes of SGN-SIG-1."""
    if message is None:
        message = body['format'].encode() + b'\n' + canonical(body).encode()
    signature = signer.sign(signer.seed_of(name), message)
    return {**body, 'signature': b64(change(signature) if change else signature)}


def build() -> dict:
    public = {name: signer.public_key(signer.seed_of(name)) for name in ('a', 'b', 'root')}
    small = order_8()
    small_order = [signer.encode(signer.multiply(i, small)) for i in range(8)]
    assert len(set(small_order)) == 8
    large = next(y for y in range(2, 19) if point_of(y) is not None)  # p + y is a second encoding of this y
    no_x = next(y for y in range(2, 100) if point_of(y) is None)
    mixed = {}
    for n in range(200):  # one message for each result of the mixed key
        message = f'mixed order {n}'.encode()
        key, signature, k = sign_mixed(signer.seed_of('mixed'), message, small)
        mixed.setdefault(k % 8 == 0, (key, message, signature))
    assert set(mixed) == {True, False}
    text = b64(public['a'])

    keys = [
        ('the test key a', text, True),
        ('the test key root', b64(public['root']), True),
        ('RFC 8032, test 1', b64(bytes.fromhex(RFC_8032[0][2])), True),
        ('a key of mixed order: a point of large order plus a point of order 8', b64(mixed[True][0]), True),
        *[(f'the point of small order {i}', b64(data), False) for i, data in enumerate(small_order)],
        ('y equal to p: a second encoding of y = 0', b64(signer.P.to_bytes(32, 'little')), False),
        ('y equal to p + 1: a second encoding of the neutral point', b64((signer.P + 1).to_bytes(32, 'little')), False),
        (f'y equal to p + {large}: a second encoding of a point of large order', b64((signer.P + large).to_bytes(32, 'little')), False),
        ('x equal to 0 with the sign bit 1, y = 1', b64(flip(NEUTRAL, 31)[:31] + b'\x80'), False),
        ('x equal to 0 with the sign bit 1, y = p - 1', b64(((signer.P - 1) | (1 << 255)).to_bytes(32, 'little')), False),
        (f'y = {no_x}, which has no x on the curve', b64(no_x.to_bytes(32, 'little')), False),
        ('31 bytes', b64(public['a'][:31]), False),
        ('33 bytes', b64(public['a'] + b'\x00'), False),
        ('a text with unused bits that are not 0', loose(text), False),
        ('a text with no padding', text.rstrip('='), False),
        ('a text with a line feed', text + '\n', False),
        ('no text', '', False),
    ]

    raw = [(f'RFC 8032, {name}', pk, message, signature, True) for name, _, pk, message, signature in RFC_8032]
    _, _, pk, message, signature = (bytes.fromhex(v) if i else v for i, v in enumerate(RFC_8032[1]))
    raw += [
        ('S plus L', pk, message, plus_order(signature), False),
        ('one changed bit of R', pk, message, flip(signature, 0), False),
        ('one changed bit of S', pk, message, flip(signature, 32), False),
        ('one more byte of the message', pk, message + b'\x00', signature, False),
        ('no message', pk, b'', signature, False),
        ('63 bytes of signature', pk, message, signature[:63], False),
        ('65 bytes of signature', pk, message, signature + b'\x00', False),
        ('the key of a different signer', bytes.fromhex(RFC_8032[0][2]), message, signature, False),
        ('31 bytes of key', pk[:31], message, signature, False),
        ('the neutral point as the key, with R the neutral point and S = 0', NEUTRAL, b'each message', NEUTRAL + bytes(32), False),
        ('a second encoding of the neutral point as the key, with R the neutral point and S = 0',
         (signer.P + 1).to_bytes(32, 'little'), b'each message', NEUTRAL + bytes(32), False),
        ('a key of mixed order, k is a multiple of 8', *mixed[True], True),
        ('a key of mixed order, k is not a multiple of 8', *mixed[False], False),
        ('a key of mixed order, S plus L', mixed[True][0], mixed[True][1], plus_order(mixed[True][2]), False),
    ]
    raw = [(name, *(v if isinstance(v, str) else v.hex() for v in (pk, message, signature)), passes)
           for name, pk, message, signature, passes in raw]

    digest = lambda name: 'sha256:' + hashlib.sha256(name.encode()).hexdigest()  # noqa: E731
    statement = {'format': STATEMENT_FORMAT, 'roots': [digest('root 1')], 'time': '2026-05-01T08:00:00Z', 'key_id': 'a'}
    full = {**statement, 'roots': [digest('root 2'), digest('root 1')], 'base': [digest('base 1')],
            'filter': {'equals': {'region': 'β', 'ratio': 1.5, 'whole': 2.0, 'sign': '€'}, 'precedence': ['region']}, 'withheld': [digest('bytes 1')],
            'key_id': 'clé-α'}
    key_set = {'format': KEYS_FORMAT, 'version': 3, 'keys': [{'key_id': 'a', 'public_key': text}, {'key_id': 'clé-α', 'public_key': b64(public['b'])}],
               'compromised': ['old'], 'root': b64(public['root'])}
    as_statement = STATEMENT_FORMAT.encode() + b'\n' + canonical(key_set).encode()
    documents = [
        ('a statement', text, with_signature(statement, 'a'), True),
        ('a statement with each optional field', text, with_signature(full, 'a'), True),
        ('a key set', b64(public['root']), with_signature(key_set, 'root'), True),
        ('a key set with only the necessary fields', b64(public['root']),
         with_signature({'format': KEYS_FORMAT, 'version': 1, 'keys': []}, 'root'), True),
        ('a statement, with the key of a different signer', b64(public['b']), with_signature(statement, 'a'), False),
        ('a statement, with a different root after the signature', text, {**with_signature(statement, 'a'), 'roots': [digest('root 2')]}, False),
        ('a statement, with a different order of the roots after the signature', text,
         {**with_signature(full, 'a'), 'roots': [digest('root 1'), digest('root 2')]}, False),
        ('a statement, with a different time after the signature', text, {**with_signature(statement, 'a'), 'time': '2026-05-01T08:00:01Z'}, False),
        ('a statement, with one more field after the signature', text, {**with_signature(statement, 'a'), 'note': ''}, False),
        ('a statement, with no filter after the signature', text, {k: v for k, v in with_signature(full, 'a').items() if k != 'filter'}, False),
        ('a statement, signed with no format line', text, with_signature(statement, 'a', canonical(statement).encode()), False),
        ('a statement, signed with a text that is not the RFC 8785 encoding', text,
         with_signature(statement, 'a', STATEMENT_FORMAT.encode() + b'\n' + json.dumps(statement).encode()), False),
        ('a statement, signed with its signature field', text,
         with_signature(statement, 'a', STATEMENT_FORMAT.encode() + b'\n' + canonical({**statement, 'signature': ''}).encode()), False),
        ('a key set, signed with the format line of a statement', b64(public['root']), with_signature(key_set, 'root', as_statement), False),
        ('a key set, with a different version after the signature', b64(public['root']), {**with_signature(key_set, 'root'), 'version': 4}, False),
        ('a statement, S plus L', text, with_signature(statement, 'a', change=plus_order), False),
        ('a statement, one changed bit of the signature', text, with_signature(statement, 'a', change=lambda s: flip(s, 63)), False),
        ('a statement, 63 bytes of signature', text, with_signature(statement, 'a', change=lambda s: s[:63]), False),
        ('a statement, a signature text with unused bits that are not 0', text,
         (lambda out: {**out, 'signature': loose(out['signature'])})(with_signature(statement, 'a')), False),
        ('a statement, a signature text with no padding', text,
         (lambda out: {**out, 'signature': out['signature'].rstrip('=')})(with_signature(statement, 'a')), False),
        ('a statement, a key text with unused bits that are not 0', loose(text), with_signature(statement, 'a'), False),
        ('a statement, with no signature', text, statement, False),
    ]
    return {
        'keys': [{'name': n, 'public_key': k, 'valid': v} for n, k, v in keys],
        'raw': [{'name': n, 'public_key': k, 'message': m, 'signature': s, 'passes': p} for n, k, m, s, p in raw],
        'documents': [{'name': n, 'public_key': k, 'document': d, 'passes': p} for n, k, d, p in documents],
    }


def text_of(cases: dict) -> str:
    return json.dumps(cases, indent=1, ensure_ascii=False) + '\n'


if __name__ == '__main__':
    PATH.write_text(text_of(build()), encoding='utf-8')
