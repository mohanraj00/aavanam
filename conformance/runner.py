"""Run the conformance vectors against an implementation through an adapter.

Usage: python3 -B conformance/runner.py --adapter null_adapter:NullAdapter [--expect FILE] [vector-id ...]
"""
from __future__ import annotations

import argparse
import base64
import copy
import hashlib
import importlib
import json
import math
import sys
from collections import Counter
from decimal import Decimal
from pathlib import Path

HERE = Path(__file__).resolve().parent
VECTORS = HERE / 'vectors'
sys.path.insert(0, str(HERE.parent / 'tools'))
import check_spec  # noqa: E402
import signer  # noqa: E402
BASE_PROFILE = 'aavanam/base/v1'
NOT_READ = {'unsupported_operation', 'reserved_profile'}
ENVELOPE_FIELDS = ('status', 'reasons', 'operation', 'operation_profile', 'context')


class VectorError(Exception):
    """The vector does not agree with the format in conformance/README.md."""


def load(root: Path = VECTORS) -> dict[str, dict]:
    """Return each vector under `root` by its ID, the path without `.json`."""
    vectors = {}
    for path in sorted(root.rglob('*.json')):
        vid = path.relative_to(root).with_suffix('').as_posix()
        try:
            vectors[vid] = json.loads(path.read_text())
        except json.JSONDecodeError as e:
            raise VectorError(f'{vid}: not valid JSON: {e}') from None
    return vectors


def digest(data: bytes) -> str:
    return 'sha256:' + hashlib.sha256(data).hexdigest()


RAW_FORMAT = 'aavanam-bundle-raw/v1'  # BUN-RAW-1
RAW_FAULTS = ('raw_digest', 'raw_truncated', 'raw_trailing', 'raw_format', 'raw_manifest', 'raw_size_large', 'raw_size_beyond',
              'raw_deep')
# The size of the added entry of `raw_size_large` and of `raw_size_beyond`: the largest integer below the limit
# of BUN-RAW-6 (2**63) that an I-JSON number gives exactly, and the canonical form of 2**63 (STS-MAL-3 step 1).
RAW_SIZES = {'raw_size_large': 9223372036854775000, 'raw_size_beyond': 9223372036854776000}
RAW_DEPTH = 1_000_000  # the nesting depth of the manifest line of `raw_deep`
STATEMENT_FORMAT = 'aavanam-root-statement/v1'  # SGN-STM-1
SIGNATURE_FAULTS = ('signature', 'high_s', 'signature_text')  # the faults of `signed`
BASE64 = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/'
STATEMENT_TIME = '2026-05-01T08:00:00Z'  # the `time` of a statement of the runner, if the vector gives none
EXTRA_PAYLOAD = b'aavanam-vector extra payload'  # bytes that no descriptor of a vector names (SGN-IMP-4)


def signed(value: dict, key: str, fault: str | None = None) -> dict:
    """Return the signed object with the signature of the test key `key` in its field `signature` (SGN-SIG-1, SGN-SIG-2).

    The runner makes the signed bytes from the clause: the `format`, one line feed byte, then the RFC 8785
    encoding of the object without `signature`. The fault `signature` changes one bit of the signature. The fault
    `high_s` puts `S + L` in the place of `S`: `[S + L]B` is `[S]B`, and only condition 2 of SGN-SIG-2 refuses it.
    The fault `signature_text` gives a text of the same bytes with an unused bit that is not 0 (SGN-SIG-3).
    """
    body = {k: v for k, v in value.items() if k != 'signature'}
    message = str(body.get('format')).encode('utf-8') + b'\n' + canonical(body).encode('utf-8')
    signature = signer.sign(signer.seed_of(key), message)
    if fault == 'signature':
        signature = bytes([signature[0] ^ 1]) + signature[1:]
    elif fault == 'high_s':
        signature = signature[:32] + (int.from_bytes(signature[32:], 'little') + signer.L).to_bytes(32, 'little')
    elif fault not in (None, 'signature_text'):
        raise VectorError(f'unknown signature fault {fault}')
    text = base64.b64encode(signature).decode()
    if fault == 'signature_text':  # 64 bytes give 88 characters; the last one before the padding has 4 unused bits
        text = text[:-3] + BASE64[BASE64.index(text[-3]) + 1] + '=='
    return {**body, 'signature': text}


def statement_of(bundle: dict, spec: dict) -> dict:
    """Return the statement of a bundle, signed with the test key `key` of `spec` (SGN-STM-1, SGN-STM-2).

    `key_id` is the name of the key, or the `key_id` of `spec`. `requires` is the field `requires` of the
    statement, with its handles expanded (SGN-STM-5). The fault `drop_time` removes the field `time`, and the
    fault `drop_requires` removes the field `requires`, after the signature.
    """
    if not isinstance(spec, dict) or not isinstance(spec.get('key'), str) \
            or set(spec) - {'key', 'key_id', 'time', 'of', 'fault', 'requires'}:
        raise VectorError('a statement of a bundle handle needs a key, and has only key, key_id, time, of, fault and requires')
    fault = spec.get('fault')
    body = {'format': STATEMENT_FORMAT, 'roots': bundle['roots'], **{f: bundle[f] for f in ('base', 'filter', 'withheld') if f in bundle},
            **({'requires': spec['requires']} if 'requires' in spec else {}),
            'time': spec.get('time', STATEMENT_TIME), 'key_id': spec.get('key_id', spec['key'])}
    out = signed(body, spec['key'], fault if fault in SIGNATURE_FAULTS else None)
    if fault == 'drop_time':
        del out['time']
    elif fault == 'drop_requires' and 'requires' in out:
        del out['requires']
    elif fault not in (None, *SIGNATURE_FAULTS):
        raise VectorError(f'unknown statement fault {fault}')
    return out


class StepProblem(Exception):
    """The implementation did not give a value that the step needs. The step fails."""


def raw_form(bundle: dict, name: str = RAW_FORMAT) -> tuple[bytes, bytes]:
    """Return the manifest line and the payload section of a raw form of a bundle (BUN-RAW-1 to BUN-RAW-3).

    The entries are in ascending digest order. The runner makes this form from the clauses, with no call to an implementation.
    """
    data = {k: base64.b64decode(v, validate=True) for k, v in sorted(bundle['payloads'].items())}
    manifest = {**bundle, 'format': name, 'payloads': [{'digest': k, 'size': len(v)} for k, v in data.items()]}
    line = json.dumps(manifest, sort_keys=True, separators=(',', ':'), ensure_ascii=True, allow_nan=False).encode() + b'\n'
    return line, b''.join(data.values())


def raw_problem(data, bundle: dict) -> str | None:
    """Check that `data` is a raw form of the bundle (BUN-RAW-1 to BUN-RAW-3)."""
    if not isinstance(data, bytes) or b'\n' not in data:
        return 'the raw form is not a byte sequence with a manifest line (BUN-RAW-1)'
    line, _, section = data.partition(b'\n')
    try:
        manifest = json.loads(line.decode('utf-8'), object_pairs_hook=unique_keys)
    except ValueError:
        return 'the manifest line of the raw form is not the text of one JSON object (BUN-RAW-1)'
    if not isinstance(manifest, dict) or manifest.get('format') != RAW_FORMAT or set(manifest) != set(bundle):
        return 'the manifest of the raw form does not have the format and the fields of its bundle (BUN-RAW-1, BUN-RAW-3)'
    same = {k: v for k, v in bundle.items() if k not in ('format', 'payloads')}
    if json.dumps({k: manifest[k] for k in same}, sort_keys=True) != json.dumps(same, sort_keys=True):
        return 'the manifest of the raw form does not have the roots, descriptors, withheld, filter and base of its bundle (BUN-RAW-3)'
    entries = manifest.get('payloads')
    if not (isinstance(entries, list) and all(isinstance(e, dict) and set(e) == {'digest', 'size'} and isinstance(e['digest'], str)
                                              and isinstance(e['size'], int) and not isinstance(e['size'], bool) and e['size'] >= 0
                                              for e in entries)
            and len({e['digest'] for e in entries}) == len(entries)):
        return 'the payloads of the raw manifest are not a list of entries with different digests (BUN-RAW-1)'
    found, at = {}, 0
    for e in entries:
        piece = section[at:at + e['size']]
        if len(piece) != e['size'] or digest(piece) != e['digest']:
            return f'the payload section does not have the bytes of the entry {e["digest"]} (BUN-RAW-2)'
        found[e['digest']] = base64.b64encode(piece).decode()
        at += e['size']
    if at != len(section):
        return 'the payload section has bytes after the last entry (BUN-RAW-2)'
    if found != bundle['payloads']:
        return 'the entries of the raw form are not the payloads of its bundle (BUN-RAW-3)'
    return None


class Expander:
    """Replace the handles of one vector with values for the adapter."""

    def __init__(self, vid: str, vector: dict):
        self.vid = vid
        self.payloads = vector.get('payloads', {})
        self.refs: dict[str, str] = {}
        self.contexts: dict[str, str] = {}
        self.grants: dict[str, str] = {}
        self.user: dict = {}  # the last envelope of the user store (USR-PRF-5)
        self.bundles: dict[str, dict] = {}
        self.stored: dict[str, str] = {}
        self.encode = None  # the raw form of a bundle from the implementation of the current step (BUN-RAW-3)

    def payload(self, name: str, fault: str | None, sent: dict[str, str]) -> dict:
        if name not in self.payloads:
            raise VectorError(f'{self.vid}: unknown payload {name}')
        decl = self.payloads[name]
        if 'records' in decl:
            data = self.records(decl)
        else:
            data = decl['text'].encode() if 'text' in decl else base64.b64decode(decl['base64'], validate=True)
        value = {'digest': digest(data), 'media_type': decl['media_type'], 'size': len(data)}
        if fault == 'digest':
            value['digest'] = digest(data + b' fault')
        elif fault == 'size':
            value['size'] += 1
        elif fault is not None:
            raise VectorError(f'{self.vid}: unknown payload fault {fault}')
        if decl.get('stored', True):
            sent[value['digest']] = base64.b64encode(data).decode()
        return value

    def records(self, decl: dict) -> bytes:
        """Return the bytes of a payload of vector records: the digest bytes of the reference, then one byte for each
        element (IDX-VEC-3). The runner makes them from the clause, with no call of an implementation. The records
        are in ascending order of the reference. With the order `descending`, they are in the opposite order."""
        found = []
        for record in decl['records']:
            key, vector = self.value(record['key'], {}), self.value(record['vector'], {})
            found.append(bytes.fromhex(key.removeprefix('sha256:')) + bytes(x & 0xff for x in vector))
        return b''.join(sorted(found, reverse=decl.get('order') == 'descending'))

    def bundle(self, name: str, fault: str | None, form: str | None = None, encoder: str | None = None,
               statement: dict | None = None, other: str | None = None, repeat: int | None = None):
        """Return the bundle, or a raw form of it as bytes if `form` is `raw` (BUN-RAW-3). With `statement`,
        the bundle has a statement that the runner makes and signs before it plants a fault (SGN-STM-2). With
        `repeat`, the list `roots` of the bundle and of its statement has each root `repeat` times (BUN-MAN-1)."""
        if name not in self.bundles or (other is not None and other not in self.bundles):
            raise VectorError(f'{self.vid}: bundle handle {name if name not in self.bundles else other} is not bound')
        if repeat is not None and (type(repeat) is not int or repeat < 2):
            raise VectorError(f'{self.vid}: repeat_roots of bundle {name} is not an integer of 2 or more')
        value = copy.deepcopy(self.bundles[name])
        if repeat:
            value['roots'] = value['roots'] * repeat
        if statement is not None:
            # The statement is the statement of the bundle `of`, or of this bundle with no fault. Thus a fault
            # of the bundle comes after the signature, as a change by a different party does (SGN-IMP-2).
            source = statement.get('of', name) if isinstance(statement, dict) else name
            if source not in self.bundles:
                raise VectorError(f'{self.vid}: bundle handle {source} is not bound')
            if isinstance(statement, dict) and 'requires' in statement:
                statement = {**statement, 'requires': self.value(statement['requires'], {})}
            try:
                source = copy.deepcopy(self.bundles[source])
                if repeat:  # the statement has the roots of the bundle, as the same list (SGN-STM-2)
                    source['roots'] = source['roots'] * repeat
                value['statement'] = statement_of(source, statement)
            except VectorError as e:
                raise VectorError(f'{self.vid}: {e}') from None
        if form not in (None, 'raw') or encoder not in (None, 'store') or (encoder and (form != 'raw' or fault)) \
                or (fault in RAW_FAULTS and form != 'raw'):
            raise VectorError(f'{self.vid}: bundle {name} has a form, an encoder or a fault that the runner does not have')
        if form == 'raw' and encoder == 'store':
            # The implementation makes the raw form. The runner checks it against the clauses before the step uses it.
            try:
                data = self.encode(value)
            except Exception as e:  # noqa: BLE001  an implementation with no raw form fails this step only
                raise StepProblem(f'the adapter did not give the raw form of the bundle: {e!r} (BUN-RAW-3)') from None
            if problem := raw_problem(data, value):
                raise StepProblem(problem)
            return data
        if form == 'raw' and fault in RAW_FAULTS + (None,):
            line, section = raw_form(value, 'aavanam-bundle/v1' if fault == 'raw_format' else RAW_FORMAT)
            if fault in ('raw_digest', 'raw_truncated') and not section:
                raise VectorError(f'{self.vid}: bundle {name} has no payload bytes for {fault}')
            if fault in ('raw_digest', 'raw_size_large', 'raw_size_beyond'):  # the first entry has bytes with a different digest (BUN-RAW-4 step 3)
                manifest = json.loads(line)
                first = next(e['size'] for e in manifest['payloads'])
                if not first:
                    raise VectorError(f'{self.vid}: the first payload of bundle {name} is empty')
                section = bytes([section[0] ^ 1]) + section[1:]
                if fault in RAW_SIZES:  # and a last entry that has no bytes in the section, with a size near the limit of BUN-RAW-6
                    if digest(EXTRA_PAYLOAD) in {e['digest'] for e in manifest['payloads']} | set(manifest.get('withheld', [])):
                        raise VectorError(f'{self.vid}: bundle {name} already has the digest of the added entry')
                    manifest['payloads'].append({'digest': digest(EXTRA_PAYLOAD), 'size': RAW_SIZES[fault]})
                    line = json.dumps(manifest, sort_keys=True, separators=(',', ':'), ensure_ascii=True, allow_nan=False).encode() + b'\n'
            elif fault == 'raw_truncated':  # the payload section ends before the bytes of the last entry
                section = section[:-1]
            elif fault == 'raw_trailing':  # one byte after the last entry (BUN-RAW-4 step 4)
                section += b'\x00'
            elif fault == 'raw_manifest':  # the manifest line is not a JSON text (BUN-RAW-4 step 1)
                line = line[:len(line) // 2] + b'\n'
            elif fault == 'raw_deep':  # a JSON text of nested lists, not an object (BUN-RAW-4 step 2)
                line = b'[' * RAW_DEPTH + b']' * RAW_DEPTH + b'\n'
            return line + section
        if fault == 'drop_payload':
            payloads = value.get('payloads') if isinstance(value, dict) else None
            if not isinstance(payloads, dict) or not payloads:
                raise VectorError(f'{self.vid}: bundle {name} has no payload to drop')
            del payloads[min(payloads)]
        elif fault == 'drop_withheld':
            if not value.get('withheld'):
                raise VectorError(f'{self.vid}: bundle {name} has no withheld digest to drop')
            del value['withheld']
        elif fault == 'format':
            value['format'] = 'sample/bundle/v1'
        elif fault == 'format_major':
            value['format'] = 'aavanam-bundle/v2'  # a different major version of the format (MIG-MAJ-2)
        elif fault in ('withheld_size', 'withheld_excerpt_range'):
            # Plant a fault behind absent bytes, with a valid root revision (BUN-IMP-9, BUN-IMP-10).
            schemas = check_spec.schemas()
            descriptors = [json.loads(t) for t in value['descriptors']]
            roots = value['roots']
            matches = [(n, d) for n, d in enumerate(descriptors) if len(roots) == 1 and revision(d, schemas) == roots[0]]
            if len(matches) != 1:
                raise VectorError(f'{self.vid}: bundle {name} needs one root descriptor for {fault}')
            n, desc = matches[0]
            if desc.get('payload', {}).get('digest') not in value.get('withheld', []):
                raise VectorError(f'{self.vid}: bundle {name} root has no withheld payload for {fault}')
            if fault == 'withheld_size':
                desc['payload']['size'] += 1
            else:
                if desc.get('kind') != 'excerpt' or not desc.get('ranges'):
                    raise VectorError(f'{self.vid}: bundle {name} root is not an excerpt for {fault}')
                desc['ranges'][-1]['end'] += 1
            value['descriptors'][n] = canonical(desc)
            value['roots'] = [revision(desc, schemas)]
        elif fault == 'filter_form':
            value['filter'] = {}  # An empty filter fails the form check (DSC-FLT-8, BUN-FLT-4).
        elif fault == 'merge':  # the descriptors and the payloads of a second bundle; the roots stay (SGN-IMP-4)
            if other is None:
                raise VectorError(f'{self.vid}: the fault merge of bundle {name} needs a second bundle in `with`')
            more = self.bundles[other]
            value['descriptors'] += [t for t in more['descriptors'] if t not in value['descriptors']]
            value['payloads'] = {**more['payloads'], **value['payloads']}
        elif fault == 'extra_payload':  # bytes that no descriptor of the bundle names (SGN-IMP-4)
            value['payloads'][digest(EXTRA_PAYLOAD)] = base64.b64encode(EXTRA_PAYLOAD).decode()
        elif fault == 'withhold_payload':  # the payload with the lowest digest becomes a withheld digest (BUN-IMP-9)
            if not value.get('payloads'):
                raise VectorError(f'{self.vid}: bundle {name} has no payload to withhold')
            lowest = min(value['payloads'])
            del value['payloads'][lowest]
            value['withheld'] = sorted([*value.get('withheld', []), lowest])
        elif fault is not None:
            raise VectorError(f'{self.vid}: unknown bundle fault {fault}')
        if form == 'raw':
            return b''.join(raw_form(value))  # a fault of BUN-MAN-1 in a raw form
        return value

    def value(self, v, sent: dict[str, str]):
        if isinstance(v, list):
            return [self.value(x, sent) for x in v]
        if not isinstance(v, dict):
            return v
        if '$ref' in v:
            if v['$ref'] not in self.refs:
                raise VectorError(f'{self.vid}: handle {v["$ref"]} is not bound')
            return self.refs[v['$ref']]
        if '$context' in v:
            if v['$context'] not in self.contexts:
                raise VectorError(f'{self.vid}: context handle {v["$context"]} is not bound')
            return self.contexts[v['$context']]
        if '$grant' in v:
            if v['$grant'] not in self.grants:
                raise VectorError(f'{self.vid}: grant handle {v["$grant"]} is not bound')
            return self.grants[v['$grant']]
        if '$text' in v:  # the base64 text of the UTF-8 bytes (USR-PRF-7)
            return base64.b64encode(v['$text'].encode()).decode()
        if '$user' in v:  # a value of the store that the vector cannot know, for example the generation (USR-ID-2)
            if v['$user'] == 'generation_id':  # a restore gives the number, and the ID is random (USR-BAK-8)
                return (self.user.get('generation') or {}).get('id')
            return self.user.get(v['$user'])
        if '$bundle' in v:
            return self.bundle(v['$bundle'], v.get('fault'), v.get('form'), v.get('encoder'), v.get('statement'), v.get('with'),
                               v.get('repeat_roots'))
        if '$key' in v:  # the public key of a test key (SGN-SIG-3)
            return base64.b64encode(signer.public_key(signer.seed_of(v['$key']))).decode()
        if '$signed' in v:  # a signed object, for example a key set document (SGN-KEY-4)
            body = self.value(v['$signed'], sent)
            if not isinstance(body, dict) or not isinstance(v.get('key'), str):
                raise VectorError(f'{self.vid}: a $signed handle needs an object and a key')
            try:
                return signed(body, v['key'], v.get('fault'))
            except VectorError as e:
                raise VectorError(f'{self.vid}: {e}') from None
        if '$repeat' in v:  # a list with one value many times, for example a vector with the largest dimensions
            return [self.value(v['$repeat'], sent)] * v['count']
        if '$absent' in v:
            return digest(f'aavanam-vector absent {v["$absent"]}'.encode())
        if '$payload' in v:
            return self.payload(v['$payload'], v.get('fault'), sent)
        if '$digest' in v:
            return self.payload(v['$digest'], None, {})['digest']
        return {k: self.value(x, sent) for k, x in v.items()}

    def request(self, operation: str, request: dict) -> tuple[dict, list[str | None]]:
        """Return the adapter request and the handle of each `put` descriptor."""
        sent: dict[str, str] = {}
        if operation != 'put' or 'descriptors' not in request:  # a user store does not check the input of a put (USR-PRF-4)
            return self.value(request, sent), []
        texts, names = [], []
        for entry in request['descriptors']:
            if 'raw' in entry:
                texts.append(entry['raw'])
            else:
                value = self.value(entry['value'], sent)
                texts.append(json.dumps(value, ensure_ascii=False, separators=(',', ':'), sort_keys=True))
            names.append(entry.get('as'))
        return {'descriptors': texts, 'payloads': sent}, names


def codes(reasons, where: str, problems: list[str]) -> list[str]:
    if not isinstance(reasons, list):
        problems.append(f'{where}: reasons is not a list')
        return []
    out = []
    for r in reasons:
        if not (isinstance(r, dict) and isinstance(r.get('code'), str)
                and isinstance(r.get('refs'), list) and isinstance(r.get('capabilities'), list)):
            problems.append(f'{where}: a reason does not have code, refs and capabilities (STS-RSN-2): {r}')
            continue
        out.append(r['code'])
    return sorted(out)


def same(value):
    """Return a value that is equal for two JSON values only if they have the same JSON types and values."""
    if isinstance(value, bool) or value is None:
        return (type(value).__name__, value)
    if isinstance(value, (int, float)):
        return ('number', value)
    if isinstance(value, list):
        return ('array', [same(x) for x in value])
    if isinstance(value, dict):
        return ('object', sorted((k, same(x)) for k, x in value.items()))
    return (type(value).__name__, value)


def detail_problems(details: list[dict], reasons, where: str) -> list[str]:
    """Compare each reason code with its sorted `refs` or `capabilities`, as `reason_details` gives them (STS-RSN-2)."""
    keys = [k for k in ('refs', 'capabilities') if all(k in r for r in details)]
    want = sorted([r['code'], *(sorted(r[k]) for k in keys)] for r in details)
    have = [r for r in reasons if isinstance(r, dict)] if isinstance(reasons, list) else []
    if not all(isinstance(r.get('code'), str) for r in have):
        return [f'{where}: a reason has a code that is not a string (STS-RSN-2)']
    if not all(isinstance(r.get(k), list) and all(isinstance(x, str) for x in r[k]) for r in have for k in keys):
        return [f'{where}: a reason has {" or ".join(keys)} that is not a list of strings (STS-RSN-2)']
    got = sorted([r.get('code'), *(sorted(r[k]) for k in keys)] for r in have)
    return [] if got == want else [f'{where}: the reasons with {" and ".join(keys)} are {got}, not {want} (STS-RSN-2)']


def item_problems(e: dict, a: dict, where: str) -> list[str]:
    """Return the differences between an expected and an actual item."""
    problems = []
    if a.get('status') != e['status']:
        problems.append(f'{where}: status is {a.get("status")!r}, not {e["status"]!r}')
    got = codes(a.get('reasons'), where, problems)
    if got != sorted(e['reasons']):
        problems.append(f'{where}: reasons are {got}, not {sorted(e["reasons"])}')
    for k, v in sorted(e.get('fields', {}).items()):
        if k not in a or same(a[k]) != same(v):
            problems.append(f'{where}: {k} is {a.get(k, "absent")!r}, not {v!r}')
    if 'no_other_fields' in e:
        other = sorted(set(a) - set(e.get('fields', {})) - set(e['no_other_fields']) - {'status', 'reasons'})
        if other:
            problems.append(f'{where}: the item has the fields {other}, which the vector does not permit')
    if 'reason_details' in e:
        problems += detail_problems(e['reason_details'], a.get('reasons'), where)
    return problems


def match(expected: list[dict], actual: list[dict], used: frozenset = frozenset()) -> bool:
    """Return True if each expected item matches a different actual item."""
    if not expected:
        return True
    return any(i not in used and isinstance(a, dict) and not item_problems(expected[0], a, '')
               and match(expected[1:], actual, used | {i}) for i, a in enumerate(actual))


def compare(expect: dict, actual, operation: str) -> list[str]:
    """Return the differences between an expected and an actual envelope. Handles in `expect` are replaced."""
    if not isinstance(actual, dict):
        return [f'the result is not a JSON object: {actual!r}']
    problems = [f'envelope has no field {f} (STS-ENV-1)' for f in ENVELOPE_FIELDS if f not in actual]
    if actual.get('operation') != operation:
        problems.append(f'operation is {actual.get("operation")!r}, not {operation!r}')
    if actual.get('status') != expect['status']:
        problems.append(f'status is {actual.get("status")!r}, not {expect["status"]!r}')
    got = codes(actual.get('reasons'), 'envelope', problems)
    if got != sorted(expect['reasons']):
        problems.append(f'reasons are {got}, not {sorted(expect["reasons"])}')
    if 'reason_details' in expect:
        problems += detail_problems(expect['reason_details'], actual.get('reasons'), 'envelope')
    for k, v in sorted(expect.get('fields', {}).items()):
        if k not in actual or same(actual[k]) != same(v):
            problems.append(f'envelope: {k} is {actual.get(k, "absent")!r}, not {v!r}')
    items = actual.get('items')
    if 'items' in actual:
        if not isinstance(items, list):
            return problems + ['items is not a list']
        for i, a in enumerate(items):
            if not isinstance(a, dict) or 'status' not in a or 'reasons' not in a:
                problems.append(f'item {i} does not have status and reasons (STS-ENV-2)')
            elif 'items' not in expect:
                got_item = codes(a['reasons'], f'item {i}', problems)
                status = a['status']
                if not isinstance(status, str) or status not in ITEM_STATUSES or (status == 'ok') != (got_item == []):
                    problems.append(f'item {i} has status {status!r} with reasons {got_item} (STS-SET-1, STS-RSN-1)')
                elif wrong := [c for c in got_item if not check_spec.EXT_CODE.match(c) and REASON_STATUS.get(c) != status]:
                    problems.append(f'item {i} has status {status!r} with reasons {wrong} of other statuses (STS-RSN-3)')
    if 'items' in expect:
        if not isinstance(items, list) or len(items) != len(expect['items']):
            n = len(items) if isinstance(items, list) else 'no'
            return problems + [f'result has {n} items, not {len(expect["items"])}']
        if expect.get('unordered'):
            if not match(expect['items'], items):
                problems.append('the items do not match the expected items in any order')
            return problems
        for i, (e, a) in enumerate(zip(expect['items'], items)):
            if isinstance(a, dict):
                problems += item_problems(e, a, f'item {i}')
    return problems


def es_number(x: float) -> str:
    """Return the ECMAScript form of a finite number, as RFC 8785 section 3.2.2.3 requires."""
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
    e = f'{n - 1:+d}'
    return (d if k == 1 else d[0] + '.' + d[1:]) + 'e' + e


class _Token(str):
    """A part of the canonical text that is already encoded."""


def canonical(value) -> str:
    """Return the JSON canonical form of RFC 8785 (IDN-CAN-1). It uses no recursion, so any depth that JSON parses is valid."""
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
            out.append(es_number(finite(value)))
    return ''.join(out)


def finite(value) -> float:
    try:
        x = float(value) if isinstance(value, (int, float)) else math.nan
    except OverflowError:
        x = math.inf
    if not math.isfinite(x):
        raise ValueError(f'{value!r} is not a finite JSON number (RFC 8785 section 3.2.2.3)')
    return x


def revision(descriptor, schemas: dict) -> str:
    """Return the descriptor revision: the digest of the canonical form (IDN-CAN-1, IDN-CAN-2)."""
    return digest(canonical(normal(descriptor, schemas)).encode('utf-8'))


def lock_descriptor(operation: str, request: dict, view=None) -> dict:
    """Return the lock that an ok lock operation writes for a request (LCK-EXE-4, LCK-BLD-3). `view` is the
    base snapshot and the layer of a layered context, or None (LYR-LCK-1). The lock has the `indexes` of the request (IDX-LCK-3)."""
    kind, fields = {'execution_inputs': ('execution-lock', ('binding_set', 'context_inputs', 'requires', 'indexes', 'consumer', 'completeness')),
                    'build_inputs': ('build-lock', ('inputs', 'requires', 'indexes', 'consumer', 'completeness'))}[operation]
    return {'descriptor_profile': BASE_PROFILE, 'kind': kind, **{f: request[f] for f in fields if f in request},
            **({'view': view} if view else {})}


def snapshot_descriptor(request: dict) -> dict:
    """Return the snapshot that an ok create_snapshot writes for a request (PUB-SNP-1)."""
    return {**request, 'descriptor_profile': BASE_PROFILE, 'kind': 'snapshot'}


def candidate_identity(request: dict) -> str:
    """Return the identity of the candidate of a create_candidate request (PUB-CND-3, PUB-CND-7)."""
    record = {'format': 'aavanam-candidate/v1', 'snapshot': request['snapshot'], 'checks': sorted(request.get('checks', [])),
              'policy': request['policy'], 'expected_head': request['expected_head']}
    if 'expected_heads' in request:
        record['expected_heads'] = request['expected_heads']  # PUB-CND-7
    return digest(canonical(record).encode('utf-8'))


def created(operation: str, request: dict) -> tuple[str, str]:
    """Return the item field and the value that an ok create_snapshot or create_candidate returns (PUB-SNP-3, PUB-CND-3)."""
    if operation == 'create_snapshot':
        return 'ref', revision(snapshot_descriptor(request), check_spec.schemas())
    return 'candidate', candidate_identity(request)


def created_problems(operation: str, request: dict, expect: dict, actual: dict) -> list[str]:
    """An ok create_snapshot has the revision of its snapshot, and an ok create_candidate has its identity (PUB-SNP-3, PUB-CND-3)."""
    if operation not in CREATE_OPERATIONS or expect['status'] != 'ok':
        return []
    field, want = created(operation, request)
    items = actual.get('items')
    got = items[0].get(field) if isinstance(items, list) and items and isinstance(items[0], dict) else None
    return [] if got == want else [f'item 0 has {field} {got!r}, not {want} (PUB-SNP-3, PUB-CND-3)']


def schema_of(descriptor, schemas: dict) -> dict[str, tuple[str, str]]:
    kind = descriptor.get('kind') if isinstance(descriptor, dict) else None
    return {**schemas[''], **(schemas.get(kind, {}) if isinstance(kind, str) else {})}


def payload_objects(descriptor, schemas: dict) -> list:
    """Return the values of the payload fields of a descriptor (KND-DEP-3). Other JSON is opaque."""
    if not isinstance(descriptor, dict):
        return []
    fields = schema_of(descriptor, schemas)
    return [descriptor[f] for f, (vtype, _) in sorted(fields.items()) if vtype == 'payload' and f in descriptor]


def reference_values(descriptor, schemas: dict) -> list[str]:
    """Return the references in the reference fields of a descriptor (KND-DEP-1). Other JSON is opaque."""
    out = []
    if not isinstance(descriptor, dict):
        return out
    for field, (vtype, _) in schema_of(descriptor, schemas).items():
        value = descriptor.get(field)
        if vtype not in check_spec.REF_TYPES or value is None:
            continue
        values = value.values() if isinstance(value, dict) else value if isinstance(value, list) else [value]
        out += [r for r in values if isinstance(r, str)]
    return out


def stored_closure(roots: list, stored: dict[str, str], schemas: dict) -> set[str] | None:
    """Return the closure of the roots over the descriptors that the vector stored (KND-DEP-3), or None if one is not known."""
    seen, todo = set(), list(roots)
    while todo:
        ref = todo.pop()
        if ref in seen:
            continue
        if not isinstance(ref, str) or ref not in stored:
            return None
        seen.add(ref)
        todo += reference_values(json.loads(stored[ref]), schemas)
    return seen


def normal(descriptor, schemas: dict):
    """Return the descriptor without empty optional lists and with sorted reference sets (KND-SCH-3, KND-SCH-5)."""
    if not isinstance(descriptor, dict):
        return descriptor
    out = dict(descriptor)
    for field, (_, count) in schema_of(descriptor, schemas).items():
        value = out.get(field)
        if not isinstance(value, list):
            continue
        if not value and count in ('0..n', '0..n list'):
            del out[field]
        elif count in ('0..n', '1..n') and all(isinstance(v, str) for v in value):
            out[field] = sorted(value)
    return out


def unique_keys(pairs: list) -> dict:
    keys = [k for k, _ in pairs]
    if len(set(keys)) != len(keys):
        raise ValueError('duplicate key')
    return dict(pairs)


def bundle_problems(operation: str, request: dict, expect: dict, actual: dict, stored: dict[str, str], base=None) -> list[str]:
    """Check the bundle of an export result (BUN-MAN-1, BUN-EXP-1, BUN-EXP-2, BUN-RED-5, BUN-FLT-3, BUN-FLT-4 and BUN-DLT-2)."""
    if operation != 'export':
        return []
    bundle = actual.get('bundle')
    if expect['status'] != 'ok':
        return [] if bundle is None else ['a refused export has a bundle (BUN-EXP-1)']
    if not isinstance(bundle, dict) or set(bundle) - {'withheld', 'filter', 'base'} != {'format', 'roots', 'descriptors', 'payloads'}:
        return ['bundle does not have the fields of BUN-MAN-1']
    problems = []
    schemas = check_spec.schemas()
    delta = 'base_context' in request  # `base` has the roots of the base context, from its open_context step (BUN-DLT-1)
    if delta and (base is None or bundle.get('base') != base):
        problems.append('bundle base is not the base roots in ascending order (BUN-DLT-2)')
    elif not delta and 'base' in bundle:
        problems.append('a bundle of an export with no base context has a base (BUN-DLT-3)')
    omitted = stored_closure(base, stored, schemas) if delta and base is not None else set()
    if omitted is None:
        return problems + ['the runner does not have each descriptor of the base closure, so it cannot check the delta bundle (BUN-DLT-2)']
    base_digests = {p['digest'] for r in omitted for p in payload_objects(json.loads(stored[r]), schemas)
                    if isinstance(p, dict) and isinstance(p.get('digest'), str)}
    withheld = bundle.get('withheld', [])
    if not isinstance(withheld, list) or ('withheld' in bundle and not withheld) or not all(isinstance(w, str) for w in withheld) \
            or len(set(withheld)) != len(withheld):
        return ['bundle withheld is not a list of one or more different digests (BUN-MAN-1)']
    if bundle['format'] != 'aavanam-bundle/v1':
        problems.append(f'bundle format is {bundle["format"]!r} (BUN-MAN-1)')
    if 'filter' in request:
        # BUN-FLT-3: the roots are the matched items, in ascending string order. BUN-FLT-4: the bundle records the filter.
        items = actual.get('items') if isinstance(actual.get('items'), list) else []
        matched = [i.get('ref') for i in items if isinstance(i, dict) and i.get('matched') is True]
        if not all(isinstance(i, dict) and isinstance(i.get('matched'), bool) for i in items):
            problems.append('an item of a filtered export has no boolean field matched (BUN-FLT-3)')
        roots = bundle['roots'] if isinstance(bundle['roots'], list) else []
        if delta and request.get('with_filter_metadata') is True:  # FMD-EXP-3: the delta bundle of the matched roots and M
            problems += metadata_root_problems(bundle, roots, matched, omitted, stored)
        elif delta:  # BUN-DLT-2: a matched root in the base closure has no item
            if not roots or roots != sorted(map(str, roots)) or not set(matched) <= set(roots) or not set(roots) - set(matched) <= omitted:
                problems.append('bundle roots are not the matched items and matched objects of the base closure, in ascending order (BUN-FLT-3, BUN-DLT-2)')
        elif request.get('with_filter_metadata') is True:  # FMD-EXP-3 rule 1: the matched items and one OverlaySet M
            problems += metadata_root_problems(bundle, roots, matched)
        elif not matched or bundle['roots'] != sorted(map(str, matched)):
            problems.append('bundle roots are not the matched items in ascending order (BUN-FLT-3)')
        if 'filter' not in bundle or json.dumps(bundle['filter'], sort_keys=True) != json.dumps(request['filter'], sort_keys=True):
            problems.append('bundle filter is not the filter of the request (BUN-FLT-4)')
    elif 'filter' in bundle:
        problems.append('a bundle of an export with no filter has a filter (BUN-FLT-4)')
    elif not isinstance(bundle['roots'], list) or sorted(map(str, bundle['roots'])) != sorted(map(str, request.get('roots', []))):
        problems.append('bundle roots are not the request roots (BUN-EXP-2)')
    texts, payloads = bundle['descriptors'], bundle['payloads']
    if not isinstance(texts, list) or not all(isinstance(t, str) for t in texts) or not isinstance(payloads, dict):
        return problems + ['bundle descriptors or payloads do not have the form of BUN-MAN-1']
    if len(set(texts)) != len(texts):
        problems.append('bundle has a descriptor more than one time (BUN-EXP-2)')
    try:
        values = [json.loads(t, object_pairs_hook=unique_keys) for t in texts]
        for v in values:
            canonical(v)
    except (ValueError, RecursionError):
        return problems + ['a bundle descriptor is not JSON, has a duplicate key or a number that is not finite (BUN-MAN-1, STS-MAL-3, IDN-CAN-1)']
    if delta and any(revision(normal(v, schemas), schemas) in omitted for v in values):
        problems.append('a delta bundle has a descriptor of the base closure (BUN-DLT-2)')
    refs = [i.get('fields', {}).get('ref') for i in expect.get('items', [])]
    if refs and all(r in stored for r in refs):
        mine = sorted(canonical(normal(v, schemas)) for v in values)
        if mine != sorted(canonical(normal(json.loads(stored[r]), schemas)) for r in refs):
            problems.append('bundle descriptors are not the descriptors of the closure (BUN-EXP-2)')
    elif isinstance(actual.get('items'), list) and len(texts) != len(actual['items']):
        problems.append(f'bundle has {len(texts)} descriptors for {len(actual["items"])} items (BUN-EXP-2)')
    wanted = {}
    for value in values:
        for p in payload_objects(value, schemas):
            if isinstance(p, dict) and isinstance(p.get('digest'), str):
                wanted[p['digest']] = p.get('size')
    parents = set()  # BUN-DLT-2 rule 3: a delta bundle can also list the withheld digest of the parent of an excerpt (BUN-EXC-3)
    if delta:  # BUN-DLT-2 rules 2 and 3: no bytes of a base digest, and only the withheld digests that a check reads
        parents = {p['digest'] for v in values if v.get('kind') == 'excerpt' and v.get('parent') in stored
                   for p in payload_objects(json.loads(stored[v['parent']]), schemas) if isinstance(p, dict)}
        if set(payloads) != set(wanted) - set(withheld) - base_digests or not set(withheld) <= set(wanted) | parents:
            problems.append('the payloads and withheld digests of a delta bundle are not those of its descriptors without the base digests (BUN-DLT-2)')
    elif set(wanted) != set(payloads) | set(withheld) or set(payloads) & set(withheld):
        problems.append('bundle payloads and withheld digests are not the byte closure of its descriptors (BUN-EXP-2, BUN-RED-5)')
    flagged = [i.get('fields', {}) for i in expect.get('items', [])]
    if flagged and all('withheld' in f and f.get('ref') in stored for f in flagged):
        mine = {p['digest'] for f in flagged if f['withheld'] is True
                for p in payload_objects(json.loads(stored[f['ref']]), schemas)
                if isinstance(p, dict) and isinstance(p.get('digest'), str)}
        if not mine <= set(withheld) <= mine | parents:
            problems.append('bundle withheld digests are not the payload digests of the withheld items (BUN-RED-5)')
    for digest, text in payloads.items():
        try:
            data = base64.b64decode(text, validate=True)
        except (TypeError, ValueError):
            problems.append(f'bundle payload {digest} is not base64 (BUN-MAN-1)')
            continue
        if digest != 'sha256:' + hashlib.sha256(data).hexdigest() or (digest in wanted and wanted[digest] != len(data)):
            problems.append(f'bundle payload {digest} does not agree with its digest and size (KND-OPQ-1)')
    return problems


STORE_READS = {'snapshot_changes', 'item_history'}  # the operations that read no read context (LIF-ITM-4)


def context_problems(operation: str, step: dict, request: dict, expect: dict, actual: dict) -> list[str]:
    """Return the problems of the envelope field `context` (CTX-OPN-2, CTX-OPN-3)."""
    if NOT_READ & set(expect['reasons']):
        return []  # STS-MAL-5: the store does not read the input.
    context = actual.get('context')
    if operation == 'open_context':
        if expect['status'] == 'ok' and not isinstance(context, str):
            return [f'context is {context!r}, not a context identity (CTX-OPN-2)']
        if expect['status'] != 'ok' and context is not None:
            return [f'context is {context!r}, not null (CTX-OPN-2)']
    elif operation in STORE_READS:
        if context is not None:
            return [f'context is {context!r}, not null (LIF-ITM-4)']
    elif is_context_handle(step.get('request', {}).get('context')) and same(context) != same(request['context']):
        return [f'context is {context!r}, not the request context (CTX-OPN-3)']
    return []


ITEM_STATUSES = set(check_spec.STATUS_SET) - {'partial'}  # STS-SET-1
REASON_STATUS = check_spec.reason_statuses()  # STS-RSN-3
LOCK_OPERATIONS = {'execution_inputs', 'build_inputs'}
CREATE_OPERATIONS = {'create_snapshot', 'create_candidate'}


RENDER_FIELDS = {  # the fields of each entry type of a render item, without status and reasons (RND-SCP-1 to RND-SCP-4)
    'subject': {'entry', 'ref', 'kind'},
    'check': {'entry', 'subject', 'ref', 'check_profile', 'outcome', 'scope', 'origin'},
    'coverage': {'entry', 'subject', 'ref', 'unit', 'covered', 'total', 'omissions'},
    'gap': {'entry', 'subject', 'gap', 'ref'},
}
GAPS = {'no_check', 'no_coverage', 'values_form', 'unknown_total', 'omissions', 'withdrawn'}
RENDER_PROFILE = 'aavanam/render/v1'


def render_document(request: dict, items: list[dict]) -> dict:
    """Make the document of a render result from the request and the items (RND-DOC-3)."""
    entries = [{k: v for k, v in i.items() if k not in ('status', 'reasons')} for i in items if i.get('status') == 'ok']
    omitted = {i.get('ref') for i in items if i.get('status') != 'ok' and isinstance(i.get('ref'), str)}
    return {'format': 'aavanam-render/v1', 'render_profile': request.get('render_profile', RENDER_PROFILE),
            'context': request.get('context'), 'roots': sorted(set(request.get('roots', []))),
            'entries': sorted(entries, key=canonical), 'omitted': sorted(omitted)}


def render_problems(operation: str, request: dict, actual: dict) -> list[str]:
    """Check the items and the document of a render result (RND-DOC-2, RND-DOC-3, RND-SCP-5)."""
    if operation != 'render':
        return []
    problems = [f'the envelope has the field {f}, which render does not have (RND-DOC-3, RND-SCP-5)'
                for f in sorted(set(actual) - set(ENVELOPE_FIELDS) - {'items', 'document', 'document_id'})]
    problems += [f'the envelope has no field {f} (RND-DOC-3)' for f in ('document', 'document_id') if f not in actual]
    document, document_id = actual.get('document'), actual.get('document_id')
    items = actual.get('items')
    if not isinstance(items, list) or not all(isinstance(i, dict) for i in items):
        items = []  # compare() reports the malformed items.
    for n, item in enumerate(items):
        fields = set(item) - {'status', 'reasons'}
        if not isinstance(item.get('entry'), str) or not isinstance(item.get('gap', ''), str):
            problems.append(f'item {n} has an entry or a gap that is not a string (RND-SCP-1, RND-SCP-4)')
        elif item.get('status') != 'ok':
            if fields != {'entry', 'ref'} or item.get('entry') != 'subject':
                problems.append(f'item {n} is not ok, so it is a subject item with only entry and ref (RND-DOC-2)')
        elif RENDER_FIELDS.get(item.get('entry')) != fields:
            problems.append(f'item {n} has the fields {sorted(fields)}, not the fields of its entry (RND-SCP-1 to RND-SCP-5)')
        elif item['entry'] == 'gap' and item['gap'] not in GAPS:
            problems.append(f'item {n} has the gap {item["gap"]!r}, not a gap of RND-SCP-4')
    if actual.get('status') not in ('ok', 'partial'):
        if document is not None or document_id is not None:
            problems.append('a render that is not ok or partial has a document (RND-DOC-3)')
        return problems
    if problems:
        return problems
    try:
        want = render_document(request, items)
        want_id = digest(canonical(want).encode('utf-8'))
    except (TypeError, ValueError):
        return ['the items of the render result cannot make a document (RND-DOC-3)']
    if same(document) != same(want):
        problems.append('document is not the document of the request and the items (RND-DOC-3)')
    if document_id != want_id:
        problems.append(f'document_id is {document_id!r}, not {want_id} (RND-DOC-3)')
    return problems


def complete_operations(*profiles: str) -> set[str]:
    """Return the operations whose row in the operation table does not permit `partial` (STS-ENV-4), for a store
    that declares `profiles` (IDX-PRF-4)."""
    return {op for op, statuses in check_spec.operations(*profiles).items() if 'partial' not in statuses}


def complete_problems(operation: str, actual: dict, complete: set[str]) -> list[str]:
    """A complete operation that is not ok returns no lock and no bundle (STS-ENV-4)."""
    if operation not in complete or actual.get('status') == 'ok':
        return []
    if actual.get('lock') is not None or actual.get('bundle') is not None:
        return ['a complete operation that is not ok returned a lock or a bundle (STS-ENV-4)']
    return []


def reserved_problems(operation: str, expect: dict, actual: dict, profiles: dict[str, str]) -> list[str]:
    """A reserved operation names its profile in the reason `reserved_profile` and returns no lock or bundle (RSV-RSP-1, STS-ENV-4)."""
    if operation not in profiles or 'reserved_profile' not in expect['reasons']:
        return []
    problems = []
    if actual.get('lock') is not None or actual.get('bundle') is not None:
        problems.append('a reserved operation returned a lock or a bundle (STS-ENV-4)')
    reasons = actual.get('reasons')
    if not isinstance(reasons, list):
        return problems  # compare() reports the malformed reasons.
    want = {'code': 'reserved_profile', 'refs': [], 'capabilities': [profiles[operation]]}
    found = [r for r in reasons if isinstance(r, dict) and r.get('code') == 'reserved_profile']
    if any({k: r.get(k) for k in want} != want for r in found):
        problems.append(f'the reason reserved_profile does not have capabilities [{profiles[operation]!r}] and no refs (RSV-RSP-1)')
    return problems


VALUE_FIELDS = {'query_data': ('rows', 'next', 'metadata')}


def user_problems(actual: dict, before: dict) -> list[str]:
    """The envelope of a user store (USR-PRF-5). `before` is its last envelope. Only a restore changes the store ID and the generation."""
    problems = []
    if actual.get('operation_profile') != check_spec.USER_PROFILE or actual.get('context') is not None:
        problems.append(f'the operation_profile is not {check_spec.USER_PROFILE}, or the context is not null (USR-PRF-5)')
    if check_spec.user_refusal(str(actual.get('operation'))):
        return problems  # USR-PRF-4: the fields of USR-PRF-5 are for the operations of the profile
    store_id, generation, sequence = (actual.get(f) for f in ('store_id', 'generation', 'sequence'))
    restored = (actual.get('operation'), actual.get('status')) == ('user_restore', 'ok')
    if restored:  # USR-BAK-8: a new generation, and a new sequence
        if isinstance(generation, dict) and generation.get('id') == (before.get('generation') or {}).get('id'):
            problems.append('a restore did not make a new generation (USR-BAK-8)')
        before = {}
    if not isinstance(store_id, str) or not store_id or before.get('store_id', store_id) != store_id:
        problems.append('the envelope does not have the store_id of the store (USR-ID-1)')
    if (not isinstance(generation, dict) or set(generation) != {'number', 'id'} or not isinstance(generation['number'], int) or isinstance(generation['number'], bool)
            or generation['number'] < 1 + restored or not (restored or before) and generation['number'] != 1
            or not isinstance(generation['id'], str) or not generation['id'] or before.get('generation', generation) != generation):
        problems.append('the envelope does not have the generation of the store (USR-ID-2)')
    if not isinstance(sequence, int) or isinstance(sequence, bool) or sequence - before.get('sequence', sequence) not in (0, 1):
        problems.append('the envelope does not have the sequence of the store (USR-ID-3)')
    if actual.get('status') not in ('ok', 'partial') and sequence != before.get('sequence', sequence):
        problems.append('a refusal changed the sequence (USR-ID-3)')
    if actual.get('operation') in ('user_info', 'user_commit', 'user_restore') and actual.get('cleanup') not in ('complete', 'pending'):
        problems.append('the envelope does not have the field cleanup (USR-SEA-7)')
    return problems


def value_problems(operation: str, actual: dict) -> list[str]:
    """An item that is not ok has no value field (QRY-DAT-3)."""
    items = actual.get('items') if isinstance(actual.get('items'), list) else []
    return [f'item {n} is {i.get("status")!r} but has the field {f} (QRY-DAT-3)'
            for n, i in enumerate(items) if isinstance(i, dict) and i.get('status') != 'ok'
            for f in VALUE_FIELDS.get(operation, ()) if f in i]


def read_many_problems(adapter, operation: str, request: dict, actual: dict, store: str) -> list[str]:
    """A completed `read_many` has one item for each entry of `refs`, in order, with the status, the reasons and the
    fields that `read` gives for the same reference (CRD-MANY-2, CRD-MANY-3)."""
    items = actual.get('items')
    if operation != 'read_many' or not isinstance(items, list) or not items and actual.get('status') not in ('ok', 'partial'):
        return []  # the operation did not complete, so it has no items
    refs = request['refs']
    if len(items) != len(refs):
        return [f'read_many gave {len(items)} items for {len(refs)} references (CRD-MANY-2)']
    single, problems = {}, []
    for n, (ref, found) in enumerate(zip(refs, items)):
        if ref not in single:
            try:
                result = adapter.call('read', {'context': request['context'], 'ref': ref}, store=store)
                single[ref] = result['items'][0]
            except Exception as e:  # noqa: BLE001  STS-MAL-1: no raw exception crosses the API
                return [f'the read of {ref} gave no item: {type(e).__name__}: {e}']
        want = dict(single[ref])
        if request.get('descriptors_only') is True:
            for f in ('selector', 'data', 'row'):
                want.pop(f, None)
        got, want = ({k: [{f: r[f] for f in ('code', 'refs', 'capabilities')} for r in v] if k == 'reasons' else v
                      for k, v in x.items()} for x in (found, want))
        if same(got) != same(want):
            problems.append(f'item {n} of read_many is not the item of read for {ref} (CRD-MANY-2, CRD-MANY-3)')
    return problems


def stale_many_problems(adapter, operation: str, request: dict, actual: dict, store: str) -> list[str]:
    """A completed `stale_inputs_many` has one item for each entry of `locks`, in order, with the status, the reasons and
    the differences that `stale_inputs` gives for the same lock (CHG-BAT-2, CHG-BAT-3)."""
    items = actual.get('items')
    if operation != 'stale_inputs_many' or not isinstance(items, list) or not items and actual.get('status') not in ('ok', 'partial'):
        return []  # the operation did not complete, so it has no items
    locks = request['locks']
    if len(items) != len(locks):
        return [f'stale_inputs_many gave {len(items)} items for {len(locks)} locks (CHG-BAT-2)']
    single, problems = {}, []
    more = {'max_refs': request['max_refs']} if 'max_refs' in request else {}
    def plain(reasons): return [{f: r[f] for f in ('code', 'refs', 'capabilities')} for r in reasons]
    for n, (lock, found) in enumerate(zip(locks, items)):
        if lock not in single:
            try:
                one = adapter.call('stale_inputs', {'context': request['context'], 'lock': lock, **more}, store=store)
                want = {'ref': lock, 'status': one['status'], 'reasons': plain(one['reasons'])}
                if one['status'] == 'ok':
                    want['closure'] = 'changed' if one['items'] else 'unchanged'
                    want['differences'] = [{k: v for k, v in i.items() if k not in ('status', 'reasons')} for i in one['items']]
                single[lock] = want
            except Exception as e:  # noqa: BLE001  STS-MAL-1: no raw exception crosses the API
                return [f'stale_inputs of {lock} gave no result: {type(e).__name__}: {e}']
        if same({**found, 'reasons': plain(found['reasons'])}) != same(single[lock]):
            problems.append(f'item {n} of stale_inputs_many is not the result of stale_inputs for {lock} (CHG-BAT-2, CHG-BAT-3)')
    return problems


def lock_problems(operation: str, request: dict, expect: dict, actual: dict, view=None) -> list[str]:
    """An ok lock result has the reference of the lock. Any other result has no lock (LCK-EXE-4, LCK-EXE-6, LCK-BLD-3, LCK-BLD-5)."""
    if operation not in LOCK_OPERATIONS or NOT_READ & set(expect['reasons']):
        return []
    lock = actual.get('lock')
    if expect['status'] == 'ok' and lock != revision(lock_descriptor(operation, request, view), check_spec.schemas()):
        return [f'lock is {lock!r}, not the revision of the lock of the request (LCK-EXE-4, LCK-BLD-3, IDN-CAN-2)']
    if expect['status'] != 'ok' and lock is not None:
        return [f'lock is {lock!r}, but a result that is not ok has no lock (LCK-EXE-6, LCK-BLD-5)']
    return []


def stored_lock_problems(adapter, operation: str, request: dict, lock: str, store: str = 'writer', view=None) -> list[str]:
    """Read the lock in the store that keeps it: a put of a descriptor that the store has gives its ref and does
    not change the store (IDN-CAN-3). Thus the store has the lock (LCK-EXE-4, LCK-BLD-3)."""
    text = canonical(normal(lock_descriptor(operation, request, view), check_spec.schemas()))
    before = adapter.fingerprint(store=store)
    try:
        result = adapter.call('put', {'descriptors': [text], 'payloads': {}}, store=store)
    except Exception as e:  # noqa: BLE001
        return [f'the put of the lock raised {type(e).__name__}: {e}']
    expect = {'status': 'ok', 'reasons': [], 'items': [{'status': 'ok', 'reasons': [], 'fields': {'ref': lock}}]}
    if problems := compare(expect, result, 'put'):
        return [f'a put of the lock does not give ok with ref {lock} (IDN-CAN-3): {p}' for p in problems]
    if result.get('context') is not None:
        return [f'a put of the lock has the context {result["context"]!r}, not null (STS-ENV-1)']
    if adapter.fingerprint(store=store) != before:
        return ['a put of the lock changed the store, so the store did not have the lock (LCK-EXE-4, LCK-BLD-3, IDN-CAN-3)']
    return []


def revision_problems(operation: str, request: dict, expect: dict, actual: dict) -> list[str]:
    """Each ok item of an ok put has the revision of its descriptor in the field `ref` (IDN-CAN-2)."""
    if operation != 'put' or expect['status'] != 'ok' or not isinstance(actual.get('items'), list):
        return []
    schemas, problems = check_spec.schemas(), []
    for i, (text, item) in enumerate(zip(request['descriptors'], actual['items'])):
        want = revision(json.loads(text), schemas)
        if isinstance(item, dict) and item.get('ref') != want:
            problems.append(f'item {i} has ref {item.get("ref")!r}, not the revision {want} (IDN-CAN-2)')
    return problems


def is_context_handle(value) -> bool:
    return isinstance(value, dict) and '$context' in value


def register(adapter, expander: Expander, acceptance: dict, calls: list) -> None:
    """Register the test policy of a vector (PUB-RCP-1). It accepts only the listed pairs of candidate and receipt.

    Each call adds its pair, its decision and its activation to `calls`. A pair with a handle that a later step binds is not accepted yet.
    The decision does not depend on the activation. The activation is null if the request has none (PUB-RCP-2).
    For a pair in `no_answer`, the validator does not answer before its deadline: the decision is None, and the
    validator raises TimeoutError (PUB-RCP-4).
    An accepted pair can have a third member, the heads that the validator read (PUB-RCP-5). The validator then
    returns these heads in place of True. `condition` is the condition of the candidate that the store gives, or None.
    """
    def listed(field: str, candidate, receipt):
        for pair in acceptance.get(field, []):
            try:
                if (value := expander.value(pair, {}))[:2] == [candidate, receipt]:
                    return value[2] if len(value) == 3 else True
            except VectorError:
                continue
        return False

    def validate(candidate: str, receipt: str, activation: str | None = None, condition: dict | None = None):
        if listed('no_answer', candidate, receipt):
            calls.append((candidate, receipt, None, activation, condition))
            raise TimeoutError('the validator did not answer before its deadline (PUB-RCP-4)')
        decision = listed('accept', candidate, receipt)
        calls.append((candidate, receipt, decision is not False, activation, condition))
        return decision
    adapter.accept(acceptance['policy'], validate)


def expected_item(operation: str, expect: dict) -> dict:
    items = expect.get('items') if operation == 'publish' else None
    return items[0] if isinstance(items, list) and items and isinstance(items[0], dict) else {}


# The activation checks give these reasons before step 4 of PUB-HED-3, so the store does not call the validator (PUB-ACT-3).
ACTIVATION_REASONS = frozenset({'activation_required', 'activation_mismatch', 'lock_has_snapshot',
                                'lock_outside_snapshot', 'change_outside_lock', 'removal_refused'})


def validator_problems(operation: str, request: dict, expect: dict, calls: list, conditions: dict | None = None) -> list[str]:
    """The store calls the validator only in step 4 of PUB-HED-3, with the pair of the request (PUB-RCP-2, PUB-HED-5).

    An ok publish with disposition `published` and an `incompatible` publish pass step 4, so they call it.
    Each other step does not call it. A publish that the validator did not accept is not `published`.
    The activation checks come before step 4, so a publish with one of their reasons does not call it (PUB-ACT-3).
    A vector declares each gate before its first step, so no gate starts while a validator runs.
    Each call has the activation of the request, or None if the request has none (PUB-RCP-2).
    A publish that expects `deadline_exceeded` passes step 4 with a validator that does not answer (PUB-RCP-4).
    A publish that expects `condition_required` does not call it (PUB-HED-7). `conditions` has the condition of each
    candidate that has one, by its identity. Each call has it, or None for a candidate without a condition (PUB-RCP-5).
    """
    item = expected_item(operation, expect)
    published = item.get('fields', {}).get('disposition') == 'published'
    required = 'condition_required' in item.get('reasons', [])
    gated = required or bool(ACTIVATION_REASONS & set(item.get('reasons', [])))
    late = operation == 'publish' and 'deadline_exceeded' in expect.get('reasons', [])
    if gated or not (item.get('status') == 'incompatible' or published or late):
        if calls:
            clause = 'PUB-HED-7' if required else 'PUB-ACT-3' if gated else 'PUB-HED-3, PUB-HED-5'
            return [f'the store called the validator {len(calls)} time(s), but this step does not call it ({clause})']
        return []
    pair = (request.get('candidate'), request.get('receipt'))
    if not calls:
        return ['the store did not call the validator of the policy (PUB-RCP-2)']
    if any(call[:2] != pair for call in calls):
        return [f'the store called the validator with {[list(c[:2]) for c in calls]}, not with the pair of the request {list(pair)} (PUB-RCP-2)']
    if any(call[3] != request.get('activation') for call in calls):
        return [f'the store called the validator with the activation {[c[3] for c in calls]}, not with {request.get("activation")} (PUB-RCP-2)']
    condition = (conditions or {}).get(request.get('candidate'))
    given = [call[4] if len(call) > 4 else None for call in calls]
    if any(value != condition for value in given):
        return [f'the store called the validator with the condition {given}, not with {condition} (PUB-RCP-5)']
    accepted = calls[-1][2]
    if late and accepted is not None:
        return ['the validator answered, but the result has deadline_exceeded (PUB-RCP-4)']
    if accepted is None and not late:
        return ['the validator did not answer before its deadline, but the result is not deadline_exceeded (PUB-RCP-4)']
    if published and not accepted:
        return ['the validator did not accept the receipt, but the store published the candidate (PUB-RCP-2)']
    if 'receipt_rejected' in item.get('reasons', []) and accepted:
        return ['the validator accepted the receipt, but the result has receipt_rejected (PUB-HED-3 step 4)']
    for code in ('head_moved', 'other_head_moved', 'condition_mismatch'):
        if code in item.get('reasons', []) and not accepted:
            return [f'the validator did not accept the receipt, but the result has {code} (PUB-HED-3 steps 4 and 5, PUB-HED-7)']
    return []


def declare_problem(adapter, profiles: list[str]) -> str | None:
    """Make the new stores of the adapter declare the profiles of the vector (LYR-PRF-1). A base vector declares none."""
    if not profiles:
        return None
    try:
        adapter.declare(profiles)
    except Exception as e:  # noqa: BLE001  an implementation without the profile fails this vector only
        return f'the adapter did not declare the profile {', '.join(profiles)}: {e!r}'
    return None


def restored_result(operation: str, step: dict, request: dict, contexts: dict, bundles: dict) -> dict:
    """Return the values that the runner binds for a step of a release store, with no call of the store.

    The adapter restored the store of the step from a stored form of the release. Thus the store already has
    the result of the step. A revision is a function of the descriptor (IDN-CAN-2), so the runner computes it.
    A context identity and a bundle come from the files of the release.
    """
    schemas = check_spec.schemas()
    if operation == 'put':
        return {'items': [{'ref': revision(json.loads(text), schemas)} for text in request['descriptors']]}
    if operation in CREATE_OPERATIONS:
        field, value = created(operation, request)
        return {'items': [{field: value}]}
    if operation == 'open_context':
        name = step['as_context']
        if not isinstance(contexts.get(name), str):
            raise VectorError(f'the restored store gave no context identity for the handle {name}')
        return {'context': contexts[name], 'items': [{'ref': r} for r in request['roots']]}
    if operation == 'export':
        return {'bundle': bundles[step['as_bundle']]}
    if operation == 'import':
        return {'items': [{'ref': revision(json.loads(text), schemas)} for text in request['bundle']['descriptors']]}
    return {}


def run_vector(adapter, vid: str, vector: dict) -> list[str]:
    """Run each step of one vector. Return the problems of the first step that fails."""
    try:
        planned = len(check_spec.release_steps(vector))  # the steps of the release store come first
        bundles = check_spec.release_bundles(vector['release']) if planned else {}
        release = vector.get('release')
        vector = check_spec.with_fixture(vector)
    except (ValueError, OSError) as e:
        raise VectorError(f'{vid}: {e}') from None
    adapter.reset()
    profile = vector.get('profile', BASE_PROFILE)
    if problem := check_spec.other_profiles_problem(vector):
        raise VectorError(f'{vid}: {problem}')
    declared = [p for p in (profile, *vector.get('other_profiles', [])) if p not in (BASE_PROFILE, check_spec.DEVICE_LAYOUT)]
    if problem := declare_problem(adapter, declared):
        return [problem]
    # The stores that the adapter made from a stored form of the release (MIG-VER-1). A restored store is a new
    # open, so the policies, the gates and the sections of the vector come after it.
    restored: dict[str, dict] = {}
    if planned and hasattr(adapter, 'restore'):
        try:
            if vector.get('device_read_only'):
                restored = adapter.restore(release, device_read_only=True)
                if 'device' not in restored or 'output' not in restored:
                    return ['the adapter did not restore the device and output stores in read-only mode (BUN-RO-1, DEV-RO-1)']
            else:
                restored = adapter.restore(release)
        except Exception as e:  # noqa: BLE001  a stored form that does not open fails this vector only
            return [f'the adapter did not open the stores of release {release}: {e!r} (MIG-VER-1)']
    expander = Expander(vid, vector)
    profiles = check_spec.reserved()
    complete = complete_operations(profile, *vector.get('other_profiles', []))
    calls = []  # the validator calls of the current step (PUB-RCP-2)
    conditions: dict[str, dict] = {}  # the condition of each candidate that has one (PUB-CND-6)
    if 'acceptance' in vector:
        register(adapter, expander, vector['acceptance'], calls)
    for collection in vector.get('gates', []):
        try:
            adapter.gate(collection)  # PUB-GAT-1: before the first call
        except Exception as e:  # noqa: BLE001  a missing gate fails this vector only
            return [f'the adapter did not declare the gated collection {collection}: {e!r} (PUB-GAT-1)']
    for collection, names in vector.get('required_heads', {}).items():
        try:
            adapter.require_heads(collection, names)  # PUB-REQ-1: before the first call
        except Exception as e:  # noqa: BLE001  a missing declaration fails this vector only
            return [f'the adapter did not declare the required names of {collection}: {e!r} (PUB-REQ-1)']
    for collection, section in vector.get('sections', {}).items():
        try:
            adapter.section(collection, section)  # PUB-SEC-1: before the first call
        except Exception as e:  # noqa: BLE001  a missing declaration fails this vector only
            return [f'the adapter did not declare the section of {collection}: {e!r} (PUB-SEC-1)']
    stores = (check_spec.USER_STORE,) if profile == check_spec.USER_PROFILE else check_spec.STORES  # USR-PRF-1
    kept = {s: set() for s in stores}  # the revisions that each store has, for the lock check (LCK-EXE-4, LCK-BLD-3)
    known = {s: set() for s in stores}  # the candidate identities that each store has (PUB-CND-4)
    views: dict[tuple, list] = {}  # the base snapshot and the layer of each layered context (LYR-LCK-1)
    bases: dict[tuple, list] = {}  # the roots of each read context, the base roots of a delta export (BUN-DLT-1)
    for n, step in enumerate(vector['steps'], 1):
        if step.get('fresh_store'):
            adapter.reset()
            if problem := declare_problem(adapter, declared):
                return [problem]
            expander.contexts.clear()
            expander.grants.clear()
            expander.user = {}
            for s in stores:
                kept[s].clear()
                known[s].clear()
            views.clear()
            bases.clear()
        operation = step['operation']
        store = step.get('store', 'writer')
        lock_store = step.get('lock_store', store)
        stored, candidates = kept[store], known[store]
        expander.encode = lambda bundle, store=store: adapter.raw_bundle(bundle, store=store)  # BUN-RAW-3
        try:
            request, names = expander.request(operation, step.get('request', {}))
        except StepProblem as e:
            return [f'step {n} ({operation}): {e}']
        expect = expander.value(step['expect'], {})
        if n <= planned and store in restored:  # the restored store has the result of this step
            try:
                actual = restored_result(operation, step, request, restored[store], bundles)
            except VectorError as e:
                return [f'step {n} ({operation}): {e}']
            if operation == 'open_context':
                bases[(store, actual['context'])] = sorted(request['roots'])
            problems = []
        else:
            if 'advance_clock' in step:
                try:
                    adapter.advance(step['advance_clock'])  # CTX-LIF-2: the clock of each store, before the call
                except Exception as e:  # noqa: BLE001  an adapter with no clock fails this vector only
                    return [f'step {n} ({operation}): the adapter did not advance the store clock: {e!r} (CTX-LIF-2)']
            if 'damage' in step:
                try:
                    adapter.damage(expander.value(step['damage'], {}), store=store)  # CTX-CHK-1: before the call and its fingerprint
                except Exception as e:  # noqa: BLE001  an adapter that cannot damage a descriptor fails this vector only
                    return [f'step {n} ({operation}): the adapter did not damage the stored descriptor: {e!r} (CTX-CHK-1)']
            prints = {s: adapter.fingerprint(store=s) for s in stores}
            before = prints[store]
            calls.clear()
            try:
                actual = adapter.call(operation, copy.deepcopy(request), store=store)  # the checks use the request of the vector
            except Exception as e:  # noqa: BLE001  STS-MAL-1: no raw exception crosses the API
                return [f'step {n} ({operation}): the adapter raised {type(e).__name__}: {e}']
            before_user = expander.user
            if store == check_spec.USER_STORE and isinstance(actual, dict):
                if not check_spec.user_refusal(operation):
                    expander.user = {f: actual.get(f) for f in ('store_id', 'generation', 'sequence')}
                expect = expander.value(step['expect'], {})  # `$user` has the values of this result
            problems = compare(expect, actual, operation)
            if store == check_spec.USER_STORE and isinstance(actual, dict):
                problems += user_problems(actual, before_user)
            if isinstance(actual, dict):
                problems += context_problems(operation, step, request, expect, actual)
                base = request.get('base_context')
                problems += bundle_problems(operation, request, expect, actual, expander.stored,
                                            bases.get((store, base)) if isinstance(base, str) else None)
                view = views.get((store, request.get('context')))  # LYR-LCK-1
                problems += lock_problems(operation, request, expect, actual, view)
                problems += value_problems(operation, actual)
                if not problems:
                    problems += read_many_problems(adapter, operation, request, actual, store)
                    problems += stale_many_problems(adapter, operation, request, actual, store)
                problems += revision_problems(operation, request, expect, actual)
                problems += created_problems(operation, request, expect, actual)
                problems += reserved_problems(operation, expect, actual, profiles)
                problems += complete_problems(operation, actual, complete)
                problems += render_problems(operation, request, actual)
            if operation == 'create_candidate' and expect['status'] == 'ok' and 'expected_heads' in request:
                conditions[candidate_identity(request)] = request['expected_heads']
            problems += validator_problems(operation, request, expect, calls, conditions)
            if operation == 'open_context' and expect['status'] == 'ok' and not problems:
                roots = {i['ref'] for i in actual.get('items') or [] if isinstance(i, dict) and isinstance(i.get('ref'), str)}  # CTX-OPN-1
                if isinstance(request.get('layer'), dict):
                    roots.add(request['layer']['ref'])  # LYR-OPN-3
                bases[(store, actual['context'])] = sorted(roots)
            if operation == 'open_context' and isinstance(request.get('layer'), dict) and expect['status'] == 'ok' and not problems:
                root = request['roots'][0] if request.get('roots') else actual['items'][0]['ref']  # the head snapshot (CTX-VIW-2)
                views[(store, actual['context'])] = [root, request['layer']['ref']]
            if expect.get('store_unchanged'):
                problems += [f'the {s} store changed (STS-MAL-2)' for s in stores if adapter.fingerprint(store=s) != prints[s]]
            if operation in LOCK_OPERATIONS and expect['status'] == 'ok' and not problems:
                if lock_store != store and adapter.fingerprint(store=store) != prints[store]:
                    problems.append(f'the {store} store changed, but the lock goes to the {lock_store} store (BUN-IMP-7)')
                if actual['lock'] not in kept[lock_store] and adapter.fingerprint(store=lock_store) == prints[lock_store]:
                    problems.append(f'the {lock_store} store did not change, so it has no lock (LCK-EXE-4, LCK-BLD-3)')
                problems += stored_lock_problems(adapter, operation, request, actual['lock'], lock_store, view)
                kept[lock_store].add(actual['lock'])
            published = expected_item(operation, expect).get('fields', {}).get('disposition') == 'published'
            if published and not problems and adapter.fingerprint(store=store) == before:
                problems.append('the store did not change, so it did not record the publication (PUB-HED-3)')
            if operation in CREATE_OPERATIONS and expect['status'] == 'ok' and not problems:
                value = created(operation, request)[1]
                if value not in (stored if operation == 'create_snapshot' else candidates) and adapter.fingerprint(store=store) == before:
                    problems.append('the store did not change, so it did not write the new record (PUB-SNP-3, PUB-CND-4)')
        if problems:
            return [f'step {n} ({operation}): {p}' for p in problems]
        if operation in ('put', 'import') and expect['status'] == 'ok' and isinstance(actual.get('items'), list):
            stored.update(i['ref'] for i in actual['items'] if isinstance(i, dict) and isinstance(i.get('ref'), str))
        if expect['status'] != 'ok':
            continue
        if 'as_context' in step:
            if not isinstance(actual.get('context'), str):
                return [f'step {n} ({operation}): no context identity for handle {step["as_context"]}']
            expander.contexts[step['as_context']] = actual['context']
        if 'as_grant' in step:
            if not isinstance(actual.get('grant'), str) or not actual['grant'] or actual['grant'] in expander.grants.values():
                return [f'step {n} ({operation}): no new grant for handle {step["as_grant"]} (USR-WRT-1)']
            expander.grants[step['as_grant']] = actual['grant']
        if 'as_bundle' in step:
            if not isinstance(actual.get('bundle'), dict):
                return [f'step {n} ({operation}): no bundle for handle {step["as_bundle"]} (BUN-EXP-2)']
            # A step of a release store gives the bundle that the release exported, also if this run made the call.
            expander.bundles[step['as_bundle']] = bundles[step['as_bundle']] if n <= planned else actual['bundle']
        if operation in CREATE_OPERATIONS:
            field, value = created(operation, request)  # created_problems() checked it.
            if operation == 'create_snapshot':
                expander.stored[value] = json.dumps(snapshot_descriptor(request), sort_keys=True)
                stored.add(value)
            else:
                candidates.add(value)
            if 'as_ref' in step:
                expander.refs[step['as_ref']] = value
        for i, name in enumerate(names):
            if name is None:
                continue
            ref = actual['items'][i]['ref']  # revision_problems() checked it (IDN-CAN-2).
            expander.refs[name] = ref
            expander.stored[ref] = request['descriptors'][i]
    return []



def metadata_root_problems(bundle: dict, roots: list, matched: list, omitted: set[str] = frozenset(),
                           stored: dict[str, str] | None = None) -> list[str]:
    """The roots of a filtered bundle with the filter metadata: the matched items and M, in ascending order (FMD-EXP-3).
    Each member of M is an overlay about a matched item (FMD-EXP-2). In a delta bundle (BUN-DLT-2), a matched root in
    the base closure has no item, and an object of the base closure has no descriptor in the bundle. The runner then
    reads its descriptor from the descriptors that the vector stored. M can also be in the base closure."""
    found, schemas = {}, check_spec.schemas()
    for text in bundle['descriptors'] if isinstance(bundle['descriptors'], list) else []:
        try:
            value = json.loads(text)
            found[revision(value, schemas)] = value
        except (ValueError, TypeError, KeyError, AttributeError):
            continue

    def descriptor(ref):
        if ref in found:
            return found[ref]
        if ref in omitted and stored and ref in stored:
            try:
                return json.loads(stored[ref])
            except ValueError:
                return None
        return None

    extra = [r for r in roots if r not in matched]
    sets = [r for r in extra if isinstance(descriptor(r), dict) and descriptor(r).get('kind') == 'overlay-set']
    others = [r for r in extra if r not in sets]  # matched roots in the base closure (BUN-DLT-2)
    if not (matched or others) or not set(matched) <= set(roots) or roots != sorted(set(map(str, roots))):
        return ['bundle roots are not the matched items and one OverlaySet, in ascending order (FMD-EXP-3)']
    if len(sets) != 1 or not set(others) <= omitted:
        if len(extra) == 1:
            return ['the root that is not matched is not an OverlaySet with only the field members (FMD-EXP-2)']
        return ['bundle roots are not the matched items and one OverlaySet, in ascending order (FMD-EXP-3)']
    made = descriptor(sets[0])
    if set(made) != {'descriptor_profile', 'kind', 'members'} or not isinstance(made['members'], list):
        return ['the root that is not matched is not an OverlaySet with only the field members (FMD-EXP-2)']
    units = set(matched) | set(others)
    for member in made['members']:
        overlay = descriptor(member)
        if not isinstance(overlay, dict) or overlay.get('kind') != 'overlay' or overlay.get('subject') not in units:
            return [f'member {member} of the OverlaySet is not an overlay about a matched item in the bundle (FMD-EXP-2)']
    return []


def load_adapter(spec: str):
    module, _, attr = spec.partition(':')
    sys.path[:0] = [str(HERE), str(Path.cwd())]
    return getattr(importlib.import_module(module), attr or 'Adapter')()


def expected(paths: list[Path], vectors: dict) -> set[str]:
    """Read the lists of --expect: one vector ID for each line. An empty line and a line that starts with # are not IDs.

    An ID can be in only one list, one time. Thus two authors can keep two lists with no shared line.
    """
    ids: list[str] = []
    for path in paths:
        try:
            lines = [line.strip() for line in path.read_text().splitlines()]
        except (OSError, UnicodeDecodeError) as e:
            raise VectorError(f'cannot read the expect list {path}: {e}') from None
        ids += [line for line in lines if line and not line.startswith('#')]
    counts = Counter(ids)
    duplicate = sorted(i for i, n in counts.items() if n > 1)
    if duplicate:
        raise VectorError(f'the expect lists have an ID two times: {duplicate}')
    unknown = sorted(set(ids) - set(vectors))
    if unknown:
        raise VectorError(f'the expect lists have unknown vector IDs: {unknown}')
    return set(ids)


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument('--adapter', required=True, help='module:class of the adapter')
    parser.add_argument('--vectors', type=Path, default=VECTORS)
    parser.add_argument('--expect', type=Path, metavar='FILE', action='append',
                        help='a list of the vector IDs that must pass; the run prints each other vector that passes. '
                             'The option can occur more than one time')
    parser.add_argument('ids', nargs='*', help='run only these vector IDs')
    args = parser.parse_args(argv)
    try:
        invalid = check_spec.check(args.vectors)
        if invalid:
            raise VectorError('the spec or the vectors have problems; run tools/check_spec.py:\n  '
                              + '\n  '.join(invalid))
        vectors = load(args.vectors)
        unknown = set(args.ids) - set(vectors)
        if unknown:
            raise VectorError(f'unknown vector IDs: {sorted(unknown)}')
        listed = expected(args.expect, vectors) if args.expect else None
        try:
            adapter = load_adapter(args.adapter)
        except Exception as e:  # noqa: BLE001  an adapter that does not start is not a failed vector
            raise VectorError(f'cannot load the adapter {args.adapter}: {e}') from None
        failed = unlisted = open_ = 0
        for vid, vector in vectors.items():
            if args.ids and vid not in args.ids:
                continue
            problems = run_vector(adapter, vid, vector)
            if listed is not None and vid not in listed:  # the list does not require this vector
                unlisted += not problems
                open_ += bool(problems)
                if not problems:
                    print(f'UNLISTED {vid}')
                continue
            print(f'{"FAIL" if problems else "PASS"} {vid}')
            for p in problems:
                print(f'  {p}')
            failed += bool(problems)
    except (VectorError, KeyError) as e:
        print(f'ERROR {e}')
        return 2
    total = len(args.ids) or len(vectors)
    if listed is None:
        print(f'{total - failed} passed, {failed} failed')
    else:
        print(f'{total - failed - unlisted - open_} listed passed, {failed} listed failed, '
              f'{unlisted} not listed passed, {open_} not listed failed')
    return 1 if failed else 0


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
