"""The active set of a device store stays after a restart and after a stop during an import (BUN-SET-6). The vector
format has no restart and no stop of a process, so these tests open the store files again."""
from __future__ import annotations

import contextlib
import io
import json
import os
import re
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

from support import BASE, ROOT, Store, payload, put_ref


def desc(kind, **fields):
    return {'descriptor_profile': BASE, 'kind': kind, **fields}


def bundle(writer, collection, text):
    """Export the snapshot of one unit with one document. Return the snapshot and the bundle."""
    obj, data = payload(text)
    doc = put_ref(writer, desc('artifact', artifact_type='sample/document/v1', payload=obj), data)
    unit = put_ref(writer, desc('knowledge-unit', binding_set=put_ref(writer, desc('binding-set', bindings={'doc': doc}))))
    made = writer.call('create_snapshot', {'collection': collection, 'units': [unit]})
    assert made['status'] == 'ok', made
    snap = made['items'][0]['ref']
    context = writer.call('open_context', {'roots': [snap]})['context']
    out = writer.call('export', {'context': context, 'roots': [snap]})
    assert out['status'] == 'ok', out
    return snap, out['bundle']


# The child process imports one bundle and stops before the commit of the import transaction.
STOP = """
import json, os, sys
from aavanam import Store

class Stop:
    def __init__(self, db):
        self.db = db
    def execute(self, sql, *args):
        if sql == 'COMMIT':
            os._exit(3)  # the device stops: no commit, no close
        return self.db.execute(sql, *args)
    def __getattr__(self, name):
        return getattr(self.db, name)

device = Store(sys.argv[1], role='device', output_path=sys.argv[2])
device.db = Stop(device.db)
device.call('import', {'bundle': json.loads(sys.argv[3])})
os._exit(0)
"""


class ActiveSetTest(unittest.TestCase):
    def setUp(self):
        self.writer = Store()
        self.catalog, self.catalog_bundle = bundle(self.writer, 'sample-catalog', 'Catalog: the river atlas is on shelf 4.\n')
        self.hours, self.hours_bundle = bundle(self.writer, 'sample-hours', 'Hours: the reading room opens at 9.\n')
        self.next_catalog, self.next_bundle = bundle(self.writer, 'sample-catalog', 'Catalog: the river atlas is on shelf 7.\n')
        self.folder = tempfile.TemporaryDirectory()
        self.paths = str(Path(self.folder.name) / 'device.db'), str(Path(self.folder.name) / 'output.db')

    def tearDown(self):
        self.writer.close()
        self.folder.cleanup()

    def device(self):
        return Store(self.paths[0], role='device', output_path=self.paths[1])

    def activated(self):
        """A device store with two imports and an active set with their roots."""
        device = self.device()
        for b in (self.catalog_bundle, self.hours_bundle):
            self.assertEqual(device.call('import', {'bundle': b})['status'], 'ok')
        result = device.call('activate_set', {'set_id': 'night-1', 'roots': [self.catalog, self.hours]})
        self.assertEqual(result['status'], 'ok', result)
        return device

    def assert_active(self, device, set_id, roots):
        result = device.call('active_set', {})
        self.assertEqual((result['status'], result['set_id'], [i['ref'] for i in result['items']]), ('ok', set_id, roots))

    def test_the_active_set_stays_after_a_restart(self):  # BUN-SET-6
        self.activated().close()
        device = self.device()
        self.assert_active(device, 'night-1', [self.catalog, self.hours])
        device.close()

    def test_a_failed_import_does_not_change_the_active_set(self):  # BUN-SET-6, BUN-UPD-6
        device = self.activated()
        broken = json.loads(json.dumps(self.next_bundle))
        broken['payloads'] = {}  # the bytes of the new document are in neither the bundle nor the store
        self.assertEqual(device.call('import', {'bundle': broken})['status'], 'failed')
        device.close()
        device = self.device()
        self.assert_active(device, 'night-1', [self.catalog, self.hours])
        device.close()

    def test_a_stop_during_an_import_keeps_the_active_set(self):  # BUN-SET-6
        self.activated().close()
        env = {**os.environ, 'PYTHONPATH': str(ROOT / 'src')}
        stopped = subprocess.run([sys.executable, '-B', '-c', STOP, *self.paths, json.dumps(self.next_bundle)], env=env, check=False)
        self.assertEqual(stopped.returncode, 3)
        device = self.device()
        self.assert_active(device, 'night-1', [self.catalog, self.hours])
        context = device.call('open_context', {'roots': [self.next_catalog]})
        self.assertEqual((context['status'], context['items'][0]['reasons'][0]['code']), ('not_found', 'unknown_ref'))
        device.close()

    def test_a_second_open_reads_the_new_active_set(self):  # BUN-SET-4, BUN-SET-7
        first = self.activated()
        second = self.device()
        self.assertEqual(second.call('import', {'bundle': self.next_bundle})['status'], 'ok')
        result = second.call('activate_set', {'set_id': 'night-2', 'roots': [self.next_catalog, self.hours]})
        self.assertEqual(result['status'], 'ok', result)
        self.assert_active(first, 'night-2', [self.next_catalog, self.hours])
        first.close()
        second.close()


class HowToTest(unittest.TestCase):
    def test_the_example_of_the_how_to_page_runs(self):
        page = (ROOT / 'docs/how-to/update-a-device.md').read_text(encoding='utf-8')
        code, expected = re.search(r'```python\n(.*?)```\n\nOutput:\n\n```text\n(.*?)```', page, re.S).groups()
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            exec(compile(code, 'update-a-device.md', 'exec'), {'__name__': 'how_to'})
        self.assertEqual(out.getvalue(), expected)


if __name__ == '__main__':
    unittest.main()
