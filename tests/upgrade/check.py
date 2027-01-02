"""Write a small synthetic store on PostgreSQL with the server of the last release, then read it and write to it with the
server under test (document 25, MIG-VER-1, MIG-VER-2 and MIG-VER-4).

The two servers use one empty database, one after the other. Each read runs in the read contexts that the last release
opened and in new contexts. The responses must have the same bytes, except for the identity of a new context. The start
of the server under test must not change the database. `last-release.json` has the version of the last release and the
list of the expected differences. An entry of `responses` also names its read contexts: `kept`, `new` or both.

Usage, with an empty database in AAVANAM_PG_DSN:

    python3 -B tests/upgrade/check.py <server of the last release> <server under test> \\
        --pg-dump 'pg_dump --dbname=<database>' [--between '<command>']

`--pg-dump` is the command that prints the dump of the database. `--between` is a command that runs after the stop of the
first server. CI uses it to plant a difference.

Exit 0: no difference. Exit 1: a check failed. Exit 2: the run did not come to its end.
"""
from __future__ import annotations

import argparse
import base64
import fnmatch
import hashlib
import http.client
import http.server
import json
import re
import shlex
import socket
import struct
import subprocess
import sys
import tempfile
import threading
import traceback
from pathlib import Path

LAST_RELEASE = Path(__file__).with_name('last-release.json')
TIMEOUT = 60
PRODUCER = 'sample-producer'


# The comparison. These functions do not need a server.

def response_problems(old: dict[str, str], new: dict[str, str], expected: list[dict]) -> list[str]:
    """Each difference between two sets of responses that is not in the list. An entry names the reads with a pattern, and
    it gives one text of the old response (`old`) and the text in its place (`new`). An entry that changes nothing is also a problem."""
    problems = [f'{name}: the read is in one set only' for name in sorted(old.keys() ^ new.keys())]
    used = set()
    for name in sorted(old.keys() & new.keys()):
        want = old[name]
        if want == new[name]:
            continue
        for n, entry in enumerate(expected):
            if fnmatch.fnmatchcase(name, entry['read']) and entry['old'] in want:
                want = want.replace(entry['old'], entry['new'])
                used.add(n)
        if want != new[name]:
            at = next((i for i, (a, b) in enumerate(zip(want, new[name])) if a != b), min(len(want), len(new[name])))
            start = max(0, at - 80)
            problems.append(f'{name}: the responses are different at character {at}\n'
                            f'    expected {want[start:at + 160]}\n    found    {new[name][start:at + 160]}')
    return problems + [f'the expected difference {e["read"]!r} did not occur' for n, e in enumerate(expected) if n not in used]


def dump_objects(text: str) -> dict[str, str]:
    """The parts of the output of pg_dump, by the type and the name in the comment above each part."""
    text = re.sub(r'(?m)^\\(un)?restrict .*$', '', text)  # pg_dump writes a random key
    text = text.replace('-- PostgreSQL database dump complete', '')
    parts = re.split(r'(?m)^-- (?:Data for )?Name: (.*?); Type: (.*?); Schema: .*$', text)
    out: dict[str, str] = {}
    for name, kind, body in zip(parts[1::3], parts[2::3], parts[3::3]):
        key = f'{kind} {name}'
        if key in out:
            raise ValueError(f'the dump has two parts {key!r}')
        out[key] = '\n'.join(line for line in body.splitlines() if line.strip() not in ('', '--'))
    if not any(key.startswith('TABLE ') for key in out):
        raise ValueError('the dump has no table')
    return out


def schema_problems(old: dict[str, str], new: dict[str, str], expected: list[dict]) -> list[str]:
    """Each difference between two dumps that is not in the list. The change `added` is a part that the old dump does not
    have, and an added TABLE DATA part has no row. The change `rows` adds the given number of rows and changes no row."""
    problems = []
    entries = {e['object']: e for e in expected}
    for key in sorted(old.keys() | new.keys()):
        entry = entries.pop(key, None)
        before, after = old.get(key), new.get(key)
        if entry is None:
            if before != after:
                problems.append(f'{key}: ' + ('added' if before is None else 'removed' if after is None else 'changed'))
        elif entry['change'] == 'added':
            rows = data_rows(after) if after is not None and key.startswith('TABLE DATA ') else []
            if before is not None or after is None or rows:
                problems.append(f'{key}: the expected addition did not occur, or it has rows')
        elif entry['change'] == 'rows':
            had, has = data_rows(before or ''), data_rows(after or '')
            if before is None or after is None or has[:len(had)] != had or len(has) != len(had) + entry['rows']:
                problems.append(f'{key}: the change is not {entry["rows"]} more rows')
        else:
            raise ValueError(f'unknown change {entry["change"]!r}')
    return problems + [f'{key}: the expected difference did not occur' for key in sorted(entries)]


def data_rows(part: str) -> list[str]:
    """The rows of a COPY statement of a dump."""
    lines = part.splitlines()
    starts = [i for i, line in enumerate(lines) if line.startswith('COPY ')]
    return lines[starts[0] + 1:lines.index('\\.')] if starts else []


def neutral(responses: dict[str, str], contexts: dict[str, str]) -> dict[str, str]:
    """The same responses with a fixed name for each read context. The `document` of `render` has the identity of the context,
    and `document_id` is its digest (RND-DOC-1). Thus a correct `document_id` also gets a fixed name."""
    out = {}
    for name, text in responses.items():
        result = json.loads(text)
        if result.get('document_id'):
            form = json.dumps(result['document'], sort_keys=True, separators=(',', ':'), ensure_ascii=False)
            text = text.replace('sha256:' + hashlib.sha256(form.encode()).hexdigest(), '<the digest of the document>')
        for view, context in contexts.items():
            text = text.replace(json.dumps(context), f'"<{view}>"')
        out[name] = text
    return out


# The servers.

class Accept(http.server.BaseHTTPRequestHandler):
    """The validator of the synthetic policy. It accepts each candidate."""

    def do_POST(self):
        self.rfile.read(int(self.headers['Content-Length']))
        body = b'{"accepted": true}'
        self.send_response(200)
        self.send_header('Content-Length', str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


class Server:
    """One run of aavanam-server with PostgreSQL. Each run has the same flags."""

    def __init__(self, binary: str, folder: str, name: str, validator: int):
        self.read, self.write = f'{folder}/{name}-r.sock', f'{folder}/{name}-w.sock'
        self.lines: list[str] = []
        self.ready = threading.Event()
        self.process = subprocess.Popen(
            [binary, '--storage', 'pg', '--read-socket', self.read, '--write-socket', self.write, '--gate', 'north',
             '--section', 'base=serving', '--section', 'records=evidence',
             '--profile', 'aavanam/layer/v1', '--profile', 'aavanam/semantic-index/v1',
             '--policy', f'sample-policy=http://127.0.0.1:{validator}/accept'],
            stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, text=True)
        threading.Thread(target=self.follow, daemon=True).start()
        if not self.ready.wait(TIMEOUT) or self.process.poll() is not None:
            self.process.kill()
            raise RuntimeError(f'the {name} server did not start:\n' + ''.join(self.lines))

    def follow(self) -> None:
        for line in self.process.stderr:
            self.lines.append(line)
            if 'the read listener is on' in line:
                self.ready.set()
        self.ready.set()

    def raw(self, operation: str, request: dict, write: bool = False) -> str:
        connection = http.client.HTTPConnection('localhost', timeout=TIMEOUT)
        connection.sock = socket.socket(socket.AF_UNIX)
        try:
            connection.sock.settimeout(TIMEOUT)
            connection.sock.connect(self.write if write else self.read)
            connection.request('POST', '/v1/op/' + operation, json.dumps(request), {'Content-Type': 'application/json'})
            response = connection.getresponse()
            data = response.read()
        finally:
            connection.close()
        if response.status != 200:
            raise RuntimeError(f'{operation}: HTTP {response.status}: {data[:300]!r}')
        return data.decode()

    def ok(self, operation: str, request: dict, write: bool = True) -> dict:
        result = json.loads(self.raw(operation, request, write))
        if result['status'] != 'ok':
            raise RuntimeError(f'{operation}: {json.dumps(result)[:600]}')
        return result

    def put(self, kind: str, raw: bytes | None = None, media: str = 'text/plain', field: str = 'payload', **fields) -> str:
        descriptor, payloads = {'descriptor_profile': 'aavanam/base/v1', 'kind': kind, **fields}, {}
        if raw is not None:
            digest = 'sha256:' + hashlib.sha256(raw).hexdigest()
            descriptor[field] = {'digest': digest, 'media_type': media, 'size': len(raw)}
            payloads[digest] = base64.b64encode(raw).decode()
        return self.ok('put', {'descriptors': [json.dumps(descriptor)], 'payloads': payloads})['items'][0]['ref']

    def stop(self) -> int:
        self.process.terminate()
        return self.process.wait(TIMEOUT)


# The synthetic store.

def unit(s: Server, logical_id: str, text: str, band: str, **bindings) -> dict:
    doc = s.put('artifact', text.encode(), artifact_type='sample/document/v1')
    ref = s.put('knowledge-unit', logical_id=logical_id, binding_set=s.put('binding-set', bindings={'doc': doc, **bindings}))
    return {'unit': ref, 'doc': doc, 'meta': s.put('overlay', subject=ref, origin=PRODUCER, values={'band': band})}


def publish(s: Server, collection: str, units: list[dict], previous: str | None, version: int, gated: bool,
            observations: list[str] = []) -> dict:
    """Publish one snapshot. For a gated collection, first ask for the publication with no activation, and keep the result."""
    roots = [u['unit'] for u in units]
    meta = s.put('overlay-set', logical_id=f'{collection}-metadata', members=[u['meta'] for u in units])
    receipt = s.put('receipt', f'{collection} {version}'.encode(), producer=PRODUCER)
    snapshot = s.ok('create_snapshot', {'collection': collection, 'units': roots, 'overlay_sets': [meta],
                                        'observations': observations})['items'][0]['ref']
    candidate = s.ok('create_candidate', {'snapshot': snapshot, 'checks': [], 'policy': 'sample-policy',
                                          'expected_head': previous})['items'][0]['candidate']
    request, layer, refused = {'candidate': candidate, 'receipt': receipt}, None, None
    if gated:
        refused = json.loads(s.raw('publish', request, True))
        lock = s.put('build-lock', inputs=roots + [meta], consumer='sample-consumer', completeness='sample/declared/v1')
        request['activation'] = s.put(
            'activation', candidate=candidate, partition=collection, lock=lock, approval=receipt, report=receipt,
            effective_from='2000-01-01', request_key=f'{collection} {version}', producer=PRODUCER, runner='sample-runner',
            approver='sample-approver', **({'base': previous} if previous else {}))
        layer = s.put('layer', base='base', scope=collection, units=roots, overlay_sets=[meta])
    s.ok('publish', request)
    return {'snapshot': snapshot, 'layer': layer, 'refused': refused}


def records(s: Server, subject: str) -> dict:
    """A collection in the Evidence section. A removal takes one of its two excerpts."""
    source = s.put('source', b'The desk opens at nine and closes at noon.')
    reading = s.put('reading', b'The desk opens at nine and closes at noon.', source=source, producer='sample/reader/v1',
                    coverage_profile='sample/coverage/v1')
    first = s.put('excerpt', b'opens at nine', parent=reading, ranges=[{'start': 9, 'end': 22}])
    second = s.put('excerpt', b'closes at noon', parent=reading, ranges=[{'start': 27, 'end': 41}])
    proof = [s.put('evidence', subject=subject, supports=e, origin='sample/editor/v1') for e in (first, second)]
    seen = s.put('observation', subjects=[reading], observation_type='aavanam/coverage/v1', scope={'reading': 'whole'},
                 values={'unit': 'lines', 'covered': 1, 'total': None, 'omissions': []})
    snapshot = s.ok('create_snapshot', {'collection': 'records', 'relation_sets': [s.put('relation-set', members=proof)],
                                        'observations': [seen]})['items'][0]['ref']
    ended = s.ok('open_context', {'roots': [snapshot]}, False)['context']
    s.ok('remove', {'ref': first, 'reason': 'sample removal request'})
    return {'snapshot': snapshot, 'reading': reading, 'excerpts': [first, second], 'subject': subject, 'ended': ended}


def produce(s: Server) -> None:
    for key in ('page-1', 'page-2', 'page-3'):
        s.ok('producer_put', {'producer': PRODUCER, 'key': key, 'data': base64.b64encode(f'raw {key}'.encode()).decode()})
    s.ok('producer_forget', {'producer': PRODUCER, 'key': 'page-3', 'reason': 'sample removal request'})
    for sequence in (1, 2):
        s.ok('producer_append', {'producer': PRODUCER, 'log': ['runs'], 'sequence': sequence,
                                 'entry': base64.b64encode(f'run {sequence}'.encode()).decode()})


def build(s: Server) -> dict:
    schema = s.put('schema', b'{"fields": ["key", "group", "value"]}', 'application/json', schema_profile='sample/schema/v1')
    rows = [['k0', 'g0', 'nine'], ['k1', 'g1', 'ten'], ['k2', 'g0', 'noon']]
    table = s.put('data-resource', json.dumps({'columns': ['key', 'group', 'value'], 'key': ['key'], 'rows': rows}).encode(),
                  'application/json', data_profile='aavanam/table/v1', schema=schema)
    hours = unit(s, 'hours', 'The amber harbor reading room opens at nine.', 'b0', table=table)
    loans = unit(s, 'loans', 'The loan period of the \u201camber\u201d harbor library is 21 days.', 'b0')
    prints = unit(s, 'prints', 'Each printed page costs ten cents.', 'b1')
    seen = s.put('observation', subjects=[hours['doc']], observation_type='aavanam/coverage/v1', scope={'document': 'whole'},
                 values={'unit': 'pages', 'covered': 1, 'total': None, 'omissions': []})
    first = publish(s, 'base', [hours, loans, prints], None, 1, False, [seen])
    opened = s.ok('open_context', {'roots': [first['snapshot']]}, False)['context']
    lock = s.ok('build_inputs', {'context': opened, 'inputs': [hours['unit'], prints['unit']], 'consumer': 'sample/emitter/v1',
                                 'completeness': 'sample/declared/v1'})['lock']
    prints2 = unit(s, 'prints', 'Each printed page costs twelve cents.', 'b1')
    second = publish(s, 'base', [hours, loans, prints2], first['snapshot'], 2, False, [seen])
    north_loans = unit(s, 'loans', 'The north branch of the amber harbor library has a loan period of 14 days.', 'b0')
    north_maps = unit(s, 'maps', 'The north branch lends maps for the weekend.', 'b0')
    north = publish(s, 'north', [north_loans, north_maps], None, 1, True)
    words = s.put('retrieval-index', snapshot=second['snapshot'], method='aavanam/hashed-terms/v1', parameters={'dimensions': 4096})
    vectors = {hours['unit']: (110, 30, 40, 5), loans['unit']: (10, 115, 5, 50), prints2['unit']: (-20, 5, 124, 10)}
    model = {'name': 'sample-model', 'digest': 'sample-revision-1'}
    near = s.put('retrieval-index', b''.join(bytes.fromhex(r.removeprefix('sha256:')) + struct.pack('4b', *vectors[r])
                                             for r in sorted(vectors)),
                 'application/octet-stream', 'vectors', snapshot=second['snapshot'], method='aavanam/supplied-vectors/v1',
                 parameters={'model': model, 'dimensions': 4, 'element': 'int8', 'similarity': 'dot'})
    produce(s)
    spare = s.ok('create_snapshot', {'collection': 'spare', 'units': [hours['unit']]})['items'][0]['ref']
    waiting = {'candidate': s.ok('create_candidate', {'snapshot': spare, 'checks': [], 'policy': 'sample-policy',
                                                      'expected_head': None})['items'][0]['candidate'],
               'receipt': s.put('receipt', b'spare 1', producer=PRODUCER)}
    return {'table': table, 'units': [hours, loans, prints2], 'north_units': [north_loans, north_maps], 'first': first,
            'second': second, 'north': north, 'words': words, 'near': near, 'lock': lock, 'records': records(s, table),
            'spare': spare, 'waiting': waiting}


# The reads.

def open_contexts(s: Server, w: dict) -> tuple[dict[str, str], dict[str, str]]:
    """The identity of each new read context, and the raw responses."""
    layer = {'ref': w['north']['layer'], 'scope': 'north'}
    requests = {
        'heads': {'heads': ['base', 'north']},
        'snapshot': {'roots': [w['second']['snapshot']]},
        'layer': {'heads': ['base'], 'layer': layer},
        'layer_index': {'heads': ['base'], 'layer': layer, 'indexes': [w['words'], w['near']]},
        'index': {'roots': [w['words'], w['near']]},
        'records': {'roots': [w['records']['snapshot']]}}
    contexts, responses = {}, {}
    for view, request in requests.items():
        text = s.raw('open_context', request)
        if json.loads(text)['status'] != 'ok':
            raise RuntimeError(f'open_context {view}: {text[:600]}')
        contexts[view], responses[f'{view}/open_context'] = json.loads(text)['context'], text
    return contexts, responses


def read_all(s: Server, w: dict, contexts: dict[str, str]) -> dict[str, str]:
    """The raw response of each read. A reference that is not in a context also has a fixed response."""
    out: dict[str, str] = {}
    docs, units = [u['doc'] for u in w['units'] + w['north_units']], [u['unit'] for u in w['units'] + w['north_units']]
    r, cut = w['records'], {'selector_profile': 'aavanam/bytes/v1', 'start': 0, 'end': 8}
    for view, context in contexts.items():
        def add(name: str, operation: str, **request) -> None:
            out[f'{view}/{name}'] = s.raw(operation, {'context': context, **request})

        roots = {'index': [w['words']], 'records': [r['snapshot']]}.get(view, [w['second']['snapshot']])
        subject = r['reading'] if view == 'records' else docs[0]
        band = {'equals': {'band': 'b0'}}
        add('list_items', 'list_items', kinds=['knowledge-unit', 'excerpt'])
        add('list_items_filter', 'list_items', kinds=['knowledge-unit'], filter=band)
        add('search_text', 'search_text', query='amber harbor')
        add('search_text_filter', 'search_text', query='branch', filter=band)
        add('search', 'search', query='opens at nine')
        add('query_data', 'query_data', resources=[w['table']], where={'group': 'g0'})
        for n, ref in enumerate(docs + [r['reading'], *r['excerpts']]):
            add(f'read_{n}', 'read', ref=ref)
        add('read_many', 'read_many', refs=docs + [r['reading'], *r['excerpts']])
        add('read_many_subject', 'read_many', refs=[subject])
        for n, ref in enumerate(units):
            add(f'get_{n}', 'get', refs=[ref])
        add('export', 'export', roots=roots)
        add('context_bundle', 'context_bundle', roots=[r['snapshot'] if view == 'records' else units[0]])
        add('evidence', 'evidence', subject=r['subject'])
        add('observations', 'observations', subject=subject)
        add('coverage', 'coverage', subject=subject)
        add('impact', 'impact', changed=[r['excerpts'][1] if view == 'records' else docs[0]])
        add('stale_inputs', 'stale_inputs', lock=w['lock'])
        add('compare', 'compare', before=docs[0], after=docs[1], selector=cut)
        add('render', 'render', roots=[subject])
        add('semantic_search_words', 'semantic_search', index=w['words'], query='amber harbor loan period')
        add('semantic_search_near', 'semantic_search', index=w['near'], vector=[20, 120, -10, 30], model='sample-revision-1')
    out['layer/export_layer'] = s.raw('export', {'context': contexts['layer'], 'roots': [w['second']['snapshot'], w['north']['layer']]})
    out['ended/read'] = s.raw('read', {'context': r['ended'], 'ref': r['reading']})
    for collection in ('base', 'north', 'records'):
        out[f'store/publications_{collection}'] = s.raw('publications', {'collection': collection})
    out['store/snapshot_changes'] = s.raw('snapshot_changes', {'before': w['first']['snapshot'], 'after': w['second']['snapshot']})
    out['store/item_history'] = s.raw('item_history', {'collection': 'base', 'logical_id': 'prints'})
    out['store/removals'] = s.raw('removals', {}, True)
    for key in ('page-1', 'page-3'):
        out[f'producer/get_{key}'] = s.raw('producer_get', {'producer': PRODUCER, 'key': key}, True)
    out['producer/read'] = s.raw('producer_read', {'producer': PRODUCER, 'log': ['runs']}, True)
    for operation in ('producer_keys', 'producer_logs', 'producer_removals'):
        out[f'producer/{operation}'] = s.raw(operation, {'producer': PRODUCER}, True)
    return out


# Each of these reads must be `ok` and have an item on the last release, so the comparison is not only of refusals. The
# list has each read operation one time or more.
MUST = [
    'heads/list_items', 'heads/search_text', 'heads/get_0', 'heads/export', 'snapshot/list_items_filter', 'snapshot/query_data',
    'snapshot/read_0', 'snapshot/read_many_subject', 'snapshot/observations', 'snapshot/coverage', 'snapshot/impact',
    'snapshot/stale_inputs', 'snapshot/compare', 'snapshot/render', 'snapshot/context_bundle', 'layer/list_items', 'layer/search_text',
    'layer/search_text_filter', 'layer/query_data', 'layer/read_3', 'layer/export_layer', 'index/semantic_search_words',
    'index/semantic_search_near', 'layer_index/semantic_search_words', 'layer_index/semantic_search_near',
    'records/list_items', 'records/search', 'records/coverage', 'records/evidence', 'records/render',
    'store/publications_base', 'store/publications_north', 'store/snapshot_changes', 'store/item_history', 'store/removals',
    'producer/get_page-1', 'producer/read', 'producer/producer_keys', 'producer/producer_logs', 'producer/producer_removals']


class Report:
    def __init__(self):
        self.failed = 0

    def check(self, name: str, problems: list[str]) -> None:
        print(('FAIL  ' if problems else 'ok    ') + name, flush=True)
        for problem in problems:
            print('  ' + problem, flush=True)
        self.failed += bool(problems)


def not_ok(responses: dict[str, str]) -> list[str]:
    found = []
    for name in MUST:
        result = json.loads(responses[name])
        if result['status'] != 'ok' or not result['items']:
            found.append(f'{name}: {responses[name][:400]}')
    return found


def gate_problems(refused: dict) -> list[str]:
    """PUB-GAT-1: a gated collection refuses a publication with no activation."""
    codes = [r['code'] for r in refused['reasons'] + [r for i in refused['items'] for r in i.get('reasons', [])]]
    return [] if refused['status'] != 'ok' and 'activation_required' in codes else [json.dumps(refused)[:400]]


def dump(command: list[str]) -> dict[str, str]:
    return dump_objects(subprocess.run(command, check=True, capture_output=True, text=True, timeout=TIMEOUT).stdout)


def run(args: argparse.Namespace, folder: str, validator: int, servers: list[Server]) -> int:
    expected, report = json.loads(LAST_RELEASE.read_text()), Report()
    release, pg_dump = expected['release'], shlex.split(args.pg_dump)

    old = Server(args.old, folder, 'old', validator)
    servers.append(old)
    w = build(old)
    kept, opened_old = open_contexts(old, w)
    before = read_all(old, w, kept)
    report.check(f'{release}: each operation has a read with a result', not_ok(before))
    report.check(f'{release}: the gate refuses a publication with no activation', gate_problems(w['north']['refused']))
    report.check(f'{release}: the server stops with code 0', [] if old.stop() == 0 else old.lines[-5:] or ['no log'])
    if args.between:
        subprocess.run(shlex.split(args.between), check=True, timeout=TIMEOUT)
    stored = dump(pg_dump)

    new = Server(args.new, folder, 'new', validator)
    servers.append(new)
    report.check('the start of the new server makes only the expected changes of the database',
                 schema_problems(stored, dump(pg_dump), expected['schema']))
    in_kept = read_all(new, w, kept)
    fresh, opened_new = open_contexts(new, w)
    in_fresh = read_all(new, w, fresh)
    want = neutral({**before, **opened_old}, kept)
    report.check(f'{len(before)} reads in the contexts of {release}',
                 response_problems(before, in_kept, [e for e in expected['responses'] if 'kept' in e['contexts']]))
    report.check(f'{len(want)} reads in new contexts', response_problems(
        want, neutral({**in_fresh, **opened_new}, fresh), [e for e in expected['responses'] if 'new' in e['contexts']]))

    more = unit(new, 'maps', 'The north branch lends maps for one week.', 'b0')
    later = publish(new, 'north', [w['north_units'][0], more], w['north']['snapshot'], 2, True)
    report.check('the gate of the new server refuses a publication with no activation', gate_problems(later['refused']))
    log = new.ok('publications', {'collection': 'north'}, False)['items']
    head = new.ok('open_context', {'heads': ['north']}, False)['items'][0]['ref']
    old_log = json.loads(before['store/publications_north'])['items']
    report.check(f'a gated publication of the new server follows the publication of {release}',
                 [] if log[:-1] == old_log and len(log) == 2 and head == later['snapshot'] else [json.dumps(log)[:600], head])
    made = json.loads(new.raw('publish', w['waiting'], True))
    report.check(f'the new server publishes a candidate of {release}',
                 [] if made['status'] == 'ok' and made['items'][0].get('head') == w['spare'] else [json.dumps(made)[:400]])
    report.check('the new server stops with code 0', [] if new.stop() == 0 else new.lines[-5:] or ['no log'])
    print(f'{report.failed} checks failed' if report.failed else 'each check passed')
    return 1 if report.failed else 0


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description='Open a database of the last release with the server under test.')
    parser.add_argument('old', help='aavanam-server of the last release')
    parser.add_argument('new', help='aavanam-server under test')
    parser.add_argument('--pg-dump', required=True, help='the command that prints the dump of the database')
    parser.add_argument('--between', help='a command between the two servers')
    args = parser.parse_args(argv)
    validator = http.server.ThreadingHTTPServer(('127.0.0.1', 0), Accept)
    threading.Thread(target=validator.serve_forever, daemon=True).start()
    servers: list[Server] = []
    with tempfile.TemporaryDirectory(prefix='up-') as folder:
        try:
            return run(args, folder, validator.server_port, servers)
        except Exception:
            traceback.print_exc()
            return 2
        finally:
            for server in servers:
                if server.process.poll() is None:
                    server.process.kill()
                    server.process.wait()
            validator.shutdown()


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
