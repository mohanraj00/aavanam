"""Run the write service example with one command.

Run it from the root of a checkout:

    python3 -B examples/write_service/run.py

The command starts the backend driver `aavanam-conform` with the storage in memory and a write socket. Then it
starts the write service with writers.json, and calls the service as two writers. The command builds the
driver with `go build`, unless AAVANAM_CONFORM_BIN gives its command. It prints the job file at the end.
"""
from __future__ import annotations

import base64
import hashlib
import json
import subprocess
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent.parent
sys.path.insert(0, str(ROOT / 'conformance'))
sys.path.insert(0, str(HERE))

from backend_adapter import Driver, command  # noqa: E402  the driver client of the conformance adapter
from service import UnixHTTPConnection  # noqa: E402


def call(socket_path: str, operation: str, request: dict, body: bytes | None = None) -> tuple[int, dict]:
    """Call one operation on a Unix socket. Return the HTTP status and the JSON body."""
    connection = UnixHTTPConnection(socket_path, timeout=60)
    try:
        data = body if body is not None else json.dumps(request).encode()
        connection.request('POST', f'/v1/op/{operation}', body=data, headers={'Content-Type': 'application/json'})
        response = connection.getresponse()
        return response.status, json.loads(response.read())
    finally:
        connection.close()


def document(text: str) -> dict:
    """The `put` request of one text artifact."""
    raw = text.encode()
    digest = 'sha256:' + hashlib.sha256(raw).hexdigest()
    descriptor = {'descriptor_profile': 'aavanam/base/v1', 'kind': 'artifact', 'artifact_type': 'sample/note/v1',
                  'payload': {'digest': digest, 'media_type': 'text/plain', 'size': len(raw)}}
    return {'descriptors': [json.dumps(descriptor)], 'payloads': {digest: base64.b64encode(raw).decode()}}


def unit(socket_path: str, text: str) -> str:
    """Put one artifact, its binding set and its unit. Return the reference of the unit."""
    put = lambda request: call(socket_path, 'put', request)[1]['items'][0]['ref']
    doc = put(document(text))
    descriptor = lambda kind, **fields: {'descriptors': [json.dumps({'descriptor_profile': 'aavanam/base/v1', 'kind': kind, **fields})]}
    binding = put(descriptor('binding-set', bindings={'note': doc}))
    return put(descriptor('knowledge-unit', binding_set=binding))


class Stack:
    """The driver with a write socket, and the write service in front of it."""

    def __init__(self, folder: str, driver: list[str] | None = None, config: Path = HERE / 'writers.json',
                 service_args: tuple[str, ...] = ()):
        root = Path(folder)
        (root / 'store').mkdir(mode=0o700)
        (root / 'writers').mkdir(mode=0o700)
        self.store_socket = str(root / 'store' / 'write.sock')
        self.socket_dir, self.jobs, self.config = root / 'writers', root / 'jobs.jsonl', config
        argv = driver or command('conform', folder)
        self.driver = Driver(argv + ['-storage', 'mem', '-write-socket', self.store_socket])
        self.service, self.service_args = None, list(service_args)
        try:
            self.start_service()
        except BaseException:
            self.close()
            raise

    def start_service(self) -> None:
        self.service = subprocess.Popen(
            [sys.executable, '-B', str(HERE / 'service.py'), '--config', str(self.config), '--store-socket',
             self.store_socket, '--socket-dir', str(self.socket_dir), '--jobs', str(self.jobs), *self.service_args],
            stdout=subprocess.PIPE, text=True)
        ready = json.loads(self.service.stdout.readline() or '{}')
        if ready.get('ready') is not True:
            raise RuntimeError('the write service did not start')
        self.sockets = ready['sockets']

    def stop_service(self) -> None:
        if self.service is not None:
            self.service.terminate()
            self.service.wait(timeout=30)
            self.service.stdout.close()
            self.service = None

    def restart_service(self) -> None:
        self.stop_service()
        self.start_service()

    def records(self) -> list[dict]:
        return [json.loads(line) for line in self.jobs.read_text(encoding='utf-8').splitlines()]

    def close(self) -> None:
        self.stop_service()
        self.driver.close()


def main() -> int:
    with tempfile.TemporaryDirectory(prefix='aavanam-writes-') as folder:
        stack = Stack(folder)
        try:
            catalog, hours = stack.sockets['catalog-loader'], stack.sockets['hours-loader']
            status, out = call(catalog, 'create_snapshot', {'collection': 'sample-catalog',
                                                            'units': [unit(catalog, 'The river atlas is on shelf 4.\n')]})
            print('catalog-loader create_snapshot sample-catalog:', status, out['status'])
            status, out = call(hours, 'create_snapshot', {'collection': 'sample-hours',
                                                          'units': [unit(hours, 'The reading room opens at 9.\n')]})
            print('hours-loader create_snapshot sample-hours:', status, out['status'])
            # A defect in hours-loader: a snapshot of the catalog collection.
            status, out = call(hours, 'create_snapshot', {'collection': 'sample-catalog',
                                                          'units': [unit(hours, 'The river atlas is lost.\n')]})
            print('hours-loader create_snapshot sample-catalog:', status, out['refused'])
            for record in stack.records():
                print(record['writer'], record['operation'], record['collection'], record.get('status') or record['refused'])
        finally:
            stack.close()
    return 0


if __name__ == '__main__':
    sys.exit(main())
