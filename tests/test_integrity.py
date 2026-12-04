"""The integrity check of a store file (python3 -m aavanam.integrity, docs/how-to/check-a-store.md).

Each expected report comes from the rules of the guide, not from a run of the check: a payload with different
bytes, a missing payload and a missing object are problems. A withheld payload (BUN-IMP-9) and a removed object
(REL-RMV-7) are not problems, and the report counts them apart. The check does not change the store file.
"""
from __future__ import annotations

import contextlib
import hashlib
import io
import json
import sqlite3
import tempfile
import unittest
from pathlib import Path

from support import BASE, Store, canonical, payload, put_ref, revision
from aavanam import integrity


def desc(kind, **fields):
    return {'descriptor_profile': BASE, 'kind': kind, **fields}


def evidence(store, tag: str, collection: str) -> dict:
    """A source, a reading, an excerpt, a table with its schema, an evidence record and a snapshot. Eight objects and
    four payloads. Return the references and the payload digests by name."""
    text = f'{tag}: synthetic source text of the library catalog.'
    obj, data = payload(text)
    schema, fields = payload('{"fields": ["' + tag + '"]}')
    table, rows = payload('{"columns": ["part"], "key": ["part"], "rows": [["' + tag + '"]]}')
    part, part_data = payload(text[:16 + len(tag)])
    out = {'schema': put_ref(store, desc('schema', schema_profile='sample/schema/v1', payload=schema), fields)}
    out['table'] = put_ref(store, desc('data-resource', data_profile='aavanam/table/v1', schema=out['schema'], payload=table), rows)
    out['source'] = put_ref(store, desc('source', payload=obj), data)
    out['reading'] = put_ref(store, desc('reading', source=out['source'], producer='sample/reader/v1',
                                         coverage_profile='sample/coverage/v1', payload=obj), data)
    out['excerpt'] = put_ref(store, desc('excerpt', parent=out['reading'], ranges=[{'start': 0, 'end': 16 + len(tag)}],
                                         payload=part), part_data)
    out['evidence'] = put_ref(store, desc('evidence', subject=out['table'], supports=out['excerpt'], origin='sample/editor/v1'))
    out['set'] = put_ref(store, desc('relation-set', members=[out['evidence']]))
    made = store.call('create_snapshot', {'collection': collection, 'relation_sets': [out['set']]})
    assert made['status'] == 'ok', made
    out['snapshot'] = made['items'][0]['ref']
    out.update(text_digest=obj['digest'], schema_digest=schema['digest'], table_digest=table['digest'], part_digest=part['digest'])
    return out


def counts(snapshots=1, objects=8, payloads=4, withheld=0, removed=0):
    return {'snapshots': snapshots, 'objects': objects, 'payloads': payloads, 'withheld': withheld, 'removed': removed}


class IntegrityTest(unittest.TestCase):
    def setUp(self):
        self.folder = tempfile.TemporaryDirectory()
        self.addCleanup(self.folder.cleanup)
        self.path = str(Path(self.folder.name) / 'store.db')

    def writer(self, sections=()) -> dict:
        """A writer store file with the collection `sample-evidence`. Return the names of its objects."""
        store = Store(self.path)
        for collection, section in sections:
            store.section(collection, section)
        names = evidence(store, 'a1', 'sample-evidence')
        store.close()
        return names

    def change(self, statement: str, *values) -> None:
        """Change the store file with no store operation, as a storage fault does."""
        db = sqlite3.connect(self.path)
        with db:
            self.assertEqual(db.execute(statement, values).rowcount, 1)
        db.close()

    def test_a_clean_store_has_no_problem(self):
        self.writer()
        before = hashlib.sha256(Path(self.path).read_bytes()).hexdigest()
        self.assertEqual(integrity.check(self.path), {'format': 'aavanam/store-check/v1', 'scope': {}, 'counts': counts(),
                                                      'problems': []})
        self.assertEqual(hashlib.sha256(Path(self.path).read_bytes()).hexdigest(), before)  # the check does not write
        self.assertEqual(sorted(p.name for p in Path(self.folder.name).iterdir()), ['store.db'])

    def test_a_payload_with_different_bytes_is_a_problem(self):
        names = self.writer()
        self.change('UPDATE blobs SET data = ? WHERE digest = ?', b'different bytes', names['table_digest'])
        found = 'sha256:' + hashlib.sha256(b'different bytes').hexdigest()
        result = integrity.check(self.path)
        self.assertEqual(result['problems'], [{'problem': 'payload_mismatch', 'digest': names['table_digest'], 'found': found}])
        self.assertEqual(result['counts'], counts())

    def test_a_missing_payload_is_a_problem(self):
        names = self.writer()
        self.change('DELETE FROM blobs WHERE digest = ?', names['text_digest'])
        result = integrity.check(self.path)
        first = min(names['source'], names['reading'])  # the two objects name the payload
        self.assertEqual(result['problems'], [{'problem': 'missing_payload', 'digest': names['text_digest'], 'ref': first}])
        self.assertEqual(result['counts'], counts(payloads=3))

    def test_a_missing_object_is_a_problem(self):
        names = self.writer()
        self.change('DELETE FROM objects WHERE ref = ?', names['schema'])
        result = integrity.check(self.path)
        self.assertEqual(result['problems'], [{'problem': 'missing_object', 'ref': names['schema'], 'from': names['table']}])
        self.assertEqual(result['counts'], counts(objects=7))  # the check reads the payload that no object names now

    def test_a_removed_object_is_not_a_problem(self):
        names = self.writer()
        store = Store(self.path)
        self.assertEqual(store.call('remove', {'ref': names['excerpt'], 'reason': 'sample removal'})['status'], 'ok')
        store.close()
        result = integrity.check(self.path)  # REL-RMV-4: the removal took the object and its payload
        self.assertEqual(result, {'format': 'aavanam/store-check/v1', 'scope': {},
                                  'counts': counts(objects=7, payloads=3, removed=1), 'problems': []})

    def test_a_withheld_payload_is_not_a_problem(self):
        src_obj, src_data = payload('sample source')
        rd_obj, rd_data = payload('abcdef')
        ex_obj, _ = payload('abc')
        src = desc('source', payload=src_obj)
        rd = desc('reading', source=revision(src), producer='sample/reader/v1', coverage_profile='aavanam/coverage/v1', payload=rd_obj)
        ex = desc('excerpt', parent=revision(rd), ranges=[{'start': 0, 'end': 3}], payload=ex_obj)
        bundle = {'format': 'aavanam-bundle/v1', 'roots': [revision(ex)], 'descriptors': [canonical(x) for x in (src, rd, ex)],
                  'payloads': {**src_data, **rd_data}, 'withheld': [ex_obj['digest']]}
        device = Store(self.path, role='device', output_path=str(Path(self.folder.name) / 'output.db'))
        self.assertEqual(device.call('import', {'bundle': bundle})['status'], 'ok')
        device.close()
        result = integrity.check(self.path)  # BUN-IMP-9: the store keeps the excerpt without its bytes
        self.assertEqual(result['problems'], [])
        self.assertEqual(result['counts'], counts(snapshots=0, objects=3, payloads=2, withheld=1))

    def test_a_local_output_file_reads_the_device_file(self):
        src_obj, src_data = payload('sample source')
        rd_obj, rd_data = payload('abcdef')
        ex_obj, ex_data = payload('abc')
        src = desc('source', payload=src_obj)
        rd = desc('reading', source=revision(src), producer='sample/reader/v1', coverage_profile='aavanam/coverage/v1', payload=rd_obj)
        ex = desc('excerpt', parent=revision(rd), ranges=[{'start': 0, 'end': 3}], payload=ex_obj)
        bundle = {'format': 'aavanam-bundle/v1', 'roots': [revision(ex)], 'descriptors': [canonical(x) for x in (src, rd, ex)],
                  'payloads': {**src_data, **rd_data, **ex_data}}
        output_path = str(Path(self.folder.name) / 'output.db')
        device = Store(self.path, role='device', output_path=output_path)
        self.assertEqual(device.call('import', {'bundle': bundle})['status'], 'ok')
        # The local output store keeps a second reading of the source and an excerpt of it. Their bytes are the bytes
        # of the reading and of the excerpt of the device store, so the local output store does not keep them (BUN-IMP-8).
        output = device.output
        reading = put_ref(output, desc('reading', source=revision(src), producer='sample/reader/v2',
                                       coverage_profile='aavanam/coverage/v1', payload=rd_obj), {})
        part = put_ref(output, desc('excerpt', parent=reading, ranges=[{'start': 0, 'end': 3}], payload=ex_obj), {})
        schema, fields = payload('{"fields": ["part"]}')
        table, rows = payload('{"columns": ["part"], "key": ["part"], "rows": [["abc"]]}')
        schema_ref = put_ref(output, desc('schema', schema_profile='sample/schema/v1', payload=schema), fields)
        table_ref = put_ref(output, desc('data-resource', data_profile='aavanam/table/v1', schema=schema_ref, payload=table), rows)
        note = put_ref(output, desc('evidence', subject=table_ref, supports=part, origin='sample/editor/v1'))
        group = put_ref(output, desc('relation-set', members=[note]))
        made = output.call('create_snapshot', {'collection': 'sample-notes', 'relation_sets': [group]})
        self.assertEqual(made['status'], 'ok', made)
        device.close()
        for bound in ({}, {'collection': 'sample-notes'}):
            with self.subTest(bound=bound):
                result = integrity.check(output_path, device=self.path, **bound)
                self.assertEqual(result['problems'], [])
                self.assertEqual(result['counts'], counts(objects=7, payloads=4))
        # Without the device file, the check cannot find the source and the bytes of the reading and of the excerpt.
        alone = integrity.check(output_path)
        self.assertEqual(alone['problems'], [
            *sorted(({'problem': 'missing_payload', 'digest': rd_obj['digest'], 'ref': reading},
                     {'problem': 'missing_payload', 'digest': ex_obj['digest'], 'ref': part}), key=lambda item: item['digest']),
            {'problem': 'missing_object', 'ref': revision(src), 'from': reading}])
        self.assertEqual(alone['counts'], counts(objects=7, payloads=2))
        self.assertEqual(integrity.check(self.path)['counts'], counts(snapshots=0, objects=3, payloads=3))
        out = io.StringIO()
        self.assertEqual(integrity.main([output_path, '--device', self.path], out), 0)
        self.assertEqual(json.loads(out.getvalue())['counts'], counts(objects=7, payloads=4))

    def test_a_bound_limits_the_check_to_one_collection_or_one_section(self):
        store = Store(self.path)
        store.section('sample-evidence', 'evidence')
        store.section('sample-other', 'evidence')
        first = evidence(store, 'a1', 'sample-evidence')
        second = evidence(store, 'b2', 'sample-other')
        store.close()
        self.change('UPDATE blobs SET data = ? WHERE digest = ?', b'different bytes', second['table_digest'])
        found = 'sha256:' + hashlib.sha256(b'different bytes').hexdigest()
        problem = {'problem': 'payload_mismatch', 'digest': second['table_digest'], 'found': found}
        self.assertNotEqual(first['table_digest'], second['table_digest'])
        self.assertEqual(integrity.check(self.path, collection='sample-evidence'),
                         {'format': 'aavanam/store-check/v1', 'scope': {'collection': 'sample-evidence'}, 'counts': counts(),
                          'problems': []})
        self.assertEqual(integrity.check(self.path, collection='sample-other')['problems'], [problem])
        section = integrity.check(self.path, section='evidence')
        self.assertEqual(section['scope'], {'section': 'evidence'})
        self.assertEqual(section['counts'], counts(snapshots=2, objects=16, payloads=8))
        self.assertEqual(section['problems'], [problem])
        self.assertEqual(integrity.check(self.path, section='serving')['counts'], counts(snapshots=0, objects=0, payloads=0))
        self.assertEqual(integrity.check(self.path)['counts'], counts(snapshots=2, objects=16, payloads=8))
        with self.assertRaises(ValueError):
            integrity.check(self.path, collection='sample-evidence', section='evidence')

    def test_the_command_prints_the_report_and_gives_the_exit_status(self):
        names = self.writer()
        out = io.StringIO()
        self.assertEqual(integrity.main([self.path], out), 0)
        self.assertEqual(json.loads(out.getvalue())['counts'], counts())
        self.change('DELETE FROM blobs WHERE digest = ?', names['part_digest'])
        out = io.StringIO()
        self.assertEqual(integrity.main([self.path, '--collection', 'sample-evidence'], out), 1)
        self.assertEqual(json.loads(out.getvalue())['problems'],
                         [{'problem': 'missing_payload', 'digest': names['part_digest'], 'ref': names['excerpt']}])
        other = Path(self.folder.name) / 'notes.txt'
        other.write_text('not a store')
        for path in (str(other), str(Path(self.folder.name) / 'absent.db')):
            with self.subTest(path=path):
                self.assertEqual(integrity.main([path], io.StringIO()), 2)
        self.assertFalse((Path(self.folder.name) / 'absent.db').exists())  # the check makes no file

    def test_the_command_reports_a_descriptor_that_it_cannot_read(self):  # exit status 2, not a traceback
        for text in ('[]', '{', '{"kind":"snapshot"'):
            with self.subTest(text=text):
                self.writer()
                self.change("UPDATE objects SET descriptor = ? WHERE kind = 'snapshot'", text)
                out, errors = io.StringIO(), io.StringIO()
                with contextlib.redirect_stderr(errors):
                    self.assertEqual(integrity.main([self.path], out), 2)
                self.assertEqual(out.getvalue(), '')  # no report
                self.assertTrue(errors.getvalue().startswith('the check did not run: '), errors.getvalue())
                self.assertEqual(errors.getvalue().count('\n'), 1)  # one line, with no traceback
                Path(self.path).unlink()


if __name__ == '__main__':
    unittest.main()
