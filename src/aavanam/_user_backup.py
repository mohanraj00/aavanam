"""The body of a backup of a user store, the erase list and the restore (document 28, USR-BAK-1 to USR-BAK-10).

These functions are internal. The body is in plain form, so no operation and no public function gives it (USR-BAK-1)."""
from __future__ import annotations

import base64
import json
import secrets

from .jsontext import FormError, parse
from .user import SOURCES, Form, Many, Refusal, UserStore, at_least, canonical, data, one_of, text, texts

FORMAT = 'aavanam-user-backup-body/v1'
LIMIT = 268435456  # bytes (USR-BAK-4)
LAST = 2 ** 53 - 2  # a restore adds 1 to a sequence and to the number of a generation (USR-BAK-6)


def below(least: int):
    return lambda value: at_least(least)(value) and value <= LAST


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


def number(value) -> bool:
    return value is None or at_least(1)(value)


GENERATION = nested(Form(number=below(1), id=text))
ERASE = {'key': text, 'revision': at_least(1), 'sequence': below(1), 'generation': GENERATION}
CHANGES = Many(Form(key=text, revision=at_least(1)))
HEAD = Form(format=one_of(FORMAT), store_id=text, generation=GENERATION, sequence=below(0), last_number=at_least(0),
            revisions=at_least(0), requests=at_least(0), erases=at_least(0))
LIVE = Form(key=text, revision=at_least(1), state=one_of('live'), type=text, value=data, sources=SOURCES, request=text)
ERASED = Form(key=text, revision=at_least(1), state=one_of('erased'))
INTENT = Form(type=text, input=data, affects=texts(), sources=SOURCES)
RECEIPT = Form(type=text, decision=data, sources=SOURCES, writes=CHANGES, erases=CHANGES, sequence=at_least(1), generation=GENERATION)
REQUEST = Form(request=text, number=number, state=one_of('open', 'committed', 'acknowledged'), intent=nested(INTENT, null=True),
               receipt=nested(RECEIPT, null=True))
ERASED_REQUEST = Form(request=text, number=number, state=one_of('erased'))
INPUTS = Form(expected_store_id=text, erase_list=Many(Form(store_id=text, **ERASE)), newest_generation=below(0))


def line(record: dict) -> bytes:
    """One line of the body. The entries of a set are in the order of their encoding (USR-BAK-3)."""
    def ordered(value: dict | None) -> dict | None:
        return value and {k: sorted(v, key=canonical) if k in ('sources', 'affects') else v for k, v in value.items()}
    record = ordered(record)
    for name in ('intent', 'receipt'):
        if name in record:
            record[name] = ordered(record[name])
    return canonical(record).encode() + b'\n'


# The export

def _body(store: UserStore, most: int = LIMIT) -> bytes:
    """The body of one state of the store (USR-BAK-2)."""
    with store.mutex:
        store.db.execute('BEGIN')
        try:
            store.content.sync()
            facts = store.facts()
            count = {t: store.db.execute(f'SELECT count(*) FROM {t}').fetchone()[0] for t in ('revisions', 'requests', 'erases')}
            out = bytearray(line({'format': FORMAT, **facts, 'last_number': store.last_number(), **count}))
            for record in records(store):
                out += line(record)
                if len(out) > most:
                    raise Refusal('backup_too_large')
        finally:
            store.db.execute('ROLLBACK')  # it changed nothing
    if len(out) > most:
        raise Refusal('backup_too_large')
    return bytes(out)


def records(store: UserStore):
    for row in store.db.execute(f'{store.REVISION} ORDER BY key, revision'):  # SQLite compares the UTF-8 bytes of the keys
        yield store.record(row)
    for row in store.db.execute(f'{store.REQUEST} ORDER BY request'):
        yield store.asked(row)
    for key, revision, sequence, generation in store.db.execute('SELECT key, revision, sequence, generation FROM erases ORDER BY sequence, position'):
        yield {'key': key, 'revision': revision, 'sequence': sequence, 'generation': json.loads(generation)}


# The check of a body

def demand(fact) -> None:
    if not fact:
        raise Refusal('backup_invalid')


def checked(body: bytes) -> tuple[dict, list[dict], list[dict], list[dict]]:
    """The head, the revisions, the requests and the erase entries of a valid body (USR-BAK-5)."""
    try:
        lines = [parse(one) for one in body.decode().split('\n')[:-1]]
        demand(lines and all(isinstance(one, dict) for one in lines))
        head = lines[0]
        HEAD.check(head)
        first = 1 + head['revisions']
        second = first + head['requests']
        demand(len(lines) == second + head['erases'])
        revisions, requests, erases = lines[1:first], lines[first:second], lines[second:]
        for form, erased, group in ((LIVE, ERASED, revisions), (REQUEST, ERASED_REQUEST, requests)):
            for record in group:
                (erased if record.get('state') == 'erased' else form).check(record)
        for entry in erases:
            Form(**ERASE).check(entry)
    except (Refusal, FormError, UnicodeDecodeError, RecursionError) as e:
        raise Refusal('backup_invalid') from e
    demand(b''.join(map(line, lines)) == body)  # the encoding and the order of each set (USR-BAK-3)
    for keys in ([(r['key'], r['revision']) for r in revisions], [r['request'] for r in requests]):
        demand(all(a < b for a, b in zip(keys, keys[1:])))  # a comparison of code points is a comparison of UTF-8 bytes
    demand(all(a['sequence'] <= b['sequence'] for a, b in zip(erases, erases[1:])))
    demand(len(set(map(canonical, erases))) == len(erases))

    numbers = [r['number'] for r in requests if r['number'] is not None]
    demand(len(numbers) == head['last_number'] and sorted(numbers) == list(range(1, len(numbers) + 1)))
    state = {(r['key'], r['revision']): r['state'] for r in revisions} | {r['request']: r['state'] for r in requests}
    for r in requests:
        if r['state'] != 'erased':
            demand((r['number'] is None) == (r['intent'] is None))
            demand((r['receipt'] is None) == (r['state'] == 'open') and (r['intent'] or r['receipt']))
    named = {(e['key'], e['revision']) for e in erases}
    before = (None, 0)
    for r in revisions:
        expected = before[1] + 1 if r['key'] == before[0] else 1
        demand(r['revision'] == expected or r['state'] == 'erased' and (r['key'], r['revision']) in named)
        before = (r['key'], r['revision'])
        demand(r['state'] == 'erased' or state.get(r['request'], 'open') != 'open')
    for part in [*revisions, *(part for r in requests for part in (r.get('intent'), r.get('receipt')) if part)]:
        for s in part.get('sources', ()):
            demand(state.get(s['request'] if 'request' in s else (s['key'], s['revision']), 'erased') != 'erased')
    highest: dict[str, int] = {}
    for e in erases:
        demand(e['sequence'] <= head['sequence'] and e['generation']['number'] <= head['generation']['number'])
        highest[e['key']] = max(e['revision'], highest.get(e['key'], 0))
    demand(all(item in state for item in highest.items()))
    demand(all(r['state'] == 'erased' or r['revision'] > highest.get(r['key'], 0) for r in revisions))
    return head, revisions, requests, erases


# The restore

def _restore(store: UserStore, body: bytes, inputs: dict, most: int = LIMIT) -> None:
    """Write the body into a new store and apply the erase list, in one transaction. A Refusal changes nothing."""
    INPUTS.check(inputs)
    with store.mutex:
        store.db.execute('BEGIN IMMEDIATE')
        try:
            store.content.sync()
            if store.facts()['sequence'] or store.writer() is not None:
                raise Refusal('store_not_empty')
            if len(body) > most:
                raise Refusal('backup_too_large')
            head, revisions, requests, erases = checked(body)
            listed = inputs['erase_list']
            if any(one != head['store_id'] for one in [inputs['expected_store_id'], *(e['store_id'] for e in listed)]):
                raise Refusal('store_mismatch')
            generation = max([head['generation']['number'], inputs['newest_generation'], *(e['generation']['number'] for e in listed)]) + 1
            sequence = max([head['sequence'], *(e['sequence'] for e in listed)]) + 1
            store.db.execute('UPDATE store SET store_id = ?, generation = ?, generation_id = ?, sequence = ?, last_number = ?',
                             (head['store_id'], generation, secrets.token_hex(16), sequence, head['last_number']))
            store.content.renew()  # the identity of the store is in each seal, so it comes before the content (USR-SEA-3)
            write(store, head, revisions, requests, erases)
            erase(store, erases, listed)
            added(store, erases, listed)
            store.db.execute('COMMIT')
        except BaseException:
            if store.db.in_transaction:
                store.db.execute('ROLLBACK')
            raise


def write(store: UserStore, head: dict, revisions: list[dict], requests: list[dict], erases: list[dict]) -> None:
    """Step 1 of USR-BAK-8."""
    def packed(value: str) -> bytes:
        return base64.b64decode(value)

    def pairs(changes: list[dict]) -> str:
        return canonical([[c['key'], c['revision'] - 1] for c in changes])

    for r in revisions:
        content = (None,) * 4 if r['state'] == 'erased' else (
            *store.content.put('revision', r['key'], r['revision'], {k: r[k] for k in ('request', 'sources')}, r['type'], packed(r['value'])),
            canonical(r['sources']), r['request'])
        store.db.execute('INSERT INTO revisions (key, revision, state, type, value, sources, request) VALUES (?, ?, ?, ?, ?, ?, ?)',
                         (r['key'], r['revision'], r['state'], *content))
    for r in requests:
        i, x = r.get('intent'), r.get('receipt')
        store.db.execute(
            'INSERT INTO requests (request, number, state, intent_type, input, affects, intent_sources, type, decision, sources, writes, '
            'erases, sequence, generation) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)',
            (r['request'], r['number'], r['state'],
             *((*store.content.put('intent', r['request'], r['number'], {k: i[k] for k in ('affects', 'sources')}, i['type'], packed(i['input'])),
                canonical(i['affects']), canonical(i['sources'])) if i else (None,) * 4),
             *((*store.content.put('receipt', r['request'], r['number'], {k: x[k] for k in x if k not in ('type', 'decision')}, x['type'],
                                   packed(x['decision'])), canonical(x['sources']), pairs(x['writes']), pairs(x['erases']), x['sequence'],
                canonical(x['generation'])) if x else (None,) * 7)))
    for e in erases:
        keep(store, e)


def keep(store: UserStore, entry: dict) -> None:
    """Add an erase entry after the entries with the same sequence."""
    store.db.execute('INSERT INTO erases (sequence, position, key, revision, generation) VALUES '
                     '(?1, (SELECT count(*) FROM erases WHERE sequence = ?1), ?2, ?3, ?4)',
                     (entry['sequence'], entry['key'], entry['revision'], canonical(entry['generation'])))


def erase(store: UserStore, erases: list[dict], listed: list[dict]) -> None:
    """Steps 2 to 6 of USR-BAK-8."""
    def highest(group: list[dict]) -> dict[str, int]:
        out: dict[str, int] = {}
        for e in group:
            out[e['key']] = max(e['revision'], out.get(e['key'], 0))
        return out

    done = highest(erases)
    last = {key: e for key, e in highest(listed).items() if done.get(key, 0) < e}
    if not last:
        return
    found = store.walk(lambda key, n: n <= last.get(key, 0),
                       lambda affects, writes: any(not any(k == key and n > last[key] for k, n in writes) for key in affects & set(last)))
    short = {key: e for key, e in last.items() if store.current(key) < e}
    store.remove(*found, set(short))
    for key, e in short.items():
        store.db.execute("INSERT INTO revisions (key, revision, state) VALUES (?, ?, 'erased')", (key, e))


def added(store: UserStore, erases: list[dict], listed: list[dict]) -> None:
    """Step 7 of USR-BAK-8."""
    have = set(map(canonical, erases))
    new = {canonical(e): e for e in ({k: v for k, v in e.items() if k != 'store_id'} for e in listed)}
    for entry in sorted((e for text_, e in new.items() if text_ not in have),
                        key=lambda e: (e['sequence'], e['generation']['number'], e['generation']['id'], e['key'], e['revision'])):
        keep(store, entry)
