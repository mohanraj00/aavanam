"""An example write service in front of the write socket of a store.

The service is the only client of the write socket. Each writer process calls the service on its own Unix
socket, `<socket-dir>/<writer>.sock`, with the paths, the request bodies and the result envelopes of the write
socket. The service knows the writer from the socket of the connection. It ignores each writer name in a
request body or a header.

For each call, the service does these steps:

1. It finds the collection of the call from the request body (see `collection_of`).
2. If the configuration does not give that collection to the writer, it refuses the call with a typed reason
   and does not call the store.
3. Otherwise it sends the request body to the write socket with no change, and gives the response of the store
   with no change. It does not decide acceptance and it does not make an activation record.
4. It appends one job record to the job file, for a permitted call and for a refused call.

Run it from the root of a checkout:

    python3 -B examples/write_service/service.py --config writers.json --store-socket /path/write.sock \\
        --socket-dir /path/writers --jobs /path/jobs.jsonl

The first line on stdout is a JSON object with the socket of each writer.
"""
from __future__ import annotations

import argparse
import hashlib
import http.client
import http.server
import json
import os
import re
import signal
import socket
import socketserver
import struct
import sys
import threading
import time
import uuid
from datetime import datetime, timezone
from pathlib import Path
from typing import NamedTuple

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / 'src'))  # the reference implementation of the checkout
from aavanam.descriptors import Refusal as DescriptorRefusal, check as normal_form  # noqa: E402
from aavanam.jsontext import FormError, parse, revision  # noqa: E402

SERVICE = 'write-service/v1'
NAME = re.compile(r'[a-z0-9][a-z0-9-]{0,62}')  # a writer name is also the file name of its socket
PATH = re.compile(r'/v1/op/([a-z_]{1,64})')
MAX_BODY = 16 << 20  # the default request body limit of the write listener of the driver
CONNECTIONS = 8  # the default number of open connections of one writer
IDLE_TIMEOUT = 30.0  # the default seconds that the service waits for each read of a request
STORE_TIMEOUT = 120.0  # the seconds that the service waits for the store
RATE = 50  # the default calls each second of one writer
JOB_BYTES = 64 << 20  # the default bytes of call records in the job file before a rotation
EMPTY_SHA256 = hashlib.sha256(b'').hexdigest()

# The descriptor kinds that name a collection, and the field of the collection. A `put` cannot write them.
COLLECTION_KINDS = {'snapshot': 'collection', 'layer': 'base'}

# The operations that the service can send to the store. Each other operation is refused, because it is not a
# write of one collection: for example `gc_collect` and `remove` change the whole store.
OPERATIONS = ('put', 'create_snapshot', 'create_candidate', 'publish', 'import', 'build_inputs')
# The operations of a writer with no field `operations` in the configuration.
DEFAULT_OPERATIONS = frozenset(('put', 'create_snapshot', 'create_candidate', 'publish'))


# The peer credentials of a Unix socket connection. Linux gives `struct ucred` (SO_PEERCRED). macOS gives `struct
# xucred` (LOCAL_PEERCRED at level SOL_LOCAL 0): the version 0, the user ID, the number of groups, then 16 group IDs.
# Its first group is the effective group ID.
UCRED = struct.Struct('iII')
XUCRED = struct.Struct('IIh2xI60x')
PEER_CREDENTIALS = hasattr(socket, 'SO_PEERCRED') or hasattr(socket, 'LOCAL_PEERCRED')


class Writer(NamedTuple):
    """The collections of a writer, the user ID and the group ID that its peer process must have, its calls each
    second (None: the default of the service), and the operations that it can call."""

    collections: frozenset[str]
    uid: int | None = None
    gid: int | None = None
    rate: int | None = None
    operations: frozenset[str] = DEFAULT_OPERATIONS

    @property
    def checks_peer(self) -> bool:
        return self.uid is not None or self.gid is not None

    def permits(self, peer: tuple[int, int] | None) -> bool:
        """True if the peer has the user ID and the group ID of the writer. A peer that the service cannot read is
        refused when the writer has a user ID or a group ID."""
        if not self.checks_peer:
            return True
        return peer is not None and self.uid in (None, peer[0]) and self.gid in (None, peer[1])


def peer_credentials(connection: socket.socket) -> tuple[int, int] | None:
    """The effective user ID and group ID of the peer process of a connection, or None."""
    try:
        if hasattr(socket, 'SO_PEERCRED'):
            _, uid, gid = UCRED.unpack(connection.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, UCRED.size))
            return uid, gid
        if hasattr(socket, 'LOCAL_PEERCRED'):
            version, uid, count, gid = XUCRED.unpack(connection.getsockopt(0, socket.LOCAL_PEERCRED, XUCRED.size))
            return (uid, gid) if version == 0 and count > 0 else None
    except (OSError, struct.error):
        pass
    return None


class Bucket:
    """A token bucket: at most `rate` calls at once, and `rate` new calls each second. A rate of 0 has no limit."""

    def __init__(self, rate: int):
        self.rate, self.tokens, self.time, self.lock, self.refused = rate, float(rate), time.monotonic(), \
            threading.Lock(), 0

    def take(self) -> bool:
        if not self.rate:
            return True
        with self.lock:
            moment = time.monotonic()
            self.tokens = min(float(self.rate), self.tokens + (moment - self.time) * self.rate)
            self.time = moment
            if self.tokens >= 1:
                self.tokens -= 1
                return True
            self.refused += 1
            return False

    def refusals(self) -> int:
        """The calls over the rate since the last call of this method."""
        with self.lock:
            count, self.refused = self.refused, 0
            return count


class ConfigError(ValueError):
    """The configuration file is not valid."""


class Refused(Exception):
    """The service refuses a call. The store does not get it."""

    def __init__(self, code: str, http_status: int = 403):
        super().__init__(code)
        self.code, self.http_status = code, http_status


def load_config(path: Path) -> dict[str, Writer]:
    """Read the writer names, the collections of each writer, and the user ID and the group ID of its peer.

    The value of a writer is a list of collections, or an object with the field `collections` and the optional
    fields `uid`, `gid`, `rate` and `operations`."""
    try:
        value = json.loads(path.read_text(encoding='utf-8'), object_pairs_hook=unique_keys)
    except (OSError, ValueError) as e:
        raise ConfigError(f'cannot read {path}: {e}') from e
    writers = value.get('writers') if isinstance(value, dict) else None
    if not isinstance(writers, dict) or set(value) != {'writers'}:
        raise ConfigError('the configuration must be {"writers": {<writer>: [<collection>, ...]}}')
    out = {}
    for name, entry in writers.items():
        if not NAME.fullmatch(name):
            raise ConfigError(f'the writer name {name!r} must match {NAME.pattern}')
        fields = entry if isinstance(entry, dict) else {'collections': entry}
        if 'collections' not in fields or not set(fields) <= {'collections', 'uid', 'gid', 'rate', 'operations'}:
            raise ConfigError(f'the writer {name!r} must be a list, or an object with collections, uid, gid, rate, '
                              'operations')
        collections = fields['collections']
        if not isinstance(collections, list) or not all(isinstance(c, str) and c for c in collections):
            raise ConfigError(f'the collections of {name!r} must be a list of names')
        ids = {k: fields[k] for k in ('uid', 'gid') if k in fields}
        if not all(type(v) is int and 0 <= v < 1 << 32 for v in ids.values()):
            raise ConfigError(f'the uid and the gid of {name!r} must be integers from 0 to 4294967295')
        rate = fields.get('rate')
        if rate is not None and not (type(rate) is int and 0 <= rate <= 1_000_000):
            raise ConfigError(f'the rate of {name!r} must be an integer from 0 to 1000000')
        operations = fields.get('operations', sorted(DEFAULT_OPERATIONS))
        if not isinstance(operations, list) or not all(o in OPERATIONS for o in operations) or \
                len(set(operations)) != len(operations):
            raise ConfigError(f'the operations of {name!r} must be a list with no duplicate of: {", ".join(OPERATIONS)}')
        out[name] = Writer(frozenset(collections), ids.get('uid'), ids.get('gid'), rate, frozenset(operations))
        if out[name].checks_peer and not PEER_CREDENTIALS:
            raise ConfigError(f'the writer {name!r} has a uid or a gid, and this platform gives no peer credentials')
    return out


def unique_keys(pairs: list[tuple[str, object]]) -> dict:
    """A JSON object hook that refuses a duplicate key. A duplicate key can make two readers see two values."""
    keys = [k for k, _ in pairs]
    if len(keys) != len(set(keys)):
        raise ValueError('duplicate key')
    return dict(pairs)


def now() -> str:
    return datetime.now(timezone.utc).isoformat(timespec='milliseconds').replace('+00:00', 'Z')


class Jobs:
    """The append-only job file, and the collection of each snapshot and candidate that the service made.

    The service is the only client of the write socket. Thus each snapshot and each candidate of the store came
    from a job record of this file, and the file gives the collection of each one after a restart."""

    def __init__(self, path: Path, max_bytes: int = JOB_BYTES):
        self.path, self.lock, self.collections = path, threading.Lock(), {}
        self.calls, self.stopping, self.idle = 0, False, threading.Condition(self.lock)
        self.max_bytes, self.written = max_bytes, 0
        self.old, self.new = path.with_name(path.name + '.1'), path.with_name(path.name + '.new')
        self.new.unlink(missing_ok=True)  # a rotation that stopped before its last step
        data = path.read_bytes() if path.exists() else b''
        lines = data.split(b'\n')
        tail = lines.pop()  # empty if the file ends with a newline
        for line in lines:
            self.learn(json.loads(line))  # a complete line that is not a record stops the start
        partial = None
        if tail:
            try:
                self.learn(json.loads(tail))
            except (ValueError, RecursionError):
                partial = tail  # an append that stopped before its end
        if partial is not None:  # remove the partial line, so that each line of the file is a record
            with path.open('r+b') as file:
                file.truncate(len(data) - len(partial))
                os.fsync(file.fileno())
        self.file = path.open('a', encoding='utf-8')
        if tail and partial is None:
            self.write('\n')  # the next record starts on a new line
        if partial is not None:
            self.append(self.event('partial_line_ignored', hashlib.sha256(partial).hexdigest(),
                                   partial_bytes=len(partial)))

    @staticmethod
    def event(status: str, request_sha256: str = EMPTY_SHA256, **fields) -> dict:
        """A record of the service itself. It has no writer and no call."""
        time_now = now()
        return {'job': uuid.uuid4().hex, 'writer': None, 'operation': None, 'collection': None, 'status': status,
                'request_sha256': request_sha256, 'started': time_now, 'ended': time_now, **fields}

    def write(self, text: str) -> None:
        self.file.write(text)
        self.file.flush()
        os.fsync(self.file.fileno())

    def learn(self, record: dict) -> None:
        if record.get('status') == 'ok' and record.get('collection'):
            for ref in record.get('refs', []):
                self.collections[ref] = record['collection']

    def collection(self, ref: object) -> str | None:
        with self.lock:
            return self.collections.get(ref) if isinstance(ref, str) else None

    def append(self, record: dict) -> None:
        line = json.dumps(record, sort_keys=True, separators=(',', ':')) + '\n'
        with self.lock:
            self.write(line)
            self.learn(record)
            self.written += len(line.encode('utf-8'))
            if self.written > self.max_bytes:
                self.rotate()

    def rotate(self) -> None:
        """Move the records to `<jobs>.1`, and start the job file again with the records that a restart needs: the
        collection of each snapshot and each candidate. Each step keeps a complete job file at its path."""
        refs: dict[str, list[str]] = {}
        for ref, collection in sorted(self.collections.items()):
            refs.setdefault(collection, []).append(ref)
        kept = [self.event('ok', operation='rotate', collection=c, refs=r) for c, r in sorted(refs.items())]
        with self.new.open('w', encoding='utf-8') as new:
            new.write(''.join(json.dumps(r, sort_keys=True, separators=(',', ':')) + '\n' for r in kept))
            new.flush()
            os.fsync(new.fileno())
        self.old.unlink(missing_ok=True)
        os.link(self.path, self.old)
        os.replace(self.new, self.path)
        folder = os.open(self.path.parent, os.O_RDONLY)
        try:
            os.fsync(folder)
        finally:
            os.close(folder)
        self.file.close()
        self.file = self.path.open('a', encoding='utf-8')
        self.written = 0

    def begin(self) -> bool:
        """Start a call. False after `drain`: the service stops and takes no new call."""
        with self.lock:
            if self.stopping:
                return False
            self.calls += 1
            return True

    def end(self) -> None:
        with self.lock:
            self.calls -= 1
            self.idle.notify_all()

    def drain(self, timeout: float) -> None:
        """Take no new call, and wait until each active call has its record in the file."""
        with self.lock:
            self.stopping = True
            self.idle.wait_for(lambda: self.calls == 0, timeout)

    def close(self) -> None:
        self.file.close()


def collection_of(operation: str, request: dict, jobs: Jobs) -> str | None:
    """The collection that a call writes, or None for `put` and `build_inputs`.

    - `put` writes content-addressed objects. It changes no collection until a snapshot names the objects. A
      `put` cannot write a descriptor that names a collection (see `put_collection`), or a removed object (see
      `written_revisions`).
    - `import` writes the descriptors of a bundle. Its collection is the one collection that its snapshot and
      layer descriptors name (see `import_collection`). It cannot write a removed object.
    - `build_inputs` writes one `build-lock`, a content-addressed object that changes no collection (LCK-BLD-3).
      A `put` of the same lock is also permitted.
    - `create_snapshot` names its collection in the field `collection`.
    - `create_candidate` names a snapshot, and `publish` names a candidate. The job file gives their collection.
    """
    if operation == 'put':
        return put_collection(request)
    if operation == 'import':
        return import_collection(request)
    if operation == 'build_inputs':
        return None
    if operation == 'create_snapshot':
        name = request.get('collection')
        if not isinstance(name, str) or not name:
            raise Refused('collection_absent', 400)
        return name
    ref = request.get('snapshot' if operation == 'create_candidate' else 'candidate')
    name = jobs.collection(ref)
    if name is None:
        raise Refused('unknown_target')  # the snapshot or the candidate did not come from this service
    return name


def put_collection(request: dict) -> None:
    """Refuse a `put` that writes a descriptor that names a collection, and each descriptor that the service
    cannot read.

    A snapshot names its collection and a layer names its base collection, and the store accepts both in a
    `put`. The job file does not record a descriptor of a `put`, so the service gives no permission to it. A
    writer makes a snapshot with `create_snapshot`, where the service checks the collection."""
    descriptors = request.get('descriptors', [])
    if not isinstance(descriptors, list) or not all(isinstance(d, str) for d in descriptors):
        raise Refused('malformed_request', 400)
    for text in descriptors:
        try:
            descriptor = json.loads(text, object_pairs_hook=unique_keys)
        except (ValueError, RecursionError):  # RecursionError: the text is nested past the parser limit
            raise Refused('malformed_request', 400) from None
        kind = descriptor.get('kind', '') if isinstance(descriptor, dict) else None
        if not isinstance(kind, str):
            raise Refused('malformed_request', 400)
        if kind in COLLECTION_KINDS:
            raise Refused('descriptor_not_permitted')
    return None


def import_descriptors(request: dict) -> list[str]:
    """The descriptor texts of the bundle of an `import` (BUN-MAN-1). The write socket takes only the JSON request
    of BUN-IMP-1, not a raw bundle (BUN-RAW-4)."""
    bundle = request.get('bundle')
    descriptors = bundle.get('descriptors') if isinstance(bundle, dict) else None
    if not isinstance(descriptors, list) or not all(isinstance(d, str) for d in descriptors):
        raise Refused('malformed_request', 400)
    return descriptors


def import_collection(request: dict) -> str | None:
    """The one collection that the snapshot and the layer descriptors of an `import` name, or None if the bundle
    has no such descriptor. A bundle with descriptors of two or more collections is refused, because each job
    record has one collection."""
    names = set()
    for text in import_descriptors(request):
        try:
            descriptor = json.loads(text, object_pairs_hook=unique_keys)
        except (ValueError, RecursionError):  # RecursionError: the text is nested past the parser limit
            raise Refused('malformed_request', 400) from None
        kind = descriptor.get('kind', '') if isinstance(descriptor, dict) else None
        if not isinstance(kind, str):
            raise Refused('malformed_request', 400)
        if kind in COLLECTION_KINDS:
            name = descriptor.get(COLLECTION_KINDS[kind])
            if not isinstance(name, str) or not name:
                raise Refused('malformed_request', 400)
            names.add(name)
    if len(names) > 1:
        raise Refused('mixed_collections')
    return names.pop() if names else None


def descriptor_revision(text: str) -> str | None:
    """The revision of a descriptor (IDN-CAN-2): of its normal form, or of its JSON value if a check of the normal
    form fails. The store refuses a text that it cannot parse, so such a text has no revision."""
    try:
        value = parse(text)
    except FormError:
        return None
    try:
        return revision(normal_form(value))
    except DescriptorRefusal:
        return revision(value)


def written_revisions(operation: str, request: dict) -> set[str]:
    """The revision of each descriptor that a `put` or an `import` writes."""
    texts = request.get('descriptors', []) if operation == 'put' else import_descriptors(request)
    return {r for r in map(descriptor_revision, texts) if r is not None}


def imported_snapshots(request: dict) -> set[str]:
    """The revision of each snapshot descriptor of the bundle of an `import`."""
    out = set()
    for text in import_descriptors(request):
        value = json.loads(text, object_pairs_hook=unique_keys)  # import_collection read each text before
        if value.get('kind') == 'snapshot':
            out.add(descriptor_revision(text))
    return out - {None}


def removed_refs(store_socket: str) -> set[str]:
    """The reference of each removal record of the store (REL-RMV-6)."""
    try:
        status, _, reply = forward(store_socket, '/v1/op/removals', b'{}')
        result = json.loads(reply)
    except (OSError, http.client.HTTPException, ValueError, RecursionError):
        raise Refused('removals_unavailable', 502) from None
    items = result.get('items') if isinstance(result, dict) and result.get('status') == 'ok' else None
    if status != 200 or not isinstance(items, list):
        raise Refused('removals_unavailable', 502)
    return {i['ref'] for i in items if isinstance(i, dict) and isinstance(i.get('ref'), str)}


def result_refs(operation: str, request: dict, result: dict) -> list[str]:
    """The snapshot or the candidate that an `ok` result made, so a later call can find its collection. For an
    `import`, these are the items of the result that are snapshot descriptors of the bundle (BUN-IMP-3)."""
    field = {'create_snapshot': 'ref', 'create_candidate': 'candidate', 'import': 'ref'}.get(operation)
    items = result.get('items') if isinstance(result, dict) else None
    if not field or not isinstance(items, list):
        return []
    refs = [i[field] for i in items if isinstance(i, dict) and isinstance(i.get(field), str)]
    if operation == 'import':
        snapshots = imported_snapshots(request)
        refs = sorted(r for r in set(refs) if r in snapshots)
    return refs


class UnixHTTPConnection(http.client.HTTPConnection):
    """An HTTP connection to a Unix socket."""

    def __init__(self, path: str, timeout: float):
        super().__init__('localhost', timeout=timeout)
        self.socket_path = path

    def connect(self) -> None:
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(self.timeout)
        self.sock.connect(self.socket_path)


def forward(store_socket: str, path: str, body: bytes) -> tuple[int, str, bytes]:
    """Send the body to the write socket with no change. Return the HTTP status, the media type and the body."""
    connection = UnixHTTPConnection(store_socket, timeout=STORE_TIMEOUT)
    try:
        connection.request('POST', path, body=body, headers={'Content-Type': 'application/json'})
        response = connection.getresponse()
        return response.status, response.getheader('Content-Type', 'application/json'), response.read()
    finally:
        connection.close()


class Handler(http.server.BaseHTTPRequestHandler):
    server: WriterServer
    protocol_version = 'HTTP/1.1'

    def setup(self) -> None:  # each read of the request waits at most the idle timeout of the server
        self.timeout = self.server.idle_timeout
        super().setup()

    def log_message(self, format: str, *args) -> None:  # the job file is the record, not stderr
        pass

    def handle(self) -> None:
        """Check the peer process before the service reads a request. A refused peer gets no response."""
        peer = peer_credentials(self.connection)
        if self.server.rule.permits(peer):
            super().handle()
            return
        self.close_connection = True
        # A refused peer has its own bucket, so that it does not use the calls of the writer.
        if self.server.peer_bucket.take() and self.server.jobs.begin():
            try:
                record = {'job': uuid.uuid4().hex, 'writer': self.server.writer, 'operation': None,
                          'collection': None, 'started': now(), 'refused': 'peer_not_permitted',
                          'peer_uid': peer[0] if peer else None, 'peer_gid': peer[1] if peer else None,
                          'request_sha256': EMPTY_SHA256}
                record['ended'] = now()
                self.count_refusals(record, self.server.peer_bucket)
                self.server.jobs.append(record)
            finally:
                self.server.jobs.end()

    def do_POST(self) -> None:
        self.call(self.post)

    def do_GET(self) -> None:
        self.close_connection = True  # the service does not read a body of this request
        self.call(lambda: self.reply(
            405, 'application/json', json.dumps({'service': SERVICE, 'refused': 'method_not_allowed'}).encode(),
            {'job': uuid.uuid4().hex, 'writer': self.server.writer, 'operation': None, 'collection': None,
             'started': now(), 'refused': 'method_not_allowed'}))

    def call(self, handle) -> None:
        """Run one call. A stop of the service waits for the record of each call that started."""
        if not self.server.bucket.take():
            # No record, so that a writer cannot make the job file grow at a high rate. The next record of the
            # writer counts the refusals. The connection closes after the response.
            self.close_connection = True
            match = PATH.fullmatch(self.path)
            self.send(429, 'application/json', json.dumps(
                {'service': SERVICE, 'refused': 'rate_limited', 'writer': self.server.writer,
                 'operation': match.group(1) if match else None, 'collection': None}).encode())
            self.discard_body()
            return
        if not self.server.jobs.begin():
            self.close_connection = True
            self.send_error(503, 'the service stops')  # no record: the service did not call the store
            self.discard_body()
            return
        self.body_read = False
        try:
            handle()
        finally:
            self.server.jobs.end()
        if not self.body_read:  # after end(), so that a stop does not wait for a body that has no use
            self.discard_body()

    def discard_body(self) -> None:
        """Read the body of a refused call and drop it, before the connection closes. A client can send the head and
        the body in two writes. If the connection closes between them, the second write fails, and the client does
        not read the response. The connection closes at once if the body is over the limit or has no valid length."""
        try:
            left = int(self.headers.get('Content-Length', ''))
            if left > MAX_BODY:
                return
            while left > 0:
                chunk = self.rfile.read(min(left, 65536))
                if not chunk:
                    return
                left -= len(chunk)
        except (OSError, ValueError):  # the idle timeout, a closed connection or a wrong length
            pass

    def post(self) -> None:
        started, body = now(), b''
        record = {'job': uuid.uuid4().hex, 'writer': self.server.writer, 'operation': None, 'collection': None,
                  'started': started}
        # The bytes of a body that the service did not read must not run as the next request. Thus the connection
        # stays open only after the service read the full body.
        close, self.close_connection = self.close_connection, True
        try:
            match = PATH.fullmatch(self.path)
            if not match:
                raise Refused('unknown_path', 404)
            record['operation'] = operation = match.group(1)
            length = self.headers.get('Content-Length')
            if self.headers.get('Transfer-Encoding') or length is None or not length.isdigit():
                raise Refused('length_required', 411)
            if int(length) > MAX_BODY:
                raise Refused('body_too_large', 413)
            try:
                body = self.rfile.read(int(length))
            except TimeoutError:
                raise Refused('request_timeout', 408) from None
            self.close_connection, self.body_read = close, True
            record['request_sha256'] = hashlib.sha256(body).hexdigest()
            if operation not in self.server.rule.operations:
                raise Refused('operation_not_permitted')
            try:
                request = json.loads(body, object_pairs_hook=unique_keys)
            except (ValueError, RecursionError):  # RecursionError: the body is nested past the parser limit
                raise Refused('malformed_request', 400) from None
            if not isinstance(request, dict):
                raise Refused('malformed_request', 400)
            record['collection'] = collection = collection_of(operation, request, self.server.jobs)
            allowed = self.server.collections
            if not allowed or (collection is not None and collection not in allowed):
                raise Refused('collection_not_permitted')
            # A `put` or an `import` adds a removed object again (REL-RMV-11), and the object then can be in a
            # collection that the writer does not have. Thus the service refuses it for each writer. An operator adds
            # a removed object again on the write socket directly.
            revisions = written_revisions(operation, request) if operation in ('put', 'import') else set()
            if revisions and revisions & removed_refs(self.server.store_socket):
                raise Refused('removed_object')
            try:
                status, media_type, reply = forward(self.server.store_socket, self.path, body)
            except (OSError, http.client.HTTPException):
                raise Refused('store_unavailable', 502) from None  # the store can have the write
            try:
                result = json.loads(reply)
            except ValueError:
                result = None
            record['status'] = result.get('status') if isinstance(result, dict) else f'http_{status}'
            record['refs'] = result_refs(operation, request, result) if record['status'] == 'ok' else []
            self.reply(status, media_type, reply, record)
        except Refused as refused:
            record['refused'] = refused.code
            reply = json.dumps({'service': SERVICE, 'refused': refused.code, 'writer': record['writer'],
                                'operation': record['operation'], 'collection': record['collection']}).encode()
            self.reply(refused.http_status, 'application/json', reply, record)

    @staticmethod
    def count_refusals(record: dict, bucket: Bucket) -> None:
        refused = bucket.refusals()
        if refused:
            record['rate_limited'] = refused

    def reply(self, status: int, media_type: str, body: bytes, record: dict) -> None:
        record['ended'] = now()
        record.setdefault('request_sha256', EMPTY_SHA256)
        self.count_refusals(record, self.server.bucket)
        self.server.jobs.append(record)  # the record is in the file before the writer gets the response
        self.send(status, media_type, body)

    def send(self, status: int, media_type: str, body: bytes) -> None:
        try:
            self.send_response(status)
            self.send_header('Content-Type', media_type)
            self.send_header('Content-Length', str(len(body)))
            if self.close_connection:
                self.send_header('Connection', 'close')
            self.end_headers()
            self.wfile.write(body)
        except OSError:
            self.close_connection = True  # the writer closed the connection: the record stays as it is


class WriterServer(socketserver.ThreadingMixIn, socketserver.UnixStreamServer):
    """The listener of one writer. The writer name comes from the listener, never from a request.

    Each writer has its own limit of open connections. When a writer has the limit, the service closes each
    new connection of that writer at once. Thus one writer cannot use the threads of the other writers."""

    daemon_threads = True

    def __init__(self, path: Path, writer: str, rule: Writer, store_socket: str, jobs: Jobs,
                 connections: int = CONNECTIONS, idle_timeout: float = IDLE_TIMEOUT, rate: int = RATE):
        self.writer, self.rule, self.store_socket, self.jobs = writer, rule, store_socket, jobs
        self.collections = rule.collections
        self.bucket = Bucket(rule.rate if rule.rate is not None else rate)
        self.peer_bucket = Bucket(rule.rate if rule.rate is not None else rate)
        self.slots, self.idle_timeout = threading.BoundedSemaphore(connections), idle_timeout
        # Mode 0600: only the user of the service can open the socket. A writer with a uid or a gid runs as a
        # different user, so its socket has mode 0666, and the service checks the peer of each connection.
        old = os.umask(0o111 if rule.checks_peer else 0o177)
        try:
            super().__init__(str(path), Handler)
        finally:
            os.umask(old)

    def get_request(self):  # a Unix socket has no client address, and http.server needs one
        request, _ = super().get_request()
        return request, (self.writer, 0)

    def process_request(self, request, client_address) -> None:
        if not self.slots.acquire(blocking=False):
            self.shutdown_request(request)  # the writer has the limit of open connections
            return
        super().process_request(request, client_address)

    def process_request_thread(self, request, client_address) -> None:
        try:
            super().process_request_thread(request, client_address)
        finally:
            self.slots.release()


def start(config: dict[str, Writer], store_socket: str, socket_dir: Path, jobs: Jobs,
          connections: int = CONNECTIONS, idle_timeout: float = IDLE_TIMEOUT,
          rate: int = RATE) -> dict[str, WriterServer]:
    servers = {}
    for writer, rule in sorted(config.items()):
        server = WriterServer(socket_dir / f'{writer}.sock', writer, rule, store_socket, jobs,
                              connections, idle_timeout, rate)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        servers[writer] = server
    return servers


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description='A write service with a writer permission for each collection.')
    parser.add_argument('--config', type=Path, required=True, help='the JSON file of the writers and their collections')
    parser.add_argument('--store-socket', required=True, help='the write socket of the store')
    parser.add_argument('--socket-dir', type=Path, required=True, help='the directory of the socket of each writer')
    parser.add_argument('--jobs', type=Path, required=True, help='the append-only job file, in JSON Lines')
    parser.add_argument('--connections', type=int, default=CONNECTIONS, help='the open connections of one writer')
    parser.add_argument('--idle-timeout', type=float, default=IDLE_TIMEOUT,
                        help='the seconds that the service waits for each read of a request')
    parser.add_argument('--rate', type=int, default=RATE,
                        help='the calls each second of a writer with no rate in the configuration (0: no limit)')
    parser.add_argument('--jobs-max-bytes', type=int, default=JOB_BYTES,
                        help='the bytes of call records in the job file before a rotation to <jobs>.1')
    args = parser.parse_args(argv)
    try:
        config = load_config(args.config)
    except ConfigError as e:
        print(f'write service: {e}', file=sys.stderr)
        return 2
    signal.signal(signal.SIGTERM, lambda *_: (_ for _ in ()).throw(KeyboardInterrupt()))  # stop as with Ctrl-C
    if args.connections < 1 or args.idle_timeout <= 0 or args.jobs_max_bytes < 1:
        print('write service: --connections, --idle-timeout and --jobs-max-bytes must be more than 0', file=sys.stderr)
        return 2
    if not 0 <= args.rate <= 1_000_000:
        print('write service: --rate must be from 0 to 1000000', file=sys.stderr)
        return 2
    jobs = Jobs(args.jobs, args.jobs_max_bytes)
    servers = start(config, args.store_socket, args.socket_dir, jobs, args.connections, args.idle_timeout,
                    args.rate)
    try:  # a caller can stop the service as soon as it reads the ready line
        print(json.dumps({'service': SERVICE, 'ready': True,
                          'sockets': {w: s.server_address for w, s in servers.items()}}), flush=True)
        while True:
            time.sleep(3600)
    except KeyboardInterrupt:
        pass
    finally:
        for server in servers.values():
            server.shutdown()  # no new connection
        jobs.drain(2 * STORE_TIMEOUT + 10)  # a put calls the store two times, then appends its record
        for server in servers.values():
            server.server_close()
            os.unlink(server.server_address)
        jobs.close()
    return 0


if __name__ == '__main__':
    sys.exit(main())
