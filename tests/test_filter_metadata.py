"""The filter metadata profile: an OverlaySet root and the export option (FMD-PRF-1 to FMD-DEV-1, #203)."""
from __future__ import annotations

import json
import unittest

from support import BASE, Store, put_ref, revision

FMD = 'aavanam/filter-metadata/v1'
BASE_ONLY = ()
NORTH = {'equals': {'branch': 'north'}, 'precedence': ['reviewed']}


def overlay(store, subject: str, values, precedence: str | None = None) -> str:
    desc = {'descriptor_profile': BASE, 'kind': 'overlay', 'subject': subject, 'origin': 'sample-producer', 'values': values}
    if precedence:
        desc['precedence'] = precedence
    return put_ref(store, desc)


def unit(store, logical_id: str) -> str:
    bset = put_ref(store, {'descriptor_profile': BASE, 'kind': 'binding-set', 'bindings': {}, 'logical_id': f'bindings:{logical_id}'})
    return put_ref(store, {'descriptor_profile': BASE, 'kind': 'knowledge-unit', 'logical_id': logical_id, 'binding_set': bset})


def overlay_set(store, members: list[str]) -> str:
    return put_ref(store, {'descriptor_profile': BASE, 'kind': 'overlay-set', 'members': members})


class FilterMetadataTest(unittest.TestCase):
    def setUp(self):
        self.store = Store(debug=True)
        self.addCleanup(self.store.close)
        s = self.store
        self.u1, self.u2, self.u3 = unit(s, 'rule-1'), unit(s, 'rule-2'), unit(s, 'rule-3')
        self.o1 = overlay(s, self.u1, {'branch': 'north', 'member_type': 'student'}, precedence='reviewed')
        self.o1b = overlay(s, self.u1, {'branch': 'south'}, precedence='draft')  # a candidate that the filter tier drops
        self.o2 = overlay(s, self.u2, {'branch': 'north', 'member_type': 'staff'})
        self.o2x = overlay(s, self.u2, {'shelf': 4})  # no filter key
        self.o2v = overlay(s, self.u2, ['branch'])  # `values` is not an object
        self.o3 = overlay(s, self.u3, {'branch': 'south'})
        self.os = overlay_set(s, [self.o1, self.o1b, self.o2, self.o2x, self.o2v, self.o3])
        snap = s.call('create_snapshot', {'collection': 'sample-rules', 'units': [self.u1, self.u2, self.u3], 'overlay_sets': [self.os]})
        self.assertEqual(snap['status'], 'ok', snap)
        self.snap = snap['items'][0]['ref']
        self.context = s.call('open_context', {'roots': [self.snap]})['context']

    def export(self, **extra) -> dict:
        return self.store.call('export', {'context': self.context, 'roots': [self.snap], **extra})

    def test_the_option_writes_one_overlay_set_root(self):  # FMD-EXP-2, FMD-EXP-3
        flt = NORTH
        result = self.export(filter=flt, with_filter_metadata=True)
        self.assertEqual(result['status'], 'ok', result)
        made = {'descriptor_profile': BASE, 'kind': 'overlay-set', 'members': sorted([self.o1, self.o1b, self.o2])}
        m = revision(made)
        bundle = result['bundle']
        self.assertEqual(bundle['roots'], sorted([self.u1, self.u2, m]))
        self.assertIn(json.dumps(made, separators=(',', ':'), sort_keys=True), bundle['descriptors'])
        items = {i['ref']: i for i in result['items']}
        self.assertEqual({r for r, i in items.items() if i['matched']}, {self.u1, self.u2})
        self.assertEqual((items[m]['redistribution'], items[m]['withheld']), ('no_payload', False))
        self.assertFalse({self.o2x, self.o2v, self.o3, self.u3, self.os} & set(items))
        self.assertEqual(bundle['filter'], flt)

    def test_the_export_does_not_write_the_overlay_set(self):  # FMD-EXP-2
        rows = lambda: self.store.db.execute('SELECT ref FROM objects ORDER BY ref').fetchall()
        before = rows()
        result = self.export(filter=NORTH, with_filter_metadata=True)
        self.assertEqual(result['status'], 'ok', result)
        self.assertEqual(rows(), before)  # the writer store has no new object
        m = next(r for r in result['bundle']['roots'] if r not in (self.u1, self.u2))
        opened = self.store.call('open_context', {'roots': [m]})
        self.assertEqual((opened['status'], opened['items'][0]['reasons'][0]['code']), ('not_found', 'unknown_ref'))

    def test_false_is_the_same_as_no_option(self):  # FMD-EXP-1
        plain, off = self.export(filter=NORTH), self.export(filter=NORTH, with_filter_metadata=False)
        self.assertEqual(off['bundle'], plain['bundle'])
        self.assertEqual(plain['bundle']['roots'], sorted([self.u1, self.u2]))

    def test_the_form_of_the_option(self):  # FMD-EXP-1
        for extra, code in (({'filter': NORTH, 'with_filter_metadata': 'yes'}, 'field_type'),
                            ({'with_filter_metadata': True}, 'field_count')):
            result = self.export(**extra)
            self.assertEqual((result['status'], [r['code'] for r in result['reasons']], result['items']), ('failed', [code], []))
            self.assertNotIn('bundle', result)

    def test_an_overlay_set_root(self):  # FMD-ROT-1
        opened = self.store.call('open_context', {'roots': [overlay_set(self.store, [self.o3])]})
        self.assertEqual(opened['status'], 'ok', opened)
        listed = self.store.call('list_items', {'context': opened['context'], 'kinds': ['knowledge-unit'], 'filter': {'equals': {'branch': 'south'}}})
        self.assertEqual([i['ref'] for i in listed['items']], [self.u3])

    def test_two_overlay_sets_give_one_set_of_candidates(self):  # FMD-KEY-1
        a = overlay_set(self.store, [self.o1, self.o2])
        b = overlay_set(self.store, [self.o1, self.o1b])  # o1 is in both sets: one candidate
        opened = self.store.call('open_context', {'roots': [a, b]})
        listing = lambda flt: self.store.call('list_items', {'context': opened['context'], 'kinds': ['knowledge-unit'], 'filter': flt})
        conflict = listing({'equals': {'branch': 'north'}})  # no precedence: o1 and o1b are in one tier
        self.assertEqual(sorted(i['status'] for i in conflict['items']), ['ambiguous', 'ok'])
        self.assertIn({'code': 'overlay_conflict', 'refs': [self.u1]},
                      [{k: r[k] for k in ('code', 'refs')} for i in conflict['items'] for r in i['reasons']])
        self.assertEqual([i['ref'] for i in listing({'equals': {'branch': 'north'}, 'precedence': ['draft']})['items']], [self.u2])
        self.assertEqual(sorted(i['ref'] for i in listing({'equals': {'branch': 'south'}, 'precedence': ['draft']})['items']), [self.u1])

    def test_a_device_filters_the_bundle_again(self):  # FMD-CLS-1, FMD-DEV-1
        result = self.export(filter=NORTH, with_filter_metadata=True)
        narrow = {'equals': {'branch': 'north', 'member_type': 'student'}, 'precedence': ['reviewed']}
        on_writer = self.store.call('list_items', {'context': self.context, 'kinds': ['knowledge-unit'], 'filter': NORTH})
        device = Store(role='device')
        self.addCleanup(device.close)
        self.assertEqual(device.call('import', {'bundle': result['bundle']})['status'], 'ok')
        opened = device.call('open_context', {'roots': result['bundle']['roots']})
        self.assertEqual(opened['status'], 'ok', opened)
        listed = device.call('list_items', {'context': opened['context'], 'kinds': ['knowledge-unit'], 'filter': NORTH})
        self.assertEqual(listed['status'], 'ok', listed)
        self.assertEqual([i['ref'] for i in listed['items']], [i['ref'] for i in on_writer['items']])
        # member_type is not a filter key of the export, but the overlays about the matched units carry it (FMD-EXP-4).
        self.assertEqual([i['ref'] for i in device.call('list_items', {'context': opened['context'], 'kinds': ['knowledge-unit'],
                                                                      'filter': narrow})['items']], [self.u1])

    def test_a_store_of_the_base_profile(self):  # FMD-PRF-1, FMD-DEV-1
        result = self.export(filter=NORTH, with_filter_metadata=True)
        base = Store(profiles=BASE_ONLY)
        self.addCleanup(base.close)
        self.assertEqual(base.call('import', {'bundle': result['bundle']})['status'], 'ok')  # BUN-CLS-5: no kind check
        m = next(r for r in result['bundle']['roots'] if r not in (self.u1, self.u2))
        opened = base.call('open_context', {'roots': [m]})
        self.assertEqual((opened['status'], opened['items'][0]['reasons'][0]['code']), ('unsupported', 'unsupported_target_kind'))
        context = base.call('open_context', {'roots': [self.u1, self.u2]})['context']
        refused = base.call('export', {'context': context, 'roots': [self.u1], 'filter': NORTH, 'with_filter_metadata': True})
        self.assertEqual((refused['status'], [r['code'] for r in refused['reasons']]), ('failed', ['field_type']))
        listed = base.call('list_items', {'context': context, 'kinds': ['knowledge-unit'], 'filter': NORTH})
        self.assertEqual({i['status'] for i in listed['items']}, {'unresolved'})  # BUN-CLS-2: no overlay of M

    def test_activate_set_takes_an_overlay_set_root(self):  # FMD-ROT-1, BUN-SET-3
        result = self.export(filter=NORTH, with_filter_metadata=True)
        device = Store(role='device')
        self.addCleanup(device.close)
        device.call('import', {'bundle': result['bundle']})
        activated = device.call('activate_set', {'set_id': 'night-1', 'roots': result['bundle']['roots']})
        self.assertEqual(activated['status'], 'ok', activated)


if __name__ == '__main__':
    unittest.main()
