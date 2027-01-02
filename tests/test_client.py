"""The clients of the write socket and of the read socket (aavanam.client, issues #284 and #335).

The server of most of these tests is a Unix socket in a thread. It gives planted bytes, or the results of the reference
store. tests/test_groundgate_seam.py runs the write client against aavanam-server. ReadServerTest runs the read client
against aavanam-server, if AAVANAM_SEAM_SERVER gives the server program. `make check-client-mem` and
`make check-client-pg` build the server.
"""
from __future__ import annotations

import contextlib
import io
import json
import os
import re
import socket
import subprocess
import tempfile
import threading
import time
import unittest
import uuid
from pathlib import Path
from unittest import mock

from support import BASE, ROOT, Store, candidate, payload, put_ref, receipt

from aavanam import client
from aavanam.client import OperationRefused, ReadClient, SocketRefused, TransportError, WriteClient

PUT = {'producer': 'example/run-writer', 'key': 'k1', 'data': 'YQ=='}
ENVELOPE = {'status': 'ok', 'reasons': [], 'operation': 'producer_put', 'operation_profile': 'aavanam/base/v1',
            'context': None, 'items': [{'status': 'ok', 'reasons': [], 'key': 'k1', 'size': 1}]}


def response(body: bytes, status: str = '200 OK', length: int | None = None) -> bytes:
    size = len(body) if length is None else length
    return f'HTTP/1.1 {status}\r\nContent-Type: application/json\r\nContent-Length: {size}\r\n\r\n'.encode() + body


def chunked(*chunks: bytes, end: bytes = b'0\r\n\r\n') -> bytes:
    return (b'HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n'
            + b''.join(b'%x\r\n%s\r\n' % (len(c), c) for c in chunks) + end)


class Server:
    """A Unix socket that reads one request from each connection and gives it to `answer(connection, path, body)`."""

    def __init__(self, path: str, answer):
        self.path, self.answer, self.requests, self.stopped = path, answer, [], threading.Event()
        self.listener = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.listener.bind(path)
        os.chmod(path, 0o600)
        self.listener.listen()
        self.listener.settimeout(0.02)  # a close does not stop an accept on each system
        self.connections = 0
        self.thread = threading.Thread(target=self.run, daemon=True)
        self.thread.start()

    def run(self) -> None:
        while not self.stopped.is_set():
            try:
                connection, _ = self.listener.accept()
            except TimeoutError:
                continue
            self.connections += 1
            connection.settimeout(10)
            with connection, contextlib.suppress(OSError), connection.makefile('rb') as received:
                line, length = received.readline(), 0
                while (header := received.readline()) not in (b'\r\n', b''):
                    if header.lower().startswith(b'content-length:'):
                        length = int(header.split(b':')[1])
                body = received.read(length)
                self.requests.append((line.split(b' ')[1].decode(), body))
                self.answer(connection, *self.requests[-1])

    def close(self) -> None:
        self.stopped.set()
        self.thread.join(15)
        self.listener.close()


class ClientCase(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory(prefix='aavanam-client-')
        self.addCleanup(folder.cleanup)
        self.folder = Path(folder.name)
        self.path = str(self.folder / 'write.sock')

    def serve(self, answer) -> Server:
        """Serve planted bytes, or a function."""
        server = Server(self.path, answer if callable(answer) else lambda connection, *_: connection.sendall(answer))
        self.addCleanup(server.close)
        return server

    def fault(self, sent: bool, message: str, **options) -> TransportError:
        with self.assertRaisesRegex(TransportError, message) as raised:
            WriteClient(self.path, **options).call('producer_put', PUT)
        self.assertIs(raised.exception.sent, sent)
        self.assertIn('can have the write' if sent else 'did not run', str(raised.exception))
        return raised.exception


class CallTest(ClientCase):
    def test_a_call_gives_the_envelope_of_the_server(self):  # NET-TRN-1, NET-TRN-3
        body = json.dumps(ENVELOPE).encode()
        for data in (response(body), chunked(body[:10], body[10:])):
            with self.subTest(data[:60]):
                server = self.serve(data)
                self.assertEqual(WriteClient(self.path).call('producer_put', PUT), ENVELOPE)
                self.assertEqual([(p, json.loads(b)) for p, b in server.requests], [('/v1/op/producer_put', PUT)])
                server.close()
                os.unlink(self.path)

    def test_a_status_that_is_not_ok_is_a_result(self):  # NET-TRN-3
        refused = {**ENVELOPE, 'status': 'incompatible', 'reasons': [{'code': 'producer_key_conflict'}], 'items': []}
        self.serve(response(json.dumps(refused).encode()))
        self.assertEqual(WriteClient(self.path).call('producer_put', PUT), refused)

    def test_the_numbers_have_the_values_of_the_reference_store(self):  # IDN-CAN-1
        text = json.dumps({**ENVELOPE, 'items': ['N']}).replace('"N"', '1e+21, 2.5, 7')
        self.serve(response(text.encode()))
        items = WriteClient(self.path).call('producer_put', PUT)['items']
        self.assertEqual([(i, type(i)) for i in items], [(10**21, int), (2.5, float), (7, int)])

    def test_an_operation_name_is_one_path_segment(self):  # NET-TRN-1
        name = 'a/b c\r\nX: é'
        server = self.serve(response(json.dumps({**ENVELOPE, 'operation': name}).encode()))
        self.assertEqual(WriteClient(self.path).call(name, {})['operation'], name)
        self.assertEqual(server.requests, [('/v1/op/a%2Fb%20c%0D%0AX%3A%20%C3%A9', b'{}')])

    def test_a_call_with_no_json_form_does_not_connect(self):
        server = self.serve(b'')
        for operation, request in ((None, {}), ('\ud800', {}), ('put', {'a': b'x'}), ('put', {'a': float('nan')})):
            with self.subTest((operation, request)), self.assertRaisesRegex(ValueError, 'no JSON form'):
                WriteClient(self.path).call(operation, request)
        self.assertEqual(server.connections, 0)

    def test_the_limits_are_more_than_zero(self):
        for options in ({'timeout': 0}, {'timeout': -1}, {'timeout': float('inf')}, {'timeout': float('nan')},
                        {'max_response_bytes': 0}):
            with self.subTest(options), self.assertRaises(ValueError):
                WriteClient(self.path, **options)


class FaultTest(ClientCase):
    """Each fault gives TransportError. The client sends a request at most one time."""

    def test_no_socket(self):
        self.fault(False, 'No such file')

    def test_a_socket_with_no_listener(self):
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as stale:
            stale.bind(self.path)
        os.chmod(self.path, 0o600)
        self.fault(False, 'refused')

    def test_a_response_that_is_not_the_result_of_the_call(self):
        body = json.dumps(ENVELOPE).encode()
        wrong = {name: json.dumps(value).encode() for name, value in {
            'a list': [ENVELOPE], 'a different operation': {**ENVELOPE, 'operation': 'producer_get'},
            'no status': {k: v for k, v in ENVELOPE.items() if k != 'status'},
            'no reasons': {k: v for k, v in ENVELOPE.items() if k != 'reasons'},
            'no profile': {k: v for k, v in ENVELOPE.items() if k != 'operation_profile'},
            'no context': {k: v for k, v in ENVELOPE.items() if k != 'context'}}.items()}
        cases = {
            'a close with no response': (b'', 'closed connection'),
            'a close in the head': (b'HTTP/1.1 200 OK\r\nContent-Le', 'no result'),
            'a close in the body': (response(body, length=len(body) + 1), 'before the end'),
            'a complete envelope, then a close': (response(body, length=len(body) + 100), 'before the end'),
            'a close in the chunks': (chunked(body, end=b''), 'no result'),
            'a close in one chunk': (chunked(body)[:-20], 'no result'),
            'not HTTP': (body + b'\r\n', 'no result'),
            'not JSON': (response(b'ok'), 'not JSON'),
            'an empty body': (response(b''), 'not JSON'),
            'not UTF-8': (response(body.replace(b'k1', b'\xff')), 'not JSON'),
            'a constant that is not JSON': (response(body.replace(b'"size": 1', b'"size": NaN')), 'not JSON'),
            'HTTP 413': (response(b'Request Entity Too Large', '413 Request Entity Too Large'), 'HTTP status is 413'),
            'HTTP 500 with an envelope': (response(body, '500 Internal Server Error'), 'HTTP status is 500'),
            **{name: (response(data), 'not the envelope') for name, data in wrong.items()},
        }
        for name, (data, message) in cases.items():
            with self.subTest(name):
                server = self.serve(data)
                self.fault(True, message)
                server.close()
                self.assertEqual((server.connections, len(server.requests)), (1, 1))  # no second request
                os.unlink(self.path)

    def test_a_response_at_the_size_limit_passes_and_a_larger_one_is_a_fault(self):
        body = json.dumps(ENVELOPE).encode()
        for data in (response(body), chunked(body[:50], body[50:])):
            with self.subTest(data[:60]):
                server = self.serve(data)
                self.assertEqual(WriteClient(self.path, max_response_bytes=len(body)).call('producer_put', PUT), ENVELOPE)
                self.fault(True, 'larger than', max_response_bytes=len(body) - 1)
                server.close()
                os.unlink(self.path)

    def test_a_declared_size_above_the_limit_is_a_fault_before_the_read_of_the_body(self):
        self.serve(response(b'', length=1 << 50))
        self.fault(True, 'larger than')

    def test_the_time_limit_applies_to_the_full_call(self):
        """The server sends one byte at a time. Each read is fast, but the call is not."""
        data = response(json.dumps(ENVELOPE).encode())
        for name, fast in {'the head': 0, 'the body': data.index(b'\r\n\r\n') + 4}.items():
            def answer(connection, *_, fast=fast):
                connection.sendall(data[:fast])
                for n in range(fast, len(data)):
                    connection.sendall(data[n:n + 1])
                    time.sleep(0.05)
            with self.subTest(name):
                server = self.serve(answer)
                start = time.monotonic()
                error = self.fault(True, 'did not end|timed out', timeout=0.4)
                self.assertLess(time.monotonic() - start, 4)  # the full response takes more than 8 seconds
                self.assertIsInstance(error.__cause__, TimeoutError)
                server.close()
                os.unlink(self.path)

    def test_the_time_limit_applies_to_a_server_that_does_not_read(self):
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as listener:
            listener.bind(self.path)
            os.chmod(self.path, 0o600)
            listener.listen()
            with self.assertRaises(TransportError) as raised:
                WriteClient(self.path, timeout=0.3).call('producer_put', {**PUT, 'data': 'A' * (8 << 20)})
        self.assertTrue(raised.exception.sent)
        self.assertIsInstance(raised.exception.__cause__, TimeoutError)


class RefusalTest(ClientCase):
    """The checks of the path are those of the server. Each refusal occurs before the connect."""

    def setUp(self):
        super().setUp()
        self.base = self.folder / 'base'
        self.base.mkdir(mode=0o700)
        self.store = self.base / 'store'
        self.store.mkdir(mode=0o700)
        self.path = str(self.store / 'write.sock')
        self.server = self.serve(response(json.dumps(ENVELOPE).encode()))

    def accepted(self, path) -> None:
        before = self.server.connections
        self.assertEqual(WriteClient(path).call('producer_put', PUT), ENVELOPE)
        self.assertEqual(self.server.connections, before + 1)

    def refused(self, message: str, path=None) -> None:
        before = self.server.connections
        with self.assertRaisesRegex(SocketRefused, message) as raised, \
                mock.patch.object(client.socket, 'socket', side_effect=AssertionError('a connect')):
            WriteClient(path or self.path).call('producer_put', PUT)
        self.assertIs(raised.exception.sent, False)
        self.assertEqual(self.server.connections, before)

    def test_the_path_is_an_absolute_file_path(self):
        for path in ('write.sock', '', '\0abstract', self.path + '\0'):
            with self.subTest(path):
                self.refused('absolute file path', path or os.path.relpath(self.path))
        self.accepted(Path(self.path))

    def test_the_mode_of_the_socket(self):
        for mode in (0o660, 0o606, 0o700, 0o400, 0o666):
            with self.subTest(oct(mode)):
                os.chmod(self.path, mode)
                self.refused('mode 0600')
        os.chmod(self.path, 0o600)
        self.accepted(self.path)

    def test_the_path_names_a_socket_and_not_a_link_or_a_file(self):
        (self.store / 'file').touch(mode=0o600)
        (self.store / 'link').symlink_to(self.path)
        for name in ('file', 'link', ''):
            with self.subTest(name):
                self.refused('not a socket', f'{self.store}/{name}')

    def test_the_mode_of_the_socket_folder(self):
        for mode in (0o720, 0o702, 0o1777):  # the sticky bit does not permit a shared socket folder
            with self.subTest(oct(mode)):
                self.store.chmod(mode)
                self.refused('write permission')
        self.store.chmod(0o755)
        self.accepted(self.path)

    def test_the_mode_of_a_folder_above(self):
        for mode in (0o720, 0o702):
            with self.subTest(oct(mode)):
                self.base.chmod(mode)
                self.refused('no sticky bit')
        self.base.chmod(0o1777)
        self.accepted(self.path)

    def test_a_link_in_the_path_is_followed(self):
        """A check of the clean path does not see the folder of the link target."""
        shared = self.folder / 'shared'
        (shared / 'inner').mkdir(parents=True)
        (shared / 'store').symlink_to(self.store)
        (self.folder / 'link').symlink_to(shared / 'inner')
        path = f'{self.folder}/link/../store/write.sock'
        self.accepted(path)
        shared.chmod(0o777)
        self.refused('no sticky bit', path)

    def test_a_relative_link_is_followed(self):
        (self.folder / 'link').symlink_to('base/./store')
        self.accepted(f'{self.folder}/link/write.sock')

    def test_a_loop_of_links_is_refused(self):
        (self.folder / 'loop').symlink_to('loop')
        self.refused('symbolic links', f'{self.folder}/loop/write.sock')

    def test_the_owner_of_each_name(self):
        """A test cannot make a file of a different user, so it changes the owner that lstat gives."""
        real, uid = os.lstat, os.geteuid()

        def owned(name: str, owner: int):
            target = real(self.folder / name)

            def lstat(path):
                info = real(path)
                fields = list(info)
                if os.path.samestat(info, target):
                    fields[4] = owner
                return os.stat_result(fields)
            return mock.patch.object(client.os, 'lstat', lstat)
        for name, message in (('base', 'root or the user'), ('base/store', 'root or the user'),
                              ('base/store/write.sock', 'own the socket')):
            with self.subTest(name), owned(name, uid + 1):
                self.refused(message)
        with owned('base', 0):  # the root can own a folder above
            self.accepted(self.path)
        if uid != 0:
            with owned('base/store', 0):
                self.refused('own the folder')
            with owned('base/store/write.sock', 0):
                self.refused('own the socket')


GET = {'context': 'ctx:1', 'refs': ['sha256:' + 'a' * 64]}
RESULT = {**ENVELOPE, 'operation': 'get', 'context': 'ctx:1', 'items': [{'status': 'ok', 'reasons': [], 'ref': GET['refs'][0]}]}


def binding() -> tuple[set[str], set[str]]:
    """The operation names of the table of document 03, and those of NET-SCP-1, from the contracts."""
    table = (ROOT / 'docs/contracts/03-statuses-and-reasons.md').read_text(encoding='utf-8').split('The operation table:')[1]
    known = set(re.findall(r'^\| `(\w+)` \| \d\d \|', table, re.M))
    clause = re.search(r'^\*\*NET-SCP-1\.\*\* .*$', (ROOT / 'docs/contracts/22-network-read-binding.md').read_text(encoding='utf-8'),
                       re.M).group()
    return known, set(re.findall(r'`(\w+)`', clause)) & known


class ReadClientTest(ClientCase):
    def test_a_call_gives_the_envelope_of_the_server(self):  # NET-TRN-1, NET-TRN-3
        server = self.serve(response(json.dumps(RESULT).encode()))
        self.assertEqual(ReadClient(self.path).call('get', GET), RESULT)
        self.assertEqual([(p, json.loads(b)) for p, b in server.requests], [('/v1/op/get', GET)])

    def test_a_write_operation_is_refused_before_the_connect(self):  # NET-SCP-3
        server = self.serve(response(json.dumps(RESULT).encode()))
        known, reads = binding()
        reserved = {'semantic_search', 'workspace_open', 'workspace_append', 'workspace_read', 'lease_acquire', 'lease_release',
                    'open_cross_catalog_context', 'query_build_inputs', 'declare_signed_collection', 'rotate_key_set',
                    'publish_signed', 'rotate_root', 'mark_compromise'}
        self.assertTrue(reserved < known and len(reads) >= 20)
        self.assertEqual(client.NOT_IN_READ_BINDING, known - reads - reserved)
        with mock.patch.object(client.socket, 'socket', side_effect=AssertionError('a connect')):
            for name in sorted(client.NOT_IN_READ_BINDING):
                with self.subTest(name), self.assertRaisesRegex(OperationRefused, 'did not run') as raised:
                    ReadClient(self.path).call(name, {})
                self.assertIs(raised.exception.sent, False)
        self.assertEqual(server.connections, 0)
        ReadClient(self.path).call('get', GET)  # the pair: the same client with an operation of the binding
        self.assertEqual(server.connections, 1)

    def test_an_operation_that_the_client_does_not_know_goes_to_the_server(self):  # NET-SCP-2, NET-CMP-2
        later = {**RESULT, 'operation': 'a_later_read', 'status': 'unsupported', 'reasons': [{'code': 'unsupported_operation'}]}
        self.serve(response(json.dumps(later).encode()))
        self.assertEqual(ReadClient(self.path).call('a_later_read', {}), later)

    def test_a_socket_of_a_different_mode_is_refused(self):
        self.serve(response(json.dumps(RESULT).encode()))
        os.chmod(self.path, 0o660)
        with self.assertRaisesRegex(SocketRefused, 'mode 0600'):
            ReadClient(self.path).call('get', GET)

    def test_a_response_that_is_not_the_result_of_the_call(self):
        body = json.dumps(RESULT).encode()
        for name, data, options in (
                ('a close with no response', b'', {}), ('a close in the body', response(body, length=len(body) + 1), {}),
                ('HTTP 404', response(b'Not Found', '404 Not Found'), {}),
                ('a different operation', response(json.dumps(ENVELOPE).encode()), {}),
                ('a large response', response(body), {'max_response_bytes': len(body) - 1})):
            with self.subTest(name):
                server = self.serve(data)
                with self.assertRaisesRegex(TransportError, 'can have run. It changes no content') as raised:
                    ReadClient(self.path, **options).call('get', GET)
                self.assertIs(raised.exception.sent, True)
                server.close()
                os.unlink(self.path)


SERVER = os.environ.get('AAVANAM_SEAM_SERVER')


@unittest.skipUnless(SERVER, 'set AAVANAM_SEAM_SERVER to run the read client on aavanam-server')
class ReadServerTest(unittest.TestCase):
    """Each operation of the binding through ReadClient on aavanam-server (NET-SCP-1). The write client writes the content.
    Each run has a new collection name."""

    def start(self, storage: str, dsn: str | None = None) -> tuple[ReadClient, WriteClient]:
        folder = tempfile.TemporaryDirectory(prefix='aavanam-read-')
        self.addCleanup(folder.cleanup)
        env = {k: v for k, v in os.environ.items() if k != 'AAVANAM_PG_DSN'}
        paths = [os.path.join(folder.name, name) for name in ('read.sock', 'write.sock')]
        process = subprocess.Popen(
            [SERVER, '--storage', storage, '--read-socket', paths[0], '--write-socket', paths[1]],
            env=env if dsn is None else {**env, 'AAVANAM_PG_DSN': dsn}, stderr=subprocess.PIPE, text=True)
        self.addCleanup(process.stderr.close)
        self.addCleanup(process.wait, 30)
        self.addCleanup(process.terminate)
        lines = []
        for line in process.stderr:
            lines.append(line)
            if 'the read listener is on' in line:
                return ReadClient(paths[0]), WriteClient(paths[1])
        self.fail('aavanam-server did not start: ' + ''.join(lines))

    def check_each_operation(self, reader: ReadClient, writer: WriteClient) -> None:
        name = f'catalog-{uuid.uuid4().hex}'
        obj, data = payload(f'Opening hours of {name}\n')
        page = put_ref(writer, {'descriptor_profile': BASE, 'kind': 'artifact', 'artifact_type': 'sample/page/v1',
                                'logical_id': f'page:{name}', 'payload': obj}, data)
        obj_schema, schema_data = payload('{"fields": ["day", "opens"]}')
        schema = put_ref(writer, {'descriptor_profile': BASE, 'kind': 'schema', 'schema_profile': 'sample/schema/v1',
                                  'payload': obj_schema}, schema_data)
        obj_table, table_data = payload('{"columns": ["day", "opens"], "key": ["day"], "rows": [["monday", 9], ["friday", 10]]}')
        table = put_ref(writer, {'descriptor_profile': BASE, 'kind': 'data-resource', 'data_profile': 'aavanam/table/v1',
                                 'schema': schema, 'payload': obj_table}, table_data)
        bindings = put_ref(writer, {'descriptor_profile': BASE, 'kind': 'binding-set', 'bindings': {'hours': table, 'page': page}})
        unit = put_ref(writer, {'descriptor_profile': BASE, 'kind': 'knowledge-unit', 'logical_id': f'unit:{name}',
                                'binding_set': bindings})
        made = writer.call('create_snapshot', {'collection': name, 'logical_id': f'snapshot:{name}', 'units': [unit]})
        self.assertEqual(made['status'], 'ok', made)
        snap = made['items'][0]['ref']
        opened = reader.call('open_context', {'roots': [snap]})
        self.assertEqual(opened['status'], 'ok', opened)
        context = opened['context']
        in_context = {'context': context}
        locked = writer.call('build_inputs', {**in_context, 'inputs': [unit], 'consumer': 'sample/emitter/v1',
                                              'completeness': 'sample/declared/v1'})
        self.assertEqual(locked['status'], 'ok', locked)
        calls = {
            'get': {**in_context, 'refs': [unit]}, 'read': {**in_context, 'ref': page},
            'read_many': {**in_context, 'refs': [page, unit]},
            'list_items': {**in_context, 'kinds': ['artifact']}, 'search_text': {**in_context, 'query': 'opening hours'},
            'search': {**in_context, 'query': 'hours'}, 'context_bundle': {**in_context, 'roots': [unit]},
            'evidence': {**in_context, 'subject': unit}, 'coverage': {**in_context, 'subject': unit},
            'observations': {**in_context, 'subject': unit}, 'render': {**in_context, 'roots': [unit]},
            'impact': {**in_context, 'changed': [page]},
            'compare': {**in_context, 'before': page, 'after': page,
                        'selector': {'selector_profile': 'aavanam/bytes/v1', 'start': 0, 'end': 7}},
            'snapshot_changes': {'before': snap, 'after': snap}, 'publications': {'collection': name},
            'item_history': {'collection': name, 'logical_id': f'unit:{name}'},
            'export': {**in_context, 'roots': [snap]}, 'query_data': {**in_context, 'resources': [table], 'where': {'day': 'friday'}},
            'stale_inputs': {**in_context, 'lock': locked['lock']}, 'stale_inputs_many': {**in_context, 'locks': [locked['lock']]},
            'semantic_search': {},
        }
        self.assertEqual(set(calls) | {'open_context', 'close_context'}, binding()[1])
        results = {}
        for operation, request in calls.items():
            with self.subTest(operation):
                results[operation] = reader.call(operation, request)
                # The write listener gives the result of the store for the same request.
                self.assertEqual(results[operation], writer.call(operation, request))
                # A server with no index profile does not have `semantic_search` (RSV-LST-4).
                self.assertEqual(results[operation]['status'], 'unsupported' if operation == 'semantic_search' else 'ok')
        self.assertEqual(results['read']['items'][0]['data'], data[obj['digest']])
        self.assertEqual([i['ref'] for i in results['list_items']['items']], [page])
        self.assertEqual(results['query_data']['items'][0]['rows'], [{'day': 'friday', 'opens': 10}])
        self.assertEqual(reader.call('close_context', in_context)['status'], 'ok')
        self.assertEqual(reader.call('read', calls['read'])['reasons'][0]['code'], 'context_expired')

    def test_each_read_operation_on_the_storage_in_memory(self):
        self.check_each_operation(*self.start('mem'))

    def test_each_read_operation_on_postgresql(self):
        dsn = os.environ.get('AAVANAM_PG_DSN')
        if not dsn:
            self.skipTest('set AAVANAM_PG_DSN to run the read client on PostgreSQL')
        self.check_each_operation(*self.start('pg', dsn))


class HowToTest(ClientCase):
    """The server of each example gives the results of the reference store."""

    def run_the_example(self, page: str, path: str, store: Store) -> None:
        def answer(connection, target, body):
            result = store.call(target.removeprefix('/v1/op/'), json.loads(body))
            connection.sendall(response(json.dumps(result).encode()))
        self.serve(answer)
        text = (ROOT / 'docs/how-to' / page).read_text(encoding='utf-8')
        code, expected = re.search(r'```python\n(.*?)```\n\nOutput:\n\n```text\n(.*?)```', text, re.S).groups()
        self.assertEqual(code.count(repr(path)), 1)
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            exec(compile(code.replace(repr(path), repr(self.path)), page, 'exec'), {'__name__': 'how_to'})
        self.assertEqual(out.getvalue(), expected)

    def store(self) -> Store:
        store = Store()
        self.addCleanup(store.close)
        return store

    def test_the_example_of_the_write_page_runs(self):
        self.run_the_example('write-from-python.md', '/run/capture/write.sock', self.store())

    def test_the_example_of_the_read_page_runs(self):
        store = self.store()
        store.accept('sample-policy', lambda *_: True)
        units = []
        for name, text in (('harbor-lights', 'Harbor Lights, shelf 4'), ('river-maps', 'River Maps, shelf 9')):
            obj, data = payload(text)
            book = put_ref(store, {'descriptor_profile': BASE, 'kind': 'artifact', 'artifact_type': 'sample/book/v1',
                                   'logical_id': f'book:{name}', 'payload': obj}, data)
            bindings = put_ref(store, {'descriptor_profile': BASE, 'kind': 'binding-set', 'bindings': {'book': book}})
            units.append(put_ref(store, {'descriptor_profile': BASE, 'kind': 'knowledge-unit', 'binding_set': bindings}))
        made = store.call('create_snapshot', {'collection': 'catalog', 'units': units})
        published = store.call('publish', {'candidate': candidate(store, made['items'][0]['ref']), 'receipt': receipt(store)})
        self.assertEqual(published['status'], 'ok', published)
        self.run_the_example('read-from-python.md', '/run/desk/read.sock', store)


if __name__ == '__main__':
    unittest.main()
