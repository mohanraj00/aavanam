"""The write service example of examples/write_service (issue #210).

The test starts the backend driver with the storage in memory and a write socket, then the write service in front
of it. `make check-backend-mem` sets AAVANAM_WRITE_EXAMPLE=1, so a driver that does not build or start fails
there. In other runs, the test skips unless AAVANAM_CONFORM_BIN gives a built driver.
"""
from __future__ import annotations

import base64
import hashlib
import http.client
import http.server
import importlib.util
import json
import os
import pathlib
import re
import select
import signal
import socket
import socketserver
import stat
import subprocess
import sys
import tempfile
import threading
import time
import unittest

from support import ROOT

EXAMPLE = ROOT / 'examples' / 'write_service'
REQUIRED = os.environ.get('AAVANAM_WRITE_EXAMPLE') == '1'
CAN_RUN = REQUIRED or bool(os.environ.get('AAVANAM_CONFORM_BIN'))

if CAN_RUN:
    sys.path.insert(0, str(EXAMPLE))
    from run import Stack, call, command, unit  # noqa: E402

DRIVER: list[str] = []
BUILD = tempfile.TemporaryDirectory(prefix='aavanam-conform-')


def closed_read(connection: socket.socket, size: int = 1) -> bytes:
    """Read from a connection. A reset is a close: Linux resets a connection that the peer closed with
    unread data, and macOS ends it."""
    try:
        return connection.recv(size)
    except ConnectionResetError:
        return b''


def read_reply(connection: socket.socket) -> tuple[bytes, bytes]:
    """Read one HTTP response: the head, then the body to its Content-Length or to the close. The service can
    send the head and the body in two writes, so one recv can give only the head."""
    data = b''
    while b'\r\n\r\n' not in data:
        chunk = connection.recv(4096)
        if not chunk:
            return data, b''
        data += chunk
    head, _, body = data.partition(b'\r\n\r\n')
    length = re.search(rb'(?im)^content-length:\s*(\d+)\s*$', head)
    while length is None or len(body) < int(length.group(1)):
        chunk = closed_read(connection, 4096)
        if not chunk:
            break
        body += chunk
    return head, body


def setUpModule():
    if CAN_RUN:
        DRIVER[:] = command('conform', BUILD.name)  # one build for each test


def tearDownModule():
    BUILD.cleanup()


@unittest.skipUnless(CAN_RUN, 'set AAVANAM_CONFORM_BIN or AAVANAM_WRITE_EXAMPLE=1 to run the write service example')
class WriteServiceTest(unittest.TestCase):
    def setUp(self):
        self.folder = tempfile.TemporaryDirectory(prefix='aavanam-writes-')
        self.stack = Stack(self.folder.name, DRIVER)
        self.catalog = self.stack.sockets['catalog-loader']
        self.hours = self.stack.sockets['hours-loader']

    def tearDown(self):
        self.stack.close()
        self.folder.cleanup()

    def fingerprint(self) -> str:
        return self.stack.driver.request({'cmd': 'fingerprint', 'store': 'writer'})['fingerprint']

    def records(self) -> list[dict]:
        return self.stack.records()

    def snapshot(self, socket_path: str, collection: str, text: str) -> tuple[int, dict]:
        return call(socket_path, 'create_snapshot', {'collection': collection, 'units': [unit(socket_path, text)]})

    def test_a_permitted_put_changes_the_store_and_has_one_record(self):
        before = self.fingerprint()
        body = json.dumps({'descriptors': [json.dumps({'descriptor_profile': 'aavanam/base/v1', 'kind': 'binding-set',
                                                       'bindings': {}})]}).encode()
        status, out = call(self.catalog, 'put', {}, body)
        self.assertEqual((status, out['status']), (200, 'ok'))
        self.assertNotEqual(self.fingerprint(), before)
        [record] = self.records()
        self.assertEqual((record['writer'], record['operation'], record['collection'], record['status']),
                         ('catalog-loader', 'put', None, 'ok'))
        self.assertEqual(record['request_sha256'], hashlib.sha256(body).hexdigest())
        self.assertNotIn('refused', record)

    def test_a_call_outside_the_collections_of_its_writer_is_refused(self):
        status, _ = self.snapshot(self.hours, 'sample-hours', 'The reading room opens at 9.\n')
        self.assertEqual(status, 200)
        ref = unit(self.hours, 'The river atlas is lost.\n')
        before, count = self.fingerprint(), len(self.records())
        body = json.dumps({'collection': 'sample-catalog', 'units': [ref]}).encode()
        status, out = call(self.hours, 'create_snapshot', {}, body)
        self.assertEqual((status, out['refused'], out['writer']), (403, 'collection_not_permitted', 'hours-loader'))
        self.assertEqual(self.fingerprint(), before)  # the service did not call the store
        records = self.records()
        self.assertEqual(len(records), count + 1)
        self.assertEqual((records[-1]['writer'], records[-1]['collection'], records[-1]['refused']),
                         ('hours-loader', 'sample-catalog', 'collection_not_permitted'))
        self.assertNotIn('status', records[-1])
        self.assertEqual(records[-1]['request_sha256'], hashlib.sha256(body).hexdigest())

    def test_a_writer_name_in_the_request_does_not_change_the_caller(self):
        ref = unit(self.hours, 'The river atlas is lost.\n')
        before = self.fingerprint()
        status, out = call(self.hours, 'create_snapshot',
                           {'collection': 'sample-catalog', 'units': [ref], 'writer': 'catalog-loader'})
        self.assertEqual((status, out['refused']), (403, 'collection_not_permitted'))
        self.assertEqual(self.fingerprint(), before)
        self.assertEqual(self.records()[-1]['writer'], 'hours-loader')

    def test_a_duplicate_key_is_refused(self):
        ref = unit(self.hours, 'The river atlas is lost.\n')
        body = ('{"collection": "sample-hours", "collection": "sample-catalog", "units": ["%s"]}' % ref).encode()
        before = self.fingerprint()
        status, out = call(self.hours, 'create_snapshot', {}, body)
        self.assertEqual((status, out['refused']), (400, 'malformed_request'))
        self.assertEqual(self.fingerprint(), before)

    def test_a_put_of_a_descriptor_that_names_a_collection_is_refused(self):
        ref = unit(self.hours, 'The river atlas is lost.\n')
        for collection in ('sample-catalog', 'sample-hours'):
            snapshot = {'descriptor_profile': 'aavanam/base/v1', 'kind': 'snapshot', 'collection': collection,
                        'units': [ref]}
            layer = {'descriptor_profile': 'aavanam/layer/v1', 'kind': 'layer', 'base': collection, 'units': [ref]}
            for descriptors in ([snapshot], [layer], [{'descriptor_profile': 'aavanam/base/v1',
                                                       'kind': 'binding-set', 'bindings': {}}, layer]):
                before = self.fingerprint()
                status, out = call(self.hours, 'put', {'descriptors': [json.dumps(d) for d in descriptors]})
                self.assertEqual((status, out['refused']), (403, 'descriptor_not_permitted'), descriptors)
                self.assertEqual(self.fingerprint(), before)
        for descriptors in (['not json'], ['[]'], [{}], 'x', ['{"kind": []}'], ['{"kind": {}}'], ['{"kind": null}']):
            before = self.fingerprint()
            status, out = call(self.hours, 'put', {'descriptors': descriptors})
            self.assertEqual((status, out['refused']), (400, 'malformed_request'), descriptors)
            self.assertEqual(self.records()[-1]['refused'], 'malformed_request', descriptors)
            self.assertEqual(self.fingerprint(), before)

    def test_a_body_nested_past_the_parser_limit_is_refused(self):
        depth = 1_000_000  # past the parser limit of each thread stack, and below the body limit
        nested = '[' * depth + ']' * depth
        for body in (('{"descriptors": %s}' % nested).encode(), json.dumps({'descriptors': [nested]}).encode()):
            before, count = self.fingerprint(), len(self.records())
            status, out = call(self.hours, 'put', {}, body)
            self.assertEqual((status, out['refused'], out['writer']), (400, 'malformed_request', 'hours-loader'))
            self.assertEqual(self.fingerprint(), before)  # the service did not call the store
            records = self.records()
            self.assertEqual(len(records), count + 1)
            self.assertEqual((records[-1]['operation'], records[-1]['refused']), ('put', 'malformed_request'))
            self.assertEqual(records[-1]['request_sha256'], hashlib.sha256(body).hexdigest())

    def test_a_put_of_a_removed_object_is_refused(self):
        def source(text: str) -> dict:
            raw = text.encode()
            digest = 'sha256:' + hashlib.sha256(raw).hexdigest()
            descriptor = {'descriptor_profile': 'aavanam/base/v1', 'kind': 'source',
                          'payload': {'digest': digest, 'media_type': 'text/plain', 'size': len(raw)}}
            return {'descriptors': [json.dumps(descriptor)], 'payloads': {digest: base64.b64encode(raw).decode()}}

        removed = source('The river atlas was on shelf 4.\n')
        status, out = call(self.catalog, 'put', removed)
        self.assertEqual((status, out['status']), (200, 'ok'))
        ref = out['items'][0]['ref']
        put = lambda **fields: call(self.catalog, 'put', {'descriptors': [json.dumps(
            {'descriptor_profile': 'aavanam/base/v1', **fields})]})[1]['items'][0]['ref']
        check = put(kind='check', subject=ref, check_profile='sample/check/v1', outcome='pass', scope={},
                    origin='sample-checker')
        knowledge = put(kind='knowledge-unit', binding_set=put(kind='binding-set'),
                        relation_sets=[put(kind='relation-set', members=[check])])
        status, _ = call(self.catalog, 'create_snapshot', {'collection': 'sample-catalog', 'units': [knowledge]})
        self.assertEqual(status, 200)  # the closure of the snapshot has the source
        status, out = call(self.stack.store_socket, 'remove', {'ref': ref, 'reason': 'The operator removed it.'})
        self.assertEqual((status, out['status']), (200, 'ok'))  # an operator calls `remove` on the write socket

        other = source('The reading room opens at 9.\n')
        both = {'descriptors': other['descriptors'] + removed['descriptors'],
                'payloads': {**other['payloads'], **removed['payloads']}}
        for socket_path, writer in ((self.hours, 'hours-loader'), (self.catalog, 'catalog-loader')):
            for request in (removed, both):
                before, count = self.fingerprint(), len(self.records())
                status, out = call(socket_path, 'put', request)
                self.assertEqual((status, out['refused'], out['writer']), (403, 'removed_object', writer))
                self.assertEqual(self.fingerprint(), before)  # the service did not call the store
                records = self.records()
                self.assertEqual(len(records), count + 1)
                self.assertEqual((records[-1]['writer'], records[-1]['operation'], records[-1]['collection'],
                                  records[-1]['refused']), (writer, 'put', None, 'removed_object'))
                self.assertNotIn('status', records[-1])
        status, out = call(self.hours, 'put', other)  # an object that no removal record names
        self.assertEqual((status, out['status']), (200, 'ok'))
        self.assertEqual(self.records()[-1]['status'], 'ok')

    def test_a_store_wide_operation_is_refused(self):
        before = self.fingerprint()
        status, out = call(self.catalog, 'gc_collect', {})
        self.assertEqual((status, out['refused']), (403, 'operation_not_permitted'))
        self.assertEqual(self.fingerprint(), before)
        self.assertEqual(self.records()[-1]['refused'], 'operation_not_permitted')

    def test_a_candidate_has_the_collection_of_its_snapshot_after_a_restart(self):
        self.stack.driver.request({'cmd': 'accept', 'policy': 'sample/policy/v1'})
        status, out = self.snapshot(self.catalog, 'sample-catalog', 'The river atlas is on shelf 4.\n')
        snapshot = out['items'][0]['ref']
        request = {'snapshot': snapshot, 'policy': 'sample/policy/v1', 'expected_head': None}
        status, out = call(self.hours, 'create_candidate', request)
        self.assertEqual((status, out['refused']), (403, 'collection_not_permitted'))
        self.stack.restart_service()  # the job file gives the collection of the snapshot after a restart
        self.catalog, self.hours = self.stack.sockets['catalog-loader'], self.stack.sockets['hours-loader']
        status, out = call(self.catalog, 'create_candidate', request)
        self.assertEqual((status, out['status']), (200, 'ok'), out)
        candidate = out['items'][0]['candidate']
        status, out = call(self.hours, 'publish', {'candidate': candidate, 'receipt': snapshot})
        self.assertEqual((status, out['refused'], out['collection']), (403, 'collection_not_permitted', 'sample-catalog'))
        status, out = call(self.catalog, 'publish', {'candidate': 'sha256:' + '0' * 64, 'receipt': snapshot})
        self.assertEqual((status, out['refused']), (403, 'unknown_target'))

    def test_a_rotation_keeps_the_collection_of_each_snapshot(self):
        self.stack.close()
        self.folder.cleanup()
        self.folder = tempfile.TemporaryDirectory(prefix='aavanam-writes-')
        self.stack = Stack(self.folder.name, DRIVER, service_args=('--jobs-max-bytes', '2000'))
        self.catalog, self.hours = self.stack.sockets['catalog-loader'], self.stack.sockets['hours-loader']
        status, out = self.snapshot(self.catalog, 'sample-catalog', 'The river atlas is on shelf 4.\n')
        self.assertEqual(status, 200)
        snapshot = out['items'][0]['ref']
        old = self.stack.jobs.with_name(self.stack.jobs.name + '.1')
        while not old.exists():
            self.assertEqual(call(self.hours, 'gc_collect', {})[0], 403)  # each refusal has a record
        self.assertLess(self.stack.jobs.stat().st_size, 2000 + 1000)
        kept = self.records()[0]
        self.assertEqual((kept['operation'], kept['collection'], kept['refs'], kept['status']),
                         ('rotate', 'sample-catalog', [snapshot], 'ok'))
        self.stack.restart_service()  # the rotated job file gives the collection of the snapshot
        self.catalog, self.hours = self.stack.sockets['catalog-loader'], self.stack.sockets['hours-loader']
        request = {'snapshot': snapshot, 'policy': 'sample/policy/v1', 'expected_head': None}
        status, out = call(self.hours, 'create_candidate', request)
        self.assertEqual((status, out['refused'], out['collection']), (403, 'collection_not_permitted', 'sample-catalog'))

    def test_a_writer_at_its_connection_limit_does_not_block_another_writer(self):
        self.stack.close()
        self.folder.cleanup()
        self.folder = tempfile.TemporaryDirectory(prefix='aavanam-writes-')
        self.stack = Stack(self.folder.name, DRIVER, service_args=('--connections', '2', '--idle-timeout', '1'))
        catalog, hours = self.stack.sockets['catalog-loader'], self.stack.sockets['hours-loader']
        idle = [socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) for _ in range(2)]
        try:
            for s in idle:
                s.connect(hours)
                s.sendall(b'POST /v1/op/put HTTP/1.1\r\n')  # a request line and no headers
            time.sleep(0.2)
            extra = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
            extra.settimeout(5)
            extra.connect(hours)
            try:
                extra.sendall(b'POST /v1/op/gc_collect HTTP/1.1\r\nContent-Length: 2\r\n\r\n{}')
            except OSError:
                pass  # the service closed the connection before the request
            self.assertEqual(closed_read(extra), b'')  # no response: the service closed the connection over the limit
            extra.close()
            status, _ = self.snapshot(catalog, 'sample-catalog', 'The river atlas is on shelf 4.\n')
            self.assertEqual(status, 200)  # the other writer works
            for s in idle:
                s.settimeout(5)
                while closed_read(s, 4096):  # the idle timeout closes each idle connection
                    pass
        finally:
            for s in idle:
                s.close()
        status, _ = self.snapshot(hours, 'sample-hours', 'The reading room opens at 9.\n')
        self.assertEqual(status, 200)  # the writer has free connections again

    def test_a_writer_that_disconnects_gets_one_record(self):
        before = len(self.records())
        body = json.dumps({'descriptors': [json.dumps({'descriptor_profile': 'aavanam/base/v1', 'kind': 'binding-set',
                                                       'bindings': {}})]}).encode()
        connection = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        connection.connect(self.catalog)
        connection.sendall(b'POST /v1/op/put HTTP/1.1\r\nContent-Length: %d\r\n\r\n' % len(body) + body)
        connection.close()  # before the response
        deadline = time.monotonic() + 10
        while len(self.records()) == before and time.monotonic() < deadline:
            time.sleep(0.05)
        time.sleep(0.5)  # a second record of the same call comes at once, if it comes
        records = self.records()[before:]
        self.assertEqual(len(records), 1, records)
        self.assertEqual((records[0]['status'], 'refused' in records[0]), ('ok', False))

    def test_each_socket_has_mode_0600(self):
        for path in self.stack.sockets.values():
            self.assertEqual(stat.S_IMODE(os.stat(path).st_mode), 0o600, path)
        self.assertEqual(stat.S_IMODE(os.stat(self.stack.store_socket).st_mode), 0o600)

    def test_each_record_has_the_fields_of_a_job(self):
        self.snapshot(self.catalog, 'sample-catalog', 'The river atlas is on shelf 4.\n')
        call(self.catalog, 'gc_collect', {})
        jobs = set()
        for record in self.records():
            self.assertLessEqual({'job', 'writer', 'operation', 'collection', 'request_sha256', 'started', 'ended'},
                                 set(record))
            self.assertEqual(len({'status', 'refused'} & set(record)), 1, record)
            self.assertRegex(record['request_sha256'], r'^[0-9a-f]{64}$')
            self.assertLessEqual(record['started'], record['ended'])
            jobs.add(record['job'])
        self.assertEqual(len(jobs), len(self.records()))


IMPORT_WRITERS = {'importer': {'collections': ['notes'], 'operations': ['import', 'create_candidate', 'publish']},
                  'reader-only': {'collections': ['notes'], 'operations': []},
                  'builder': {'collections': ['notes'], 'operations': ['build_inputs']}}


def base(kind: str, **fields) -> dict:
    return {'descriptor_profile': 'aavanam/base/v1', 'kind': kind, **fields}


def ref_of(descriptor: dict) -> str:
    """The reference of a descriptor (IDN-CAN-2), from the reference implementation of the checkout."""
    from aavanam.descriptors import check
    from aavanam.jsontext import revision
    return revision(check(descriptor))


def note_bundle(collection: str, text: str) -> tuple[dict, str, str]:
    """A bundle with one snapshot of the collection and its closure (an artifact, its binding set and its unit),
    and a receipt of the text for a `publish`. Return the request of `import`, the reference of the snapshot and the
    reference of the receipt."""
    raw = text.encode()
    digest = 'sha256:' + hashlib.sha256(raw).hexdigest()
    payload = {'digest': digest, 'media_type': 'text/plain', 'size': len(raw)}
    artifact = base('artifact', artifact_type='sample/note/v1', payload=payload)
    binding = base('binding-set', bindings={'note': ref_of(artifact)})
    knowledge = base('knowledge-unit', binding_set=ref_of(binding))
    snapshot = base('snapshot', collection=collection, units=[ref_of(knowledge)])
    receipt = base('receipt', producer='sample-reviewer', payload=payload)
    bundle = {'format': 'aavanam-bundle/v1', 'roots': [ref_of(snapshot)],
              'descriptors': [json.dumps(d) for d in (artifact, binding, knowledge, snapshot, receipt)],
              'payloads': {digest: base64.b64encode(raw).decode()}}
    return {'bundle': bundle}, ref_of(snapshot), ref_of(receipt)


@unittest.skipUnless(CAN_RUN, 'set AAVANAM_CONFORM_BIN or AAVANAM_WRITE_EXAMPLE=1 to run the write service example')
class ImportTest(unittest.TestCase):
    """The service forwards `import` and `build_inputs` (issue #275)."""

    def setUp(self):
        self.folder = tempfile.TemporaryDirectory(prefix='aavanam-import-')
        config = pathlib.Path(self.folder.name) / 'writers.json'
        config.write_text(json.dumps({'writers': IMPORT_WRITERS}), encoding='utf-8')
        self.stack = Stack(self.folder.name, DRIVER, config=config)
        self.sockets = self.stack.sockets

    def tearDown(self):
        self.stack.close()
        self.folder.cleanup()

    def fingerprint(self) -> str:
        return self.stack.driver.request({'cmd': 'fingerprint', 'store': 'writer'})['fingerprint']

    def refused(self, writer: str, operation: str, request: dict, reason: str, http_status: int = 403) -> dict:
        """Call and check a refusal: the store does not change, and the call has one record. Return the record."""
        before, count = self.fingerprint(), len(self.stack.records())
        body = json.dumps(request).encode()
        status, out = call(self.sockets[writer], operation, {}, body)
        self.assertEqual((status, out.get('refused'), out.get('writer')), (http_status, reason, writer), request)
        self.assertEqual(self.fingerprint(), before)  # the service did not call the store
        records = self.stack.records()
        self.assertEqual(len(records), count + 1)
        record = records[-1]
        self.assertEqual((record['writer'], record['operation'], record['refused']), (writer, operation, reason))
        self.assertEqual(record['request_sha256'], hashlib.sha256(body).hexdigest())
        self.assertNotIn('status', record)
        return record

    def test_an_imported_snapshot_is_a_target_of_a_candidate_and_a_publish(self):
        self.stack.driver.request({'cmd': 'accept', 'policy': 'sample/policy/v1'})
        request, snapshot, receipt = note_bundle('notes', 'The river atlas is on shelf 4.\n')
        body = json.dumps(request).encode()
        before = self.fingerprint()
        status, out = call(self.sockets['importer'], 'import', {}, body)
        self.assertEqual((status, out['status']), (200, 'ok'), out)
        self.assertEqual(len(out['items']), 5)  # the response of the store, with no change (BUN-IMP-3)
        self.assertNotEqual(self.fingerprint(), before)
        record = self.stack.records()[-1]
        self.assertEqual((record['writer'], record['operation'], record['collection'], record['status'],
                          record['refs']), ('importer', 'import', 'notes', 'ok', [snapshot]))
        self.assertEqual(record['request_sha256'], hashlib.sha256(body).hexdigest())

        status, out = call(self.sockets['importer'], 'create_candidate',
                           {'snapshot': snapshot, 'policy': 'sample/policy/v1', 'expected_head': None})
        self.assertEqual((status, out['status']), (200, 'ok'), out)
        candidate = out['items'][0]['candidate']
        # The service permits the publish and sends it to the store. The write socket of the test driver has no
        # connection to a validator, so the store gives its own `failed` result, and the service gives it with no
        # change. The service makes no acceptance decision.
        status, out = call(self.sockets['importer'], 'publish', {'candidate': candidate, 'receipt': receipt})
        self.assertNotIn('refused', out)
        self.assertEqual((status, out['operation']), (200, 'publish'), out)
        records = [r for r in self.stack.records() if r['writer'] == 'importer']
        self.assertEqual([(r['operation'], r['collection'], r['status']) for r in records],
                         [('import', 'notes', 'ok'), ('create_candidate', 'notes', 'ok'),
                          ('publish', 'notes', out['status'])])

        self.refused('reader-only', 'import', note_bundle('notes', 'The reading room opens at 9.\n')[0],
                     'operation_not_permitted')

        self.stack.restart_service()  # the job file gives the collection of the imported snapshot after a restart
        self.sockets = self.stack.sockets
        status, out = call(self.sockets['importer'], 'create_candidate',
                           {'snapshot': snapshot, 'policy': 'sample/policy/v1', 'expected_head': candidate})
        self.assertNotIn('refused', out)
        self.assertEqual(self.stack.records()[-1]['collection'], 'notes')

    def test_an_import_outside_the_collections_of_its_writer_is_refused(self):
        request = note_bundle('catalog', 'The river atlas is lost.\n')[0]
        record = self.refused('importer', 'import', request, 'collection_not_permitted')
        self.assertEqual(record['collection'], 'catalog')
        layer = {'descriptor_profile': 'aavanam/layer/v1', 'kind': 'layer', 'base': 'catalog', 'scope': 'north',
                 'units': []}
        request['bundle']['descriptors'] = request['bundle']['descriptors'][:3] + [json.dumps(layer)]
        self.assertEqual(self.refused('importer', 'import', request, 'collection_not_permitted')['collection'],
                         'catalog')

    def test_an_import_of_two_collections_is_refused(self):
        first = note_bundle('notes', 'The river atlas is on shelf 4.\n')[0]
        second = note_bundle('catalog', 'The river atlas is lost.\n')[0]
        bundle = first['bundle']
        bundle['descriptors'] += second['bundle']['descriptors']
        bundle['roots'] += second['bundle']['roots']
        bundle['payloads'].update(second['bundle']['payloads'])
        self.assertIsNone(self.refused('importer', 'import', first, 'mixed_collections')['collection'])

    def test_a_malformed_import_is_refused(self):
        snapshot = lambda collection: json.dumps(base('snapshot', collection=collection, units=[]))
        for request in ({}, {'bundle': 'x'}, {'bundle': {}}, {'bundle': {'descriptors': 'x'}},
                        {'bundle': {'descriptors': [{}]}}, {'bundle': {'descriptors': ['not json']}},
                        {'bundle': {'descriptors': ['[]']}}, {'bundle': {'descriptors': ['{"kind": null}']}},
                        {'bundle': {'descriptors': [snapshot([])]}}, {'bundle': {'descriptors': [snapshot('')]}},
                        {'bundle': {'descriptors': ['{"kind": "snapshot", "kind": "artifact"}']}}):
            self.refused('importer', 'import', request, 'malformed_request', 400)

    def test_an_import_of_a_removed_object_is_refused(self):
        raw = b'The river atlas was on shelf 4.\n'
        digest = 'sha256:' + hashlib.sha256(raw).hexdigest()
        source = base('source', payload={'digest': digest, 'media_type': 'text/plain', 'size': len(raw)})
        payloads = {digest: base64.b64encode(raw).decode()}
        store = self.stack.store_socket  # an operator writes and removes on the write socket directly
        status, out = call(store, 'put', {'descriptors': [json.dumps(source)], 'payloads': payloads})
        self.assertEqual((status, out['status']), (200, 'ok'), out)
        status, out = call(store, 'remove', {'ref': out['items'][0]['ref'], 'reason': 'The operator removed it.'})
        self.assertEqual((status, out['status']), (200, 'ok'), out)
        request = note_bundle('notes', 'The reading room opens at 9.\n')[0]
        request['bundle']['descriptors'].append(json.dumps(source))
        request['bundle']['payloads'].update(payloads)
        self.refused('importer', 'import', request, 'removed_object')

    def test_build_inputs_is_forwarded_for_a_writer_that_has_it(self):
        request, snapshot, _ = note_bundle('notes', 'The river atlas is on shelf 4.\n')
        status, out = call(self.sockets['importer'], 'import', request)
        self.assertEqual((status, out['status']), (200, 'ok'), out)
        status, out = call(self.stack.store_socket, 'open_context', {'roots': [snapshot]})
        self.assertEqual((status, out['status']), (200, 'ok'), out)
        lock = {'context': out['context'], 'inputs': [snapshot], 'consumer': 'sample-builder',
                'completeness': 'sample/complete/v1'}
        body = json.dumps(lock).encode()
        before = self.fingerprint()
        status, out = call(self.sockets['builder'], 'build_inputs', {}, body)
        self.assertEqual((status, out['status']), (200, 'ok'), out)
        self.assertTrue(out['lock'])
        self.assertNotEqual(self.fingerprint(), before)  # the store wrote the build lock
        record = self.stack.records()[-1]
        self.assertEqual((record['writer'], record['operation'], record['collection'], record['status'],
                          record['refs']), ('builder', 'build_inputs', None, 'ok', []))
        self.assertEqual(record['request_sha256'], hashlib.sha256(body).hexdigest())
        self.refused('importer', 'build_inputs', lock, 'operation_not_permitted')
        self.refused('builder', 'import', request, 'operation_not_permitted')


class SlowStore(socketserver.ThreadingMixIn, socketserver.UnixStreamServer):
    """A write socket that answers each call with `ok` after a delay.

    If `truncate` is true, the response declares more bytes than it sends, and the connection then closes."""

    daemon_threads = True

    def __init__(self, path: str, delay: float, truncate: bool = False):
        class Handler(http.server.BaseHTTPRequestHandler):
            def do_POST(handler):
                handler.rfile.read(int(handler.headers['Content-Length']))
                time.sleep(delay)
                body = b'{"status": "ok", "items": []}'
                handler.send_response(200)
                handler.send_header('Content-Type', 'application/json')
                handler.send_header('Content-Length', str(len(body) + 16 * truncate))
                handler.end_headers()
                handler.wfile.write(body)
                handler.close_connection = True

            def log_message(handler, *args):
                pass

        super().__init__(path, Handler)


def load_service():
    """Load service.py of the example under its own name. Other examples of the suite also have a module `run`."""
    name = 'write_service_example'
    if name not in sys.modules:
        spec = importlib.util.spec_from_file_location(name, EXAMPLE / 'service.py')
        sys.modules[name] = module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
    return sys.modules[name]


def post(socket_path: str, operation: str, request: dict) -> tuple[int, dict]:
    """Call one operation on a socket of the service, with no driver."""
    connection = load_service().UnixHTTPConnection(socket_path, timeout=30)
    try:
        connection.request('POST', f'/v1/op/{operation}', body=json.dumps(request).encode())
        response = connection.getresponse()
        return response.status, json.loads(response.read())
    finally:
        connection.close()


class PeerTest(unittest.TestCase):
    """The service checks the user ID and the group ID of the peer process, in front of a test write socket. CI has
    one user, so a refused writer has a configured ID that is not the ID of the test process."""

    def test_a_peer_with_a_different_user_or_group_is_refused(self):
        uid, gid = os.geteuid(), os.getegid()
        writers = {'catalog-loader': {'collections': ['sample-catalog'], 'uid': uid, 'gid': gid},
                   'hours-loader': {'collections': ['sample-hours'], 'uid': (uid + 1) % (1 << 32)},
                   'rota-loader': {'collections': ['sample-rota'], 'uid': uid, 'gid': (gid + 1) % (1 << 32)},
                   'notes-loader': ['sample-notes']}
        with tempfile.TemporaryDirectory(prefix='aavanam-peer-') as folder:
            root = pathlib.Path(folder)
            (root / 'writers').mkdir()
            config = root / 'writers.json'
            config.write_text(json.dumps({'writers': writers}), encoding='utf-8')
            store = SlowStore(str(root / 'write.sock'), delay=0)
            threading.Thread(target=store.serve_forever, daemon=True).start()
            jobs = root / 'jobs.jsonl'
            service = subprocess.Popen(
                [sys.executable, '-B', str(EXAMPLE / 'service.py'), '--config', str(config), '--store-socket',
                 str(root / 'write.sock'), '--socket-dir', str(root / 'writers'), '--jobs', str(jobs)],
                stdout=subprocess.PIPE, text=True)
            try:
                sockets = json.loads(service.stdout.readline())['sockets']
                modes = {w: stat.S_IMODE(os.stat(path).st_mode) for w, path in sockets.items()}
                self.assertEqual(modes, {'catalog-loader': 0o666, 'hours-loader': 0o666, 'rota-loader': 0o666,
                                         'notes-loader': 0o600})
                for writer in ('hours-loader', 'rota-loader'):
                    connection = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
                    connection.settimeout(10)
                    connection.connect(sockets[writer])
                    self.assertEqual(closed_read(connection), b'')  # no response, before a request
                    connection.close()
                for writer in ('catalog-loader', 'notes-loader'):
                    status, out = post(sockets[writer], 'put', {'descriptors': []})
                    self.assertEqual((status, out['status']), (200, 'ok'), writer)
                service.send_signal(signal.SIGTERM)
                self.assertEqual(service.wait(timeout=30), 0)
            finally:
                if service.poll() is None:
                    service.kill()
                service.stdout.close()
                store.shutdown()
                store.server_close()
            records = [json.loads(line) for line in jobs.read_text(encoding='utf-8').splitlines()]
            self.assertEqual([(r['writer'], r['operation'], r.get('refused'), r.get('status')) for r in records],
                             [('hours-loader', None, 'peer_not_permitted', None),
                              ('rota-loader', None, 'peer_not_permitted', None),
                              ('catalog-loader', 'put', None, 'ok'), ('notes-loader', 'put', None, 'ok')])
            for record in records[:2]:
                self.assertEqual((record['peer_uid'], record['peer_gid']), (uid, gid))
                self.assertEqual(record['request_sha256'], hashlib.sha256(b'').hexdigest())
                self.assertLessEqual(record['started'], record['ended'])

    def test_a_writer_with_a_wrong_uid_or_gid_is_a_configuration_error(self):
        service = load_service()
        ConfigError, load_config = service.ConfigError, service.load_config
        with tempfile.TemporaryDirectory(prefix='aavanam-config-') as folder:
            path = pathlib.Path(folder) / 'writers.json'
            for entry in ({'collections': ['a'], 'uid': True}, {'collections': ['a'], 'uid': -1},
                          {'collections': ['a'], 'gid': 1 << 32}, {'collections': ['a'], 'uid': '1001'},
                          {'collections': ['a'], 'user': 1001}, {'uid': 1001}, {'collections': 'a', 'uid': 1},
                          {'collections': ['a'], 'rate': -1}, {'collections': ['a'], 'rate': True},
                          {'collections': ['a'], 'rate': 1.5}, {'collections': ['a'], 'rate': 1_000_001}):
                path.write_text(json.dumps({'writers': {'catalog-loader': entry}}), encoding='utf-8')
                with self.assertRaises(ConfigError, msg=entry):
                    load_config(path)
            path.write_text(json.dumps({'writers': {'catalog-loader': {'collections': ['a'], 'gid': 0}}}))
            self.assertEqual(load_config(path)['catalog-loader'].gid, 0)

    def test_the_operations_of_a_writer(self):
        service = load_service()
        ConfigError, load_config = service.ConfigError, service.load_config
        default = {'put', 'create_snapshot', 'create_candidate', 'publish'}
        with tempfile.TemporaryDirectory(prefix='aavanam-config-') as folder:
            path = pathlib.Path(folder) / 'writers.json'
            for operations in ('import', ['gc_collect'], ['remove'], ['import', 'import'], [None], {'import': 1}):
                path.write_text(json.dumps({'writers': {'w': {'collections': ['a'], 'operations': operations}}}))
                with self.assertRaises(ConfigError, msg=operations):
                    load_config(path)
            path.write_text(json.dumps({'writers': {'a': ['a'], 'b': {'collections': ['b']},
                                                    'c': {'collections': ['c'], 'operations': []},
                                                    'd': {'collections': ['d'], 'operations': [
                                                        'import', 'build_inputs', 'put']}}}))
            writers = load_config(path)
            self.assertEqual([set(writers[w].operations) for w in 'abcd'],
                             [default, default, set(), {'import', 'build_inputs', 'put'}])


class LimitTest(unittest.TestCase):
    """The rate limit and the job file, in front of a test write socket."""

    def setUp(self):
        self.folder = tempfile.TemporaryDirectory(prefix='aavanam-limit-')
        self.root = pathlib.Path(self.folder.name)
        (self.root / 'writers').mkdir()
        self.jobs = self.root / 'jobs.jsonl'
        self.store = SlowStore(str(self.root / 'write.sock'), delay=0)
        threading.Thread(target=self.store.serve_forever, daemon=True).start()
        self.service = None

    def tearDown(self):
        if self.service is not None and self.service.poll() is None:
            self.service.kill()
            self.service.wait()
        if self.service is not None:
            self.service.stdout.close()
        self.store.shutdown()
        self.store.server_close()
        self.folder.cleanup()

    def start(self, writers: dict, *args: str) -> dict[str, str]:
        config = self.root / 'writers.json'
        config.write_text(json.dumps({'writers': writers}), encoding='utf-8')
        self.service = subprocess.Popen(
            [sys.executable, '-B', str(EXAMPLE / 'service.py'), '--config', str(config), '--store-socket',
             str(self.root / 'write.sock'), '--socket-dir', str(self.root / 'writers'), '--jobs', str(self.jobs),
             *args], stdout=subprocess.PIPE, text=True)
        return json.loads(self.service.stdout.readline())['sockets']

    def stop(self) -> list[dict]:
        self.service.send_signal(signal.SIGTERM)
        self.assertEqual(self.service.wait(timeout=30), 0)
        return [json.loads(line) for line in self.jobs.read_text(encoding='utf-8').splitlines()]

    def test_a_writer_over_its_rate_is_refused_with_no_record(self):
        sockets = self.start({'catalog-loader': {'collections': ['sample-catalog'], 'rate': 5},
                              'hours-loader': ['sample-hours']}, '--rate', '0')
        began = time.monotonic()
        replies = [post(sockets['catalog-loader'], 'put', {'descriptors': []}) for _ in range(20)]
        elapsed = time.monotonic() - began
        permitted = [out for status, out in replies if status == 200]
        refused = [out for status, out in replies if status != 200]
        self.assertTrue(5 <= len(permitted) <= 6 + 5 * elapsed, (len(permitted), elapsed))
        self.assertEqual({(status, out['refused'], out['writer']) for status, out in replies if status != 200},
                         {(429, 'rate_limited', 'catalog-loader')})
        self.assertTrue(all(post(sockets['hours-loader'], 'put', {'descriptors': []})[0] == 200
                            for _ in range(20)))  # --rate 0: no limit
        time.sleep(1.2)
        self.assertEqual(post(sockets['catalog-loader'], 'put', {'descriptors': []})[0], 200)
        records = self.stop()
        catalog = [r for r in records if r['writer'] == 'catalog-loader']
        self.assertEqual(len(catalog), len(permitted) + 1)  # a refusal over the rate has no record
        self.assertEqual(sum(r.get('rate_limited', 0) for r in catalog), len(refused))
        # Each record counts the refusals since the record before it. On a slow machine, the writer gets new calls
        # during the loop, so more than one record can have a count.
        counts = [0]
        for status, _ in replies:
            if status == 200:
                counts.append(0)
            else:
                counts[-1] += 1
        self.assertEqual([r.get('rate_limited', 0) for r in catalog], counts)
        self.assertEqual(len([r for r in records if r['writer'] == 'hours-loader']), 20)

    def test_a_refusal_over_the_rate_reaches_a_client_that_sends_its_body_late(self):
        sockets = self.start({'catalog-loader': {'collections': ['sample-catalog'], 'rate': 1}}, '--idle-timeout', '2')
        body = b'{"descriptors": []}'

        def late(length: int) -> http.client.HTTPConnection:
            """Use the calls of the writer, then send only the head of a call and wait for its refusal."""
            for _ in range(20):
                if post(sockets['catalog-loader'], 'put', {'descriptors': []})[0] == 429:
                    break
            connection = load_service().UnixHTTPConnection(sockets['catalog-loader'], timeout=10)
            self.addCleanup(connection.close)
            connection.putrequest('POST', '/v1/op/put')
            connection.putheader('Content-Length', str(length))
            connection.endheaders()
            self.assertTrue(select.select([connection.sock], [], [], 10)[0])  # the refusal does not wait for the body
            time.sleep(0.3)  # a service that closes at once has closed the connection now
            return connection

        connection = late(len(body))
        connection.send(body)
        head, reply = read_reply(connection.sock)
        self.assertTrue(head.startswith(b'HTTP/1.1 429'), head)
        self.assertEqual(json.loads(reply)['refused'], 'rate_limited')
        self.assertEqual(closed_read(connection.sock), b'')
        connection = late(len(body))  # the body does not come: the service waits at most the idle timeout
        began = time.monotonic()
        self.assertTrue(read_reply(connection.sock)[0].startswith(b'HTTP/1.1 429'))
        self.assertEqual(closed_read(connection.sock), b'')
        self.assertLess(time.monotonic() - began, 8)
        connection = late(load_service().MAX_BODY + 1)  # the service does not read a body over its limit
        with self.assertRaises(BrokenPipeError):
            connection.send(body)
        self.assertTrue(read_reply(connection.sock)[0].startswith(b'HTTP/1.1 429'))
        self.assertTrue(all(r['status'] == 'ok' for r in self.stop()))  # no refusal has a record

    def test_a_refusal_before_the_body_reaches_a_client_that_sends_its_body_late(self):
        sockets = self.start({'catalog-loader': ['sample-catalog']}, '--idle-timeout', '2')
        body = b'{"descriptors": []}'
        exact, over = str(len(body)), str(load_service().MAX_BODY + 1)
        cases = [  # the method, the path, the headers, the status, the reason, and true if the service drops the body
            ('POST', '/bad', {'Content-Length': exact}, 404, 'unknown_path', True),
            ('GET', '/v1/op/put', {'Content-Length': exact}, 405, 'method_not_allowed', True),
            ('POST', '/v1/op/put', {'Content-Length': exact, 'Transfer-Encoding': 'chunked'}, 411,
             'length_required', True),
            ('POST', '/v1/op/put', {'Transfer-Encoding': 'chunked'}, 411, 'length_required', False),
            ('POST', '/v1/op/put', {'Content-Length': over}, 413, 'body_too_large', False)]
        for method, path, headers, status, reason, drops in cases:
            with self.subTest(reason=reason, headers=headers):
                connection = load_service().UnixHTTPConnection(sockets['catalog-loader'], timeout=10)
                self.addCleanup(connection.close)
                connection.putrequest(method, path)
                for name, value in headers.items():
                    connection.putheader(name, value)
                connection.endheaders()
                self.assertTrue(select.select([connection.sock], [], [], 10)[0])  # the refusal does not wait
                time.sleep(0.3)  # a service that closes at once has closed the connection now
                if drops:
                    connection.send(body)
                else:
                    with self.assertRaises(BrokenPipeError):
                        connection.send(body)
                head, reply = read_reply(connection.sock)
                self.assertTrue(head.startswith(b'HTTP/1.1 %d ' % status), head)
                self.assertEqual(json.loads(reply)['refused'], reason)
                self.assertEqual(closed_read(connection.sock), b'')
        with socket.socket(socket.AF_UNIX) as client:  # the service does not wait for a second body after a full body
            client.settimeout(10)
            client.connect(sockets['catalog-loader'])
            began = time.monotonic()
            client.sendall(b'POST /v1/op/put HTTP/1.1\r\nHost: s\r\nConnection: close\r\nContent-Length: '
                           + exact.encode() + b'\r\n\r\n' + body)
            self.assertTrue(read_reply(client)[0].startswith(b'HTTP/1.1 200 '))
            self.assertEqual(closed_read(client), b'')
            self.assertLess(time.monotonic() - began, 1.5)
        self.assertEqual([r.get('refused', r.get('status')) for r in self.stop()],
                         [case[4] for case in cases] + ['ok'])  # one record for each call

    def test_the_body_of_a_refused_call_does_not_run_as_a_request(self):
        sockets = self.start({'catalog-loader': ['sample-catalog']}, '--idle-timeout', '1')
        inner = b'{"descriptors": []}'
        body = b'POST /v1/op/put HTTP/1.1\r\nHost: s\r\nContent-Length: %d\r\n\r\n' % len(inner) + inner
        exact = b'Content-Length: %d' % len(body)
        chunked = b'Transfer-Encoding: chunked'
        over = b'Content-Length: %d' % (load_service().MAX_BODY + 1)
        late = b'Content-Length: %d' % (len(body) + 1)
        cases = [  # the request line, the header of the body, the status and the reason
            (b'POST /bad', exact, 404, 'unknown_path'),
            (b'POST /v1/op/put', b'X-Length: none', 411, 'length_required'),
            (b'POST /v1/op/put', b'Content-Length: -1', 411, 'length_required'),
            (b'POST /v1/op/put', chunked, 411, 'length_required'),
            (b'POST /v1/op/put', exact + b'\r\n' + chunked, 411, 'length_required'),
            (b'POST /v1/op/put', over, 413, 'body_too_large'),
            (b'GET /v1/op/put', exact, 405, 'method_not_allowed'),
            (b'POST /v1/op/put', late, 408, 'request_timeout')]
        for line, header, status, reason in cases:
            with self.subTest(line=line, header=header), socket.socket(socket.AF_UNIX) as client:
                client.settimeout(10)
                client.connect(sockets['catalog-loader'])
                client.sendall(line + b' HTTP/1.1\r\nHost: s\r\n' + header + b'\r\n\r\n' + body)
                head, reply = read_reply(client)
                self.assertTrue(head.startswith(b'HTTP/1.1 %d ' % status), head)
                self.assertEqual(json.loads(reply)['refused'], reason)
                self.assertEqual(closed_read(client, 4096), b'')  # no second response
                self.assertIn(b'\r\nConnection: close', head)
        with socket.socket(socket.AF_UNIX) as client:  # a call with a full body keeps its connection
            client.settimeout(10)
            client.connect(sockets['catalog-loader'])
            for _ in range(2):
                client.sendall(body)
                head, _ = read_reply(client)
                self.assertTrue(head.startswith(b'HTTP/1.1 200 '), head)
                self.assertNotIn(b'Connection: close', head)
        records = self.stop()
        self.assertEqual([r.get('refused', r.get('status')) for r in records],
                         [reason for *_, reason in cases] + ['ok', 'ok'])  # one record for each call

    def test_a_partial_last_line_is_ignored_at_start(self):
        snapshot = 'sha256:' + '1' * 64
        complete = {'job': 'a' * 32, 'writer': 'catalog-loader', 'operation': 'create_snapshot',
                    'collection': 'sample-catalog', 'status': 'ok', 'refs': [snapshot],
                    'request_sha256': '0' * 64, 'started': '2026-01-01T00:00:00.000Z',
                    'ended': '2026-01-01T00:00:00.000Z'}
        partial = b'{"job":"' + b'b' * 32 + b'","writer":"catal'
        self.jobs.write_bytes(json.dumps(complete).encode() + b'\n' + partial)
        sockets = self.start({'catalog-loader': ['sample-catalog'], 'hours-loader': ['sample-hours']})
        request = {'snapshot': snapshot, 'policy': 'sample/policy/v1', 'expected_head': None}
        self.assertEqual(post(sockets['catalog-loader'], 'create_candidate', request)[0], 200)
        status, out = post(sockets['hours-loader'], 'create_candidate', request)
        self.assertEqual((status, out['refused'], out['collection']),
                         (403, 'collection_not_permitted', 'sample-catalog'))  # the complete record was read
        records = self.stop()
        self.assertEqual(records[0], complete)
        self.assertEqual((records[1]['writer'], records[1]['status'], records[1]['request_sha256'],
                          records[1]['partial_bytes']),
                         (None, 'partial_line_ignored', hashlib.sha256(partial).hexdigest(), len(partial)))
        self.assertEqual([(r['writer'], r['operation']) for r in records[2:]],
                         [('catalog-loader', 'create_candidate'), ('hours-loader', 'create_candidate')])
        self.service.stdout.close()
        self.start({'catalog-loader': ['sample-catalog'], 'hours-loader': ['sample-hours']})
        self.assertEqual(self.stop(), records)  # a second start reads the file with no change

    def test_a_last_line_with_no_newline_is_kept(self):
        complete = {'job': 'a' * 32, 'writer': 'catalog-loader', 'operation': 'put', 'collection': None,
                    'status': 'ok', 'refs': [], 'request_sha256': '0' * 64, 'started': '2026-01-01T00:00:00.000Z',
                    'ended': '2026-01-01T00:00:00.000Z'}
        self.jobs.write_bytes(json.dumps(complete).encode())
        sockets = self.start({'catalog-loader': ['sample-catalog']})
        self.assertEqual(post(sockets['catalog-loader'], 'put', {'descriptors': []})[0], 200)
        records = self.stop()
        self.assertEqual(records[0], complete)
        self.assertEqual([(r['writer'], r['status']) for r in records[1:]], [('catalog-loader', 'ok')])


class StopTest(unittest.TestCase):
    """The service runs in front of a test write socket, with no store driver."""

    def test_a_truncated_store_response_gives_one_record_for_each_call(self):
        with tempfile.TemporaryDirectory(prefix='aavanam-cut-') as folder:
            root = pathlib.Path(folder)
            (root / 'writers').mkdir()
            store = SlowStore(str(root / 'write.sock'), delay=0, truncate=True)
            threading.Thread(target=store.serve_forever, daemon=True).start()
            jobs = root / 'jobs.jsonl'
            service = subprocess.Popen(
                [sys.executable, '-B', str(EXAMPLE / 'service.py'), '--config', str(EXAMPLE / 'writers.json'),
                 '--store-socket', str(root / 'write.sock'), '--socket-dir', str(root / 'writers'), '--jobs', str(jobs)],
                stdout=subprocess.PIPE, text=True)
            try:
                ready = json.loads(service.stdout.readline())
                descriptor = json.dumps({'descriptor_profile': 'aavanam/base/v1', 'kind': 'binding-set'})
                # a put with no descriptor needs no removal records; a put with a descriptor reads them first
                for request, reason in (({'descriptors': []}, 'store_unavailable'),
                                        ({'descriptors': [descriptor]}, 'removals_unavailable')):
                    connection = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
                    connection.settimeout(10)
                    connection.connect(ready['sockets']['catalog-loader'])
                    body = json.dumps(request).encode()
                    connection.sendall(b'POST /v1/op/put HTTP/1.1\r\nContent-Length: %d\r\n\r\n' % len(body) + body)
                    head, body = read_reply(connection)
                    connection.close()
                    self.assertTrue(head.startswith(b'HTTP/1.1 502'), head)
                    self.assertEqual(json.loads(body)['refused'], reason)
                service.send_signal(signal.SIGTERM)
                self.assertEqual(service.wait(timeout=30), 0)
            finally:
                if service.poll() is None:
                    service.kill()
                service.stdout.close()
                store.shutdown()
                store.server_close()
            records = [json.loads(line) for line in jobs.read_text(encoding='utf-8').splitlines()]
            self.assertEqual([(r['writer'], r['operation'], r['refused']) for r in records],
                             [('catalog-loader', 'put', 'store_unavailable'),
                              ('catalog-loader', 'put', 'removals_unavailable')])

    def test_a_stop_immediately_after_the_ready_line_is_clean(self):
        # The process sends the signal to itself when the ready line is out, so no later statement of main ran.
        code = """
import signal, sys
sys.path.insert(0, sys.argv.pop(1))
number = int(sys.argv.pop(1))
import service
def ready(*args, **options):
    print(*args, **options)
    signal.raise_signal(number)
service.print = ready
sys.exit(service.main())
"""
        for number in (signal.SIGINT, signal.SIGTERM):
            with self.subTest(number), tempfile.TemporaryDirectory(prefix='aavanam-ready-') as folder:
                root = pathlib.Path(folder)
                (root / 'writers').mkdir()
                done = subprocess.run(
                    [sys.executable, '-B', '-c', code, str(EXAMPLE), str(int(number)), '--config',
                     str(EXAMPLE / 'writers.json'), '--store-socket', str(root / 'write.sock'), '--socket-dir',
                     str(root / 'writers'), '--jobs', str(root / 'jobs.jsonl')],
                    capture_output=True, text=True, timeout=30)
                self.assertEqual((done.returncode, done.stderr), (0, ''))
                self.assertTrue(json.loads(done.stdout)['ready'])
                self.assertEqual(list((root / 'writers').iterdir()), [])  # the service removed its sockets

    def test_a_stop_waits_for_the_record_of_an_active_call(self):
        with tempfile.TemporaryDirectory(prefix='aavanam-stop-') as folder:
            root = pathlib.Path(folder)
            (root / 'writers').mkdir()
            store = SlowStore(str(root / 'write.sock'), delay=1.0)
            threading.Thread(target=store.serve_forever, daemon=True).start()
            jobs = root / 'jobs.jsonl'
            service = subprocess.Popen(
                [sys.executable, '-B', str(EXAMPLE / 'service.py'), '--config', str(EXAMPLE / 'writers.json'),
                 '--store-socket', str(root / 'write.sock'), '--socket-dir', str(root / 'writers'), '--jobs', str(jobs)],
                stdout=subprocess.PIPE, text=True)
            try:
                ready = json.loads(service.stdout.readline())
                connection = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
                connection.settimeout(10)
                connection.connect(ready['sockets']['catalog-loader'])
                body = b'{"descriptors": []}'
                connection.sendall(b'POST /v1/op/put HTTP/1.1\r\nContent-Length: %d\r\n\r\n' % len(body) + body)
                time.sleep(0.3)  # the service waits for the store
                service.send_signal(signal.SIGTERM)
                self.assertEqual(service.wait(timeout=30), 0)
                self.assertTrue(read_reply(connection)[0].startswith(b'HTTP/1.1 200'))
                connection.close()
            finally:
                if service.poll() is None:
                    service.kill()
                service.stdout.close()
                store.shutdown()
                store.server_close()
            [record] = [json.loads(line) for line in jobs.read_text(encoding='utf-8').splitlines()]
            self.assertEqual((record['writer'], record['operation'], record['status']), ('catalog-loader', 'put', 'ok'))


@unittest.skipUnless(CAN_RUN, 'set AAVANAM_CONFORM_BIN or AAVANAM_WRITE_EXAMPLE=1 to run the write service example')
class ReadmeTest(unittest.TestCase):
    def test_the_readme_gives_the_output_of_the_example(self):
        readme = (EXAMPLE / 'README.md').read_text(encoding='utf-8')
        expected = re.search(r'Output:\n\n```text\n(.*?)```', readme, re.S).group(1)
        run = subprocess.run([sys.executable, '-B', str(EXAMPLE / 'run.py')], capture_output=True, text=True, timeout=600)
        self.assertEqual(run.returncode, 0, run.stderr[-2000:])
        self.assertEqual(run.stdout, expected)


if __name__ == '__main__':
    unittest.main()
