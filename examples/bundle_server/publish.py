"""The release step of the catalog: export a bundle, sign its root statement, and copy the files to a mirror folder.

This step runs on the catalog server, which holds the signing keys. The bundle server holds no key: it only serves the
files that this step writes. The step also writes the root key and the key set to a separate folder. A reader gets
them through a channel that it trusts (SGN-KEY-2). The distribution of the keys is outside this example.

The keys are the test keys of conformance/signer.py. Their seeds are a function of their names, so they are not
secrets. A real release uses its own signing tool and a secret key.

Run: python3 publish.py --folder mirror --keys keys
"""
from __future__ import annotations

import argparse
import base64
import hashlib
import json
import sys
from pathlib import Path

from aavanam import Store
from aavanam.store import signed_bytes  # the signed bytes of a statement or a key set (SGN-SIG-1, SGN-STM-3)

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / 'conformance'))
import signer  # noqa: E402 (the test signer of the repository; see the module docstring)

BASE = 'aavanam/base/v1'
ROOT_SEED = signer.seed_of('example catalog root')
SIGNING_KEY_ID = 'catalog-2026'
SIGNING_SEED = signer.seed_of('example catalog signing key')


def text(data: bytes) -> str:
    return base64.b64encode(data).decode('ascii')


def put(store: Store, descriptor: dict, payloads: dict | None = None) -> str:
    out = store.call('put', {'descriptors': [json.dumps(descriptor)], 'payloads': payloads or {}})
    if out['status'] != 'ok':
        sys.exit(f'put: {out["status"]} {out["reasons"]}')
    return out['items'][0]['ref']


def export_catalog(records: list[dict], feed: str) -> dict:
    """Put one knowledge unit for each record, make a snapshot of the collection and export its bundle (BUN-EXP-2)."""
    store = Store()
    units = []
    for record in records:
        data = f'Title: {record["title"]}\nShelf: {record["shelf"]}\n'.encode('utf-8')
        digest = 'sha256:' + hashlib.sha256(data).hexdigest()
        payload = {'digest': digest, 'media_type': 'text/plain', 'size': len(data)}
        doc = put(store, {'descriptor_profile': BASE, 'kind': 'artifact', 'artifact_type': 'example/catalog-record/v1',
                          'payload': payload}, {digest: text(data)})
        bindings = put(store, {'descriptor_profile': BASE, 'kind': 'binding-set', 'bindings': {'record': doc}})
        units.append(put(store, {'descriptor_profile': BASE, 'kind': 'knowledge-unit', 'binding_set': bindings}))
    made = store.call('create_snapshot', {'collection': feed, 'units': units})
    if made['status'] != 'ok':
        sys.exit(f'create_snapshot: {made["status"]} {made["reasons"]}')
    snapshot = made['items'][0]['ref']
    context = store.call('open_context', {'roots': [snapshot]})['context']
    out = store.call('export', {'context': context, 'roots': [snapshot]})
    if out['status'] != 'ok':
        sys.exit(f'export: {out["status"]} {out["reasons"]}')
    return out['bundle']


def statement_of(bundle: dict, time: str) -> dict:
    """The statement names each field of the bundle except `format`, `descriptors` and `payloads` (SGN-STM-2)."""
    statement = {'format': 'aavanam-root-statement/v1', 'roots': bundle['roots'], 'time': time, 'key_id': SIGNING_KEY_ID}
    statement.update({f: bundle[f] for f in ('base', 'filter', 'withheld') if f in bundle})
    statement['signature'] = text(signer.sign(SIGNING_SEED, signed_bytes(statement)))
    return statement


def key_set() -> dict:
    """A key set with one signing key, signed by the root key (SGN-KEY-4)."""
    document = {'format': 'aavanam-statement-keys/v1', 'version': 1,
                'keys': [{'key_id': SIGNING_KEY_ID, 'public_key': text(signer.public_key(SIGNING_SEED))}]}
    document['signature'] = text(signer.sign(ROOT_SEED, signed_bytes(document)))
    return document


def main():
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument('--folder', required=True, type=Path, help='the mirror folder that the bundle server serves')
    parser.add_argument('--keys', required=True, type=Path, help='the folder for the root key and the key set')
    parser.add_argument('--feed', default='catalog', help='the feed name and the collection name')
    parser.add_argument('--records', default=Path(__file__).with_name('catalog.json'), type=Path)
    parser.add_argument('--time', default='2026-12-01T02:00:00Z', help='the UTC time of the export (SGN-STM-1)')
    args = parser.parse_args()

    bundle = export_catalog(json.loads(args.records.read_text(encoding='utf-8')), args.feed)
    data = json.dumps(bundle, sort_keys=True, separators=(',', ':')).encode('utf-8')
    hexdigest = hashlib.sha256(data).hexdigest()
    for kind, body in (('bundles', data), ('statements', json.dumps(statement_of(bundle, args.time), indent=1).encode('utf-8'))):
        path = args.folder / kind / 'sha256' / hexdigest
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(body)
    index_path = args.folder / 'index.json'
    index = json.loads(index_path.read_text(encoding='utf-8')) if index_path.exists() else {'format': 'example-bundle-index/v1', 'feeds': {}}
    index['feeds'][args.feed] = 'sha256:' + hexdigest
    index_path.write_text(json.dumps(index, indent=1, sort_keys=True) + '\n', encoding='utf-8')

    args.keys.mkdir(parents=True, exist_ok=True)
    (args.keys / 'root.key').write_text(text(signer.public_key(ROOT_SEED)) + '\n', encoding='utf-8')
    (args.keys / 'keyset.json').write_text(json.dumps(key_set(), indent=1) + '\n', encoding='utf-8')
    print(f'published {args.feed} sha256:{hexdigest} roots {" ".join(bundle["roots"])}')


if __name__ == '__main__':
    main()
