"""The sealed form of the reference user store (USR-SEA-1 to USR-SEA-9, docs/design/user-store-encryption.md).

The Python standard library has no AES, so this module has a small AES-256-GCM. It is for the conformance vectors only.
Do not use it for real data: its time depends on the key and on the content, and it is slow."""
from __future__ import annotations

import hmac
import json
import secrets

SEALS = 2 ** 32  # the most seals of one data key (USR-SEA-4)


class KeyRefused(Exception):
    """The key does not agree with the form or with the data key of the store (USR-SEA-5)."""


# AES-256 (FIPS 197) and GCM (NIST SP 800-38D)

def _double(x: int) -> int:
    return (x << 1 ^ (0x11b if x & 0x80 else 0)) & 0xff


def _sbox() -> bytes:
    out, p, q = bytearray(256), 1, 1
    while True:
        p ^= _double(p)  # p times 3, and q divided by 3
        for n in (1, 2, 4):
            q ^= q << n & 0xff
        q ^= 9 if q & 0x80 else 0
        out[p] = 0x63 ^ q ^ (q << 1 | q >> 7) & 0xff ^ (q << 2 | q >> 6) & 0xff ^ (q << 3 | q >> 5) & 0xff ^ (q << 4 | q >> 4) & 0xff
        if p == 1:
            out[0] = 0x63
            return bytes(out)


SBOX = _sbox()
DOUBLE = bytes(_double(x) for x in range(256))
SHIFT = [(n + 4 * (n % 4)) % 16 for n in range(16)]  # ShiftRows, in the order of the columns


class AES256GCM:
    """AES-256-GCM with a nonce of 96 bits and a tag of 128 bits."""

    def __init__(self, key: bytes):
        words = [key[n:n + 4] for n in range(0, 32, 4)]
        constant = 1
        for n in range(8, 60):
            word = words[-1]
            if n % 8 == 0:
                word = bytes(SBOX[b] for b in word[1:] + word[:1])
                word = bytes([word[0] ^ constant]) + word[1:]
                constant = _double(constant)
            elif n % 8 == 4:
                word = bytes(SBOX[b] for b in word)
            words.append(bytes(a ^ b for a, b in zip(words[n - 8], word)))
        self.rounds = [b''.join(words[n:n + 4]) for n in range(0, 60, 4)]
        h = int.from_bytes(self.block(bytes(16)))
        self.powers = []  # the hash key times x^n
        for _ in range(128):
            self.powers.append(h)
            h = h >> 1 ^ (0xe1 << 120 if h & 1 else 0)

    def block(self, data: bytes) -> bytes:
        state = bytes(a ^ b for a, b in zip(data, self.rounds[0]))
        for n in range(1, 15):
            state = bytes(SBOX[state[k]] for k in SHIFT)
            if n < 14:
                mixed = bytearray()
                for c in range(0, 16, 4):
                    column = state[c:c + 4]
                    total = column[0] ^ column[1] ^ column[2] ^ column[3]
                    mixed += bytes(column[k] ^ total ^ DOUBLE[column[k] ^ column[(k + 1) % 4]] for k in range(4))
                state = bytes(mixed)
            state = bytes(a ^ b for a, b in zip(state, self.rounds[n]))
        return state

    def stream(self, nonce: bytes, data: bytes) -> bytes:
        keys = b''.join(self.block(nonce + n.to_bytes(4)) for n in range(2, 2 + (len(data) + 15) // 16))
        return bytes(a ^ b for a, b in zip(data, keys))

    def tag(self, nonce: bytes, secret: bytes, aad: bytes) -> bytes:
        total = 0
        sizes = (8 * len(aad)).to_bytes(8) + (8 * len(secret)).to_bytes(8)
        for part in (aad, secret, sizes):
            for n in range(0, len(part), 16):
                total ^= int.from_bytes(part[n:n + 16].ljust(16, b'\0'))
                product = 0
                for bit in range(128):
                    if total >> 127 - bit & 1:
                        product ^= self.powers[bit]
                total = product
        return (total ^ int.from_bytes(self.block(nonce + b'\0\0\0\1'))).to_bytes(16)

    def seal(self, nonce: bytes, plain: bytes, aad: bytes) -> bytes:
        """The nonce, the encrypted bytes and the tag."""
        secret = self.stream(nonce, plain)
        return nonce + secret + self.tag(nonce, secret, aad)

    def open(self, sealed: bytes, aad: bytes) -> bytes | None:
        """The plain bytes, or None if the check fails."""
        nonce, secret, tag = sealed[:12], sealed[12:-16], sealed[-16:]
        if len(sealed) < 28 or not hmac.compare_digest(tag, self.tag(nonce, secret, aad)):
            return None
        return self.stream(nonce, secret)


# The bytes of the design note

def fields(*parts: bytes) -> bytes:
    return b''.join(len(p).to_bytes(4) + p for p in parts)


def canonical(value) -> str:
    return json.dumps(value, ensure_ascii=False, separators=(',', ':'), sort_keys=True)


def wrap_aad(store_id: str, generation: dict) -> bytes:
    return fields(b'aavanam-user-wrap/v1', store_id.encode(), str(generation['number']).encode(), generation['id'].encode())


def seal_aad(store_id: str, part: str, name: str, number: int | None, links: dict) -> bytes:
    """The sets of the links have one order. `writes` and `erases` are lists, and they keep their order."""
    links = {k: sorted(v, key=canonical) if k in ('affects', 'sources') else v for k, v in links.items()}
    return fields(b'aavanam-user-seal/v1', store_id.encode(), part.encode(), name.encode(),
                  b'' if number is None else str(number).encode(), canonical(links).encode())


def plain_bytes(kind: str, body: bytes) -> bytes:
    return fields(kind.encode()) + body


def parts_of(plain: bytes) -> tuple[str, bytes]:
    size = 4 + int.from_bytes(plain[:4])
    return plain[4:size].decode(), plain[size:]


class Plain:
    """The plain form: the store writes the type and the body as they are."""

    def sync(self) -> None:
        pass

    def renew(self) -> None:
        pass

    def need(self, count: int) -> bool:
        return True

    def put(self, part: str, name: str, number: int | None, links: dict, kind: str, body: bytes) -> tuple[str, bytes]:
        return kind, body

    def take(self, part: str, name: str, number: int | None, links: dict, kind: str, body: bytes) -> tuple[str, bytes]:
        return kind, body


class Sealed(Plain):
    """The sealed form. The table `seal` has the wrapped data key and the count of its seals."""

    SCHEMA = 'CREATE TABLE seal (one INTEGER PRIMARY KEY CHECK (one = 1), wrapped BLOB NOT NULL, seals INTEGER NOT NULL)'

    def __init__(self, db, key: bytes):
        self.db, self.key, self.wrapped = db, AES256GCM(key), None

    def identity(self) -> tuple[str, dict]:
        store_id, number, generation = self.db.execute('SELECT store_id, generation, generation_id FROM store').fetchone()
        return store_id, {'number': number, 'id': generation}

    def renew(self) -> None:
        """Make a new data key, before the first seal of a new or a restored store (USR-SEA-3)."""
        self.db.execute('DELETE FROM seal')
        self.wrap(secrets.token_bytes(32), 'INSERT INTO seal VALUES (1, ?, 0)')
        self.sync()

    def wrap(self, data_key: bytes, statement: str) -> None:
        self.db.execute(statement, (self.key.seal(secrets.token_bytes(12), data_key, wrap_aad(*self.identity())),))

    def unwrap(self, wrapped: bytes) -> bytes:
        data_key = self.key.open(wrapped, wrap_aad(*self.identity()))
        if data_key is None or len(data_key) != 32:
            raise KeyRefused('the key does not open the data key of the store')
        return data_key

    def sync(self) -> None:
        """Get the data key of this transaction. A different process can have changed the key of the application."""
        wrapped = self.db.execute('SELECT wrapped FROM seal').fetchone()[0]
        if wrapped != self.wrapped:
            self.data, self.wrapped = AES256GCM(self.unwrap(wrapped)), wrapped

    def change(self, key: bytes) -> None:
        data_key = self.unwrap(self.db.execute('SELECT wrapped FROM seal').fetchone()[0])
        self.key = AES256GCM(key)
        self.wrap(data_key, 'UPDATE seal SET wrapped = ?')

    def need(self, count: int) -> bool:
        return self.db.execute('SELECT seals FROM seal').fetchone()[0] + count <= SEALS

    def put(self, part, name, number, links, kind, body):
        if not self.need(1):
            raise RuntimeError('the data key cannot make one more seal')  # the operation checked it before (USR-SEA-4)
        self.db.execute('UPDATE seal SET seals = seals + 1')
        aad = seal_aad(self.identity()[0], part, name, number, links)
        return '', self.data.seal(secrets.token_bytes(12), plain_bytes(kind, body), aad)

    def take(self, part, name, number, links, kind, body):
        plain = self.data.open(body, seal_aad(self.identity()[0], part, name, number, links))
        if plain is None:
            raise RuntimeError('the check of a sealed content failed')  # storage_error, with no byte of it (USR-SEA-6)
        return parts_of(plain)
