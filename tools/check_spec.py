"""Check the SPEC.md index, the clause IDs, the registry tables and the conformance vectors."""
from __future__ import annotations

import base64
import binascii
import hashlib
import json
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
STATES = {'stub', 'draft', 'normative'}
INDEX_ROW = re.compile(r'^\| ([A-Z]{3}) \| \[[^\]]+\]\((docs/contracts/[^)]+\.md)\) \|')
HEADER = re.compile(r'^State: (\w+)\. Prefix: `([A-Z]{3})`\.', re.M)
PROFILE = re.compile(r'^State: \w+\. Prefix: `([A-Z]{3})`\. Profile: `([^`]+)`\.', re.M)
BASE_PROFILE = 'aavanam/base/v1'
TOPIC_ROW = re.compile(r'^\| `([A-Z]{2,4})` \|', re.M)
DRAFT_TOPIC = re.compile(r'^\| `([A-Z]{2,4})` \|.*\(draft\) \|$', re.M)  # a draft topic of a normative document
COMPATIBILITY = re.compile(r'^## 0\.6 compatibility$(.*?)(?=^## |\Z)', re.M | re.S)
DRAFT_LIST = re.compile(r'^The topics in the `draft` state: (.+)\.$', re.M)
CLAUSE = re.compile(r'^\*\*([A-Z]{3})-([A-Z]{2,4})-([1-9][0-9]*)\.\*\*', re.M)
LOOSE_ID = re.compile(r'\b[A-Z]{3}-[A-Z]{2,4}-[0-9]+\b')
REGISTRY = ROOT / 'docs/contracts/02-kinds-and-typed-references.md'
COUNTS = {'1', '0..1', '0..n', '1..n', '0..n list', '1..n list'}
REF_TYPES = {'ref', 'ref-map'}
FORBIDDEN_FIELDS = {'refs', 'dependencies'}
STATUSES = ROOT / 'docs/contracts/03-statuses-and-reasons.md'
RESERVED = ROOT / 'docs/contracts/16-reserved-profiles.md'
RESERVED_PROFILE = re.compile(r'^aavanam/[a-z][a-z-]*/v[1-9][0-9]*$')
STATUS_SET = ['ok', 'partial', 'not_found', 'unresolved', 'ambiguous', 'incompatible', 'unsupported', 'failed']
CODE_LIST = r'((?:`[a-z_]+`(?:,? (?:and|or) |, )?)+)'
CITED_PAIR = re.compile(r'status (?:is )?`([a-z_]+)`,? (?:and|with) reasons? ' + CODE_LIST)
CITED_REASON = re.compile(r'reasons? ' + CODE_LIST)
CODE = re.compile(r'`([a-z_]+)`')
SEPARATOR = re.compile(r'^\|(\s*:?-+:?\s*\|)+$')
WITHDRAWN = re.compile(r'^\*\*([A-Z]{3}-[A-Z]{2,4}-[1-9][0-9]*)\.\*\* \(withdrawn\)', re.M)
VECTORS = ROOT / 'conformance/vectors'
FIXTURES = ROOT / 'fixtures'
FIXTURE_FIELDS = {'format', 'collection', 'root', 'payloads', 'descriptors'}
REQUIRED_COUNTS = {'1', '1..n', '1..n list'}
FIXTURE_EXCLUDED_KINDS = {'supersession'}
DEVICE_LAYOUT = 'aavanam/device-sqlite/v1'
SIGNED_PROFILE = 'aavanam/signed-bundle/v1'
VECTOR_FIELDS = {'format', 'title', 'clauses', 'provenance', 'profile', 'other_profiles', 'fixture', 'release', 'device_read_only', 'payloads', 'steps', 'pair', 'acceptance', 'gates', 'required_heads', 'sections'}
RELEASES = FIXTURES / 'releases'  # the release stores (fixtures/README.md)
RELEASE_FIELDS = {'format', 'release', 'commit', 'title', 'payloads', 'steps', 'acceptance', 'gates', 'sections'}
RELEASE_OPERATIONS = {'put', 'create_snapshot', 'create_candidate', 'publish', 'remove', 'open_context', 'export', 'import'}
RELEASE_STEP_FIELDS = {'operation', 'request', 'expect', 'as_context', 'as_bundle', 'as_ref', 'store'}
RELEASE_FILES = ('reference/writer.sqlite', 'reference/device.sqlite', 'reference/output.sqlite', 'reference/contexts.json',
                 'backend/postgresql.sql', 'backend/contexts.json', 'device/device.sqlite', 'device/output.sqlite',
                 'device/contexts.json')  # the stored forms of a release store (fixtures/README.md)
PROVENANCE = {'spec', 'spike', 'fault'}
EXPECT_FIELDS = {'status', 'reasons', 'items', 'store_unchanged', 'unordered', 'reason_details', 'fields'}
UNORDERED_OPERATIONS = {'evidence', 'observations', 'coverage', 'execution_inputs', 'build_inputs', 'export', 'import', 'render', 'gc_collect'}  # REL-EVD-4, OBS-SUB-4, OBS-COV-3, LCK-EXE-4, LCK-BLD-3, BUN-EXP-3, BUN-IMP-3, RND-DOC-5, LIF-GC-6
ITEM_FIELDS = {'status', 'reasons', 'fields', 'reason_details', 'no_other_fields'}
STEP_FIELDS = {'operation', 'request', 'expect', 'as_context', 'as_bundle', 'as_ref', 'fresh_store', 'store', 'lock_store', 'advance_clock', 'damage', 'as_grant'}
STORES = ('writer', 'device', 'output')  # the stores of one vector (conformance/README.md)
USER_PROFILE = 'aavanam/user-store/v1'  # a vector of this profile has only the store USER_STORE (USR-PRF-1)
USER_STORE = 'user'
PRECEDENCE = ['failed', 'unsupported', 'incompatible', 'ambiguous', 'unresolved', 'not_found']
EXT_CODE = re.compile(r'^ext:[^/]+/[^/]+/v[1-9][0-9]*#[a-z_]+$')


def cells(line: str) -> list[str]:
    return [c.strip().replace('`', '') for c in line.strip().strip('|').split('|')]


def table(text: str, lead: str, width: int, name: str, errors: list[str]) -> list[list[str]]:
    """Return the body rows of the table after the line `lead`, with backticks removed.

    The table ends at the first blank line. Add an error to `errors` if the
    table is missing, if its header or separator line does not have `width`
    cells, or if a row has no leading pipe or a number of cells other than `width`.
    """
    where = f'{name}: the table after "{lead}"'
    lines = text.splitlines()
    if lead not in lines:
        errors.append(f'{name}: no table after "{lead}"')
        return []
    block = []
    for line in lines[lines.index(lead) + 1:]:
        if not line.strip():
            if block:
                break
            continue
        if not line.startswith('|'):
            if not block:
                break
            errors.append(f'{where} has a row with no leading pipe: {line}')
            continue
        block.append(line)
    if (len(block) < 2 or not SEPARATOR.match(block[1].strip())
            or len(cells(block[0])) != width or len(cells(block[1])) != width):
        errors.append(f'{where} has no header of {width} cells and separator line')
        return []
    rows = []
    for line in block[2:]:
        row = cells(line)
        if len(row) != width:
            errors.append(f'{where} has a row with {len(row)} cells, not {width}: {line}')
            continue
        rows.append(row)
    if not rows:
        errors.append(f'{where} has no rows')
    return rows


FIELD_LEAD = 'The field table. The targets column applies only to the value types `ref` and `ref-map`.'
# A profile document can have these tables. They have the form of the tables of documents 02, 03 and 08
# (LYR-PRF-2, LYR-PRF-3, IDX-PRF-4).
PROFILE_KINDS, PROFILE_FIELDS, PROFILE_REASONS = 'The kind table of the profile:', 'The field table of the profile:', 'The reason table of the profile:'
PROFILE_OPERATIONS, PROFILE_CAPABILITIES = 'The operation table of the profile:', 'The capability table of the profile:'
CONTEXTS = ROOT / 'docs/contracts/08-views-contexts-and-capabilities.md'
CONTRACTS = ROOT / 'docs/contracts'  # the folder that has the profile documents
LOCK_KINDS = {'execution-lock', 'build-lock'}  # a profile can add an optional field to these kinds only (KND-REG-2)


def profile_rows(lead: str, width: int, errors: list[str] | None = None) -> list[tuple[Path, list[str]]]:
    """Return the rows of the table after `lead` in each contract document that has it, with the document."""
    out = []
    for path in sorted(CONTRACTS.glob('*.md')):
        if path in (REGISTRY, STATUSES, CONTEXTS):
            continue
        text = path.read_text()
        if lead in text.splitlines():
            out += [(path, row) for row in table(text, lead, width, path.name, errors if errors is not None else [])]
    return out


def profiles() -> dict[str, str]:
    """Return the profile of each document prefix, from the header line of the document."""
    out = {}
    for path in sorted((ROOT / 'docs/contracts').glob('*.md')):
        found = PROFILE.search(path.read_text())
        if found:
            out[found.group(1)] = found.group(2)
    return out


def profile_of(path: Path) -> str:
    """Return the profile in the header line of a contract document."""
    found = PROFILE.search(path.read_text())
    return found.group(2) if found else BASE_PROFILE


def operations(*profiles: str) -> dict[str, set[str]]:
    """Return the statuses of each operation for a store that declares `profiles`: the operation table of document 03,
    with each row of the operation table of a profile document in place of its row (IDX-PRF-4)."""
    rows = table(STATUSES.read_text(), 'The operation table:', 3, STATUSES.name, [])
    if USER_PROFILE in profiles:  # a user store refuses each operation of the base profile (USR-PRF-4)
        rows = [[*row[:2], 'unsupported'] for row in rows]
    rows += [row for path, row in profile_rows(PROFILE_OPERATIONS, 3) if profile_of(path) in set(profiles) - {BASE_PROFILE}]
    return {row[0]: {s.strip() for s in row[2].split(',')} for row in rows}


def user_refusal(operation: str) -> str | None:
    """Return the reason of a user store for an operation that is not in its operation table, or None (USR-PRF-4)."""
    if operation in {row[0] for path, row in profile_rows(PROFILE_OPERATIONS, 3) if profile_of(path) == USER_PROFILE}:
        return None
    rows = {row[0]: row for row in table(STATUSES.read_text(), 'The operation table:', 3, STATUSES.name, [])}
    if operation not in rows:
        return 'unsupported_operation'
    _, document, statuses = rows[operation]
    return 'reserved_profile' if statuses == 'unsupported' else 'producer_section_absent' if document == '19' else 'unsupported_role'


def capabilities(profile: str = BASE_PROFILE) -> dict[str, tuple[str, ...]]:
    """Return the operations of each capability for a store that declares `profile`: the capability table of
    CTX-PRJ-1, and the rows of the capability table of the profile document (IDX-PRF-4)."""
    lines = CONTEXTS.read_text().splitlines()
    start = lines.index('| Capability | Operations |')
    rows = [cells(line) for line in lines[start + 2:lines.index('', start)]]
    rows += [row for path, row in profile_rows(PROFILE_CAPABILITIES, 2) if profile != BASE_PROFILE and profile_of(path) == profile]
    return {row[0]: tuple(x.strip() for x in row[1].split(',')) for row in rows}


def check_profile_tables() -> list[str]:
    """Check the tables of each profile document against the tables of documents 02 and 03 (KND-REG-2, STS-RSN-2)."""
    if not REGISTRY.exists() or not STATUSES.exists():
        return []
    errors: list[str] = []
    text = REGISTRY.read_text()
    base_kinds = {row[0] for row in table(text, 'The kind table:', 3, REGISTRY.name, [])}
    types = {row[0] for row in table(text, 'The value types:', 2, REGISTRY.name, [])}
    groups = {row[0] for row in table(text, 'The target groups:', 2, REGISTRY.name, [])}
    common = {row[0] for row in table(text, 'The common fields:', 4, REGISTRY.name, [])}
    base_fields = {(row[0], row[1]) for row in table(text, FIELD_LEAD, 5, REGISTRY.name, [])}
    added = set()
    for path, row in profile_rows(PROFILE_KINDS, 3, errors):
        if row[0] in base_kinds | added | groups:
            errors.append(f'{path.name}: kind {row[0]} of the profile is a base kind, a group or listed twice')
        added.add(row[0])
    fields = set()
    for path, (kind, field, vtype, count, names) in profile_rows(PROFILE_FIELDS, 5, errors):
        where = f'{path.name}: {kind}.{field}'
        if kind not in added and not (kind in LOCK_KINDS and count in ('0..1', '0..n')):
            errors.append(f'{where}: a profile adds a field to its own kind, or an optional field to a lock kind (KND-REG-2)')
        if (kind, field) in base_fields | fields or field in common or field in FORBIDDEN_FIELDS:
            errors.append(f'{where}: the field is a base field, a common field, a second dependency list or listed twice')
        fields.add((kind, field))
        if vtype not in types or count not in COUNTS:
            errors.append(f'{where}: unknown value type or count')
        if vtype in REF_TYPES:
            for target in (x.strip() for x in names.split(',')):
                if target not in base_kinds | added | groups:
                    errors.append(f'{where}: unknown target {target}')
        elif names != '-':
            errors.append(f'{where}: only ref and ref-map fields have targets')
    for kind in sorted(added - {k for k, _ in fields}):
        errors.append(f'kind {kind} of a profile has no fields')
    base_reasons = {row[0] for row in table(STATUSES.read_text(), 'The reason table:', 3, STATUSES.name, [])}
    seen = set()
    for path, (code, status, _) in profile_rows(PROFILE_REASONS, 3, errors):
        if code in base_reasons | seen:
            errors.append(f'{path.name}: reason {code} of the profile is a base reason or listed twice')
        seen.add(code)
        if status not in STATUS_SET or status in ('ok', 'partial'):
            errors.append(f'{path.name}: reason {code} has the status {status}')
    held = reserved() if RESERVED.exists() else {}
    base_operations = {row[0] for row in table(STATUSES.read_text(), 'The operation table:', 3, STATUSES.name, [])}
    own: dict[Path, set[str]] = {}
    for path, (op, doc, listed) in profile_rows(PROFILE_OPERATIONS, 3, errors):
        if profile_of(path) == USER_PROFILE:  # the profile takes the place of the base profile, so no row is reserved (USR-PRF-1)
            if op in base_operations | own.get(path, set()):
                errors.append(f'{path.name}: operation {op} of a user store is a base operation or listed twice (USR-PRF-1)')
        elif held.get(op) != profile_of(path) or op in own.get(path, set()):
            errors.append(f'{path.name}: operation {op} is not a reserved operation of the profile of the document, or it is listed twice (RSV-LST-3)')
        own.setdefault(path, set()).add(op)
        if doc != path.name[:2] or not {s.strip() for s in listed.split(',')} <= set(STATUS_SET):
            errors.append(f'{path.name}: the row of operation {op} has a different document or an unknown status')
    base = capabilities() if CONTEXTS.exists() else {}
    names = set()
    for path, (name, listed) in profile_rows(PROFILE_CAPABILITIES, 2, errors):
        if name in base or name in names:
            errors.append(f'{path.name}: capability {name} is a base capability or listed twice')
        names.add(name)
        for op in (x.strip() for x in listed.split(',')):
            if op not in own.get(path, set()):
                errors.append(f'{path.name}: capability {name} names {op}, which is not in the operation table of the profile')
    return errors


def check_registry() -> list[str]:
    if not REGISTRY.exists():
        return []
    text = REGISTRY.read_text()
    name = REGISTRY.name
    errors = []
    kinds = set()
    for row in table(text, 'The kind table:', 3, name, errors):
        if row[0] in kinds:
            errors.append(f'{name}: kind {row[0]} is listed twice')
        kinds.add(row[0])
    types = {row[0] for row in table(text, 'The value types:', 2, name, errors)}
    groups = {}
    for row in table(text, 'The target groups:', 2, name, errors):
        if row[0] in kinds:
            errors.append(f'{name}: group {row[0]} has the name of a kind')
        if row[0] in groups:
            errors.append(f'{name}: group {row[0]} is listed twice')
        groups[row[0]] = {k.strip() for k in row[1].split(',')}
        for k in groups[row[0]] - kinds:
            errors.append(f'{name}: group {row[0]} names unknown kind {k}')
    common = set()
    for field, vtype, count, _ in table(text, 'The common fields:', 4, name, errors):
        where = f'{name}: common field {field}'
        if field in common:
            errors.append(f'{where} is listed twice')
        common.add(field)
        if field in FORBIDDEN_FIELDS:
            errors.append(f'{where}: a second dependency list is not permitted')
        if vtype in REF_TYPES:
            errors.append(f'{where}: a common field cannot be a reference, because it has no targets')
        elif vtype not in types:
            errors.append(f'{where} has unknown type {vtype}')
        if count not in COUNTS:
            errors.append(f'{where} has unknown count {count}')
    fields = set()
    lead = FIELD_LEAD
    for kind, field, vtype, count, targets in table(text, lead, 5, name, errors):
        where = f'{name}: {kind}.{field}'
        if kind not in kinds:
            errors.append(f'{where}: kind is not registered')
        if (kind, field) in fields:
            errors.append(f'{where}: field is listed twice')
        fields.add((kind, field))
        if field in common:
            errors.append(f'{where}: the field has the name of a common field')
        if field in FORBIDDEN_FIELDS:
            errors.append(f'{where}: a second dependency list is not permitted')
        if vtype not in types:
            errors.append(f'{where}: unknown value type {vtype}')
        if count not in COUNTS:
            errors.append(f'{where}: unknown count {count}')
        if vtype in REF_TYPES:
            for target in (x.strip() for x in targets.split(',')):
                if target not in kinds and target not in groups:
                    errors.append(f'{where}: unknown target {target}')
        elif targets != '-':
            errors.append(f'{where}: only ref and ref-map fields have targets')
    for kind in sorted(kinds - {k for k, _ in fields}):
        errors.append(f'{name}: kind {kind} has no fields')
    return errors


def schemas() -> dict[str, dict[str, tuple[str, str]]]:
    """Return the value type and count of each field of each kind, with the common fields under the key ''."""
    text, out = REGISTRY.read_text(), {'': {}}
    for field, vtype, count, _ in table(text, 'The common fields:', 4, REGISTRY.name, []):
        out[''][field] = (vtype, count)
    lead = FIELD_LEAD
    for kind, field, vtype, count, _ in table(text, lead, 5, REGISTRY.name, []):
        out.setdefault(kind, {})[field] = (vtype, count)
    for _, (kind, field, vtype, count, _) in profile_rows(PROFILE_FIELDS, 5):  # the kinds and fields of a profile (KND-REG-2)
        out.setdefault(kind, {})[field] = (vtype, count)
    return out


def check_statuses(docs: list[Path]) -> list[str]:
    if not STATUSES.exists():
        return []
    text = STATUSES.read_text()
    name = STATUSES.name
    errors = []
    statuses = [row[0] for row in table(text, 'The status table:', 2, name, errors)]
    if statuses != STATUS_SET:
        errors.append(f'{name}: the status table is not the closed set {STATUS_SET}')
    reasons = {}
    for code, status, _ in table(text, 'The reason table:', 3, name, errors):
        if code in reasons:
            errors.append(f'{name}: reason {code} is listed twice')
        if status not in STATUS_SET:
            errors.append(f'{name}: reason {code} has unknown status {status}')
        reasons[code] = status
    ops = set()
    for op, _, listed in table(text, 'The operation table:', 3, name, errors):
        if op in ops:
            errors.append(f'{name}: operation {op} is listed twice')
        ops.add(op)
        for s in (x.strip() for x in listed.split(',')):
            if s not in STATUS_SET:
                errors.append(f'{name}: operation {op} has unknown status {s}')
    reasons.update({row[0]: row[1] for _, row in profile_rows(PROFILE_REASONS, 3)})  # the reasons of a profile (STS-RSN-2)
    for path in docs:
        if not path.exists():
            continue
        body = ' '.join(path.read_text().split())
        for status, listed in CITED_PAIR.findall(body):
            for code in CODE.findall(listed):
                if code in reasons and reasons[code] != status:
                    errors.append(f'{path.name}: reason {code} has status {reasons[code]}, not {status}')
        for code in {c for listed in CITED_REASON.findall(body) for c in CODE.findall(listed)}:
            if code not in reasons:
                errors.append(f'{path.name}: reason {code} is not in the reason table')
    return errors


def reserved(errors: list[str] | None = None) -> dict[str, str]:
    """Return the profile of each reserved operation in the reserved profile table (RSV-LST-1)."""
    errors = [] if errors is None else errors
    out, profiles = {}, set()
    for profile, _, listed in table(RESERVED.read_text(), 'The reserved profile table:', 3, RESERVED.name, errors):
        if not RESERVED_PROFILE.match(profile) or profile == 'aavanam/base/v1':
            errors.append(f'{RESERVED.name}: {profile} is not a reserved profile name')
        if profile in profiles:
            errors.append(f'{RESERVED.name}: profile {profile} is listed twice')
        profiles.add(profile)
        for op in (x.strip() for x in listed.split(',')):
            if op in out:
                errors.append(f'{RESERVED.name}: operation {op} is listed twice (RSV-LST-2)')
            out[op] = profile
    return out


def check_reserved() -> list[str]:
    """Each reserved operation has a row in document 03 with document 16 and only `unsupported` (RSV-LST-2)."""
    if not (RESERVED.exists() and STATUSES.exists()):
        return []
    errors = []
    ops = reserved(errors)
    rows = {op: (doc, {s.strip() for s in listed.split(',')})
            for op, doc, listed in table(STATUSES.read_text(), 'The operation table:', 3, STATUSES.name, [])}
    for op in sorted(ops):
        if rows.get(op) != ('16', {'unsupported'}):
            errors.append(f'{RESERVED.name}: {op} has no row in document 03 with document 16 and only unsupported (RSV-LST-2)')
    for op, (doc, listed) in sorted(rows.items()):
        if (doc == '16' or listed == {'unsupported'}) and op not in ops:
            errors.append(f'{STATUSES.name}: {op} is reserved but not in the reserved profile table (RSV-LST-2)')
    return errors


def handles(value, found: dict[str, set]) -> None:
    """Add each $ref, $context, $bundle, $payload and $grant name in `value` to `found`. Add a name that is not a string to `bad`."""
    if isinstance(value, list):
        for x in value:
            handles(x, found)
    elif isinstance(value, dict):
        for key in ('$ref', '$context', '$bundle', '$payload', '$grant'):
            if key in value:
                found[key if isinstance(value[key], str) else 'bad'].add(str(value[key]))
        for x in value.values():
            handles(x, found)


def is_codes(value) -> bool:
    return isinstance(value, list) and all(isinstance(c, str) for c in value)


def other_profiles_problem(vector: dict) -> str | None:
    """Check the form of `other_profiles`: one or more names of profile documents, with no name two times."""
    if 'other_profiles' not in vector:
        return None
    others = vector['other_profiles']
    if not is_codes(others) or not others:
        return 'other_profiles is not a list of profiles'
    unknown = sorted(set(others) - set(profiles().values()))
    if unknown:
        return f'other_profiles has the unknown profiles {unknown}'
    names = [vector.get('profile'), *others]
    if len(set(map(str, names))) != len(names):
        return 'other_profiles has a profile that occurs again'
    return None


def is_records(payload: dict) -> bool:
    """Tell if a payload declaration has vector records: each has a `$ref` key and a vector of signed bytes (IDX-VEC-3)."""
    def is_vector(value) -> bool:
        values = [value['$repeat']] if isinstance(value, dict) and set(value) == {'$repeat', 'count'} and type(value['count']) is int else value
        return isinstance(values, list) and all(type(x) is int and -128 <= x <= 127 for x in values)
    return payload.get('order', 'ascending') in ('ascending', 'descending') and isinstance(payload['records'], list) and all(
        isinstance(r, dict) and set(r) == {'key', 'vector'} and isinstance(r['key'], dict) and set(r['key']) == {'$ref'} and is_vector(r['vector'])
        for r in payload['records'])


def is_entry(value) -> bool:
    return isinstance(value, dict) and isinstance(value.get('status'), str) and is_codes(value.get('reasons'))


# The reasons of the whole-operation outcomes that STS-ENV-3 rule 1 names, with STS-MAL-5
WHOLE_OUTCOMES = {'context_expired', 'deadline_exceeded', 'storage_error', 'unsupported_operation', 'reserved_profile',
                  'read_only_store', 'read_only_mode'}


def check_reduction(where: str, operation: str, status: str, codes: list[str], items: list[dict],
                    errors: list[str], permits_partial: bool = False) -> None:
    """Check that the expected envelope agrees with its expected items (STS-ENV-3, STS-ENV-5)."""
    if status == 'ok' and any(i['status'] != 'ok' for i in items):
        errors.append(f'{where}: an ok envelope has an item that is not ok (STS-ENV-3)')
    if operation == 'put' and status != 'ok' and any(i['status'] == 'ok' for i in items):
        errors.append(f'{where}: a put that is not ok has an ok item (STS-ENV-5)')
    if status == 'partial':
        not_ok = any(i['status'] != 'ok' for i in items)
        want = {c for c, on in (('bounds_reached', 'bounds_reached' in codes), ('items_not_ok', not_ok)) if on}
        if not any(i['status'] == 'ok' for i in items) or not want or set(codes) != want:
            errors.append(f'{where}: a partial envelope with these items has the reasons {sorted(want)} '
                          f'and one or more ok items, not {sorted(codes)} (STS-ENV-3 rules 2 and 5)')
        return
    counted = [i for i in items if i['status'] != 'ok' and i['reasons'] != ['batch_aborted']]
    item_codes = {c for i in items for c in i['reasons']}
    # rule 1: the items do not change a whole-operation outcome. The base profile does not give the scope of an
    # extension reason (STS-RSN-2), so it can be one
    if status in ('ok', 'partial') or all(c in WHOLE_OUTCOMES or EXT_CODE.match(c) for c in codes):
        return
    if permits_partial and any(i['status'] == 'ok' for i in items):
        # an ok item shows that the operation completed, so rule 1 does not apply
        errors.append(f'{where}: the items give status partial with reason items_not_ok, '
                      f'not {status} with {sorted(codes)} (STS-ENV-3 rule 5)')
        return
    if not set(codes) <= item_codes:
        return  # rule 1, for example a malformed request (STS-MAL-1)
    if not counted:
        errors.append(f'{where}: the envelope reasons come only from batch_aborted items (STS-ENV-5)')
        return
    first = next(s for s in PRECEDENCE if any(i['status'] == s for i in counted))
    want = sorted(c for i in counted if i['status'] == first for c in i['reasons'])
    if status != first or sorted(codes) != want:
        errors.append(f'{where}: the items give status {first} with reasons {want}, '
                      f'not {status} with {sorted(codes)} (STS-ENV-3 rule 6)')


def check_expect(where: str, expect, ops: dict[str, set[str]], reasons: dict[str, str], operation: str,
                 errors: list[str], refusal: str | None = None) -> str | None:
    """Check one expected envelope against the status, reason and operation tables. Return its status.
    `refusal` is the only reason that a user store has for the operation (USR-PRF-4)."""
    if not is_entry(expect):
        errors.append(f'{where}: expect needs a status and a list of reason codes')
        return None
    for f in sorted(set(expect) - EXPECT_FIELDS):
        errors.append(f'{where}: unknown expect field {f}')
    for f in ('store_unchanged', 'unordered'):
        if not isinstance(expect.get(f, False), bool):
            errors.append(f'{where}: {f} is not true or false')
    if expect.get('unordered') is True and operation not in UNORDERED_OPERATIONS:
        errors.append(f'{where}: the clauses of {operation} give an item order, so it cannot be unordered')
    status = expect['status']
    items = expect.get('items')
    if 'items' in expect and not (isinstance(items, list) and all(is_entry(i) for i in items)):
        errors.append(f'{where}: items is not a list of objects with a status and a list of reason codes')
        items = None
    for n, item in enumerate(items or []):
        for f in sorted(set(item) - ITEM_FIELDS):
            errors.append(f'{where} item {n}: unknown item field {f}')
        if not isinstance(item.get('fields', {}), dict):
            errors.append(f'{where} item {n}: fields is not a JSON object')
        other = item.get('no_other_fields', [])
        if not (isinstance(other, list) and all(isinstance(f, str) for f in other)):
            errors.append(f'{where} item {n}: no_other_fields is not a list of field names')
        check_details(f'{where} item {n}', item, errors)
    if not isinstance(expect.get('fields', {}), dict):
        errors.append(f'{where}: fields is not a JSON object')
    check_details(where, expect, errors)
    entries = [(where, status, expect['reasons'])]
    entries += [(f'{where} item {n}', i['status'], i['reasons']) for n, i in enumerate(items or [])]
    valid = True
    for n, item in enumerate(items or []):
        if item['status'] == 'partial':
            errors.append(f'{where} item {n}: an item cannot be partial (STS-SET-1)')
            valid = False
    for at, s, codes in entries:
        if s not in STATUS_SET:
            errors.append(f'{at}: unknown status {s}')
            valid = False
            continue
        if (s == 'ok') != (not codes):
            errors.append(f'{at}: status {s} with reasons {codes} (STS-RSN-1)')
        for code in codes:
            if EXT_CODE.match(code):
                continue
            if code not in reasons:
                errors.append(f'{at}: reason {code} is not in the reason table')
            elif reasons[code] != s:
                errors.append(f'{at}: reason {code} has status {reasons[code]}, not {s} (STS-RSN-3)')
    if operation in ops:
        if status not in ops[operation]:
            errors.append(f'{where}: {operation} cannot return {status} (STS-SET-3)')
        elif refusal:
            if expect['reasons'] != [refusal] or items != []:
                errors.append(f'{where}: a user store refuses {operation} with the one reason {refusal} and no items (USR-PRF-4)')
        elif ops[operation] == {'unsupported'} and expect['reasons'] != ['reserved_profile']:
            errors.append(f'{where}: {operation} is reserved, so its reason is reserved_profile (STS-MAL-5)')
    elif (status, expect['reasons']) != ('unsupported', ['unsupported_operation']):
        errors.append(f'{where}: operation {operation} has no row, so it is unsupported (STS-SET-3)')
    if valid and items is not None:
        check_reduction(where, operation, status, expect['reasons'], items, errors,
                        'partial' in ops.get(operation, set()))
    return status


def reason_statuses() -> dict[str, str]:
    """Return the status of each reason code in the reason table (STS-RSN-3)."""
    if not STATUSES.exists():
        return {}
    out = {row[0]: row[1] for row in table(STATUSES.read_text(), 'The reason table:', 3, STATUSES.name, [])}
    return {**out, **{row[0]: row[1] for _, row in profile_rows(PROFILE_REASONS, 3)}}  # STS-RSN-2


def check_gates(where: str, gates) -> list[str]:
    """The gated collections of a vector are a set of collection names (PUB-GAT-1, KND-SCH-5)."""
    if not (isinstance(gates, list) and gates and all(isinstance(g, str) and g for g in gates)):
        return [f'{where}: gates needs a list of one or more collection names']
    if len(set(gates)) != len(gates):
        return [f'{where}: gates names a collection twice']
    return []


def check_required_heads(where: str, required) -> list[str]:
    """The required names of a vector map a target collection to one or more other collection names (PUB-REQ-1)."""
    if not (isinstance(required, dict) and required and all(
            isinstance(names, list) and names and all(isinstance(n, str) and n and n != target for n in names)
            and len(set(names)) == len(names) for target, names in required.items())):
        return [f'{where}: required_heads needs an object from a collection name to a list of one or more other collection names']
    return []


def check_sections(where: str, sections) -> list[str]:
    """The sections of a vector map collection names to the sections of PUB-SEC-1."""
    if not (isinstance(sections, dict) and sections and all(s in ('serving', 'evidence') for s in sections.values())):
        return [f'{where}: sections needs an object from a collection name to serving or evidence']
    return []


def check_acceptance(where: str, acceptance, bound: set[str]) -> list[str]:
    """The test policy of a vector has a name and the accepted pairs of candidate and receipt (PUB-RCP-1)."""
    if not (isinstance(acceptance, dict) and {'policy', 'accept'} <= set(acceptance) <= {'policy', 'accept', 'no_answer'}
            and isinstance(acceptance['policy'], str)
            and all(isinstance(acceptance.get(f, []), list) and all(isinstance(p, list) and len(p) in sizes for p in acceptance.get(f, []))
                    for f, sizes in (('accept', (2, 3)), ('no_answer', (2,))))):
        return [f'{where}: acceptance needs a policy, a list of accepted [candidate, receipt] pairs and, optionally, a list no_answer of such pairs']
    heads = [p[2] for p in acceptance['accept'] if len(p) == 3]  # the heads that the validator read (PUB-RCP-5)
    if not all(isinstance(h, dict) for h in heads):
        return [f'{where}: the third member of an accepted pair is an object from a collection name to a reference or null']
    members = [m for f in ('accept', 'no_answer') for p in acceptance.get(f, []) for m in p[:2]]
    members += [m for h in heads for m in h.values() if m is not None]
    if not all(isinstance(m, str) or (isinstance(m, dict) and set(m) == {'$ref'} and isinstance(m['$ref'], str)) for m in members):
        return [f'{where}: each acceptance pair member is a string or a {{"$ref": name}} handle']
    refs = {m['$ref'] for m in members if isinstance(m, dict)}
    return [f'{where}: acceptance handle {h} is not bound by a step' for h in sorted(refs - bound)]


def check_vectors(clauses: set[str], withdrawn: set[str], root: Path = VECTORS) -> list[str]:
    if not STATUSES.exists():
        return []
    if not root.is_dir():
        return [f'{root}: not a folder of vectors']
    errors: list[str] = []
    reasons = reason_statuses()
    document_profiles = profiles()
    profile_ops: dict[tuple, dict] = {}
    vectors, final = {}, {}
    for path in sorted(root.rglob('*.json')):
        vid = path.relative_to(root).with_suffix('').as_posix()
        try:
            vectors[vid] = json.loads(path.read_text())
        except json.JSONDecodeError as e:
            errors.append(f'vector {vid}: not valid JSON: {e}')
    if not vectors:
        errors.append(f'{root}: no vectors')
    for vid, v in vectors.items():
        where = f'vector {vid}'
        if not isinstance(v, dict):
            errors.append(f'{where}: not a JSON object')
            continue
        try:
            v = with_fixture(v)
        except ValueError as e:
            errors.append(f'{where}: {e}')
            continue
        for f in sorted(set(v) - VECTOR_FIELDS):
            errors.append(f'{where}: unknown field {f}')
        if v.get('format') != 'aavanam-vector/v1':
            errors.append(f'{where}: format is not aavanam-vector/v1')
        cited = {document_profiles.get(c[:3], BASE_PROFILE) for c in v.get('clauses', []) if isinstance(c, str)} - {BASE_PROFILE}
        wanted, others = v.get('profile'), v.get('other_profiles', [])
        if len(cited) < 2 and wanted != (wanted := min(cited, default=BASE_PROFILE)):
            errors.append(f'{where}: profile is not {wanted}, the profile of the documents of its clauses')
        if problem := other_profiles_problem(v):
            errors.append(f'{where}: {problem}')
            others = []
        if len(cited) > 1 and sorted([str(wanted), *others]) != sorted(cited):
            errors.append(f'{where}: the clauses are of more than one profile document, and profile and other_profiles do not name these profiles')
        elif len(cited) < 2 and others:
            errors.append(f'{where}: other_profiles needs a clause of each profile document')
        declared = tuple(sorted({str(wanted), *others}))
        ops = profile_ops.setdefault(declared, operations(*declared))  # a store that declares the profiles of the vector (IDX-PRF-4)
        if 'device_read_only' in v and (
                v['device_read_only'] is not True or 'release' not in v or wanted not in (DEVICE_LAYOUT, SIGNED_PROFILE)):
            errors.append(f'{where}: device_read_only must be true and needs a release store and the device layout or signed bundle profile')
        if not isinstance(v.get('title'), str) or not v['title']:
            errors.append(f'{where}: no title')
        cited = v.get('clauses')
        if not is_codes(cited) or not cited:
            errors.append(f'{where}: clauses is not a list of clause IDs')
            cited = []
        for cid in cited:
            if cid not in clauses:
                errors.append(f'{where}: clause {cid} is not defined')
            elif cid in withdrawn:
                errors.append(f'{where}: clause {cid} is withdrawn')
        prov = v.get('provenance')
        if (not isinstance(prov, dict) or not isinstance(prov.get('type'), str) or prov['type'] not in PROVENANCE
                or not isinstance(prov.get('note'), str)):
            errors.append(f'{where}: provenance needs a type from {sorted(PROVENANCE)} and a note')
        elif prov['type'] == 'spike' and not isinstance(prov.get('source'), str):
            errors.append(f'{where}: a spike vector needs a provenance source')
        payloads = v.get('payloads', {})
        if not isinstance(payloads, dict) or not all(
                isinstance(p, dict) and isinstance(p.get('media_type'), str) and isinstance(p.get('stored', True), bool)
                and (isinstance(p.get('text'), str)) + ('base64' in p) + ('records' in p) == 1
                and ('base64' not in p or is_base64(p['base64'])) and ('records' not in p or is_records(p))
                for p in payloads.values()):
            errors.append(f'{where}: each payload needs media_type and one of text, base64 or records')
            payloads = {}
        steps = v.get('steps')
        if not isinstance(steps, list) or not steps:
            errors.append(f'{where}: no steps')
            continue
        bound: set[str] = set()
        contexts: dict[str, str] = {}  # each context handle and the store that binds it
        grants: set[str] = set()  # each grant handle (USR-WRT-1)
        user = wanted == USER_PROFILE
        bundles: set[str] = set()
        for n, step in enumerate(steps, 1):
            at = f'{where} step {n}'
            if not isinstance(step, dict) or not isinstance(step.get('operation'), str):
                errors.append(f'{at}: no operation')
                final[vid] = None
                continue
            for f in sorted(set(step) - STEP_FIELDS):
                errors.append(f'{at}: unknown step field {f}')
            if 'as_ref' in step and step['operation'] not in ('create_snapshot', 'create_candidate'):
                errors.append(f'{at}: only create_snapshot and create_candidate have as_ref')
            if 'as_grant' in step and step['operation'] != 'user_acquire':
                errors.append(f'{at}: only user_acquire has as_grant')
            for f in ('as_context', 'as_bundle', 'as_ref', 'as_grant'):
                if not isinstance(step.get(f, ''), str):
                    errors.append(f'{at}: {f} is not a string')
            clock = step.get('advance_clock', 1)
            if not isinstance(clock, int) or isinstance(clock, bool) or clock < 1:
                errors.append(f'{at}: advance_clock is not an integer of 1 or more')
            if 'damage' in step:
                damage = step['damage']
                if not (isinstance(damage, dict) and set(damage) == {'$ref'} and isinstance(damage['$ref'], str)):
                    errors.append(f'{at}: damage is not a {{"$ref": name}} handle')
                elif damage['$ref'] not in bound:
                    errors.append(f'{at}: damage handle {damage["$ref"]} is not bound by an earlier step')
                if not (isinstance(prov, dict) and prov.get('type') == 'fault'):
                    errors.append(f'{at}: damage needs the provenance type fault')
            expect = step.get('expect') if isinstance(step.get('expect'), dict) else {}
            if step['operation'] == 'publish' and expect.get('status') == 'ok':
                items = expect.get('items')
                fields = items[0].get('fields') if isinstance(items, list) and len(items) == 1 and isinstance(items[0], dict) else None
                if not (isinstance(fields, dict) and fields.get('disposition') in ('published', 'already_published', 'superseded')
                        and 'head' in fields):
                    errors.append(f'{at}: an ok publish expects one item with a disposition and a head (PUB-HED-4)')
            if not isinstance(step.get('fresh_store', False), bool):
                errors.append(f'{at}: fresh_store is not true or false')
            if step.get('fresh_store') is True:
                contexts.clear()
                grants.clear()
            store = step.get('store', 'writer')
            if user != (store == USER_STORE):
                errors.append(f'{at}: each step of a vector of the user store profile, and no other step, is on the {USER_STORE} store (USR-PRF-1)')
            for f in ('store', 'lock_store'):
                if step.get(f, 'writer') not in (*STORES, USER_STORE):
                    errors.append(f'{at}: {f} is not one of {", ".join(STORES)}')
            if 'lock_store' in step and step['operation'] not in ('execution_inputs', 'build_inputs'):
                errors.append(f'{at}: only execution_inputs and build_inputs have lock_store')
            elif step['operation'] in ('execution_inputs', 'build_inputs') and \
                    step.get('lock_store', store) != ('output' if store == 'device' else store):
                errors.append(f'{at}: the lock of a step on the {store} store goes to the '
                              f'{"output" if store == "device" else store} store (BUN-IMP-7)')
            op, request = step['operation'], step.get('request', {})
            if not isinstance(request, dict):
                errors.append(f'{at}: request is not a JSON object')
                request = {}
            found: dict[str, set] = {'$ref': set(), '$context': set(), '$bundle': set(), '$payload': set(), '$grant': set(), 'bad': set()}
            handles([request, step.get('expect')], found)
            for h in sorted(found['$grant'] - grants):
                errors.append(f'{at}: grant handle {h} is not bound by an earlier step')
            handles([payloads[p].get('records') for p in found['$payload'] if p in payloads], found)  # the keys of vector records
            for h in sorted(found['bad']):
                errors.append(f'{at}: handle or payload name {h} is not a string')
            for h in sorted(found['$ref'] - bound):
                errors.append(f'{at}: handle {h} is not bound by an earlier step')
            for h in sorted(found['$context'] - set(contexts)):
                errors.append(f'{at}: context handle {h} is not bound by an earlier step')
            for h in sorted(h for h in found['$context'] & set(contexts) if contexts[h] != store):
                errors.append(f'{at}: context handle {h} is bound in the {contexts[h]} store, not in the {store} store')
            for h in sorted(found['$bundle'] - bundles):
                errors.append(f'{at}: bundle handle {h} is not bound by an earlier step')
            for p in sorted(found['$payload'] - set(payloads)):
                errors.append(f'{at}: payload {p} is not declared')
            expect = step.get('expect')
            status = check_expect(at, expect, ops, reasons, op, errors, user_refusal(op) if user else None)
            if status == 'ok' and isinstance(step.get('as_grant'), str):
                grants.add(step['as_grant'])
            if op == 'put' and not user:
                entries = request.get('descriptors')
                if not isinstance(entries, list) or not entries or not all(
                        isinstance(e, dict) and len({'value', 'raw'} & set(e)) == 1
                        and isinstance(e.get('as', ''), str) and isinstance(e.get('raw', ''), str)
                        for e in entries):
                    errors.append(f'{at}: put needs descriptors, each with one of value or raw, and a string as')
                    entries = []
                items = expect.get('items') if isinstance(expect, dict) else None
                codes = expect.get('reasons') if isinstance(expect, dict) else None
                if codes == ['read_only_store'] and items != []:
                    errors.append(f'{at}: a put that gives read_only_store has no items (BUN-IMP-6)')
                elif codes == ['read_only_mode'] and items != []:
                    errors.append(f'{at}: a put that gives read_only_mode has no items (BUN-RO-3)')
                elif codes not in (['read_only_store'], ['read_only_mode']) and (
                        not isinstance(items, list) or len(items) != len(entries)):
                    errors.append(f'{at}: put needs one expected item for each descriptor')
                if status == 'ok':
                    bound |= {e['as'] for e in entries if 'as' in e}
            if status == 'ok' and isinstance(step.get('as_ref'), str):
                bound.add(step['as_ref'])
            if status == 'ok' and isinstance(step.get('as_context'), str):
                contexts[step['as_context']] = store
            if status == 'ok' and isinstance(step.get('as_bundle'), str):
                bundles.add(step['as_bundle'])
            if n < len(steps) and status != 'ok':
                errors.append(f'{at}: only the last step can expect a status other than ok')
            final[vid] = status
        if 'acceptance' in v:
            errors += check_acceptance(where, v['acceptance'], bound)
        if 'gates' in v:
            errors += check_gates(where, v['gates'])
        if 'required_heads' in v:
            errors += check_required_heads(where, v['required_heads'])
        if 'sections' in v:
            errors += check_sections(where, v['sections'])
    for vid, v in vectors.items():
        if not isinstance(v, dict) or final.get(vid) is None:
            continue
        pair = v.get('pair')
        if final[vid] == 'ok':
            if pair is not None:
                errors.append(f'vector {vid}: only a refusal vector has a pair')
        elif not isinstance(pair, str) or pair not in vectors:
            errors.append(f'vector {vid}: a refusal vector needs a pair that names a vector')
        elif final.get(pair) != 'ok':
            errors.append(f'vector {vid}: its pair {pair} does not end with ok')
    return errors


def release_definition(name, root: Path = RELEASES) -> dict:
    """Return the definition of a release store: the calls that made the stores of one release (fixtures/README.md)."""
    folder = root / name if isinstance(name, str) and re.fullmatch(r'[0-9]+\.[0-9]+\.[0-9]+', name) else None
    if folder is None or not (folder / 'release.json').is_file():
        raise ValueError(f'release {name!r} is not a folder in fixtures/releases/')
    try:
        definition = json.loads((folder / 'release.json').read_text(), object_pairs_hook=unique_pairs, parse_constant=no_constant)
    except ValueError as e:
        raise ValueError(f'release {name}: release.json is not JSON without duplicate keys: {e}') from None
    if not isinstance(definition, dict) or not isinstance(definition.get('steps'), list) \
            or not all(isinstance(s, dict) for s in definition['steps']) or not isinstance(definition.get('payloads', {}), dict):
        raise ValueError(f'release {name} is not valid; check_releases gives the problems')
    return definition


def release_steps(vector: dict, root: Path = RELEASES) -> list:
    """Return the steps of the release store of a vector, or an empty list (conformance/README.md)."""
    return release_definition(vector['release'], root)['steps'] if isinstance(vector, dict) and 'release' in vector else []


def release_bundles(name: str, root: Path = RELEASES) -> dict[str, dict]:
    """Return the bundles that the release exported, by the handle of the export step."""
    steps = release_definition(name, root)['steps']
    return {s['as_bundle']: json.loads((root / name / 'bundles' / f'{s["as_bundle"]}.json').read_text())
            for s in steps if isinstance(s.get('as_bundle'), str)}


def with_release(vector: dict, root: Path = RELEASES) -> dict:
    """Return the vector with the steps, the payloads and the declarations of its release store before its own."""
    if 'release' not in vector:
        return vector
    definition = release_definition(vector['release'], root)
    if not isinstance(vector.get('steps'), list) or not vector['steps']:
        raise ValueError('a vector with a release store needs its own steps')
    if not isinstance(vector.get('payloads', {}), dict):
        raise ValueError('payloads is not a JSON object')
    for f in ('fixture', 'acceptance', 'gates', 'required_heads', 'sections'):
        if f in vector:
            raise ValueError(f'a vector with a release store has no {f} of its own')
    for clash in sorted(set(vector.get('payloads', {})) & set(definition.get('payloads', {}))):
        raise ValueError(f'payload {clash} is also a payload of the release store')
    declared = {f: definition[f] for f in ('acceptance', 'gates', 'sections') if f in definition}
    return {**vector, **declared, 'payloads': {**definition.get('payloads', {}), **vector.get('payloads', {})},
            'steps': definition['steps'] + vector['steps']}


def with_fixture(vector: dict, root: Path = FIXTURES) -> dict:
    """Return the vector with the put steps and payloads of its fixtures before its own (conformance/README.md).
    A vector with a release store gets the steps of that store (with_release)."""
    if 'release' in vector:
        return with_release(vector, root / 'releases')
    if 'fixture' not in vector:
        return vector
    if not isinstance(vector.get('steps'), list) or not vector['steps']:
        raise ValueError('a scenario needs its own steps')
    if not isinstance(vector.get('payloads', {}), dict):
        raise ValueError('payloads is not a JSON object')
    names = vector['fixture']
    if isinstance(names, list):
        if len(names) < 2 or not all(isinstance(n, str) for n in names) or len(set(names)) != len(names):
            raise ValueError('a list of fixtures has two or more different names')
        loaded = [fixture_steps(n, root, f'{n}:') for n in names]
    else:
        loaded = [fixture_steps(names, root, '')]
    payloads, steps = {}, []
    for p, s in loaded:
        payloads.update(p)
        steps += s
    own = vector.get('payloads', {})
    for clash in sorted(set(own) & set(payloads)):
        raise ValueError(f'payload {clash} is also a payload of a fixture')
    return {**vector, 'payloads': {**payloads, **own}, 'steps': steps + vector['steps']}


def fixture_steps(name, root: Path, prefix: str) -> tuple[dict, list]:
    """Return the payloads and the put steps of one fixture. Each handle and payload name gets the prefix."""
    folder = root / name if isinstance(name, str) and re.fullmatch(r'[a-z0-9-]+', name) else None
    if folder is None or not (folder / 'fixture.json').is_file():
        raise ValueError(f'fixture {name!r} is not a folder in fixtures/')
    try:
        fixture = json.loads((folder / 'fixture.json').read_text())
        payloads = {prefix + p: {'media_type': d['media_type'], 'text': (folder / d['file']).read_bytes().decode('utf-8')}
                    for p, d in fixture['payloads'].items()}
        entries = [(prefix + e['as'], e['value']) for e in fixture['descriptors']]
    except (KeyError, TypeError, AttributeError, OSError) as e:
        raise ValueError(f'fixture {name} is not valid ({type(e).__name__}); check_fixtures gives the problems') from None

    def expand(value, path: str):
        if is_handle(value, '$text'):
            if path in payloads:
                raise ValueError(f'the payload name {path} of a $text handle is also a fixture payload')
            payloads[path] = {'media_type': value['media_type'], 'text': value['$text']}
            return {'$payload': path}
        if is_handle(value, '$ranges'):
            data, part = payloads[prefix + value['$ranges']]['text'].encode(), value['text'].encode()
            if data.count(part) != 1:
                raise ValueError(f'the text of $ranges in {path} does not occur one time')
            return [{'start': data.find(part), 'end': data.find(part) + len(part)}]
        for mark in ('$ref', '$payload'):
            if is_handle(value, mark):
                return {**value, mark: prefix + value[mark]}
        if isinstance(value, dict):
            return {k: expand(v, f'{path}{"." if "#" in path else "#"}{k}') for k, v in value.items()}
        if isinstance(value, list):
            return [expand(v, f'{path}.{n}') for n, v in enumerate(value)]
        return value

    try:
        steps = [{'operation': 'put', 'request': {'descriptors': [{'as': handle, 'value': expand(value, handle)}]},
                  'expect': {'status': 'ok', 'reasons': [], 'items': [{'status': 'ok', 'reasons': []}]}}
                 for handle, value in entries]
    except (KeyError, TypeError, AttributeError) as e:
        raise ValueError(f'fixture {name} is not valid ({type(e).__name__}); check_fixtures gives the problems') from None
    return payloads, steps


def targets() -> dict[tuple[str, str], set[str]]:
    """Return the target kinds of each ref and ref-map field, with the groups expanded."""
    text = REGISTRY.read_text()
    groups = {row[0]: {k.strip().strip('`') for k in row[1].split(',')}
              for row in table(text, 'The target groups:', 2, REGISTRY.name, [])}
    lead = FIELD_LEAD
    out = {}
    rows = table(text, lead, 5, REGISTRY.name, []) + [row for _, row in profile_rows(PROFILE_FIELDS, 5)]
    for kind, field, vtype, _, names in rows:
        if vtype in REF_TYPES:
            out[(kind, field)] = set().union(*(groups.get(n, {n}) for n in (x.strip() for x in names.split(','))))
    return out


def is_handle(value, mark: str) -> bool:
    return isinstance(value, dict) and mark in value and isinstance(value[mark], str)


def check_details(where: str, entry: dict, errors: list[str]) -> None:
    """Check the field `reason_details` of an envelope or an item against its reasons."""
    if 'reason_details' not in entry:
        return
    rr = entry['reason_details']
    if not is_reason_details(rr):
        errors.append(f'{where}: reason_details is not a list of objects with a code, and refs or capabilities')
    elif sorted(r['code'] for r in rr) != sorted(entry['reasons']):
        errors.append(f'{where}: the codes of reason_details are not the reasons')
    elif len({frozenset(r) for r in rr}) > 1:
        errors.append(f'{where}: each object of reason_details must have the same fields')


def is_reason_details(value) -> bool:
    """The item field `reason_details`: objects of a code with `refs` (references or `$ref` handles), `capabilities` or both."""
    def is_ref(x):
        return is_handle(x, '$ref') or (isinstance(x, str) and re.fullmatch(r'sha256:[0-9a-f]{64}', x) is not None)
    return isinstance(value, list) and all(
        isinstance(r, dict) and isinstance(r.get('code'), str) and {'code'} < set(r) <= {'code', 'refs', 'capabilities'}
        and all(isinstance(x, list) and all(is_ref(y) for y in x) for x in [r.get('refs', [])])
        and all(isinstance(x, list) and all(isinstance(y, str) for y in x) for x in [r.get('capabilities', [])]) for r in value)


def check_fixture_field(at: str, kind: str, field: str, vtype: str, count: str, value,
                        kind_of: dict, wanted: set[str] | None, identity: dict[str, str]) -> list[str]:
    """Check one fixture field value against its value type and count (KND-SCH-3 to KND-SCH-6, KND-REF-3)."""
    where = f'{at}: field {field}'
    if vtype == 'selector':
        return [f'{where}: a fixture cannot use a selector field, because check_spec.py does not check selectors']
    many = count.startswith(('0..n', '1..n')) and vtype != 'ref-map'
    if vtype == 'ref-map':
        if not isinstance(value, dict):
            return [f'{where} is not one JSON object (KND-SCH-6)']
        values = list(value.values())
    elif many:
        if not isinstance(value, list):
            return [f'{where} is not a list (KND-SCH-3)']
        values = value
    else:
        values = [value]
    errors = []
    if count.startswith('1..n') and not values:
        errors.append(f'{where} is empty (KND-SCH-3)')
    ids = [identity.get(v['$ref'], v['$ref']) if is_handle(v, '$ref') else json.dumps(v, sort_keys=True) for v in values]
    if many and 'list' not in count and len(set(ids)) != len(ids):
        errors.append(f'{where} has a duplicate (KND-SCH-5)')
    for v in values:
        if vtype in REF_TYPES:
            if not is_handle(v, '$ref'):
                errors.append(f'{where}: a reference is not a $ref handle')
            elif wanted is not None and v['$ref'] in kind_of and kind_of[v['$ref']] not in wanted:
                errors.append(f'{where}: {v["$ref"]} is a {kind_of[v["$ref"]]}, not a target of the field (KND-REF-3)')
        elif vtype == 'payload' and not (is_handle(v, '$payload') or is_handle(v, '$text')):
            errors.append(f'{where} is not a $payload or $text handle')
        elif vtype == 'string' and not isinstance(v, str):
            errors.append(f'{where} is not a string (KND-SCH-4)')
    return errors


def no_constant(name: str):
    raise ValueError(f'{name} is not an I-JSON number')


def json_strings(value):
    """Yield each string and each object key of a JSON value."""
    if isinstance(value, str):
        yield value
    elif isinstance(value, dict):
        for k, v in value.items():
            yield k
            yield from json_strings(v)
    elif isinstance(value, list):
        for v in value:
            yield from json_strings(v)


def valid_text(text: str) -> bool:
    """I-JSON (RFC 7493): no lone surrogates and no Unicode noncharacters."""
    try:
        text.encode('utf-8')
    except UnicodeEncodeError:
        return False
    return not any(0xFDD0 <= ord(c) <= 0xFDEF or ord(c) & 0xFFFE == 0xFFFE for c in text)


def is_base64(value) -> bool:
    """A base64 text of RFC 4648 section 4, in its canonical form."""
    try:
        return isinstance(value, str) and base64.b64encode(base64.b64decode(value, validate=True)).decode() == value
    except (binascii.Error, ValueError):
        return False


def payload_object(data: bytes, media_type: str) -> dict:
    return {'digest': 'sha256:' + hashlib.sha256(data).hexdigest(), 'media_type': media_type, 'size': len(data)}


def resolve(value, identity: dict[str, str], objects: dict[str, dict], data: dict[str, bytes]):
    """Return the value with each handle replaced by what the store gets: the identity of a
    descriptor for $ref, the payload object for $payload and $text, and the byte ranges
    for $ranges (BUN-EXC-1). 1.0 becomes 1."""
    if is_handle(value, '$ref'):
        return {'$revision': identity.get(value['$ref'], value['$ref'])}
    if is_handle(value, '$payload'):
        return objects.get(value['$payload'], value)
    if is_handle(value, '$ranges') and isinstance(value.get('text'), str) and value['$ranges'] in data:
        part = value['text'].encode('utf-8', 'replace')
        start = data[value['$ranges']].find(part)
        return [{'start': start, 'end': start + len(part)}] if start >= 0 else value
    if is_handle(value, '$text') and isinstance(value.get('media_type'), str):
        return payload_object(value['$text'].encode('utf-8', 'replace'), value['media_type'])
    if isinstance(value, dict):
        return {k: resolve(v, identity, objects, data) for k, v in value.items()}
    if isinstance(value, list):
        return [resolve(v, identity, objects, data) for v in value]
    if isinstance(value, float) and value.is_integer():
        return int(value)
    return value


def canonical_identity(value: dict, fields: dict) -> str:
    """The canonical form of a resolved descriptor (KND-SCH-3, KND-SCH-5)."""
    out = dict(value)
    for field, (_, count) in fields.items():
        v = out.get(field)
        if isinstance(v, list) and not v and count in ('0..n', '0..n list'):
            del out[field]
        elif isinstance(v, list) and count in ('0..n', '1..n'):
            out[field] = sorted(v, key=lambda x: json.dumps(x, sort_keys=True))
    return json.dumps(out, sort_keys=True)


def unique_pairs(pairs: list) -> dict:
    keys = [k for k, _ in pairs]
    if len(set(keys)) != len(keys):
        raise ValueError('duplicate key')
    return dict(pairs)


def fixture_handles(where: str, value, bound: set[str], texts: dict[str, str | None], errors: list[str]) -> None:
    """Check the handles of a fixture descriptor value: $ref, $payload, $ranges and $text."""
    if isinstance(value, list):
        for v in value:
            fixture_handles(where, v, bound, texts, errors)
        return
    if not isinstance(value, dict):
        return
    marks = [k for k in value if k.startswith('$')]
    if not marks:
        for v in value.values():
            fixture_handles(where, v, bound, texts, errors)
        return
    mark = marks[0]
    if not isinstance(value.get(mark), str):
        errors.append(f'{where}: the handle {mark} does not have a string value')
        return
    shapes = {'$ref': {'$ref'}, '$payload': {'$payload'}, '$ranges': {'$ranges', 'text'}, '$text': {'$text', 'media_type'}}
    if len(marks) > 1 or mark not in shapes or set(value) != shapes[mark]:
        errors.append(f'{where}: bad handle {sorted(value)}')
        return
    name = value[mark]
    if mark == '$ref' and name not in bound:
        errors.append(f'{where}: handle {name} is not bound by an earlier descriptor')
    elif mark in ('$payload', '$ranges') and name not in texts:
        errors.append(f'{where}: payload {name} is not declared')
    elif mark == '$ranges':
        text = texts[name]
        if not isinstance(value['text'], str) or not value['text']:
            errors.append(f'{where}: $ranges needs a text')
        elif text is None or text.count(value['text']) != 1:
            errors.append(f'{where}: the text of $ranges does not occur one time in payload {name}')
    elif mark == '$text' and not (isinstance(name, str) and isinstance(value['media_type'], str)):
        errors.append(f'{where}: $text needs a string and a media_type')


def check_excerpt(at: str, value: dict, kind_of: dict) -> list[str]:
    """The excerpt text must come from the payload of its parent reading (BUN-EXC-3)."""
    ranges, payload, parent = value.get('ranges'), value.get('payload'), value.get('parent')
    if not (is_handle(ranges, '$ranges') and is_handle(payload, '$text')):
        return [f'{at}: an excerpt needs a $ranges handle and a $text payload']
    if payload['$text'] != ranges.get('text'):
        return [f'{at}: the $text of the payload is not the text of $ranges (BUN-EXC-3)']
    reading = kind_of.get(parent['$ref'], (None, {}))[1] if is_handle(parent, '$ref') else {}
    source = reading.get('payload') if isinstance(reading, dict) else None
    if not is_handle(source, '$payload') or source['$payload'] != ranges['$ranges']:
        return [f'{at}: $ranges does not name the payload of the parent reading (BUN-EXC-3)']
    return []


def check_fixtures(root: Path = FIXTURES) -> list[str]:
    """Check each fixture definition against the kind table."""
    if not root.exists():
        return []
    errors, collections, kinds, field_targets = [], {}, schemas(), targets()
    for path in sorted(root.glob('*/fixture.json')):
        where = str(path.relative_to(root.parent))
        try:
            fixture = json.loads(path.read_text(), object_pairs_hook=unique_pairs, parse_constant=no_constant)
        except ValueError as e:
            errors.append(f'{where}: not JSON without duplicate keys: {e}')
            continue
        if not all(valid_text(t) for t in json_strings(fixture)):
            errors.append(f'{where}: a string is not valid I-JSON Unicode (STS-MAL-3)')
        if not isinstance(fixture, dict) or set(fixture) != FIXTURE_FIELDS:
            errors.append(f'{where}: a fixture has exactly the fields {sorted(FIXTURE_FIELDS)}')
            continue
        if fixture['format'] != 'aavanam-fixture/v1':
            errors.append(f'{where}: format is not aavanam-fixture/v1')
        collection = fixture['collection']
        if not isinstance(collection, str) or collection in collections:
            errors.append(f'{where}: collection is not a string, or another fixture uses it')
        collections[collection if isinstance(collection, str) else ''] = where
        texts: dict[str, str | None] = {}
        objects: dict[str, dict] = {}
        data: dict[str, bytes] = {}
        payloads = fixture['payloads'] if isinstance(fixture['payloads'], dict) else {}
        files = set()
        for name, decl in payloads.items():
            if not (isinstance(decl, dict) and set(decl) == {'media_type', 'file'}
                    and isinstance(decl['media_type'], str) and isinstance(decl['file'], str)):
                errors.append(f'{where}: payload {name} needs media_type and file')
                continue
            file = path.parent / decl['file']
            if '/' in decl['file'] or decl['file'].startswith('.') or not file.is_file():
                errors.append(f'{where}: payload {name}: {decl["file"]} is not a file in the fixture folder')
                continue
            files.add(decl['file'])
            data[name] = file.read_bytes()
            objects[name] = payload_object(data[name], decl['media_type'])
            try:
                texts[name] = file.read_bytes().decode('utf-8')
            except UnicodeDecodeError:
                texts[name] = None
        for extra in sorted({f.name for f in path.parent.iterdir()} - files - {'fixture.json', 'README.md'}):
            errors.append(f'{where}: {extra} is not a declared payload')
        bound, kind_of, used, identity = set(), {}, set(), {}
        entries = fixture['descriptors'] if isinstance(fixture['descriptors'], list) else []
        if not entries:
            errors.append(f'{where}: descriptors is not a list of entries')
        for n, entry in enumerate(entries):
            at = f'{where}: descriptor {n}'
            if not (isinstance(entry, dict) and set(entry) == {'as', 'value'} and isinstance(entry['as'], str)):
                errors.append(f'{at}: an entry has exactly the fields as and value')
                continue
            handle, value = entry['as'], entry['value']
            at = f'{where}: descriptor {handle}'
            if handle in bound:
                errors.append(f'{at}: the handle is bound two times')
            kind = value.get('kind') if isinstance(value, dict) else None
            if not isinstance(kind, str) or kind not in kinds or kind == '':
                errors.append(f'{at}: unknown kind {kind!r}')
            else:
                fields = {**kinds[''], **kinds[kind]}
                for field in sorted(set(value) - set(fields)):
                    errors.append(f'{at}: field {field} is not in the schema of {kind} (KND-SCH-2)')
                for field, (vtype, count) in sorted(fields.items()):
                    if count in REQUIRED_COUNTS and field not in value:
                        errors.append(f'{at}: required field {field} is absent (KND-SCH-1)')
                    elif field in value:
                        errors += check_fixture_field(at, kind, field, vtype, count, value[field],
                                                      {h: k for h, (k, _) in kind_of.items()},
                                                      field_targets.get((kind, field)), identity)
                if kind == 'excerpt':
                    errors += check_excerpt(at, value, kind_of)
                if value.get('descriptor_profile') != 'aavanam/base/v1':
                    errors.append(f'{at}: descriptor_profile is not aavanam/base/v1')
            if kind in FIXTURE_EXCLUDED_KINDS:
                errors.append(f'{at}: a fixture cannot use the kind {kind}, because check_spec.py does not check its rules')
            fixture_handles(at, value, bound, texts, errors)
            fields = {**kinds[''], **kinds.get(kind, {})} if isinstance(kind, str) else {}
            identity[handle] = canonical_identity(resolve(value, identity, objects, data), fields) if isinstance(value, dict) else ''
            used |= {m for m in re.findall(r'"\$(?:payload|ranges)": "([^"]+)"', json.dumps(value))}
            bound.add(handle)
            kind_of[handle] = (kind, value)
        for name in sorted(set(payloads) - used):
            errors.append(f'{where}: payload {name} is not used')
        top = fixture['root']
        kind, value = kind_of.get(top, (None, {})) if isinstance(top, str) else (None, {})
        if kind != 'snapshot':
            errors.append(f'{where}: root is not the handle of a snapshot')
        elif value.get('collection') != collection:
            errors.append(f'{where}: the root snapshot has a different collection')
    return errors


# The permitted statements of the PostgreSQL dump of a release store (fixtures/README.md, "Release stores").
# A program that loads the dump runs each statement, so the list permits only the full statement forms that the
# dump program writes for the tables and rows of the backend schema. A skeleton is a statement with `''` for each string, `""` for each quoted name and
# `$$` for each dollar-quoted string. backend/conformance/dump.go has the same list.
DUMP_NAME = r'[a-z_][a-z0-9_]*'
DUMP_VALUE = r"(?:''|NULL|true|false|-?[0-9]+(?:\.[0-9]+)?(?:e[+-]?[0-9]+)?)"
DUMP_SET = frozenset({
    'SET statement_timeout = 0', 'SET lock_timeout = 0', 'SET idle_in_transaction_session_timeout = 0',
    'SET transaction_timeout = 0', "SET client_encoding = 'UTF8'", 'SET standard_conforming_strings = on',
    "SELECT pg_catalog.set_config('search_path', '', false)", 'SET check_function_bodies = false',
    'SET xmloption = content', 'SET client_min_messages = warning', 'SET row_security = off',
    "SET default_tablespace = ''", 'SET default_table_access_method = heap'})
DUMP_TEXT_FORMS = [re.compile(rf"SELECT pg_catalog\.setval\('public\.{DUMP_NAME}', [0-9]+, (?:true|false)\)")]
DUMP_COLUMN = rf'(?:{DUMP_NAME}|"")'
DUMP_TYPE = r'(?:bigint|bytea|integer|text|timestamp with time zone)(?:\[\])?'
# A part of a table definition: a column, or a check of the length of one column.
DUMP_ITEM = (rf'(?:{DUMP_COLUMN} {DUMP_TYPE}(?: DEFAULT now\(\))?(?: NOT NULL)?(?: COLLATE pg_catalog\."")?'
             rf'|CONSTRAINT {DUMP_NAME} CHECK \(\(octet_length\({DUMP_NAME}\) = [0-9]+\)\))')
DUMP_KEY = rf'(?:{DUMP_NAME}|sha256\({DUMP_NAME}\))'  # a part of an index key
DUMP_EVENT = r'(?:INSERT|UPDATE|DELETE|TRUNCATE)'
# Each form is the full statement. No form permits a query, and a form permits a function call only by name.
DUMP_FORMS = [re.compile(form) for form in (
    rf'INSERT INTO public\.{DUMP_NAME} (?:\({DUMP_NAME}(?:, {DUMP_NAME})*\) )?(?:OVERRIDING SYSTEM VALUE )?VALUES \({DUMP_VALUE}(?:, {DUMP_VALUE})*\)',
    rf'CREATE TABLE public\.{DUMP_NAME} \( ?{DUMP_ITEM}(?:, {DUMP_ITEM})* ?\)',
    rf"CREATE (?:UNIQUE )?INDEX {DUMP_NAME} ON public\.{DUMP_NAME} USING btree \({DUMP_KEY}(?:, {DUMP_KEY})*\)(?: WHERE \({DUMP_NAME} = ''::text\))?",
    rf'ALTER TABLE ONLY public\.{DUMP_NAME} ADD CONSTRAINT {DUMP_NAME} (?:PRIMARY KEY|UNIQUE) \({DUMP_NAME}(?:, {DUMP_NAME})*\)',
    rf'ALTER TABLE ONLY public\.{DUMP_NAME} ALTER COLUMN {DUMP_NAME} SET STORAGE (?:PLAIN|MAIN|EXTERNAL|EXTENDED)',
    rf'ALTER TABLE public\.{DUMP_NAME} ALTER COLUMN {DUMP_NAME} ADD GENERATED ALWAYS AS IDENTITY '
    rf'\( ?SEQUENCE NAME public\.{DUMP_NAME} START WITH [0-9]+ INCREMENT BY [0-9]+ NO MINVALUE NO MAXVALUE CACHE [0-9]+ ?\)',
    rf'CREATE TRIGGER {DUMP_NAME} BEFORE {DUMP_EVENT}(?: OR {DUMP_EVENT})* ON public\.{DUMP_NAME} FOR EACH (?:ROW|STATEMENT) '
    r'EXECUTE FUNCTION public\.(?:aavanam_inserts_only|aavanam_removal_only)\(\)')]
# A function body can run each statement type. Thus a function is permitted only if the SHA-256 digest of its
# statement is on this list: the two trigger functions of the backend schema, which only raise an exception.
DUMP_FUNCTIONS = frozenset({
    'b0340c96468d0bc5a9eb17bfef88671927356bbffc00cd4ff9d3dcc512cc7a58',
    'f2985dd4459697efef17d4e29d4f828aae8f0775ffe28a014890f88cecdf3b78'})
DUMP_SPACE = ' \t\r\n\f\v'
DUMP_TAG = re.compile(r'\$(?:[A-Za-z_][A-Za-z0-9_]*)?\$')  # the start of a dollar-quoted string


def dump_flat(text: str) -> str:
    """Replace each run of white space with one space."""
    return ' '.join(part for part in re.split(r'[ \t\r\n\f\v]+', text) if part)


def dump_word(c: str) -> bool:
    return c.isascii() and (c.isalnum() or c == '_') or not c.isascii()


def dump_statements(text: str) -> list[tuple[int, str, str]]:
    """Split a dump into its statements. Return the line, the text and the skeleton of each one. Raise
    ValueError for text that this reader cannot split with certainty."""
    statements, raw, skeleton, line, start, i = [], [], [], 1, None, 0
    while i < len(text):
        c = text[i]
        if text.startswith('--', i):  # a comment to the end of the line: PostgreSQL ends it at \n or at \r
            i = next((n for n in range(i, len(text)) if text[n] in '\r\n'), len(text))
        elif c in DUMP_SPACE:
            line += c == '\n'
            raw.append(c)
            skeleton.append(' ')
            i += 1
        elif text.startswith('/*', i):
            raise ValueError(f'line {line}: a block comment is not permitted')
        elif c == '\\':
            raise ValueError(f'line {line}: a backslash outside a string is not permitted')
        elif c == ';':
            if start is not None:
                statements.append((start, ''.join(raw).strip(DUMP_SPACE), dump_flat(''.join(skeleton))))
            raw, skeleton, start = [], [], None
            i += 1
        else:
            start = line if start is None else start
            end = i + 1
            if c in '\'"':
                if c == "'" and i and (dump_word(text[i - 1]) or text[i - 1] in '&$'):
                    raise ValueError(f'line {line}: a string with a prefix is not permitted')
                while True:
                    end = text.find(c, end)
                    if end < 0:
                        raise ValueError(f'line {line}: a string does not end')
                    if not text.startswith(c * 2, end):
                        break
                    end += 2
                end, mark = end + 1, c * 2
            elif c == '$' and not (i and dump_word(text[i - 1])) and (tag := DUMP_TAG.match(text, i)):
                end = text.find(tag.group(0), tag.end())
                if end < 0:
                    raise ValueError(f'line {line}: a dollar-quoted string does not end')
                end, mark = end + len(tag.group(0)), '$$'
            elif c == '$':
                raise ValueError(f'line {line}: a dollar sign outside a string is not permitted')
            else:
                mark = c
            raw.append(text[i:end])
            skeleton.append(mark)
            line += text.count('\n', i, end)
            i = end
    if start is not None:
        raise ValueError(f'line {start}: the last statement does not end')
    return statements


def dump_problems(text: str) -> list[str]:
    """Return the problems of the PostgreSQL dump of a release store: each statement that is not on the list."""
    try:
        statements = dump_statements(text)
    except ValueError as e:
        return [str(e)]
    problems = []
    for line, raw, skeleton in statements:
        flat = dump_flat(raw)
        if skeleton.startswith('CREATE FUNCTION '):
            if hashlib.sha256(raw.encode()).hexdigest() not in DUMP_FUNCTIONS:
                problems.append(f'line {line}: not a function of the list: {skeleton[:60]}')
        elif not (flat in DUMP_SET or any(f.fullmatch(flat) for f in DUMP_TEXT_FORMS) or any(f.fullmatch(skeleton) for f in DUMP_FORMS)):
            problems.append(f'line {line}: not a permitted statement: {skeleton[:60]}')
    return problems


def check_releases(root: Path = RELEASES) -> list[str]:
    """Check the definition of each release store: its fields, its steps and its bundle files (fixtures/README.md).
    The vector check gives the problems of the steps, for each vector that names the release."""
    errors = []
    for folder in sorted(p for p in root.glob('*') if p.is_dir()) if root.is_dir() else []:
        where = f'fixtures/releases/{folder.name}'
        try:
            definition = release_definition(folder.name, root)
        except ValueError as e:
            errors.append(f'{where}: {e}')
            continue
        for f in sorted(set(definition) - RELEASE_FIELDS):
            errors.append(f'{where}: unknown field {f}')
        if definition.get('format') != 'aavanam-release-store/v1':
            errors.append(f'{where}: format is not aavanam-release-store/v1')
        if definition.get('release') != folder.name:
            errors.append(f'{where}: release is not the name of the folder')
        if not isinstance(definition.get('commit'), str) or not re.fullmatch(r'[0-9a-f]{40}', definition['commit']):
            errors.append(f'{where}: commit is not the 40 hexadecimal digits of a commit')
        if not isinstance(definition.get('title'), str) or not definition['title']:
            errors.append(f'{where}: no title')
        if not all(valid_text(t) for t in json_strings(definition)):
            errors.append(f'{where}: a string is not valid I-JSON Unicode (STS-MAL-3)')
        for name in RELEASE_FILES:
            if not (folder / name).is_file():
                errors.append(f'{where}: no file {name}')
        dump = folder / 'backend' / 'postgresql.sql'
        if dump.is_file():
            try:
                # The bytes, with no change of a line end: a program that loads the dump sends these bytes.
                errors += [f'{where}: backend/postgresql.sql: {p}' for p in dump_problems(dump.read_bytes().decode('utf-8'))]
            except UnicodeDecodeError:
                errors.append(f'{where}: backend/postgresql.sql is not UTF-8 text')
        bundles = {f'bundles/{s["as_bundle"]}.json' for s in definition['steps'] if isinstance(s.get('as_bundle'), str)}
        for path in sorted(p for p in folder.rglob('*') if p.is_file()):
            name = path.relative_to(folder).as_posix()
            if name != 'release.json' and name not in RELEASE_FILES and name not in bundles:
                errors.append(f'{where}: {name} is not a file of a release store')
        for n, step in enumerate(definition['steps'], 1):
            at = f'{where}: step {n}'
            for f in sorted(set(step) - RELEASE_STEP_FIELDS):
                errors.append(f'{at}: a step of a release store has no field {f}')
            if step.get('operation') not in RELEASE_OPERATIONS:
                errors.append(f'{at}: the operation is not one of {", ".join(sorted(RELEASE_OPERATIONS))}')
            expect = step.get('expect')
            if not isinstance(expect, dict) or expect.get('status') != 'ok':
                errors.append(f'{at}: a step of a release store expects ok')
            request = step.get('request')
            if step.get('operation') == 'open_context' and not (
                    isinstance(request, dict) and set(request) == {'roots'} and isinstance(step.get('as_context'), str)):
                errors.append(f'{at}: open_context has only roots, and it has as_context')
            if step.get('operation') == 'export' and not isinstance(step.get('as_bundle'), str):
                errors.append(f'{at}: export has as_bundle')
            if step.get('operation') != 'export' and 'as_bundle' in step:
                errors.append(f'{at}: only export has as_bundle')
            bundle = folder / 'bundles' / f'{step.get("as_bundle")}.json'
            if isinstance(step.get('as_bundle'), str):
                try:
                    if not isinstance(json.loads(bundle.read_text()), dict):
                        errors.append(f'{at}: {bundle.name} is not a JSON object')
                except (OSError, ValueError) as e:
                    errors.append(f'{at}: no bundle file bundles/{bundle.name}: {type(e).__name__}')
    return errors


def check_states(documents: dict[str, tuple[str, str]], readme: str) -> list[str]:
    """Each contract document is normative. The compatibility statement of README.md lists each draft topic, and
    the document of each listed topic marks it (SPEC.md, "Document states"). `documents` maps a prefix to the name
    and the text of its document."""
    errors, marked = [], set()
    for prefix, (name, text) in documents.items():
        header = HEADER.search(text)
        if not header:
            continue  # check() gives the problem
        state = header[1]
        if state not in STATES:
            errors.append(f'{name}: unknown state {state}')
        elif state != 'normative':
            errors.append(f'{name}: the state is {state}, not normative')
        marked |= {f'{prefix}-{topic}' for topic in DRAFT_TOPIC.findall(text)}
    section = COMPATIBILITY.search(readme)
    line = DRAFT_LIST.search(section[1]) if section else None
    if not line:
        return errors + ['README.md: the 0.6 compatibility statement does not list the draft topics']
    listed = set() if line[1] == 'none' else set(re.findall(r'`([A-Z]{3}-[A-Z]{2,4})`', line[1]))
    if line[1] != 'none' and not listed:
        errors.append('README.md: the list of draft topics is not "none" or a list of topics')
    errors += [f'{t}: a draft topic that the compatibility statement does not list' for t in sorted(marked - listed)]
    errors += [f'README.md: {t} is listed as a draft topic, but its document does not mark it' for t in sorted(listed - marked)]
    return errors


def check(vectors: Path = VECTORS) -> list[str]:
    errors = []
    index = {}
    for line in (ROOT / 'SPEC.md').read_text().splitlines():
        m = INDEX_ROW.match(line)
        if m:
            if m[1] in index:
                errors.append(f'SPEC.md: prefix {m[1]} is listed twice')
            index[m[1]] = ROOT / m[2]
    listed = set(index.values())
    for path in sorted((ROOT / 'docs/contracts').glob('*.md')):
        if path not in listed:
            errors.append(f'{path.name}: not listed in SPEC.md')
    seen = {}
    withdrawn = set()
    for prefix, path in index.items():
        if not path.exists():
            errors.append(f'SPEC.md: {path.relative_to(ROOT)} does not exist')
            continue
        text = path.read_text()
        header = HEADER.search(text)
        if not header:
            errors.append(f'{path.name}: no state and prefix line')
            continue
        state, own = header.groups()
        if own != prefix:
            errors.append(f'{path.name}: prefix {own} does not match index prefix {prefix}')
        topics = set(TOPIC_ROW.findall(text))
        clauses = CLAUSE.findall(text)
        withdrawn |= set(WITHDRAWN.findall(text))
        if state == 'stub' and clauses:
            errors.append(f'{path.name}: a stub must not contain clauses')
        for p, topic, n in clauses:
            cid = f'{p}-{topic}-{n}'
            if p != prefix:
                errors.append(f'{path.name}: {cid} uses another document prefix')
            if topic not in topics:
                errors.append(f'{path.name}: {cid} uses an unlisted topic')
            if cid in seen:
                errors.append(f'{path.name}: {cid} is also defined in {seen[cid]}')
            seen[cid] = path.name
    for path in [ROOT / 'SPEC.md', *index.values()]:
        if not path.exists():
            continue
        for cid in set(LOOSE_ID.findall(path.read_text())):
            if cid not in seen and path.name != 'SPEC.md':
                errors.append(f'{path.name}: {cid} is cited but not defined')
    documents = {prefix: (path.name, path.read_text()) for prefix, path in index.items() if path.exists()}
    errors += check_states(documents, (ROOT / 'README.md').read_text())
    return (errors + check_registry() + check_profile_tables() + check_statuses(list(index.values())) + check_reserved()
            + check_vectors(set(seen), withdrawn, vectors) + check_fixtures() + check_releases())


if __name__ == '__main__':
    problems = check()
    for p in problems:
        print(p)
    print(f'{len(problems)} problem(s)')
    sys.exit(1 if problems else 0)
