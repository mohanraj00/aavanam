"""JSON form checks, the canonical encoding and digests (STS-MAL-3 step 1, IDN-CAN-1, IDN-DIG-1)."""
from __future__ import annotations

import hashlib
import json
import math
import re
from decimal import Decimal, InvalidOperation

DIGEST = re.compile(r'sha256:[0-9a-f]{64}')


class FormError(Exception):
    """A JSON text that fails a check of STS-MAL-3 step 1. `codes` has one code for each affected value."""

    def __init__(self, codes: list[str]):
        super().__init__(codes[0])
        self.codes = codes


def digest(data: bytes) -> str:
    return 'sha256:' + hashlib.sha256(data).hexdigest()


def is_digest(value) -> bool:
    return isinstance(value, str) and DIGEST.fullmatch(value) is not None


def kept(text: str) -> bool:
    """A number that is finite as a double and that its canonical form keeps exactly (STS-MAL-3 step 1)."""
    x = float(text)
    if not math.isfinite(x):
        return False
    try:
        return Decimal(text) == Decimal(es_number(x))
    except InvalidOperation:  # an exponent outside the range of Decimal, so the double is 0
        return not any(c in '123456789' for c in text.lower().split('e')[0])


def number_value(text: str):
    """The value of a number with a fraction or an exponent. An integral value is an integer, so the canonical
    form `1e+21` of the integer 10**21 gives the same value (IDN-CAN-1)."""
    x = float(text)
    if not x.is_integer():
        return x
    try:
        return int(Decimal(text))  # exact: kept() compares this value with the canonical form
    except (InvalidOperation, OverflowError, ValueError):
        return int(x)


def valid_string(text: str) -> bool:
    """I-JSON (RFC 7493 section 2.1): no lone surrogates and no Unicode noncharacters."""
    try:
        text.encode('utf-8')
    except UnicodeEncodeError:
        return False
    return not any(0xFDD0 <= ord(c) <= 0xFDEF or ord(c) & 0xFFFE == 0xFFFE for c in text)


_SPACE = re.compile(r'[ \t\n\r]*')
_NUMBER = re.compile(r'(-?(?:0|[1-9][0-9]*))(\.[0-9]+)?([eE][-+]?[0-9]+)?')  # the number of the C scanner of json
_LITERALS = (('null', None), ('true', True), ('false', False))
_CONSTANTS = ('NaN', 'Infinity', '-Infinity')


_LIST = object()  # the entry of an open list in the stack of keys


def deep_loads(text: str, object_pairs_hook=dict, parse_float=float, parse_int=int, parse_constant=None):
    """Return the value of a JSON text as json.loads does, with an explicit stack and no recursion.

    json.loads raises RecursionError for a text with deep nesting. This function accepts the same texts and gives
    the same values, and it raises ValueError for each text that json.loads refuses with ValueError. It is slower,
    so it is only for a text that json.loads cannot read (STS-MAL-3 step 1 gives no limit of the depth).

    Memory: the read uses the memory of the value that it returns, and two stack entries (about 16 bytes) for each
    open object or list. With the default hooks in CPython, the total is less than 64 times the size of the text.
    The largest value for its text is a text of nested lists: 44 times. Thus a limit of the text size is also a
    limit of the memory of the read.
    """
    if text.startswith('\ufeff'):
        raise ValueError('a JSON text does not start with a byte order mark')
    scan = json.decoder.scanstring
    # One entry in each stack for each open object or list. `stack` has its items: the values of a list, which is
    # also the list that the read returns, or the (key, value) pairs of an object. `keys` has the key that waits
    # for its value, or _LIST for a list.
    stack: list[list] = []
    keys: list = []
    i = _SPACE.match(text, 0).end()
    while True:
        c = text[i:i + 1]
        if c == '"':
            value, i = scan(text, i + 1, True)
        elif c in ('{', '['):
            i = _SPACE.match(text, i + 1).end()
            if text[i:i + 1] == ('}' if c == '{' else ']'):
                value, i = (object_pairs_hook([]) if c == '{' else []), i + 1
            else:
                key = _LIST
                if c == '{':
                    key, i = _key(text, i)
                stack.append([])
                keys.append(key)
                continue
        else:
            value, i = _scalar(text, i, parse_float, parse_int, parse_constant)
        while True:  # put the value in its container, and close each container that ends
            i = _SPACE.match(text, i).end()
            if not stack:
                if i != len(text):
                    raise ValueError('extra data after the JSON value')
                return value
            items, key = stack[-1], keys[-1]
            is_object = key is not _LIST
            items.append((key, value) if is_object else value)
            c = text[i:i + 1]
            if c == ('}' if is_object else ']'):
                stack.pop()
                keys.pop()
                value, i = (object_pairs_hook(items) if is_object else items), i + 1
                continue
            if c != ',':
                raise ValueError('expected a comma or the end of a container')
            i = _SPACE.match(text, i + 1).end()
            if is_object:
                keys[-1], i = _key(text, i)
            break


def _key(text: str, i: int) -> tuple[str, int]:
    """Read a key and its colon. Return the key and the position of its value."""
    if text[i:i + 1] != '"':
        raise ValueError('expected a key in double quotes')
    key, i = json.decoder.scanstring(text, i + 1, True)
    i = _SPACE.match(text, i).end()
    if text[i:i + 1] != ':':
        raise ValueError('expected a colon')
    return key, _SPACE.match(text, i + 1).end()


def _scalar(text: str, i: int, parse_float, parse_int, parse_constant):
    """Read a literal, a number or a constant at the position. Return the value and the next position."""
    for word, value in _LITERALS:
        if text.startswith(word, i):
            return value, i + len(word)
    m = _NUMBER.match(text, i)
    if m:
        whole, fraction, exponent = m.groups()
        if fraction or exponent:
            return parse_float(whole + (fraction or '') + (exponent or '')), m.end()
        return parse_int(whole), m.end()
    for word in _CONSTANTS:
        if text.startswith(word, i):
            if parse_constant is None:
                return float(word), i + len(word)
            return parse_constant(word), i + len(word)
    raise ValueError('expected a JSON value')


def loads(text: str, **hooks):
    """json.loads, also for a text whose depth is more than json.loads can read."""
    try:
        return json.loads(text, **hooks)
    except RecursionError:
        return deep_loads(text, **hooks)


def parse(text: str):
    """Return the value of a JSON text. Raise FormError with the codes of the first check that fails."""
    duplicates, outside = [], []

    def pairs(items):
        seen = set()
        for k, _ in items:  # a set, so the check is linear in the number of keys
            if k in seen:
                duplicates.append(k)
            seen.add(k)
        return dict(items)

    def number(s):
        if not kept(s):
            outside.append(s)
            return 0
        return number_value(s)

    def integer(s):
        if not kept(s):
            outside.append(s)
            return 0  # the parse fails, so the value has no use, and a long token is not converted
        return int(s)

    def constant(s):
        raise ValueError(s)  # NaN and Infinity are not JSON

    hooks = {'object_pairs_hook': pairs, 'parse_float': number, 'parse_int': integer, 'parse_constant': constant}
    try:
        try:
            value = json.loads(text, **hooks)
        except RecursionError:  # a text with deep nesting is still a JSON text (STS-MAL-3 step 1)
            duplicates.clear()
            outside.clear()
            value = deep_loads(text, **hooks)
    except ValueError:
        raise FormError(['malformed_json']) from None
    if duplicates:
        raise FormError(['duplicate_key'] * len(duplicates))
    outside += [s for s in strings(value) if not valid_string(s)]
    if outside:
        raise FormError(['non_ijson_value'] * len(outside))
    return value


def strings(value):
    """Yield each key and each string value, with no recursion."""
    todo = [value]
    while todo:
        value = todo.pop()
        if isinstance(value, str):
            yield value
        elif isinstance(value, dict):
            yield from value
            todo += value.values()
        elif isinstance(value, list):
            todo += value


def is_ijson(value) -> bool:
    """A JSON value that agrees with I-JSON (RFC 7493), with no recursion."""
    todo = [value]
    while todo:
        value = todo.pop()
        if isinstance(value, dict):
            if not all(isinstance(k, str) and valid_string(k) for k in value):
                return False
            todo += value.values()
        elif isinstance(value, list):
            todo += value
        elif isinstance(value, str):
            if not valid_string(value):
                return False
        elif isinstance(value, bool) or value is None:
            continue
        elif isinstance(value, int):
            if not kept(str(value)):
                return False
        elif not (isinstance(value, float) and math.isfinite(value)):  # a double keeps its canonical form
            return False
    return True


def detached(value):
    """Return a copy of a JSON value that shares no object or list with it, with no recursion."""
    top: list = [None]
    todo = [(top, 0, value)]
    while todo:
        parent, key, value = todo.pop()
        if isinstance(value, dict):
            parent[key] = {}
            todo += [(parent[key], k, v) for k, v in value.items()]
        elif isinstance(value, list):
            parent[key] = [None] * len(value)
            todo += [(parent[key], i, v) for i, v in enumerate(value)]
        else:
            parent[key] = value
    return top[0]


def es_number(x: float) -> str:
    """Return the ECMAScript form of a finite number (RFC 8785 section 3.2.2.3)."""
    if x == 0:
        return '0'
    if x < 0:
        return '-' + es_number(-x)
    _, digits, exp = Decimal(repr(x)).as_tuple()
    d = ''.join(map(str, digits)).rstrip('0')
    k, n = len(d), len(digits) + exp
    if k <= n <= 21:
        return d + '0' * (n - k)
    if 0 < n <= 21:
        return d[:n] + '.' + d[n:]
    if -6 < n <= 0:
        return '0.' + '0' * -n + d
    return (d if k == 1 else d[0] + '.' + d[1:]) + 'e' + f'{n - 1:+d}'


class _Token(str):
    """A part of the canonical text that is already encoded."""


def canonical(value) -> str:
    """Return the RFC 8785 form of a JSON value, with no recursion (IDN-CAN-1)."""
    out, todo = [], [value]
    while todo:
        value = todo.pop()
        if isinstance(value, _Token):
            out.append(value)
        elif isinstance(value, dict):
            parts = []
            for k in sorted(value, key=lambda k: k.encode('utf-16-be')):
                parts += [_Token(','), _Token(json.dumps(k, ensure_ascii=False) + ':'), value[k]]
            todo += [_Token('}'), *reversed(parts[1:]), _Token('{')]
        elif isinstance(value, list):
            parts = [x for v in value for x in (_Token(','), v)]
            todo += [_Token(']'), *reversed(parts[1:]), _Token('[')]
        elif isinstance(value, bool) or value is None or isinstance(value, str):
            out.append(json.dumps(value, ensure_ascii=False))
        else:
            out.append(es_number(float(value)))
    return ''.join(out)


def revision(value) -> str:
    """Return the digest of the canonical form in UTF-8 (IDN-CAN-2)."""
    return digest(canonical(value).encode('utf-8'))
