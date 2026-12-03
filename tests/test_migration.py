"""The migration rules that the runner cannot express (document 25): the store file of release 0.6.0, the record
of the removed objects of a read context of that release, the result in that context after a later put, and a store
file with a form that this implementation does not know."""
import contextlib
import hashlib
import json
import os
import shutil
import sqlite3
import tempfile
import unittest
from pathlib import Path

from support import BASE, Store, payload, put_ref
from aavanam.store import UnsupportedStore

RELEASE = Path(__file__).resolve().parent.parent / 'fixtures' / 'releases' / '0.6.0'


def codes(result):
    return result['status'], [r['code'] for r in result['reasons']]


class ReleaseFile(unittest.TestCase):
    """The writer store file that the reference store of release 0.6.0 wrote (fixtures/README.md)."""

    def setUp(self):
        self.folder = tempfile.TemporaryDirectory()
        self.addCleanup(self.folder.cleanup)
        self.path = str(Path(self.folder.name) / 'writer.sqlite')
        shutil.copyfile(RELEASE / 'reference' / 'writer.sqlite', self.path)
        self.contexts = json.loads((RELEASE / 'reference' / 'contexts.json').read_text())['writer']

    def open(self):
        store = Store(self.path)
        self.addCleanup(store.close)
        return store

    def tables(self):
        db = sqlite3.connect(self.path)
        try:
            return {name for (name,) in db.execute("SELECT name FROM sqlite_master WHERE type = 'table'")}
        finally:
            db.close()

    def members(self, store, context, kind):
        result = store.call('list_items', {'context': context, 'kinds': [kind]})
        self.assertEqual(codes(result), ('ok', []))
        return [item['ref'] for item in result['items']]

    def rows(self, query, *args):
        db = sqlite3.connect(self.path)
        try:
            return sorted(db.execute(query, args))
        finally:
            db.close()

    def test_two_opens_of_a_release_file_add_the_new_table_one_time(self):
        """MIG-VER-1, MIG-STG-1, MIG-STG-2: the file has no table for the removed objects of a read context
        (REL-RMV-13). The open adds it, and a second open of the same file reads the same content."""
        self.assertNotIn('context_removed', self.tables())
        first, second = self.open(), self.open()
        self.assertIn('context_removed', self.tables())
        # The open writes the record of each read context of the release one time: the context `ce` has the removed
        # excerpt in the closure of its roots (REL-RMV-8). The other contexts have no removed object.
        removed = [ref for (ref,) in self.rows('SELECT ref FROM removals')]
        self.assertEqual(self.rows('SELECT context, ref FROM context_removed'), [(self.contexts['ce'], removed[0])])
        self.assertEqual(self.rows('SELECT name FROM migrations'), [('context_removed',)])
        for store in (first, second):
            removals = store.call('removals', {})
            self.assertEqual(codes(removals), ('ok', []))
            self.assertEqual([(r['sequence'], r['kind'], r['reason']) for r in removals['items']],
                             [(1, 'excerpt', 'sample removal request 1')])
            self.assertEqual(len(self.members(store, self.contexts['c1'], 'artifact')), 1)

    def test_an_export_in_a_context_of_the_release_gives_not_in_context_after_a_put(self):
        """REL-RMV-13: release 0.6.0 kept no record of the removed objects of a read context, and the open of this
        release writes it. After a `put` adds the removed excerpt again, an export in the context of the release
        gives `not_in_context`, as in a read context that this release opens. MIG-VER-4 permits the result of
        0.6.0, and the reference store does not use that permission."""
        store = self.open()
        old = self.contexts['ce']
        snapshot = self.members(store, old, 'snapshot')
        reading = self.members(store, old, 'reading')
        self.assertEqual((len(snapshot), len(reading)), (1, 1))
        new = store.call('open_context', {'roots': snapshot})
        self.assertEqual(codes(new), ('ok', []))
        removed = new['items'][0]['removed']
        self.assertEqual(len(removed), 1)
        part, data = payload('check the seal.')
        again = put_ref(store, {'descriptor_profile': BASE, 'kind': 'excerpt', 'parent': reading[0],
                                'ranges': [{'start': 6, 'end': 21}], 'payload': part}, data)
        self.assertEqual([again], removed)
        earlier = store.call('export', {'context': old, 'roots': snapshot})
        self.assertEqual(codes(earlier), ('not_found', ['not_in_context']))
        later = store.call('export', {'context': new['context'], 'roots': snapshot})
        self.assertEqual(codes(later), ('not_found', ['not_in_context']))
        self.assertEqual(codes(store.call('get', {'context': old, 'refs': [again]})), ('not_found', ['not_in_context']))

    def test_a_second_run_of_the_record_does_not_change_it(self):
        """MIG-STG-1: the record of a read context is the set of objects with a removal record that are in the
        closure of its roots and are not members. A removed object is never a member, and a later removal ends the
        context (REL-RMV-4). Thus a second run gives the same rows, also for a context that this release opened
        after a `put` added the removed object again: that context has the object as a member."""
        store = self.open()
        old = self.contexts['ce']
        snapshot = self.members(store, old, 'snapshot')
        reading = self.members(store, old, 'reading')
        part, data = payload('check the seal.')
        again = put_ref(store, {'descriptor_profile': BASE, 'kind': 'excerpt', 'parent': reading[0],
                                'ranges': [{'start': 6, 'end': 21}], 'payload': part}, data)
        new = store.call('open_context', {'roots': snapshot})
        self.assertEqual((codes(new), new['items'][0]['removed']), (('ok', []), []))
        self.assertEqual(codes(store.call('get', {'context': new['context'], 'refs': [again]})), ('ok', []))
        before = self.rows('SELECT context, ref FROM context_removed')
        store.close()
        db = sqlite3.connect(self.path)
        with db:
            db.execute('DELETE FROM migrations')
        db.close()
        second = self.open()
        self.assertEqual(self.rows('SELECT context, ref FROM context_removed'), before)
        self.assertEqual(before, [(old, again)])
        self.assertEqual(self.rows('SELECT name FROM migrations'), [('context_removed',)])
        self.assertEqual(codes(second.call('get', {'context': new['context'], 'refs': [again]})), ('ok', []))
        self.assertEqual(codes(second.call('get', {'context': old, 'refs': [again]})), ('not_found', ['not_in_context']))

    def test_a_file_with_a_form_version_does_not_open_and_does_not_change(self):
        """MIG-STG-7, MIG-MAJ-4: a store file with a version number has a form that this implementation does not
        know. The open fails with the reason code `unsupported_profile`, and the file does not change."""
        db = sqlite3.connect(self.path)
        db.execute('PRAGMA user_version = 2')
        db.close()
        before = hashlib.sha256(Path(self.path).read_bytes()).hexdigest()
        with self.assertRaises(UnsupportedStore) as raised:
            Store(self.path)
        self.assertEqual(raised.exception.reason, 'unsupported_profile')
        self.assertEqual(hashlib.sha256(Path(self.path).read_bytes()).hexdigest(), before)
        self.assertNotIn('context_removed', self.tables())
        self.assertFalse(list(Path(self.folder.name).glob('writer.sqlite-*')))

    def test_a_refused_open_does_not_change_a_file_with_a_log(self):
        """MIG-STG-7, MIG-MAJ-4 (issue #178): a different program wrote a store file with a version number in the
        write-ahead log mode, and it ended with no close. Thus the log has committed data. The open fails, and
        the bytes of the database file and of the log file do not change."""
        source = str(Path(self.folder.name) / 'source.sqlite')
        writer = sqlite3.connect(source)
        try:
            writer.execute('PRAGMA journal_mode = WAL')
            writer.execute('PRAGMA user_version = 2')
            writer.execute('CREATE TABLE later (value TEXT)')
            writer.execute("INSERT INTO later VALUES ('committed')")
            writer.commit()
            for suffix in ('', '-wal'):  # a copy while the writer has the file open: the log stays
                shutil.copyfile(source + suffix, self.path + suffix)
        finally:
            writer.close()
        files = [Path(self.path), Path(self.path + '-wal')]
        self.assertGreater(files[1].stat().st_size, 0)
        digests = lambda: [hashlib.sha256(f.read_bytes()).hexdigest() if f.exists() else None for f in files]
        before = digests()
        with self.assertRaises(UnsupportedStore) as raised:
            Store(self.path)
        self.assertEqual(raised.exception.reason, 'unsupported_profile')
        self.assertEqual(digests(), before)

    def test_a_store_file_with_a_hot_journal_opens(self):
        """A program of this implementation ended in a write transaction, so the store file has a rollback
        journal. A read-only connection cannot read such a file. The open still recovers the file, as before
        (issue #178), and each read gives the content of release 0.6.0."""
        source = str(Path(self.folder.name) / 'source.sqlite')
        shutil.copyfile(self.path, source)
        writer = sqlite3.connect(source, isolation_level=None)
        try:
            writer.execute('PRAGMA cache_size = 1')
            writer.execute('BEGIN IMMEDIATE')
            writer.execute('CREATE TABLE partial (value TEXT)')
            writer.executemany('INSERT INTO partial VALUES (?)', (('x' * 3000,) for _ in range(200)))
            for suffix in ('', '-journal'):  # a copy in the transaction: the journal stays
                shutil.copyfile(source + suffix, self.path + suffix)
            writer.execute('ROLLBACK')
        finally:
            writer.close()
        self.assertTrue(Path(self.path + '-journal').is_file())
        store = self.open()
        self.assertEqual(len(self.members(store, self.contexts['c1'], 'snapshot')), 1)
        self.assertNotIn('partial', self.tables())
        self.assertFalse(Path(self.path + '-journal').exists())

    def test_a_file_with_a_version_number_and_a_hot_journal_does_not_open(self):
        """MIG-STG-7: SQLite recovers a file with a rollback journal at the open of a read-write connection. If
        the recovered file has a version number, the open fails, and the store adds no table."""
        db = sqlite3.connect(self.path, isolation_level=None)
        try:
            db.execute('PRAGMA user_version = 2')
            db.execute('PRAGMA cache_size = 1')
            db.execute('BEGIN IMMEDIATE')
            db.execute('CREATE TABLE partial (value TEXT)')
            db.executemany('INSERT INTO partial VALUES (?)', (('x' * 3000,) for _ in range(200)))
            copy = str(Path(self.folder.name) / 'copy.sqlite')
            for suffix in ('', '-journal'):
                shutil.copyfile(self.path + suffix, copy + suffix)
            db.execute('ROLLBACK')
        finally:
            db.close()
        for suffix in ('', '-journal'):
            shutil.copyfile(copy + suffix, self.path + suffix)
        with self.assertRaises(UnsupportedStore):
            Store(self.path)
        self.assertEqual(self.tables() & {'partial', 'context_removed'}, set())

    def test_the_release_store_has_each_stored_form(self):
        """The release store has the definition and each stored form: the definition names the commit of
        release 0.6.0."""
        definition = json.loads((RELEASE / 'release.json').read_text())
        self.assertEqual(definition['commit'], '818ecee28bc4a262f81f6a730ef443b8a2f7fd78')
        for name in ('reference/writer.sqlite', 'reference/device.sqlite', 'reference/output.sqlite', 'reference/contexts.json',
                     'backend/postgresql.sql', 'backend/contexts.json', 'device/device.sqlite', 'device/output.sqlite',
                     'device/contexts.json', 'bundles/x1.json', 'bundles/x2.json'):
            self.assertTrue((RELEASE / name).is_file(), name)


class LayeredRecord(unittest.TestCase):
    """The record of a layered read context after a second run (MIG-STG-1, REL-RMV-13, LYR-PRE-1)."""

    def test_a_second_run_writes_no_row_for_an_object_under_a_replaced_unit(self):
        """The layer replaces the unit `a`, so the evidence record of `a` is not a member. A `put` added the record
        again before the open, so the open does not report it. The record of the unit `b` and the reading that it
        supports are removed at the open, and the open reports them. The walk reaches the reading only through the
        removed record of `b`. A second run of the record gives the same two rows: the walk goes on through a removed
        object, and it does not go past a replaced unit, which is not a member and has no removal record."""
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        path = str(Path(folder.name) / 'writer.sqlite')
        store = Store(path)
        desc = lambda kind, **fields: {'descriptor_profile': BASE, 'kind': kind, **fields}  # noqa: E731
        obj, data = payload('Source text.')
        source = put_ref(store, desc('source', payload=obj), data)
        reading = put_ref(store, desc('reading', source=source, producer='sample/reader/v1',
                                      coverage_profile='sample/coverage/v1', payload=obj), data)

        def unit(name, text):
            obj, data = payload(text)
            note = put_ref(store, desc('artifact', artifact_type='sample/note/v1', payload=obj), data)
            record = desc('evidence', subject=note, supports=reading, origin='sample/editor/v1')
            ref = put_ref(store, record)
            relations = put_ref(store, desc('relation-set', members=[ref]))
            binding = put_ref(store, desc('binding-set', parameters={'text': text}))
            return put_ref(store, desc('knowledge-unit', logical_id=name, binding_set=binding, narratives=[note],
                                       relation_sets=[relations])), record, ref

        replaced, record_a, removed_a = unit('a', 'Text of a.')
        kept, _, removed_b = unit('b', 'Text of b.')
        new, _, _ = unit('a', 'New text of a.')
        made = store.call('create_snapshot', {'collection': 'sample-parts', 'units': sorted([replaced, kept])})
        self.assertEqual(made['status'], 'ok', made)
        base = made['items'][0]['ref']
        layer = put_ref(store, desc('layer', base='sample-parts', scope='scope-1', units=[new]))
        remove = lambda ref: store.call('remove', {'ref': ref, 'reason': 'sample request'})['status']  # noqa: E731
        self.assertEqual(remove(removed_a), 'ok')
        self.assertEqual(put_ref(store, record_a), removed_a)  # a `put` adds the record of `a` again
        self.assertEqual((remove(removed_b), remove(reading)), ('ok', 'ok'))
        opened = store.call('open_context', {'roots': [base], 'layer': {'ref': layer, 'scope': 'scope-1'}})
        self.assertEqual(codes(opened), ('ok', []))
        context, reported = opened['context'], opened['items'][0]['removed']
        self.assertEqual(reported, sorted([removed_b, reading]))
        store.close()
        db = sqlite3.connect(path)
        try:
            rows = lambda: sorted(db.execute('SELECT context, ref FROM context_removed'))  # noqa: E731
            self.assertEqual(rows(), [(context, ref) for ref in reported])
            with db:  # the state of a context that an earlier release opened: no record, and no row in `migrations`
                db.execute('DELETE FROM context_removed')
                db.execute('DELETE FROM migrations')
            Store(path).close()
            self.assertEqual(rows(), [(context, ref) for ref in reported])
        finally:
            db.close()


class ReadOnlyReleasePair(unittest.TestCase):
    """BUN-RO-1 to BUN-RO-4: an earlier device store reads its existing context without a write."""

    def copy_pair(self, folder):
        files = [Path(folder) / name for name in ('device.sqlite', 'output.sqlite')]
        for path in files:
            shutil.copyfile(RELEASE / 'reference' / path.name, path)
        return files

    def test_reads_and_refusals_preserve_both_files(self):
        source = RELEASE / 'reference'
        context = json.loads((source / 'contexts.json').read_text())['device']['dc1']
        bundle = json.loads((RELEASE / 'bundles' / 'x1.json').read_text())
        root = bundle['roots'][0]
        artifact = next('sha256:' + hashlib.sha256(text.encode()).hexdigest()
                        for text in bundle['descriptors'] if json.loads(text)['kind'] == 'artifact')
        reads = [('get', {'context': context, 'refs': [root, artifact]}),
                 ('read', {'context': context, 'ref': artifact}),
                 ('search_text', {'context': context, 'query': 'seal'}),
                 ('export', {'context': context, 'roots': [root]}),
                 ('active_set', {}),
                 ('get', {'context': 'absent', 'refs': [root]})]
        with tempfile.TemporaryDirectory() as usual_dir, tempfile.TemporaryDirectory() as read_only_dir:
            usual_device, usual_output = self.copy_pair(usual_dir)
            device, output = self.copy_pair(read_only_dir)

            def digests():
                return [hashlib.sha256(path.read_bytes()).digest() for path in (device, output)]

            before = digests()
            with contextlib.closing(Store(str(usual_device), role='device', output_path=str(usual_output))) as usual:
                with contextlib.closing(Store(str(device), role='device', output_path=str(output),
                                              read_only=True, debug=True)) as reader:
                    for op, request in reads:
                        with self.subTest(operation=op):
                            self.assertEqual(reader.call(op, request), usual.call(op, request))
                            self.assertEqual(digests(), before)
                    mode, role = 'read_only_mode', 'unsupported_role'
                    refusals = [(op, mode, mode) for op in ('open_context', 'close_context', 'import',
                                                          'execution_inputs', 'build_inputs')]
                    refusals += [('remove', role, role), ('producer_put', 'producer_section_absent', 'producer_section_absent')]
                    refusals += [(op, 'read_only_store', mode) for op in ('put', 'create_snapshot', 'create_candidate', 'publish')]
                    refusals += [(op, mode, role) for op in ('activate_set', 'gc_collect')]
                    # STS-MAL-5 and BUN-RO-3: the role and mode checks precede request validation.
                    for column, store in enumerate((reader, reader.output)):
                        for op, *reasons in refusals:
                            with self.subTest(role=store.role, operation=op):
                                result = store.call(op, None)
                                self.assertEqual(codes(result), ('unsupported', [reasons[column]]))
                                self.assertEqual(result['items'], [])
                                self.assertNotIn('lock', result)
                        self.assertEqual(codes(store.call('get', None)), ('failed', ['field_type']))
                        self.assertEqual(codes(store.call('get', reads[-1][1])), ('failed', ['context_expired']))
                        with self.assertRaises(sqlite3.OperationalError) as raised:
                            store.db.execute('CREATE TABLE sample_test (x)')
                        self.assertEqual(raised.exception.sqlite_errorcode, sqlite3.SQLITE_READONLY)
            self.assertEqual(digests(), before)

    def test_read_only_files_without_removal_tables(self):
        """BUN-RO-2: an earlier file with no removal tables has no removal count or records."""
        contexts = json.loads((RELEASE / 'reference' / 'contexts.json').read_text())
        root = json.loads((RELEASE / 'bundles' / 'x1.json').read_text())['roots'][0]
        with tempfile.TemporaryDirectory() as folder:
            device, output = self.copy_pair(folder)
            with contextlib.closing(Store(str(device), role='device', output_path=str(output))) as usual:
                opened = usual.output.call('open_context', {'roots': [root]})
                self.assertEqual(codes(opened), ('ok', []))
                saved = [contexts['device']['dc1'], opened['context']]
                fingerprints = [store.fingerprint() for store in (usual, usual.output)]
            for path in (device, output):
                with contextlib.closing(sqlite3.connect(path)) as db:
                    db.executescript('DROP TABLE removal_epoch; DROP TABLE removals;')
            before = [path.read_bytes() for path in (device, output)]
            with contextlib.closing(Store(str(device), role='device', output_path=str(output),
                                          read_only=True, debug=True)) as reader:
                for store, context, fingerprint in zip((reader, reader.output), saved, fingerprints):
                    with self.subTest(role=store.role):
                        result = store.call('export', {'context': context, 'roots': [root]})
                        self.assertEqual(codes(result), ('ok', []))
                        self.assertEqual(result['bundle']['roots'], [root])
                        self.assertEqual(store.fingerprint(), fingerprint)
            self.assertEqual([path.read_bytes() for path in (device, output)], before)

    def test_read_only_context_requires_capabilities(self):
        """DEV-LAY-3: the open succeeds, but a context read requires the stored capabilities."""
        context = json.loads((RELEASE / 'reference' / 'contexts.json').read_text())['device']['dc1']
        with tempfile.TemporaryDirectory() as folder:
            device, output = self.copy_pair(folder)
            with contextlib.closing(sqlite3.connect(device)) as db:
                db.execute('ALTER TABLE contexts DROP COLUMN capabilities')
            with contextlib.closing(Store(str(device), role='device', output_path=str(output), read_only=True)) as reader:
                self.assertEqual(codes(reader.call('list_items', {'context': context})), ('failed', ['storage_error']))

    @unittest.skipIf(os.geteuid() == 0, 'root can write to the directory')
    def test_read_only_wal_in_directory_without_write_permission(self):
        """SQLite: WAL needs sidecar files that SQLite cannot create in this directory."""
        with tempfile.TemporaryDirectory() as folder:
            device, output = self.copy_pair(folder)
            paths = (device, output)
            for path in paths:
                with contextlib.closing(sqlite3.connect(path)) as db:
                    self.assertEqual(db.execute('PRAGMA journal_mode = WAL').fetchone(), ('wal',))
            directory = Path(folder)
            self.assertEqual(set(directory.iterdir()), set(paths))
            before = [path.read_bytes() for path in paths]
            directory.chmod(0o500)
            try:
                with self.assertRaises(sqlite3.OperationalError), contextlib.closing(
                        Store(str(device), role='device', output_path=str(output), read_only=True)):
                    pass
                self.assertEqual(set(directory.iterdir()), set(paths))
                self.assertEqual([path.read_bytes() for path in paths], before)
            finally:
                directory.chmod(0o700)

    def test_open_does_not_create_a_file(self):
        with tempfile.TemporaryDirectory() as folder:
            device, output = (Path(folder) / name for name in ('device.sqlite', 'output.sqlite'))
            shutil.copyfile(RELEASE / 'reference' / device.name, device)
            with self.assertRaises(sqlite3.OperationalError):
                Store(str(device), role='device', output_path=str(output), read_only=True)
            self.assertFalse(output.exists())


if __name__ == '__main__':
    unittest.main()
