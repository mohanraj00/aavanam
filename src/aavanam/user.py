"""The reference of the user store profile (document 28): the changed records of one user, with an erase.

It is a separate store with a separate file. It has no read context, no catalog and no bundle (USR-ISO-1)."""
from __future__ import annotations

import base64
import binascii
import itertools
import json
import pathlib
import secrets
import sqlite3
import threading
from datetime import datetime, timezone

from ._user_seal import KeyRefused, Plain, Sealed, canonical
from .descriptors import is_int
from .jsontext import valid_string
from .statuses import BASE_OPERATIONS, REASON_STATUS, RESERVED
from .store import first_status, reason

PROFILE = 'aavanam/user-store/v1'
FORMS_OF_FILE = {28001: 'plain', 28003: 'sealed', 28005: 'plain', 28007: 'sealed'}  # the user_version of the file. A knowledge store refuses a file with a version (MIG-STG-7, USR-ISO-3)
SCHEMA = """
CREATE TABLE store (one INTEGER PRIMARY KEY CHECK (one = 1), store_id TEXT NOT NULL, generation INTEGER NOT NULL,
  generation_id TEXT NOT NULL, sequence INTEGER NOT NULL, last_number INTEGER NOT NULL, writer TEXT, writer_start REAL, writer_life INTEGER);
CREATE TABLE revisions (key TEXT NOT NULL, revision INTEGER NOT NULL, state TEXT NOT NULL, type TEXT, value BLOB,
  sources TEXT, request TEXT, PRIMARY KEY (key, revision));
CREATE TABLE requests (request TEXT PRIMARY KEY, number INTEGER UNIQUE, state TEXT NOT NULL, intent_type TEXT, input BLOB,
  affects TEXT, intent_sources TEXT, type TEXT, decision BLOB, sources TEXT, writes TEXT, erases TEXT, sequence INTEGER,
  generation TEXT);
CREATE TABLE erases (sequence INTEGER NOT NULL, position INTEGER NOT NULL, key TEXT NOT NULL, revision INTEGER NOT NULL,
  generation TEXT NOT NULL, PRIMARY KEY (sequence, position));
"""

SUPERSEDED = 4  # a read-only store adds this to its user_version and has a table more, so an earlier release does not open it (USR-WRT-7)


class WrongStore(Exception):
    """The file is not a user store of this form (USR-ISO-3)."""


class Refusal(Exception):
    """The reason of an outcome of the operation as a whole (STS-ENV-3 rule 1)."""


def text(value) -> bool:
    return isinstance(value, str) and value != '' and valid_string(value)


def data(value) -> bool:
    if not isinstance(value, str):
        return False
    try:
        return base64.b64encode(base64.b64decode(value, validate=True)).decode() == value
    except (binascii.Error, ValueError):
        return False


def at_least(least: int):
    return lambda value: is_int(value) and least <= value <= 2 ** 53 - 1


def one_of(*values):
    return lambda value: isinstance(value, str) and value in values


class Many:
    """A list of objects with one of the forms. `once` is true for a set."""

    def __init__(self, *forms, least: int = 0, once: bool = False):
        self.forms, self.least, self.once = forms, least, once


class Form:
    """The required and the optional fields of an object, with the check of each value (USR-PRF-7)."""

    def __init__(self, optional: dict | None = None, **required):
        self.required, self.fields = required, {**required, **(optional or {})}

    def check(self, value: dict) -> None:
        if set(value) - set(self.fields):
            raise Refusal('unknown_field')
        if set(self.required) - set(value):
            raise Refusal('field_count')
        for name, want in self.fields.items():
            if name not in value:
                continue
            got = value[name]
            if isinstance(want, Many):
                if not isinstance(got, list) or len(got) < want.least or not all(isinstance(x, dict) for x in got):
                    raise Refusal('field_type')
            elif not want(got):
                raise Refusal('field_type')
        for name, want in self.fields.items():
            if name in value and isinstance(want, Many):
                for entry in value[name]:
                    want.forms[-1 if 'request' in entry else 0].check(entry)  # USR-REC-6: a source has two forms
                if want.once and len({canonical(x) for x in value[name]}) < len(value[name]):
                    raise Refusal('field_type')


def below(least: int):
    return lambda value: at_least(least)(value) and value <= 2 ** 53 - 2  # a restore adds 1 (USR-BAK-6)


def nested(form: Form, null: bool = False):
    """The check of a value that is an object of a form, or null."""
    def check(value) -> bool:
        if value is None or not isinstance(value, dict):
            return null and value is None
        try:
            form.check(value)
        except Refusal:
            return False
        return True
    return check


def sized(count: int):
    return lambda value: data(value) and len(base64.b64decode(value)) == count


def texts(least: int = 0, values=None):
    def check(value) -> bool:
        return (isinstance(value, list) and len(value) >= least and all(text(x) and (values is None or x in values) for x in value)
                and len(set(value)) == len(value))
    return check


SOURCES = Many(Form(key=text, revision=at_least(1)), Form(request=text), once=True)
GENERATION = nested(Form(number=below(1), id=text))
ERASE = {'key': text, 'revision': at_least(1), 'sequence': below(1), 'generation': GENERATION}
LIMIT = {'limit': at_least(1)}
STATES = ('open', 'committed', 'acknowledged', 'erased')
FORMS = {
    'user_info': Form(),
    'user_acquire': Form({'grant': text}, life=at_least(1)),
    'user_release': Form(grant=text),
    'user_intent': Form({'number': at_least(1), 'grant': text}, request=text, type=text, input=data, affects=texts(), sources=SOURCES),
    'user_commit': Form(grant=text, request=text, intent=one_of('stored', 'none'), type=text, decision=data, sources=SOURCES,
                        writes=Many(Form(key=text, expected=at_least(0), type=text, value=data, sources=SOURCES)),
                        erases=Many(Form(key=text, expected=at_least(0)))),
    'user_ack': Form(grant=text, request=text),
    'user_get': Form(reads=Many(Form({'revision': at_least(1)}, key=text), least=1)),
    'user_list': Form({'prefix': lambda v: v == '' or text(v), 'after': lambda v: v == '' or text(v), **LIMIT}),
    'user_request': Form({'request': text, 'number': at_least(1)}),
    'user_requests': Form({'states': texts(1, STATES), 'after': at_least(0), **LIMIT}),
    'user_erases': Form({'after': at_least(0), **LIMIT}),
    'user_export': Form({'file_id': sized(16)}, key=sized(32)),
    'user_restore': Form(key=sized(32), file=data, expected_store_id=text, erase_list=Many(Form(store_id=text, **ERASE)), newest_generation=below(0)),
    'user_supersede': Form(store_id=text, generation=GENERATION),
}
OF_WRITER = {'user_acquire', 'user_release', 'user_commit', 'user_ack'}  # the operations of the writer role (USR-WRT-5)
WRITES = OF_WRITER | {'user_intent', 'user_restore', 'user_supersede'}


def encoded(value: bytes) -> str:
    return base64.b64encode(value).decode()


def in_order(sources: list) -> str:
    """The canonical text of a set of sources. Two equal sets have one text."""
    return canonical(sorted(sources, key=canonical))


class UserStore:
    """One user store in one SQLite file (USR-PRF-4). `create=False` refuses a file that does not exist.

    A `key` of 32 bytes selects the sealed form at the create, and each later open needs it (USR-SEA-1, USR-SEA-3). Use
    a different key for each store: with one key, the file of one store opens in the place of the other. The
    cipher of this reference is for the conformance vectors only (_user_seal.py)."""

    def __init__(self, path: str = ':memory:', *, create: bool = True, debug: bool = False, key: bytes | None = None):
        if key is not None and len(key) != 32:
            raise KeyRefused('a key has 32 bytes')
        self.debug = debug  # raise in place of storage_error, for tests
        self.clock = lambda: datetime.now(timezone.utc)  # the store clock of a grant (USR-WRT-2)
        self.mutex = threading.RLock()
        memory = path == ':memory:'
        if not memory and pathlib.Path(path).exists() and pathlib.Path(path).stat().st_size:
            self.examine(path, key)  # a refused open does not change the file (USR-ISO-3)
        elif not create:
            raise WrongStore('there is no user store file at the path')
        self.db = sqlite3.connect(path, timeout=60, isolation_level=None, check_same_thread=False)
        try:
            # With these two settings, an erased value leaves no bytes in the file, and the end of the commit deletes the
            # journal. Thus no cleanup stays after a commit (USR-ERS-3, USR-SEA-7).
            self.db.execute('PRAGMA secure_delete = ON')
            self.db.execute('PRAGMA temp_store = MEMORY')
            if self.db.execute('PRAGMA journal_mode = DELETE').fetchone()[0] != ('memory' if memory else 'delete'):
                raise WrongStore('the file does not permit the journal mode DELETE')
            self.content = Sealed(self.db, key) if key is not None else Plain()
            self.db.execute('BEGIN IMMEDIATE')
            if not self.db.execute('PRAGMA user_version').fetchone()[0]:
                if self.db.execute('SELECT 1 FROM sqlite_master LIMIT 1').fetchone():
                    raise WrongStore('the file has tables of a different store')
                for statement in SCHEMA.split(';')[:-1]:
                    self.db.execute(statement)
                self.db.execute('INSERT INTO store VALUES (1, ?, 1, ?, 0, 0, NULL, NULL, NULL)', (secrets.token_hex(16), secrets.token_hex(16)))
                if key is not None:
                    self.db.execute(Sealed.SCHEMA)
                    self.content.renew()
                self.db.execute(f'PRAGMA user_version = {28001 if key is None else 28003}')
            self.content.sync()
            self.db.execute('COMMIT')
        except BaseException:
            self.db.close()
            raise

    @staticmethod
    def form(uri: str, key: bytes | None) -> None:
        """Check the form of a file and, if `key` is not None, the key. This does not change the file."""
        db = sqlite3.connect(uri, uri=True, timeout=60)
        try:
            found = db.execute('PRAGMA user_version').fetchone()[0]
            if found not in FORMS_OF_FILE:
                raise WrongStore(f'the file has the form version {found}, not one of {sorted(FORMS_OF_FILE)}')
            if (FORMS_OF_FILE[found] == 'sealed') != (key is not None):
                raise KeyRefused(f'the store is {FORMS_OF_FILE[found]}')
            if key:
                Sealed(db, key).sync()
        finally:
            db.close()

    @staticmethod
    def examine(path: str, key: bytes | None) -> None:
        uri = pathlib.Path(path).resolve().as_uri() + '?mode=ro'
        try:
            try:
                UserStore.form(uri, key)
            except sqlite3.OperationalError as e:
                if e.sqlite_errorcode != sqlite3.SQLITE_READONLY_ROLLBACK:
                    raise
                # A process stopped in a transaction, and a read-only connection cannot apply its journal. This reads the
                # form as it is in the file. The open for a write then applies the journal (USR-CMT-8) and checks the key,
                # because the stop can be in a change of the key.
                UserStore.form(uri + '&immutable=1', key and b'')
        except sqlite3.DatabaseError as e:
            raise WrongStore('the file is not a SQLite file that this process can read') from e

    def close(self) -> None:
        with self.mutex:
            self.db.close()
            self.content = None  # each later operation fails (USR-SEA-9)

    def change_key(self, key: bytes) -> None:
        """Protect the data key of a sealed store with a different key of the application. The data key stays, so this
        does not remove the access of a person who had the earlier key (USR-SEA-3)."""
        if len(key) != 32 or not isinstance(self.content, Sealed):
            raise KeyRefused('only a sealed store has a key, and a key has 32 bytes')
        with self.mutex:
            self.db.execute('BEGIN IMMEDIATE')
            earlier = self.content.key
            try:
                self.content.change(key)
                self.db.execute('COMMIT')
            except BaseException:
                self.content.key = earlier
                if self.db.in_transaction:
                    self.db.execute('ROLLBACK')
                raise

    def fingerprint(self) -> str:
        """The full logical state, for a test that compares it. The writer role is not a part (USR-ID-3)."""
        with self.mutex:
            rows = [self.db.execute('SELECT store_id, generation, generation_id, sequence, last_number FROM store').fetchall()]
            rows += [self.db.execute(f'SELECT * FROM {t} ORDER BY 1, 2').fetchall() for t in ('revisions', 'requests', 'erases')]
            rows.append(self.superseded_by())
        return repr(rows)

    # The envelope and the dispatch

    def call(self, operation: str, request) -> dict:
        """Return the envelope of one call. No raw exception crosses the API (STS-MAL-1)."""
        if not isinstance(operation, str) or operation not in FORMS:  # USR-PRF-4
            code, capabilities = 'unsupported_role', ()
            if not isinstance(operation, str) or operation not in BASE_OPERATIONS:
                code = 'unsupported_operation'
            elif operation in RESERVED:
                code, capabilities = 'reserved_profile', [RESERVED[operation]]
            elif operation.startswith('producer_'):
                code = 'producer_section_absent'
            return {'status': 'unsupported', 'reasons': [reason(code, (), capabilities)], 'operation': operation,
                    'operation_profile': PROFILE, 'context': None, 'items': []}
        with self.mutex:
            facts = {'store_id': None, 'generation': None, 'sequence': None}
            if operation in ('user_info', 'user_commit', 'user_restore'):
                facts['cleanup'] = None
            try:
                self.db.execute('BEGIN IMMEDIATE' if operation in WRITES else 'BEGIN')
                try:
                    self.content.sync()
                    if operation in OF_WRITER or operation == 'user_restore' or operation == 'user_intent' and isinstance(request, dict) and 'grant' in request:
                        self.end_life()
                    self.db.execute('SAVEPOINT change')
                    out = self.answer(operation, request)
                    if out['status'] not in ('ok', 'partial'):
                        self.db.execute('ROLLBACK TO change')  # the recorded end of a life stays (USR-WRT-5)
                    facts |= self.facts()
                    if 'cleanup' in facts:
                        facts['cleanup'] = 'complete'  # see the settings of the open (USR-SEA-7)
                    self.db.execute('COMMIT')
                except BaseException:
                    if self.db.in_transaction:
                        self.db.execute('ROLLBACK')
                    raise
            except Exception:  # noqa: BLE001  STS-MAL-1
                if self.debug:
                    raise
                out, facts = self.outcome('storage_error'), dict.fromkeys(facts)
        return {'operation': operation, 'operation_profile': PROFILE, 'context': None, **facts, **out}

    def answer(self, operation: str, request) -> dict:
        try:
            if not isinstance(request, dict):
                raise Refusal('field_type')
            FORMS[operation].check(request)
            if operation in ('user_acquire', 'user_intent', 'user_commit', 'user_ack') and self.superseded_by():
                raise Refusal('store_superseded')  # USR-WRT-7
            return getattr(self, operation)(request)
        except Refusal as r:
            return self.outcome(str(r))

    @staticmethod
    def outcome(code: str) -> dict:
        return {'status': REASON_STATUS[code], 'reasons': [reason(code)], 'items': []}

    @staticmethod
    def done(items: list[dict], bounded: bool = False, **fields) -> dict:
        """The envelope of `ok` items. `bounded` says that `limit` stopped the operation (STS-ENV-3 rule 2)."""
        items = [{'status': 'ok', 'reasons': [], **i} for i in items]
        return {'status': 'partial' if bounded else 'ok', 'reasons': [reason('bounds_reached')] if bounded else [], 'items': items, **fields}

    def facts(self) -> dict:
        store_id, number, generation, sequence = self.db.execute(
            'SELECT store_id, generation, generation_id, sequence FROM store').fetchone()
        return {'store_id': store_id, 'generation': {'number': number, 'id': generation}, 'sequence': sequence}

    def advance(self) -> int:
        self.db.execute('UPDATE store SET sequence = sequence + 1')
        return self.facts()['sequence']

    # The writer role

    def end_life(self) -> None:
        """Record the end of a life, or start the life again if the clock went back before its start (USR-WRT-5)."""
        now = self.clock().timestamp()
        self.db.execute('UPDATE store SET writer = NULL, writer_start = NULL, writer_life = NULL WHERE writer_start + writer_life <= ?', (now,))
        self.db.execute('UPDATE store SET writer_start = ?1 WHERE writer_start > ?1', (now,))

    def writer(self) -> str | None:
        """The grant that has the role, or None. end_life() ran in this transaction."""
        return self.db.execute('SELECT writer FROM store').fetchone()[0]

    def hold(self, grant: str) -> None:
        if self.writer() != grant:
            raise Refusal('writer_lost')  # USR-WRT-4

    def user_acquire(self, request: dict) -> dict:
        grant = request.get('grant')
        if grant is not None:
            self.hold(grant)  # USR-WRT-3
        elif self.writer() is not None:
            raise Refusal('writer_busy')
        else:
            grant = secrets.token_hex(16)
        self.db.execute('UPDATE store SET writer = ?, writer_start = ?, writer_life = ?', (grant, self.clock().timestamp(), request['life']))
        return self.done([], grant=grant)

    def user_release(self, request: dict) -> dict:
        self.hold(request['grant'])
        self.db.execute('UPDATE store SET writer = NULL, writer_start = NULL, writer_life = NULL')
        return self.done([])

    def superseded_by(self) -> dict | None:
        """The newest generation that the store got, if it is newer than its own (USR-WRT-7)."""
        if self.db.execute('PRAGMA user_version').fetchone()[0] - SUPERSEDED not in FORMS_OF_FILE:
            return None
        number, generation = self.db.execute('SELECT generation, generation_id FROM superseded').fetchone()
        return {'number': number, 'id': generation}

    def user_supersede(self, request: dict) -> dict:
        facts, newest, given = self.facts(), self.superseded_by(), request['generation']
        if request['store_id'] != facts['store_id']:
            raise Refusal('store_mismatch')
        known = [facts['generation'], *([newest] if newest else [])]
        if any(k['number'] == given['number'] and k['id'] != given['id'] for k in known):
            raise Refusal('generation_conflict')  # USR-WRT-8
        if given['number'] > known[-1]['number']:
            if newest is None:
                version = self.db.execute('PRAGMA user_version').fetchone()[0]
                self.db.execute('CREATE TABLE superseded (one INTEGER PRIMARY KEY CHECK (one = 1), generation INTEGER NOT NULL, generation_id TEXT NOT NULL)')
                self.db.execute(f'PRAGMA user_version = {version + SUPERSEDED}')
                self.db.execute('UPDATE store SET writer = NULL, writer_start = NULL, writer_life = NULL')
            self.db.execute('INSERT OR REPLACE INTO superseded VALUES (1, ?, ?)', (given['number'], given['id']))
        return self.done([], superseded_by=self.superseded_by())

    # Reads

    def last_number(self) -> int:
        return self.db.execute('SELECT last_number FROM store').fetchone()[0]

    def user_info(self, request: dict) -> dict:
        return self.done([], last_number=self.last_number(), superseded_by=self.superseded_by())

    REVISION = 'SELECT key, revision, state, type, value, sources, request FROM revisions'

    def record(self, row) -> dict:
        key, revision, state, kind, value, sources, request = row
        out = {'key': key, 'revision': revision, 'state': state}
        if state == 'live':  # USR-REC-1
            links = {'sources': json.loads(sources), 'request': request}
            kind, value = self.content.take('revision', key, revision, links, kind, value)
            out |= {'type': kind, 'value': encoded(value), **links}
        return out

    def current(self, key: str) -> int:
        return self.db.execute('SELECT max(revision) FROM revisions WHERE key = ?', (key,)).fetchone()[0] or 0

    def user_get(self, request: dict) -> dict:
        items = []
        for read in request['reads']:
            last = self.current(read['key'])
            row = self.db.execute(f'{self.REVISION} WHERE key = ? AND revision = ?', (read['key'], read.get('revision', last))).fetchone()
            code = 'unknown_user_key' if not last else 'unknown_revision' if row is None else 'record_erased' if row[2] == 'erased' else None
            items.append({'status': REASON_STATUS[code], 'reasons': [reason(code)]} if code else {'status': 'ok', 'reasons': [], **self.record(row)})
        bad = [i for i in items if i['status'] != 'ok']
        if not bad:
            return self.done(items)
        if len(bad) < len(items):
            return {'status': 'partial', 'reasons': [reason('items_not_ok')], 'items': items}
        status, reasons = first_status(bad)
        return {'status': status, 'reasons': reasons, 'items': items}

    def user_list(self, request: dict) -> dict:
        rows = self.db.execute(f'{self.REVISION} r WHERE key > ? AND revision = (SELECT max(revision) FROM revisions WHERE key = r.key) '
                               'ORDER BY key', (request.get('after', ''),))  # SQLite compares the UTF-8 bytes of the keys
        limit = request.get('limit')
        items = (self.record(r) for r in rows if r[0].startswith(request.get('prefix', '')))
        return self.page(list(itertools.islice(items, limit and limit + 1)), limit)

    def page(self, items: list[dict], limit: int | None) -> dict:
        return self.done(items[:limit], bounded=limit is not None and len(items) > limit)

    REQUEST = ('SELECT request, number, state, intent_type, input, affects, intent_sources, type, decision, sources, writes, erases, '
               'sequence, generation FROM requests')

    def asked(self, row) -> dict:
        request, number, state, kind, given, affects, sources, r_kind, decision, r_sources, writes, erases, sequence, generation = row
        out = {'request': request, 'number': number, 'state': state}
        if state != 'erased':  # USR-REQ-5
            out |= {'intent': None, 'receipt': None}
            if kind is not None:
                links = {'affects': json.loads(affects), 'sources': json.loads(sources)}
                kind, given = self.content.take('intent', request, number, links, kind, given)
                out['intent'] = {'type': kind, 'input': encoded(given), **links}
            if r_kind is not None:
                links = {'sources': json.loads(r_sources), 'writes': [{'key': k, 'revision': n + 1} for k, n in json.loads(writes)],
                         'erases': [{'key': k, 'revision': n + 1} for k, n in json.loads(erases)],
                         'sequence': sequence, 'generation': json.loads(generation)}
                r_kind, decision = self.content.take('receipt', request, number, links, r_kind, decision)
                out['receipt'] = {'type': r_kind, 'decision': encoded(decision), **links}
        return out

    def find(self, request: str) -> dict | None:
        row = self.db.execute(f'{self.REQUEST} WHERE request = ?', (request,)).fetchone()
        return self.asked(row) if row else None

    def user_request(self, request: dict) -> dict:
        if len(request) != 1:
            raise Refusal('field_count')
        name, value = next(iter(request.items()))
        row = self.db.execute(f'{self.REQUEST} WHERE {name} = ?', (value,)).fetchone()  # the form permits two names only
        found = self.asked(row) if row else None
        if found is None or found['state'] == 'erased':
            out = self.outcome('request_erased' if found else 'unknown_request')
            return out | {'items': [{k: out[k] for k in ('status', 'reasons')}]}
        return self.done([found])

    def user_requests(self, request: dict) -> dict:
        states = request.get('states', STATES)
        rows = self.db.execute(f'{self.REQUEST} WHERE number > ? AND state IN ({",".join("?" * len(states))}) ORDER BY number LIMIT ?',
                               (request.get('after', 0), *states, request.get('limit', -2) + 1)).fetchall()
        return self.page([self.asked(r) for r in rows], request.get('limit'))

    def user_erases(self, request: dict) -> dict:
        rows = self.db.execute('SELECT key, revision, sequence, generation FROM erases WHERE sequence > ? ORDER BY sequence, position',
                               (request.get('after', 0),)).fetchall()
        items = [{'key': k, 'revision': n, 'sequence': s, 'generation': json.loads(g)} for k, n, s, g in rows]
        limit = request.get('limit', len(items))
        while 0 < limit < len(items) and items[limit]['sequence'] == items[limit - 1]['sequence']:
            limit += 1  # the full last sequence (USR-ERS-8)
        return self.done(items[:limit], bounded=len(items) > limit)

    # The backup

    def user_export(self, request: dict) -> dict:
        from . import _user_backup  # it uses the forms of this module
        return self.done([_user_backup.export(self, request)])

    def user_restore(self, request: dict) -> dict:
        from . import _user_backup
        _user_backup.restore(self, request)
        return self.done([{'request': r, 'number': n} for r, n in
                          self.db.execute("SELECT request, number FROM requests WHERE state = 'open' ORDER BY number")])

    # Writes

    def user_intent(self, request: dict) -> dict:
        if 'grant' in request:
            self.hold(request['grant'])  # USR-REQ-10
        found = self.find(request['request'])
        if found is None:
            number = self.last_number() + 1
            if request.get('number', number) != number:
                raise Refusal('number_moved')  # USR-REQ-9
            self.check_sources(request['sources'])
            if not self.content.need(1):
                raise Refusal('seal_limit')  # USR-SEA-4
            self.db.execute('UPDATE store SET last_number = ?', (number,))
            self.db.execute('INSERT INTO requests (request, number, state, intent_type, input, affects, intent_sources) '
                            "VALUES (?, ?, 'open', ?, ?, ?, ?)",
                            (request['request'], number,
                             *self.content.put('intent', request['request'], number, {k: request[k] for k in ('affects', 'sources')},
                                               request['type'], base64.b64decode(request['input'])),
                             canonical(request['affects']), canonical(request['sources'])))
            self.advance()
            return self.done([{'request': request['request'], 'number': number, 'state': 'open', 'repeated': False}])
        if found['state'] == 'erased':
            raise Refusal('request_erased')
        intent = found['intent']
        if (intent is None or request.get('number', found['number']) != found['number'] or (intent['type'], intent['input']) != (request['type'], request['input'])
                or set(intent['affects']) != set(request['affects']) or in_order(intent['sources']) != in_order(request['sources'])):
            raise Refusal('request_conflict')
        return self.done([{k: found[k] for k in ('request', 'number', 'state')} | {'repeated': True}])

    def user_ack(self, request: dict) -> dict:
        self.hold(request['grant'])
        found = self.find(request['request'])
        code = 'unknown_request' if found is None else {'erased': 'request_erased', 'open': 'receipt_missing'}.get(found['state'])
        if code:
            raise Refusal(code)
        if found['state'] == 'committed':
            self.db.execute("UPDATE requests SET state = 'acknowledged' WHERE request = ?", (request['request'],))
            self.advance()
        return self.done([{'request': request['request'], 'state': 'acknowledged', 'repeated': found['state'] == 'acknowledged'}])

    def check_sources(self, sources: list, new: dict | None = None, own: str | None = None) -> None:
        """Check that each source is live (USR-REC-6). `new` has the revisions of the earlier writes (USR-CMT-7)."""
        for s in sources:
            if 'request' in s:
                if s['request'] == own:
                    continue
                row = self.db.execute('SELECT state FROM requests WHERE request = ?', (s['request'],)).fetchone()
            elif new and new.get(s['key']) == s['revision']:
                continue
            else:
                row = self.db.execute('SELECT state FROM revisions WHERE key = ? AND revision = ?', (s['key'], s['revision'])).fetchone()
            if row is None:
                raise Refusal('source_missing')
            if row[0] == 'erased':
                raise Refusal('source_erased')

    def same_commit(self, request: dict, found: dict) -> bool:
        """The call is the commit that wrote the receipt (USR-CMT-4). The values of its writes are in the revisions."""
        receipt = found['receipt']
        writes, erases = map(json.loads, self.db.execute('SELECT writes, erases FROM requests WHERE request = ?', (request['request'],)).fetchone())
        if ((request['intent'] == 'stored') != (found['intent'] is not None)
                or (receipt['type'], receipt['decision']) != (request['type'], request['decision'])
                or in_order(receipt['sources']) != in_order(request['sources'])
                or erases != [[e['key'], e['expected']] for e in request['erases']]
                or writes != [[w['key'], w['expected']] for w in request['writes']]):
            return False
        for w in request['writes']:
            r = self.record(self.db.execute(f'{self.REVISION} WHERE key = ? AND revision = ?', (w['key'], w['expected'] + 1)).fetchone())
            if (r['type'], r['value'], in_order(r['sources'])) != (w['type'], w['value'], in_order(w['sources'])):
                return False
        return True

    def user_commit(self, request: dict) -> dict:
        self.hold(request['grant'])
        own, writes, erases = request['request'], request['writes'], request['erases']
        found = self.find(own)
        if found and found['state'] == 'erased':
            raise Refusal('request_erased')
        if found and found['receipt']:
            if not self.same_commit(request, found):
                raise Refusal('request_conflict')
            return self.done([found | {'repeated': True}])
        if found and request['intent'] == 'none':
            raise Refusal('request_conflict')
        if not found and request['intent'] == 'stored':
            raise Refusal('intent_missing')
        keys = [e['key'] for e in writes + erases]
        if len(set(keys)) < len(keys):
            raise Refusal('repeated_key')
        if any(self.current(e['key']) != e['expected'] for e in writes + erases):
            raise Refusal('revision_moved')
        self.check_sources(request['sources'])
        new: dict[str, int] = {}
        for w in writes:
            self.check_sources(w['sources'], new, own)
            new[w['key']] = w['expected'] + 1
        gone = {e['key'] for e in erases}
        records, requests = self.walk(lambda key, _: key in gone, lambda affects, _: gone & affects) if gone else (set(), set())
        used = request['sources'] + [s for w in writes for s in w['sources']]
        if own in requests or any(s['request'] in requests if 'request' in s else (s['key'], s['revision']) in records for s in used):
            raise Refusal('source_erased')
        if not self.content.need(len(writes) + 1):
            raise Refusal('seal_limit')  # USR-SEA-4: one seal for each value and one for the receipt
        self.remove(records, requests, set(new) | {e['key'] for e in erases})
        sequence = self.advance()
        generation = canonical(self.facts()['generation'])
        for w in writes:
            self.db.execute("INSERT INTO revisions VALUES (?, ?, 'live', ?, ?, ?, ?)",
                            (w['key'], w['expected'] + 1,
                             *self.content.put('revision', w['key'], w['expected'] + 1, {'request': own, 'sources': w['sources']},
                                               w['type'], base64.b64decode(w['value'])), canonical(w['sources']), own))
        for n, e in enumerate(erases):
            self.db.execute("INSERT INTO revisions (key, revision, state) VALUES (?, ?, 'erased')", (e['key'], e['expected'] + 1))
            self.db.execute('INSERT INTO erases VALUES (?, ?, ?, ?, ?)', (sequence, n, e['key'], e['expected'] + 1, generation))
        if not found:
            self.db.execute("INSERT INTO requests (request, state) VALUES (?, 'open')", (own,))
        self.db.execute("UPDATE requests SET state = 'committed', type = ?, decision = ?, sources = ?, writes = ?, erases = ?, "
                        'sequence = ?, generation = ? WHERE request = ?',
                        (*self.content.put('receipt', own, found and found['number'],
                                           {'sources': request['sources'], 'sequence': sequence, 'generation': json.loads(generation),
                                            **{f: [{'key': e['key'], 'revision': e['expected'] + 1} for e in request[f]] for f in ('writes', 'erases')}},
                                           request['type'], base64.b64decode(request['decision'])), canonical(request['sources']),
                         canonical([[w['key'], w['expected']] for w in writes]), canonical([[e['key'], e['expected']] for e in erases]),
                         sequence, generation, own))
        return self.done([self.find(own) | {'repeated': False}])

    # The erase

    def walk(self, record, asking) -> tuple[set, set]:
        """The revisions and the requests that an erase selects (USR-ERS-2). An erased one has no more links.

        `record` tells if the walk starts from a live revision. `asking` tells if it starts from a request, by its set of
        affected keys and the new revisions of its receipt."""
        links: dict = {}  # the content that goes with each revision (a pair) and with each request (a string)
        live = self.db.execute("SELECT key, revision, sources, request FROM revisions WHERE state = 'live'").fetchall()
        asked = self.db.execute("SELECT request, affects, intent_sources, sources, writes FROM requests WHERE state <> 'erased'").fetchall()

        def add(sources: str | None, target) -> None:
            for s in json.loads(sources or '[]'):
                links.setdefault(s['request'] if 'request' in s else (s['key'], s['revision']), []).append(target)

        for key, revision, sources, request in live:
            links.setdefault((key, revision), []).append(request)
            add(sources, (key, revision))
        for request, _, intent_sources, sources, _ in asked:
            add(intent_sources, request)
            add(sources, request)
        pending = [(k, n) for k, n, _, _ in live if record(k, n)]
        pending += [r for r, affects, _, _, writes in asked
                    if asking(set(json.loads(affects or '[]')), [(k, n + 1) for k, n in json.loads(writes or '[]')])]
        found = set()
        while pending:
            item = pending.pop()
            if item not in found:
                found.add(item)
                pending += links.get(item, [])
        return {x for x in found if isinstance(x, tuple)}, {x for x in found if isinstance(x, str)}

    def remove(self, records: set, requests: set, own: set) -> None:
        """Remove the content of the selected revisions and requests (USR-ERS-3). `own` has the keys that get a new
        revision from the caller."""
        lost = {k for k, n in records if k not in own and n == self.current(k)}
        self.db.executemany("UPDATE revisions SET state = 'erased', type = NULL, value = NULL, sources = NULL, request = NULL "
                            'WHERE key = ? AND revision = ?', sorted(records))
        self.db.executemany("UPDATE requests SET state = 'erased', intent_type = NULL, input = NULL, affects = NULL, intent_sources = NULL, "
                            'type = NULL, decision = NULL, sources = NULL, writes = NULL, erases = NULL, sequence = NULL, generation = NULL '
                            'WHERE request = ?', [(r,) for r in sorted(requests)])
        for key in sorted(lost):  # a decision from before the erase gives revision_moved (USR-ERS-4)
            self.db.execute("INSERT INTO revisions (key, revision, state) VALUES (?, ?, 'erased')", (key, self.current(key) + 1))
