"""The seam tests of aavanam adapters with a pinned groundgate.

The chained-log adapter (PRD-PRO-1 to PRD-PRO-3, issue #7), its listing calls (PRD-PRO-4, issue #273) and the admitted-facts adapter (ADP-FACT-1 to
ADP-FACT-5, issue #54) use the same pin: the groundgate 1.1.0 release. It has the facts@1 export (groundgate#584)
and the store vectors in the wheel (groundgate.store.contract).
CI installs the pin from `tests/requirements-seam.txt` and sets AAVANAM_SEAM=1, so an absent package or a different pin fails there.
Without AAVANAM_SEAM=1, an absent package skips this test, because the reference implementation uses only the
standard library (constitution principle 9).

ServerSeamTest runs the store vectors through the client of the write socket (aavanam.client, issue #284) on
aavanam-server. AAVANAM_SEAM_SERVER gives the server program. `make check-client-mem` and `make check-client-pg` build
the server and set it, and a skip fails there.
"""
import hashlib
import json
import os
import subprocess
import tempfile
import unittest
import uuid
from importlib import metadata
from types import SimpleNamespace

from support import ROOT, Store

from aavanam.admitted import put_export_facts
from aavanam.chained import ChainedLogStore
from aavanam.client import WriteClient
from aavanam.jsontext import canonical

PINNED = '1.1.0'
try:
    from groundgate import verify
    from groundgate.canonical import jcs
    from groundgate.store import LOGS, NotFound, StoreError, check_bytes, contract, key, reviewer_key
    from groundgate.store import LISTING, FolderStore, need_calls
    from groundgate.review.tasks import DEFAULT_POLICY, write_tasks
    from groundgate.store.export import admitted_facts
    from groundgate.store.packets import InputGone, admit_packet, load_packet, put_reading
except ImportError:
    verify = None

# A synthetic invoice. The value and the evidence span are in the text.
TEXT = 'Invoice 0001 for sample parts.\nTotal due: 1250 units.\n'
SCHEMA = {'fields': {'total': {'type': 'number'}}}
START = TEXT.index('1250')
CANDIDATES = [{'id': 'c1', 'field': 'total', 'value': '1250',
               'evidence': {'start': START, 'end': START + 4, 'text': '1250'}}]


# The store vectors of the pinned release: their count and the SHA-256 digest of contract.dump().
STORE_VECTORS = (53, '3bef618f612bb7529190d54d2ba1d24e00b00d0e5c64cbe784f59b5cb363e2c2')
# The calibration items of the producer section (PRD-CAL-1, issue #61): the steps of these vectors.
CALIBRATION = [ROOT / f'conformance/vectors/producer/calibration-{name}-ok.json'
               for name in ('profile', 'gold', 'splits', 'events')]


def adapter(store=None, producer='groundgate'):
    rules = SimpleNamespace(key=key, check_bytes=check_bytes, jcs=jcs, LOGS=LOGS, NotFound=NotFound, StoreError=StoreError)
    return ChainedLogStore(Store() if store is None else store, producer, rules)


def calibration_steps():
    """The steps of the calibration vectors, for the producer of the adapter."""
    for path in CALIBRATION:
        for step in json.loads(path.read_text(encoding='utf-8'))['steps']:
            expect = step['expect']
            items = [{'status': i['status'], 'reasons': i['reasons'], **i['fields']} for i in expect['items']]
            yield step['operation'], {**step['request'], 'producer': 'groundgate'}, (expect['status'], items)


def require_pin(test):
    if verify is None:
        if os.environ.get('AAVANAM_SEAM') == '1':
            test.fail('AAVANAM_SEAM=1 needs groundgate ' + PINNED)
        test.skipTest('groundgate is not installed')
    test.assertEqual(metadata.version('groundgate'), PINNED)


class SeamTest(unittest.TestCase):
    def setUp(self):
        require_pin(self)

    def test_the_adapter_passes_the_store_contract(self):  # PRD-PRO-1
        for check in contract.CHECKS:
            with self.subTest(check.__name__):
                check(adapter)

    def test_the_store_vectors_pass_beside_the_calibration_items(self):  # PRD-PRO-1, PRD-CAL-1 to PRD-CAL-4
        stores = []

        def make():
            store = Store()
            self.addCleanup(store.close)
            for operation, request, expect in calibration_steps():
                result = store.call(operation, request)
                self.assertEqual((result['status'], result['items']), expect, operation)
            stores.append(store)
            return adapter(store)

        report = contract.report(make, 'aavanam ChainedLogStore')
        self.assertEqual([r for r in report['results'] if not r['passed']], [])
        self.assertEqual((report['passed'], report['vectors_sha256']), STORE_VECTORS)
        self.assertEqual(len(stores), STORE_VECTORS[0])
        # The vectors do not change a calibration item (PRD-CAL-3, PRD-CAL-4).
        reads = [(o, r, e) for o, r, e in calibration_steps() if o in ('producer_get', 'producer_read')]
        self.assertEqual(len(reads), 4)
        for store in stores:
            for operation, request, expect in reads:
                result = store.call(operation, request)
                self.assertEqual((result['status'], result['items']), expect, operation)

    def test_a_run_writes_through_the_adapter_and_verifies(self):  # PRD-PRO-2
        store = adapter()
        packet_key, receipt = admit_packet(store, TEXT, SCHEMA, CANDIDATES, None, None, None)
        store.append(('answers', packet_key, reviewer_key('sample reviewer')), {'answer': 'confirm'})
        packet = load_packet(store, packet_key)
        self.assertEqual(packet.receipt, receipt.to_dict())
        result = verify(packet.receipt, packet.text, packet.schema, packet.candidates, **packet.inputs())
        self.assertTrue(result.ok, result.problems)
        self.assertEqual([r['answer'] for r in store.read(('answers', packet_key, reviewer_key('sample reviewer')))],
                         ['confirm'])

    def test_a_forget_of_the_text_gives_the_removal_record(self):  # PRD-RMV-1, PRD-PRO-3
        store = adapter()
        packet_key, _ = admit_packet(store, TEXT, SCHEMA, CANDIDATES, None, None, None)
        text_key = key('text@1', TEXT.encode('utf-8'))
        store.forget(text_key, 'the tenant asked')
        with self.assertRaises(InputGone) as gone:
            load_packet(store, packet_key)
        self.assertEqual(gone.exception.key, text_key)
        self.assertEqual(gone.exception.deleted['reason'], 'the tenant asked')
        self.assertRegex(gone.exception.deleted['time'], r'^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$')

    def test_the_adapter_has_the_listing_calls(self):  # PRD-PRO-4
        store = adapter()
        need_calls(store, 'the seam test', *LISTING)

    def test_write_tasks_runs_on_the_adapter(self):  # PRD-LST-1, PRD-PRO-4
        audit = {**DEFAULT_POLICY, 'audit': {'rate': '1', 'seed': 'sample'}}  # one audit task for each slot
        store = adapter()
        packet_key, _ = admit_packet(store, TEXT, SCHEMA, CANDIDATES, None, None, None)
        written = write_tasks(store, packet_key, audit)
        self.assertEqual(written.problems, ())
        self.assertEqual(len(written.tasks), 1)
        task_key, task = written.tasks[0]
        self.assertIn(task_key, store.object_keys()[0])
        self.assertEqual(store.object_bytes(task_key), jcs(task).encode('utf-8'))
        self.assertEqual(write_tasks(store, packet_key, audit), written)  # the scan finds the stored task
        with tempfile.TemporaryDirectory() as folder:
            same = FolderStore(folder)
            self.assertEqual(admit_packet(same, TEXT, SCHEMA, CANDIDATES, None, None, None)[0], packet_key)
            self.assertEqual(write_tasks(same, packet_key, audit), written)

    def test_write_tasks_finds_a_stored_task_through_the_listing(self):  # PRD-LST-1, PRD-PRO-4
        audit = {**DEFAULT_POLICY, 'audit': {'rate': '1', 'seed': 'sample'}}
        store = adapter()
        packet_key, _ = admit_packet(store, TEXT, SCHEMA, CANDIDATES, None, None, None)
        first = adapter()
        admit_packet(first, TEXT, SCHEMA, CANDIDATES, None, None, None)
        _, task = write_tasks(first, packet_key, audit).tasks[0]
        store.put('task@1', jcs({**task, 'mode': 'review'}).encode('utf-8'))
        with self.assertRaisesRegex(ValueError, 'review tasks of this packet'):
            write_tasks(store, packet_key, audit)

    def test_the_listing_after_a_forget_agrees_with_the_folder_store(self):  # PRD-LST-1, PRD-LST-2, PRD-PRO-4
        def fill(store):
            keys = [store.put('text@1', t.encode('utf-8')) for t in ('First page.', 'Second page.', 'Third page.')]
            reviewer = reviewer_key('sample reviewer')
            store.append(('answers', keys[0], reviewer), {'answer': 'confirm'})
            store.append(('events', keys[2]), {'step': 'read'})
            store.forget(keys[1], 'the tenant asked')
            return keys
        store = adapter()
        keys = fill(store)
        object_keys, problems = store.object_keys()
        self.assertEqual((object_keys, problems), (sorted([keys[0], keys[2]]), []))
        for k in object_keys:
            self.assertEqual(store.object_bytes(k), store.get('text@1', k))
        names, problems = store.log_names()
        self.assertEqual(problems, [])
        self.assertEqual(len(names), 3)
        self.assertIn(('deleted',), names)
        with tempfile.TemporaryDirectory() as folder:
            same = FolderStore(folder)
            self.assertEqual(fill(same), keys)
            self.assertEqual(sorted(same.object_keys()[0]), object_keys)
            self.assertEqual(sorted(same.log_names()[0]), names)


SERVER = os.environ.get('AAVANAM_SEAM_SERVER')


@unittest.skipUnless(SERVER, 'set AAVANAM_SEAM_SERVER to run the store vectors on aavanam-server')
class ServerSeamTest(unittest.TestCase):
    """The store vectors through ChainedLogStore over WriteClient (PRD-PRO-1, issue #284).

    Each test starts its own server, with its sockets in a new folder. Each vector has a new producer name, because
    a producer has only its own objects, logs and removal records (PRD-SEC-2). Thus no vector reads or changes the
    data of a different vector, of a different test or of an earlier run on the same database.
    """

    def setUp(self):
        self.assertIsNotNone(verify, 'AAVANAM_SEAM_SERVER needs groundgate ' + PINNED)
        require_pin(self)

    def start(self, storage: str, dsn: str | None = None) -> WriteClient:
        folder = tempfile.TemporaryDirectory(prefix='aavanam-seam-')
        self.addCleanup(folder.cleanup)
        env = {k: v for k, v in os.environ.items() if k != 'AAVANAM_PG_DSN'}  # --storage mem refuses a DSN
        path = os.path.join(folder.name, 'write.sock')
        process = subprocess.Popen(
            [SERVER, '--storage', storage, '--read-socket', os.path.join(folder.name, 'read.sock'), '--write-socket', path],
            env=env if dsn is None else {**env, 'AAVANAM_PG_DSN': dsn}, stderr=subprocess.PIPE, text=True)
        self.addCleanup(process.stderr.close)
        self.addCleanup(process.wait, 30)
        self.addCleanup(process.terminate)
        lines = []
        for line in process.stderr:  # the server prints the read listener after it opens the two sockets
            lines.append(line)
            if 'the read listener is on' in line:
                return WriteClient(path)
        self.fail('aavanam-server did not start: ' + ''.join(lines))

    def check_the_store_vectors(self, client: WriteClient, backend: str) -> None:
        stores = []

        def make():
            stores.append(adapter(client, f'groundgate-{uuid.uuid4().hex}'))
            return stores[-1]
        report = contract.report(make, backend)
        self.assertEqual([r for r in report['results'] if not r['passed']], [])
        self.assertEqual((report['passed'], report['vectors_sha256']), STORE_VECTORS)
        self.assertEqual(len({s.producer for s in stores}), STORE_VECTORS[0])
        # The positive control: the server has the objects of the vectors.
        self.assertTrue(any(s.object_keys()[0] for s in stores))

    def test_the_store_vectors_pass_on_the_storage_in_memory(self):
        self.check_the_store_vectors(self.start('mem'), 'aavanam-server mem')

    def test_the_store_vectors_pass_on_postgresql(self):
        dsn = os.environ.get('AAVANAM_PG_DSN')
        if not dsn:
            self.skipTest('set AAVANAM_PG_DSN to run the store vectors on PostgreSQL')
        self.check_the_store_vectors(self.start('pg', dsn), 'aavanam-server pg')


# The neutral invoice of the admitted-facts fixture. invoice.txt is not NFC. reading.txt is its NFC text.
INVOICE = ROOT / 'fixtures/admitted-invoice'
INVOICE_SCHEMA = {'fields': {'count': {'type': 'integer'}, 'code': {'type': 'string'}, 'draft': {'type': 'integer'}}}
INVOICE_CANDIDATES = [
    {'id': 'a', 'field': 'count', 'value': 2, 'evidence': {'text': 'Count: 2'}},
    {'id': 'b', 'field': 'code', 'value': 'A17', 'evidence': {'text': 'Code: A17'}},
    # The evidence does not contain the value, so groundgate rejects it and the export omits it.
    {'id': 'c', 'field': 'draft', 'value': 98, 'evidence': {'text': 'Draft: 99'}},
]
SERVING = 'sample-invoice-serving'
EVIDENCE = 'sample-invoice-evidence'
LOCATOR = 'https://example.org/invoices/sample'
# The reader declaration of facts@1 (ADP-FXT-2). The digest forms are those of groundgate SPEC 6 and
# docs/design/store.md, section 4. The spans count UTF-8 bytes (groundgate SPEC 2.2). It is data, not glue code.
DECLARATION = {
    'format': 'facts@1', 'identity_member': 'packet_sha256', 'span_unit': 'utf8-bytes',
    'source_digest': {'form': 'aavanam/prefixed-sha256/v1', 'scheme': 'example/source-object/v1',
                      'prefix': 'groundgate-object/1:source@1\0'},
    'text_digest': {'form': 'aavanam/prefixed-jcs-sha256/v1', 'scheme': 'example/document-digest/v1',
                    'prefix': 'groundgate/1.0:document\0', 'member': 'text'},
}
# The expected facts come from the facts@1 contract (groundgate SPEC 5.1): the canonical value string of each
# admitted decision, and the cited text. The byte spans are those of the fixture in fixtures/admitted-export.
EXPECTED = {'count': ('2', b'Count: 2', (11, 19)), 'code': ('A17', b'Code: A17', (20, 29))}


class ExportSeamTest(unittest.TestCase):
    """The groundgate export of admitted facts through the admitted-facts adapter (issue #54)."""

    def setUp(self):
        require_pin(self)
        self.source = (INVOICE / 'invoice.txt').read_bytes()
        self.reading = (INVOICE / 'reading.txt').read_bytes()
        self.export = self.producer_export()
        self.store = Store()
        self.addCleanup(self.store.close)
        self.store.section(SERVING, 'serving')
        self.store.section(EVIDENCE, 'evidence')

    def producer_export(self, schema=INVOICE_SCHEMA, candidates=INVOICE_CANDIDATES, **inputs):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        path = os.path.join(folder.name, 'invoice.txt')
        with open(path, 'wb') as file:
            file.write(self.source)
        with FolderStore(os.path.join(folder.name, 'store')) as store:
            reading, _ = put_reading(store, path)
            packet_key, _ = admit_packet(store, self.reading.decode('utf-8'), schema, candidates,
                                         None, reading=reading, **inputs)
            packet = load_packet(store, packet_key)
            result = verify(packet.receipt, packet.text, packet.schema, packet.candidates, **packet.inputs())
            self.assertTrue(result.ok, result.problems)
            return admitted_facts(store, packet)

    def put(self, export):
        return put_export_facts(self.store, json.dumps(export), DECLARATION, source=self.source, reading=self.reading,
                                source_media_type='text/plain', source_locator=LOCATOR,
                                producer='example/document-reader/v1', native_scheme='example/admitted-citation/v1',
                                serving=SERVING, evidence=EVIDENCE)

    def call(self, operation, **request):
        result = self.store.call(operation, request)
        self.assertEqual(result['status'], 'ok', result)
        return result

    def test_each_admitted_fact_reads_back_with_its_citation(self):  # ADP-FACT-5, ADP-FXT-1 to ADP-FXT-7
        serving, evidence = self.put(self.export)
        context = self.call('open_context', roots=[serving, evidence])['context']
        seen = set()
        for mapping_ref in self.store.descriptor(evidence)['native_mappings']:
            record = self.store.descriptor(self.store.descriptor(mapping_ref)['subject'])
            if record['kind'] != 'evidence':
                continue
            table, = self.call('query_data', context=context, resources=[record['subject']],
                               metadata=['source_locator'])['items']
            row, = table['rows']
            value, cited, (start, end) = EXPECTED[row['field']]
            seen.add(row['field'])
            self.assertEqual(row['value'], value)
            self.assertIs(type(row['value']), str)
            self.assertEqual((row['key'], row['member'], row['unit'], row['kind']), (None, None, None, 'scalar'))
            self.assertEqual(table['metadata'], {'source_locator': LOCATOR})
            citation, = self.call('evidence', context=context, subject=record['subject'])['items']
            self.assertEqual(citation['ref'], self.store.descriptor(mapping_ref)['subject'])
            self.assertEqual(record['ext']['citation'],
                             {'selector_profile': 'aavanam/bytes/v1', 'start': start, 'end': end})
            excerpt = self.store.descriptor(record['supports'])
            self.assertEqual(self.store.blob(excerpt['payload']['digest'], ref=record['supports']), cited)
            fact = next(f for f in self.export['facts'] if f['field'] == row['field'])
            self.assertEqual(record['ext']['receipt_digest'], fact['citation']['receipt_sha256'])
            self.assertEqual(record['ext']['export_identity'], self.export['packet_sha256'])
        self.assertEqual(seen, set(EXPECTED))

    def test_a_packet_with_places_and_completeness_keeps_each_locator(self):  # ADP-FXT-2, ADP-FXT-5, ADP-FXT-7
        # Synthetic places cover the fixture spans. The box of each span is its one supplied box.
        places = [[11, 19, 2, 10, 20, 30, 40], [20, 29, 3, 50, 60, 70, 80]]
        completeness = {'status': 'partial', 'missing': [{'page': 4, 'reason': 'no_text_layer'}]}
        export = self.producer_export(places=places, completeness=completeness)
        expected = {'count': {'page': 2, 'box': [10, 20, 30, 40]},
                    'code': {'page': 3, 'box': [50, 60, 70, 80]}}
        self.assertEqual(export['completeness'], completeness)
        self.assertEqual({f['field']: f['citation']['locator'] for f in export['facts']}, expected)
        serving, evidence = self.put(export)
        context = self.call('open_context', roots=[serving, evidence])['context']
        relation = self.store.descriptor(self.store.descriptor(evidence)['relation_sets'][0])
        self.assertEqual(relation['ext'], {'completeness': completeness})
        records = relation['members']
        self.assertEqual(len(records), 2)
        for ref in records:
            record = self.store.descriptor(ref)
            table, = self.call('query_data', context=context, resources=[record['subject']])['items']
            self.assertEqual(record['ext']['locator'], expected[table['rows'][0]['field']])
            self.assertNotIn('completeness', record['ext'])

    def test_record_members_and_a_passage_keep_the_wheel_metadata(self):  # ADP-FXT-4, ADP-FXT-5, ADP-FXT-7
        schema = {'fields': {'line': {'type': 'record', 'members': {'count': {'type': 'integer'}}},
                             'note': {'type': 'passage'}}}
        candidates = [{'id': 'r', 'field': 'line.count', 'record': 'row-1', 'value': 2,
                       'evidence': {'text': 'Count: 2'}},
                      {'id': 'p', 'field': 'note', 'value': 'Code: A17', 'evidence': {'start': 20, 'end': 29}}]
        export = self.producer_export(schema, candidates, outline=[{'start': 20, 'end': 29, 'level': 1},
                                                                 {'start': 30, 'end': 35, 'level': 1}])
        facts = {f['field']: f for f in export['facts']}
        self.assertEqual(set(facts), {'line.count', 'note'})
        self.assertEqual((facts['line.count']['record'], facts['line.count']['replaced']), ('row-1', False))
        # The passage digest form is from the pinned producer, with the fixture text as input.
        expected_digest = 'sha256:' + hashlib.sha256(
            b'groundgate/1.0:passage\0{"text":"Code: A17"}').hexdigest()
        self.assertEqual(facts['note']['citation']['passage_sha256'], expected_digest)
        serving, evidence = self.put(export)
        context = self.call('open_context', roots=[serving, evidence])['context']
        records = self.store.descriptor(self.store.descriptor(evidence)['relation_sets'][0])['members']
        self.assertEqual(len(records), 2)
        for ref in records:
            record = self.store.descriptor(ref)
            table, = self.call('query_data', context=context, resources=[record['subject']])['items']
            field = table['rows'][0]['field']
            if field == 'line.count':
                self.assertEqual((record['ext']['record'], record['ext']['replaced']), ('row-1', False))
            else:
                self.assertEqual(record['ext']['passage_sha256'], expected_digest)
            self.assertEqual(table['rows'][0]['kind'], 'scalar')

    def test_a_fact_without_a_citation_or_a_changed_field_fails(self):
        fact = self.export['facts'][0]
        citation = fact['citation']
        before = self.store.fingerprint()
        changes = [
            {**self.export, 'format': 'facts@2'},
            {**self.export, 'extra': None},
            {**self.export, 'facts': [{**fact, 'citation': None}]},
            {**self.export, 'facts': [{k: v for k, v in fact.items() if k != 'citation'}]},
            {**self.export, 'facts': [{**fact, 'extra': None}]},
            {**self.export, 'facts': [{**fact, 'kind': 'table'}]},
            {**self.export, 'facts': [{**fact, 'kind': 'date'}]},
            {**self.export, 'facts': [{**fact, 'citation': {**citation, 'span': None}}]},
            {**self.export, 'facts': [{**fact, 'citation': {**citation, 'source': 'knowledge'}}]},
            {**self.export, 'facts': [{**fact, 'citation': {**citation, 'extra': None}}]},
            {**self.export, 'facts': [{**fact, 'citation': {k: v for k, v in citation.items() if k != 'url'}}]},
            {**self.export, 'facts': [{**fact, 'citation': {**citation, 'source_sha256': 'sha256:' + '0' * 64}}]},
            {**self.export, 'facts': [{**fact, 'citation': {**citation, 'text_sha256': 'sha256:' + '0' * 64}}]},
            # The byte 4 is inside the two bytes of the NFC e with acute.
            {**self.export, 'facts': [{**fact, 'citation': {**citation, 'span': {'start': 4, 'end': 9}}}]},
        ]
        for change in changes:
            with self.subTest(change=change), self.assertRaises(ValueError):
                self.put(change)
        self.assertEqual(self.store.fingerprint(), before)

    def test_a_key_and_a_unit_give_their_columns(self):  # ADP-FXT-4, ADP-FXT-6
        # The pinned release gives null for both. The facts@1 contract permits a string for each.
        fact = self.export['facts'][0]
        serving, _ = self.put({**self.export, 'facts': [{**fact, 'key': 'k1', 'unit': 'pcs'}]})
        context = self.call('open_context', roots=[serving])['context']
        resource, = self.store.descriptor(self.store.descriptor(
            self.store.descriptor(serving)['units'][0])['binding_set'])['bindings'].values()
        table, = self.call('query_data', context=context, resources=[resource], where={'unit': 'pcs'})['items']
        row, = table['rows']
        self.assertEqual((row['field'], row['key'], row['value'], row['unit']), (fact['field'], 'k1', fact['value'], 'pcs'))


if __name__ == '__main__':
    unittest.main()
