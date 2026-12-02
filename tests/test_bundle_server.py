"""The bundle server example (examples/bundle_server). The test starts the server on a local port with a fixture
mirror and a fixture key set, and runs the client against a device store. The client imports only a bundle whose
bytes have the digest of the path and whose signed root statement passes the checks of the store (SGN-IMP-2)."""
from __future__ import annotations

import hashlib
import json
import os
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

from support import ROOT, Store

EXAMPLE = ROOT / 'examples' / 'bundle_server'


def run(script: str, *args: str, cwd: Path) -> subprocess.CompletedProcess:
    env = {**{k: v for k, v in os.environ.items() if not k.startswith('PYTHON')}, 'PYTHONPATH': str(ROOT / 'src')}
    return subprocess.run([sys.executable, '-B', str(EXAMPLE / script), *args], cwd=cwd, env=env,
                          capture_output=True, text=True, timeout=120)


class BundleServerTest(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.folder = Path(folder.name)
        self.mirror = self.folder / 'mirror'
        self.device = str(self.folder / 'device.sqlite')
        done = run('publish.py', '--folder', 'mirror', '--keys', 'keys', cwd=self.folder)
        self.assertEqual(done.returncode, 0, done.stderr)
        self.published = done.stdout
        self.digest = json.loads((self.mirror / 'index.json').read_text(encoding='utf-8'))['feeds']['catalog']
        self.root = self.published.split()[-1]
        env = {**{k: v for k, v in os.environ.items() if not k.startswith('PYTHON')}, 'PYTHONPATH': str(ROOT / 'src')}
        server = subprocess.Popen([sys.executable, '-B', str(EXAMPLE / 'server.py'), '--folder', str(self.mirror), '--port', '0'],
                                  env=env, stdout=subprocess.PIPE, text=True)
        self.addCleanup(server.stdout.close)
        self.addCleanup(server.wait, 30)
        self.addCleanup(server.terminate)
        line = server.stdout.readline()
        self.assertTrue(line.startswith('serving http://127.0.0.1:'), line)
        self.server = line.split()[1]
        done = run('client.py', 'trust', '--store', self.device, '--root-key', 'keys/root.key', '--key-set', 'keys/keyset.json',
                   cwd=self.folder)
        self.assertEqual((done.returncode, json.loads(done.stdout)),
                         (0, {'declare_statement_root': 'ok', 'rotate_statement_keys': 'ok'}), done.stderr)

    def fetch(self, *more: str, server: str | None = None) -> dict:
        done = run('client.py', 'fetch', '--server', server or self.server, '--feed', 'catalog', '--store', self.device, *more,
                   cwd=self.folder)
        out = json.loads(done.stdout)
        self.assertEqual(done.returncode, 0 if out['status'] == 'ok' else 1, done.stderr)
        return out

    def state(self) -> tuple[str, str]:
        """The fingerprint of the device store, and the status of a read context on the published root."""
        store = Store(self.device, role='device')
        try:
            return store.fingerprint(), store.call('open_context', {'roots': [self.root]})['status']
        finally:
            store.close()

    def assert_refused(self, out: dict, by: str, reason: str, before: tuple[str, str]):
        self.assertEqual((out['status'], out['by'], out['reason']), ('refused', by, reason), out)
        self.assertEqual(self.state(), before)  # the store did not change
        self.assertEqual(before[1], 'not_found')

    def replace_bundle(self, change):
        """Write a changed bundle under the digest of its new bytes, with the original statement, and point the index
        to it. Thus the digest check passes, and only the statement check can find the change."""
        bundle = json.loads((self.mirror / 'bundles' / 'sha256' / self.digest[7:]).read_bytes())
        change(bundle)
        data = json.dumps(bundle, sort_keys=True, separators=(',', ':')).encode('utf-8')
        hexdigest = hashlib.sha256(data).hexdigest()
        (self.mirror / 'bundles' / 'sha256' / hexdigest).write_bytes(data)
        (self.mirror / 'statements' / 'sha256' / hexdigest).write_bytes((self.mirror / 'statements' / 'sha256' / self.digest[7:]).read_bytes())
        (self.mirror / 'index.json').write_text(json.dumps({'format': 'example-bundle-index/v1', 'feeds': {'catalog': 'sha256:' + hexdigest}}))

    def test_a_correct_bundle_imports(self):  # SGN-IMP-5
        before = self.state()
        self.assertEqual(before[1], 'not_found')
        out = self.fetch()
        self.assertEqual((out['status'], out['bundle'], out['roots']), ('ok', self.digest, [self.root]), out)
        self.assertEqual(self.state()[1], 'ok')  # the store has the new roots
        self.assertNotEqual(self.state()[0], before[0])
        # The README shows this output, and the output of the release step.
        readme = (EXAMPLE / 'README.md').read_text(encoding='utf-8')
        self.assertIn(self.published, readme)
        self.assertIn(json.dumps(out, sort_keys=True) + '\n', readme)
        self.assertEqual(self.fetch()['status'], 'ok')  # the same bundle imports again (SGN-STM-4)

    def test_a_changed_byte_fails_the_digest_check(self):
        before = self.state()
        path = self.mirror / 'bundles' / 'sha256' / self.digest[7:]
        data = bytearray(path.read_bytes())
        data[len(data) // 2] ^= 0x01
        path.write_bytes(bytes(data))
        self.assert_refused(self.fetch(), 'client', 'digest_mismatch', before)

    def test_changed_roots_fail_the_statement_check(self):  # SGN-IMP-2, rule 7
        before = self.state()
        self.replace_bundle(lambda bundle: bundle.update(roots=['sha256:' + '1' * 64]))
        self.assert_refused(self.fetch(), 'store', 'statement_mismatch', before)

    def test_a_missing_statement_fails(self):  # SGN-IMP-2, rule 2
        before = self.state()
        (self.mirror / 'statements' / 'sha256' / self.digest[7:]).unlink()
        self.assert_refused(self.fetch(), 'client', 'statement_required', before)
        store = Store(self.device, role='device')  # the store refuses it too
        try:
            bundle = json.loads((self.mirror / 'bundles' / 'sha256' / self.digest[7:]).read_bytes())
            self.assertEqual(store.call('import', {'bundle': bundle})['reasons'][0]['code'], 'statement_required')
        finally:
            store.close()
        self.assertEqual(self.state(), before)

    def test_a_store_with_no_root_key_is_refused(self):  # SGN-IMP-2, rule 1: such a store does not check the source
        for name, make in (('new.sqlite', False), ('untrusted.sqlite', True)):
            self.device = str(Path(self.folder) / name)
            if make:
                Store(self.device, role='device').close()
            before = self.state() if make else None
            out = self.fetch()
            self.assertEqual((out['status'], out['by'], out['reason']), ('refused', 'client', 'trust_root_absent'), out)
            if make:
                self.assertEqual(self.state(), before)
            else:
                self.assertFalse(Path(self.device).exists())  # the client made no store

    def test_a_statement_for_a_different_bundle_fails(self):  # SGN-IMP-2, rule 6: the signature covers the roots
        before = self.state()
        path = self.mirror / 'statements' / 'sha256' / self.digest[7:]
        statement = json.loads(path.read_bytes())
        path.write_text(json.dumps({**statement, 'roots': ['sha256:' + '1' * 64]}))
        self.assert_refused(self.fetch(), 'store', 'signature_invalid', before)

    def test_a_body_above_the_size_limit_is_refused(self):
        before = self.state()
        size = (self.mirror / 'bundles' / 'sha256' / self.digest[7:]).stat().st_size
        self.assert_refused(self.fetch('--max-bytes', str(size - 1)), 'client', 'too_large', before)
        self.assertEqual(self.fetch('--max-bytes', str(size))['status'], 'ok')

    def test_a_slow_response_is_refused(self):
        class Slow(BaseHTTPRequestHandler):
            def do_GET(self):  # noqa: N802
                self.send_response(200)
                self.send_header('Content-Length', '1000')
                self.end_headers()
                try:
                    for _ in range(300):  # one byte each 0.1 s: each read is fast, but the full body needs 100 s
                        self.wfile.write(b' ')
                        self.wfile.flush()
                        time.sleep(0.1)
                except OSError:
                    pass  # the client closed the connection

            def log_message(self, format, *args):  # noqa: A002
                pass

        server = ThreadingHTTPServer(('127.0.0.1', 0), Slow)
        server.daemon_threads = True
        threading.Thread(target=server.serve_forever, daemon=True).start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        before = self.state()
        started = time.monotonic()
        out = self.fetch('--timeout', '1', server=f'http://127.0.0.1:{server.server_address[1]}')
        self.assert_refused(out, 'client', 'timeout', before)
        self.assertLess(time.monotonic() - started, 10)  # the sender sends for 30 s

    def test_an_index_of_a_different_form_is_refused(self):
        before = self.state()
        for body, reason in (('{"format": "example-bundle-index/v1", "feeds": {"catalog": "sha256:AB"}}', 'index_invalid'),
                             ('{"format": "example-bundle-index/v1", "feeds": {}, "feeds": {}}', 'index_invalid'),
                             ('{"format": "example-bundle-index/v1", "feeds": {"other": "sha256:' + '0' * 64 + '"}}', 'feed_unknown'),
                             ('{"format": "example-bundle-index/v1", "feeds": {"catalog": "sha256:' + '0' * 64 + '"}}', 'fetch_failed')):
            (self.mirror / 'index.json').write_text(body)
            self.assert_refused(self.fetch(), 'client', reason, before)


if __name__ == '__main__':
    unittest.main()
