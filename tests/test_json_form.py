"""The JSON form step of the reference store (STS-MAL-3 step 1): the cost of many keys and texts with deep nesting (#152)."""
from __future__ import annotations

import contextlib
import io
import json
import os
import random
import tempfile
import time
import tracemalloc
import unittest

from support import BASE, Store, payload, put_ref, revision

from aavanam import integrity
from aavanam.jsontext import FormError, deep_loads, parse

DEPTH = 300000  # more than json.loads reads with no RecursionError


def deep(depth: int) -> str:
    return '[' * depth + ']' * depth


def reads(text: str):
    """The value of json.loads, or the class of its error."""
    try:
        return 'ok', json.loads(text)
    except ValueError:
        return 'error', None


class JsonFormTest(unittest.TestCase):
    def test_an_object_with_many_keys_has_a_linear_cost(self):
        keys = 80000
        text = '{' + ','.join(f'"k{i}":0' for i in range(keys)) + '}'
        start = time.monotonic()
        self.assertEqual(len(parse(text)), keys)
        self.assertLess(time.monotonic() - start, 5)  # 48 seconds with a duplicate check of quadratic cost
        with self.assertRaises(FormError) as caught:
            parse(text[:-1] + ',"k7":1,"k9":1}')
        self.assertEqual(caught.exception.codes, ['duplicate_key', 'duplicate_key'])

    def test_the_deep_reader_agrees_with_json_loads(self):
        parts = ['{', '}', '[', ']', ',', ':', '"a"', '"b"', '"\\ud800"', '"\\u00e9"', '"\x01"', '0', '-1', '1.5', '2e3',
                 '01', '1.', '-', 'true', 'false', 'null', 'nul', 'NaN', 'Infinity', '-Infinity', ' ', '\n', '﻿', 'x']
        rng = random.Random(152)
        texts = [''.join(rng.choice(parts) for _ in range(rng.randint(1, 12))) for _ in range(20000)]
        texts += ['{"a":[1,{"b":null}],"c":"d"}', ' [ 1 , 2 ] ', '{"a" : 1 , "a" : 2}', '[1,]', '{"a":1,}', '"x" 1']
        agreed = 0
        for text in texts:
            expected = reads(text)
            try:
                found = 'ok', deep_loads(text)
            except ValueError:
                found = 'error', None
            self.assertEqual(json.dumps(found), json.dumps(expected), repr(text))
            agreed += expected[0] == 'ok'
        self.assertGreater(agreed, 500)  # the texts are not only errors

    def test_a_text_with_deep_nesting_has_the_checks_of_step_1(self):
        value = parse(deep(DEPTH))
        for _ in range(DEPTH - 1):
            value = value[0]
        self.assertEqual(value, [])
        for text, code in ((deep(DEPTH)[:-1], 'malformed_json'), ('{"a":' + deep(DEPTH) + ',"a":1}', 'duplicate_key'),
                           ('[' * DEPTH + '1e400' + ']' * DEPTH, 'non_ijson_value'),
                           ('[' * DEPTH + '"\\ud800"' + ']' * DEPTH, 'non_ijson_value'),
                           ('[' * DEPTH + 'NaN' + ']' * DEPTH, 'malformed_json'),
                           # json.loads reads the first value before it raises RecursionError, so the second read counts it one time
                           ('[{"a":1,"a":2},' + deep(DEPTH) + ']', 'duplicate_key'), ('[1e400,' + deep(DEPTH) + ']', 'non_ijson_value')):
            with self.subTest(code=code, text=text[DEPTH - 2:DEPTH + 8]):
                with self.assertRaises(FormError) as caught:
                    parse(text)
                self.assertEqual(caught.exception.codes, [code])

    def test_the_deep_reader_has_a_memory_bound(self):
        """The memory of a read is less than 64 times the size of the text. The reader adds a small stack to the
        value that it returns: the peak is less than the value and 8 times the size of the text (#253)."""
        depth = 100000
        for name, text in (('nested lists', deep(depth)), ('nested objects', '{"a":' * depth + '1' + '}' * depth),
                           ('a long list', '[' + '[],{},' * depth + '1]')):
            with self.subTest(name=name):
                tracemalloc.start()
                try:
                    value = deep_loads(text)
                    kept, peak = tracemalloc.get_traced_memory()
                finally:
                    tracemalloc.stop()
                self.assertLess(peak, 64 * len(text))
                self.assertLess(peak - kept, 8 * len(text))
                del value

    def test_a_descriptor_with_deep_nesting_is_stored_read_and_imported(self):  # KND-SCH-3: a json value of any depth
        obj, data = payload('Check the pump seal every week.\n')
        head = json.dumps({'descriptor_profile': BASE, 'kind': 'artifact', 'artifact_type': 'sample/document/v1', 'payload': obj})
        text = head[:-1] + ',"ext":' + deep(DEPTH) + '}'
        with tempfile.TemporaryDirectory() as folder:
            path = os.path.join(folder, 'writer.db')
            with contextlib.closing(Store(path, debug=True)) as store:
                result = store.call('put', {'descriptors': [text], 'payloads': data})
                self.assertEqual(result['status'], 'ok', result['reasons'])
                doc = result['items'][0]['ref']
                bindings = put_ref(store, {'descriptor_profile': BASE, 'kind': 'binding-set', 'bindings': {'doc': doc}})
                unit = put_ref(store, {'descriptor_profile': BASE, 'kind': 'knowledge-unit', 'binding_set': bindings})
                snap = store.call('create_snapshot', {'collection': 'sample-manual', 'units': [unit]})
                self.assertEqual(snap['status'], 'ok', snap['reasons'])
                root = snap['items'][0]['ref']
            out = io.StringIO()  # the integrity check reads the deep descriptor: 4 objects, and the payload of the artifact
            self.assertEqual(integrity.main([path], out), 0)
            report = json.loads(out.getvalue())
            self.assertEqual(report['counts'], {'snapshots': 1, 'objects': 4, 'payloads': 1, 'withheld': 0, 'removed': 0})
            self.assertEqual(report['problems'], [])
            with contextlib.closing(Store(path, debug=True)) as store:  # a new open reads the stored text
                context = store.call('open_context', {'roots': [root]})['context']
                self.assertEqual(store.call('get', {'context': context, 'refs': [doc]})['status'], 'ok')
                exported = store.call('export', {'context': context, 'roots': [root]})
                self.assertEqual(exported['status'], 'ok', exported['reasons'])
            with contextlib.closing(Store(debug=True, role='device')) as device:
                self.assertEqual(device.call('import', {'bundle': exported['bundle']})['status'], 'ok')
                self.assertEqual(revision(device.descriptor(doc)), doc)

if __name__ == '__main__':
    unittest.main()
