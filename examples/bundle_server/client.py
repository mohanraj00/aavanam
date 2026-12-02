"""A client of the bundle server: it gets the newest bundle of a feed and imports it into a device store.

The client trusts neither the server nor its index. It imports a bundle only after these checks:

1. The SHA-256 digest of the bundle bytes is the digest in the path.
2. The device store has a root key, and the bundle has a statement. Without a root key, a store imports a bundle
   with no check of its source (SGN-IMP-2, rule 1), so the client refuses to import.
3. The device store checks the signed root statement against its key set, then the bundle against the statement
   (SGN-IMP-2), before it reads a descriptor (SGN-IMP-3).

If a step fails, the client does not import, so the store does not change. It prints one JSON line with a typed reason.

Run:
    python3 client.py trust --store device.sqlite --root-key keys/root.key --key-set keys/keyset.json
    python3 client.py fetch --server http://127.0.0.1:8080 --feed catalog --store device.sqlite
"""
from __future__ import annotations

import argparse
import hashlib
import http.client
import json
import re
import socket
import sys
import threading
import urllib.parse
from pathlib import Path

from aavanam import Store

DIGEST = re.compile(r'sha256:([0-9a-f]{64})')
INDEX_FORMAT = 'example-bundle-index/v1'


class Refused(Exception):
    """A step of the client failed. The reason is a typed code, and the client did not import."""

    def __init__(self, reason: str):
        super().__init__(reason)
        self.reason = reason


def strict_json(data: bytes, reason: str):
    """Parse UTF-8 JSON with no duplicate key and no NaN or Infinity. Two readers can read two values for a
    duplicate key, so the client refuses it."""
    def pairs(items):
        if len({k for k, _ in items}) != len(items):
            raise ValueError('duplicate key')
        return dict(items)

    def constant(name):
        raise ValueError(name)
    try:
        return json.loads(data.decode('utf-8'), object_pairs_hook=pairs, parse_constant=constant)
    except (UnicodeDecodeError, ValueError, RecursionError):
        raise Refused(reason) from None


def fetch(server: str, path: str, limit: int, timeout: float, missing_ok: bool = False) -> bytes | None:
    """GET one path. Refuse a body above `limit` bytes and a response that is not complete after `timeout` seconds.
    The client follows no redirect. With `missing_ok`, a 404 gives None."""
    url = urllib.parse.urlsplit(server)
    connection_class = http.client.HTTPSConnection if url.scheme == 'https' else http.client.HTTPConnection
    connection = connection_class(url.hostname, url.port, timeout=timeout)
    late = threading.Event()
    sockets = []

    def stop():  # the time limit is for the full response, so a slow sender cannot keep the client
        late.set()
        for sock in sockets + [connection.sock]:
            if sock is not None:
                try:
                    sock.shutdown(socket.SHUT_RDWR)
                except OSError:
                    pass
    timer = threading.Timer(timeout, stop)
    timer.start()
    try:
        connection.request('GET', url.path.rstrip('/') + path)
        # A response that closes the connection takes the socket from the connection, so keep a reference to it.
        sockets.append(connection.sock)
        if late.is_set():
            stop()
        response = connection.getresponse()
        if response.status == 404 and missing_ok:
            return None
        if response.status != 200:
            raise Refused('fetch_failed')
        length = response.getheader('Content-Length')
        if length is not None and length.isdigit() and int(length) > limit:
            raise Refused('too_large')
        body = bytearray()
        while not late.is_set() and (chunk := response.read1(65536)):
            body += chunk
            if len(body) > limit:
                raise Refused('too_large')
        if late.is_set():
            raise Refused('timeout')
        if length is not None and (not length.isdigit() or len(body) != int(length)):
            raise Refused('fetch_failed')
        return bytes(body)
    except (OSError, http.client.HTTPException):
        raise Refused('timeout' if late.is_set() else 'fetch_failed') from None
    finally:
        timer.cancel()
        connection.close()


def newest(server: str, feed: str, limit: int, timeout: float) -> str:
    """The hex digest of the newest bundle of a feed, from the index of the server."""
    index = strict_json(fetch(server, '/index.json', limit, timeout), 'index_invalid')
    if not isinstance(index, dict) or index.get('format') != INDEX_FORMAT or not isinstance(index.get('feeds'), dict):
        raise Refused('index_invalid')
    if feed not in index['feeds']:
        raise Refused('feed_unknown')
    match = DIGEST.fullmatch(index['feeds'][feed]) if isinstance(index['feeds'][feed], str) else None
    if match is None:
        raise Refused('index_invalid')
    return match.group(1)


def get_bundle(server: str, hexdigest: str, limit: int, timeout: float) -> dict:
    """The bundle with its statement, after the digest check. A bundle with no statement on the server has no
    statement field, and the client refuses to import it."""
    data = fetch(server, f'/bundles/sha256/{hexdigest}', limit, timeout)
    if hashlib.sha256(data).hexdigest() != hexdigest:
        raise Refused('digest_mismatch')
    bundle = strict_json(data, 'bundle_invalid')
    if not isinstance(bundle, dict) or 'statement' in bundle:  # an export gives no statement (SGN-STM-3)
        raise Refused('bundle_invalid')
    statement = fetch(server, f'/statements/sha256/{hexdigest}', limit, timeout, missing_ok=True)
    if statement is not None:
        bundle['statement'] = strict_json(statement, 'statement_invalid')
    return bundle


def run_fetch(args) -> dict:
    out = {'feed': args.feed}
    if not args.store.is_file():  # do not make a new store: a new store has no root key
        return {**out, 'status': 'refused', 'by': 'client', 'reason': 'trust_root_absent'}
    try:
        hexdigest = newest(args.server, args.feed, args.max_bytes, args.timeout)
        out['bundle'] = 'sha256:' + hexdigest
        bundle = get_bundle(args.server, hexdigest, args.max_bytes, args.timeout)
    except Refused as refused:
        return {**out, 'status': 'refused', 'by': 'client', 'reason': refused.reason}
    store = Store(str(args.store), role='device')
    try:
        # A store with no root key imports a bundle with no check of its source (SGN-IMP-2, rule 1). The client
        # gets the bundle from a server that it does not trust, so it requires the root key and the statement.
        if 'root' not in store.trust():
            return {**out, 'status': 'refused', 'by': 'client', 'reason': 'trust_root_absent'}
        if 'statement' not in bundle:
            return {**out, 'status': 'refused', 'by': 'client', 'reason': 'statement_required'}
        result = store.call('import', {'bundle': bundle})
    finally:
        store.close()
    if result['status'] != 'ok':
        return {**out, 'status': 'refused', 'by': 'store', 'reason': result['reasons'][0]['code']}
    return {**out, 'status': 'ok', 'roots': bundle['roots'], 'objects': len(result['items'])}


def run_trust(args) -> dict:
    """Give the device store its root key and the key set that the root key signed (SGN-KEY-2, SGN-KEY-4)."""
    root_key = args.root_key.read_text(encoding='utf-8').strip()
    key_set = json.loads(args.key_set.read_text(encoding='utf-8'))
    store = Store(str(args.store), role='device')
    out = {}
    try:
        for operation, request in (('declare_statement_root', {'root_key': root_key}), ('rotate_statement_keys', {'key_set': key_set})):
            result = store.call(operation, request)
            out[operation] = result['status'] if result['status'] == 'ok' else [result['status'], result['reasons'][0]['code']]
            if result['status'] != 'ok':
                break
    finally:
        store.close()
    return out


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    commands = parser.add_subparsers(dest='command', required=True)
    trust = commands.add_parser('trust', help='give the device store its root key and key set')
    trust.add_argument('--store', required=True, type=Path, help='the device store file')
    trust.add_argument('--root-key', required=True, type=Path, help='a file with the base64 text of the root key')
    trust.add_argument('--key-set', required=True, type=Path, help='a key set document, signed by the root key')
    fetch_command = commands.add_parser('fetch', help='get and import the newest bundle of a feed')
    fetch_command.add_argument('--server', required=True, help='the base URL of the bundle server, http or https')
    fetch_command.add_argument('--feed', required=True)
    fetch_command.add_argument('--store', required=True, type=Path, help='the device store file')
    fetch_command.add_argument('--max-bytes', default=64 * 1024 * 1024, type=int, help='the size limit of each body')
    fetch_command.add_argument('--timeout', default=60.0, type=float, help='the time limit of each response, in seconds')
    args = parser.parse_args()
    if args.command == 'fetch' and urllib.parse.urlsplit(args.server).scheme not in ('http', 'https'):
        parser.error('--server must be an http or https URL')
    out = run_trust(args) if args.command == 'trust' else run_fetch(args)
    print(json.dumps(out, sort_keys=True))
    return 0 if all(v == 'ok' for k, v in out.items() if k in ('status', 'declare_statement_root', 'rotate_statement_keys')) else 1


if __name__ == '__main__':
    sys.exit(main())
