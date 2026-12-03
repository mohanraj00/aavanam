"""A bundle server: it serves the files of one folder by the SHA-256 digest of the bundle bytes.

The server holds no signing key, and it checks no file. A reader does not trust the server or its index. The client
checks the digest of the bytes, and the device store checks the signed root statement (SGN-IMP-2).

Paths:
    GET /index.json                    the newest bundle digest of each feed
    GET /bundles/sha256/<hex>          the bytes of one bundle
    GET /statements/sha256/<hex>       the signed root statement of the bundle with that digest

Run: python3 server.py --folder mirror --port 8080
"""
from __future__ import annotations

import argparse
import re
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

# Only these paths map to a file. A path with a different form gets 404, so a request cannot name a different file.
PATHS = re.compile(r'/(index\.json|(?:bundles|statements)/sha256/[0-9a-f]{64})')


def handler(folder: Path) -> type[BaseHTTPRequestHandler]:
    class Handler(BaseHTTPRequestHandler):
        timeout = 30  # seconds for each read of a request, so an idle connection does not keep a thread

        def do_GET(self):  # noqa: N802 (the name that BaseHTTPRequestHandler calls)
            match = PATHS.fullmatch(self.path)
            path = folder / match.group(1) if match else None
            if path is None or not path.is_file():
                self.reply(404, b'{"error": "not_found"}\n')
                return
            self.reply(200, path.read_bytes())

        def reply(self, status: int, body: bytes):
            self.send_response(status)
            self.send_header('Content-Type', 'application/json')
            self.send_header('Content-Length', str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, format, *args):  # noqa: A002 (the signature of the base class)
            pass

    return Handler


def main():
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument('--folder', required=True, type=Path, help='the folder with index.json, bundles/ and statements/')
    parser.add_argument('--host', default='127.0.0.1')
    parser.add_argument('--port', default=8080, type=int, help='0 selects a free port')
    args = parser.parse_args()
    server = ThreadingHTTPServer((args.host, args.port), handler(args.folder.resolve()))
    print(f'serving http://{args.host}:{server.server_address[1]}', flush=True)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()


if __name__ == '__main__':
    main()
