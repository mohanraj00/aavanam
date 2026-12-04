"""The integrity check of a store file of the Python reference (docs/how-to/check-a-store.md).

Run: python3 -m aavanam.integrity <store file> [--collection <name> | --section <name>] [--device <device file>]

The check reads each payload of the store, calculates its SHA-256 digest and compares it with the digest that
names the payload (IDN-CAN-2). It follows the references of each snapshot, and it checks that the store has each
object that they name. It opens the file in read-only mode, and it does not change the file.

A withheld payload (BUN-IMP-9) and a removed object (REL-RMV-7) are not problems. The report counts them apart.
For the file of a local output store, give the file of its device store in `--device`: the objects and the bytes
of the device store are not missing for the local output store (BUN-IMP-8).
The check is a command, not an operation of the contract. Its report form is experimental.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import pathlib
import sqlite3
import sys
from collections import deque

from . import descriptors as d
from .jsontext import loads

FORMAT = 'aavanam/store-check/v1'
TABLES = ('objects', 'edges', 'blobs')


def digest_of(data: bytes) -> str:
    return 'sha256:' + hashlib.sha256(data).hexdigest()


def descriptor(ref: str, text: str) -> dict:
    """Return the value of a stored descriptor. A descriptor can have deep nesting (KND-SCH-3), so the read has no
    limit of the depth."""
    value = loads(text)
    if not isinstance(value, dict):
        raise ValueError(f'the descriptor of {ref} is not a JSON object')
    return value


def connect(path: str) -> tuple[sqlite3.Connection, set[str]]:
    """Open a store file in read-only mode, in one read transaction. Return the connection and its table names."""
    file = pathlib.Path(path).resolve()
    if not file.is_file():
        raise ValueError(f'{path} is not a file')
    db = sqlite3.connect(file.as_uri() + '?mode=ro', uri=True, timeout=60, isolation_level=None)
    try:
        db.execute('PRAGMA query_only = ON')
        have = {name for (name,) in db.execute("SELECT name FROM sqlite_master WHERE type = 'table'")}
        if not set(TABLES) <= have:
            raise ValueError(f'{path} is not a store file')
        db.execute('BEGIN')  # one read transaction gives one state of the file to all the reads
    except BaseException:
        db.close()
        raise
    return db, have


def check(path: str, collection: str | None = None, section: str | None = None, device: str | None = None) -> dict:
    """Check the store file and return the report. The file must be a store file of this implementation.
    `device` is the file of the device store, if `path` is the file of its local output store."""
    if collection is not None and section is not None:
        raise ValueError('a check has one bound: a collection or a section')
    db, have = connect(path)
    try:
        if device is None:
            return report(db, have, collection, section)
        parent, parent_have = connect(device)
        try:
            return report(db, have, collection, section, parent, parent_have)
        finally:
            parent.close()
    finally:
        db.close()


def report(db: sqlite3.Connection, have: set[str], collection: str | None, section: str | None,
           parent: sqlite3.Connection | None = None, parent_have: frozenset[str] | set[str] = frozenset()) -> dict:
    bound = collection is not None or section is not None
    files = [(db, have)] + ([(parent, parent_have)] if parent is not None else [])  # BUN-IMP-8
    refs = {ref for (ref,) in db.execute('SELECT ref FROM objects')}
    removed = {ref for (ref,) in db.execute('SELECT ref FROM removals')} - refs if 'removals' in have else set()
    sections = dict(db.execute('SELECT collection, section FROM sections')) if 'sections' in have else {}
    snapshots = []
    for ref, text in db.execute("SELECT ref, descriptor FROM objects WHERE kind = 'snapshot' ORDER BY ref"):
        name = descriptor(ref, text).get('collection')
        if (collection is None or name == collection) and (section is None or sections.get(name) == section):
            snapshots.append(ref)

    # The references of each snapshot (KND-DEP-3). The walk follows the kept references of a removed object (REL-RMV-8).
    problems, gone = [], set()
    seen, todo = set(snapshots), deque(snapshots)
    while todo:
        source = todo.popleft()
        targets = {t for file, _ in files for (t,) in file.execute('SELECT target FROM edges WHERE source = ?', (source,))}
        for target in sorted(targets):
            if target in seen:
                continue
            seen.add(target)
            todo.append(target)
            if target in refs or (parent is not None and parent.execute('SELECT 1 FROM objects WHERE ref = ?', (target,)).fetchone()):
                continue
            if target in removed:
                gone.add(target)
            else:
                problems.append({'problem': 'missing_object', 'ref': target, 'from': source})

    # The payloads that the objects name. With a bound, the objects are the objects of the snapshots.
    objects = sorted(seen & refs) if bound else sorted(refs)
    named: dict[str, str] = {}  # each digest and the first object that names it
    for ref in objects:
        (text,) = db.execute('SELECT descriptor FROM objects WHERE ref = ?', (ref,)).fetchone()
        for payload in d.payloads(descriptor(ref, text)):
            named.setdefault(payload['digest'], ref)

    checked = set()

    def compare(key: str, data: bytes) -> None:
        checked.add(key)
        found = digest_of(bytes(data))
        if found != key:
            problems.append({'problem': 'payload_mismatch', 'digest': key, 'found': found})

    if bound:
        for key in sorted(named):
            row = db.execute('SELECT data FROM blobs WHERE digest = ?', (key,)).fetchone()
            if row:
                compare(key, row[0])
    else:  # each payload that this file keeps, also one that no object names
        for key, data in db.execute('SELECT digest, data FROM blobs ORDER BY digest'):
            compare(key, data)
    withheld = 0
    for key in sorted(set(named) - checked):
        row = parent.execute('SELECT data FROM blobs WHERE digest = ?', (key,)).fetchone() if parent is not None else None
        if row:
            compare(key, row[0])  # the bytes that the device store keeps for an object of its local output store
        elif any('deferred' in tables and file.execute('SELECT 1 FROM deferred WHERE digest = ? LIMIT 1', (key,)).fetchone()
                 for file, tables in files):
            withheld += 1  # BUN-IMP-9
        else:
            problems.append({'problem': 'missing_payload', 'digest': key, 'ref': named[key]})

    scope = {'collection': collection} if collection is not None else {'section': section} if section is not None else {}
    order = ('payload_mismatch', 'missing_payload', 'missing_object')
    problems.sort(key=lambda p: (order.index(p['problem']), p.get('digest', p.get('ref')), p.get('from', '')))
    return {'format': FORMAT, 'scope': scope,
            'counts': {'snapshots': len(snapshots), 'objects': len(objects), 'payloads': len(checked), 'withheld': withheld,
                       'removed': len(gone)},
            'problems': problems}


def main(argv: list[str] | None = None, out=None) -> int:
    """Print the report as JSON. Exit status 0: no problem. 1: one problem or more. 2: the check did not run."""
    parser = argparse.ArgumentParser(prog='python3 -m aavanam.integrity', description='Check the integrity of a store file.')
    parser.add_argument('store', help='the store file')
    bound = parser.add_mutually_exclusive_group()
    bound.add_argument('--collection', help='check only the snapshots of this collection')
    bound.add_argument('--section', help='check only the snapshots of the collections of this section')
    parser.add_argument('--device', help='the file of the device store, if the store file is the file of its local output store')
    args = parser.parse_args(argv)
    try:
        result = check(args.store, args.collection, args.section, args.device)
    except Exception as error:  # each error of the check has this report, and the command gives no traceback
        print(f'the check did not run: {str(error) or type(error).__name__}', file=sys.stderr)
        return 2
    print(json.dumps(result, indent=2, sort_keys=True, ensure_ascii=False), file=out or sys.stdout)
    return 1 if result['problems'] else 0


if __name__ == '__main__':
    sys.exit(main())
