"""Make the bundle of the size and speed note (reference/browser/bench/README.md) with the Python reference store.

The bundle has one snapshot of `records` knowledge units. Each unit binds one text artifact (`text/plain`) of about
`size` bytes of pseudo-words. The phrase `amber harbor` is in each 100th artifact, and the syllables cannot make
these two words. The bytes come from the seed only, so two runs make the same bundle.

Run from the root of the repository:

    PYTHONPATH=src python3 -B reference/browser/bench/bundle.py --records 2000 --out "$TMPDIR/bench-bundle.json"
"""
from __future__ import annotations

import argparse
import base64
import hashlib
import json
import random
import sys

from aavanam import Store

BASE = 'aavanam/base/v1'
SYLLABLES = ['ka', 'lo', 'mi', 'nu', 'pe', 'ri', 'so', 'tu', 'va', 'ze']


def text(rng: random.Random, size: int, marked: bool) -> bytes:
    words = []
    while sum(len(w) + 1 for w in words) < size:
        words.append(''.join(rng.choice(SYLLABLES) for _ in range(rng.choice((2, 3)))))
    if marked:
        words[len(words) // 2:len(words) // 2] = ['amber', 'harbor']
    return (' '.join(words) + '\n').encode('ascii')


def put(store: Store, descriptor: dict, payloads: dict | None = None) -> str:
    out = store.call('put', {'descriptors': [json.dumps(descriptor)], 'payloads': payloads or {}})
    if out['status'] != 'ok':
        sys.exit(f'put: {out["status"]} {out["reasons"]}')
    return out['items'][0]['ref']


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument('--records', type=int, default=2000)
    parser.add_argument('--size', type=int, default=1024, help='the approximate size of each text artifact in bytes')
    parser.add_argument('--seed', type=int, default=1)
    parser.add_argument('--out', required=True)
    args = parser.parse_args()
    rng = random.Random(args.seed)
    store = Store()
    units, docs = [], []
    for i in range(args.records):
        data = text(rng, args.size, i % 100 == 0)
        digest = 'sha256:' + hashlib.sha256(data).hexdigest()
        payload = {'digest': digest, 'media_type': 'text/plain', 'size': len(data)}
        doc = put(store, {'descriptor_profile': BASE, 'kind': 'artifact', 'artifact_type': 'example/record/v1',
                          'payload': payload}, {digest: base64.b64encode(data).decode('ascii')})
        bindings = put(store, {'descriptor_profile': BASE, 'kind': 'binding-set', 'bindings': {'record': doc}})
        units.append(put(store, {'descriptor_profile': BASE, 'kind': 'knowledge-unit', 'binding_set': bindings}))
        docs.append(doc)
    made = store.call('create_snapshot', {'collection': 'records', 'units': units})
    if made['status'] != 'ok':
        sys.exit(f'create_snapshot: {made["status"]} {made["reasons"]}')
    snapshot = made['items'][0]['ref']
    context = store.call('open_context', {'roots': [snapshot]})['context']
    out = store.call('export', {'context': context, 'roots': [snapshot]})
    if out['status'] != 'ok':
        sys.exit(f'export: {out["status"]} {out["reasons"]}')
    with open(args.out, 'w', encoding='utf-8') as f:
        json.dump({'bundle': out['bundle'], 'snapshot': snapshot, 'doc': docs[len(docs) // 2]}, f)


if __name__ == '__main__':
    main()
