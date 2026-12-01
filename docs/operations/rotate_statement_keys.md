# `rotate_statement_keys`

This page describes release 1.1.0. Contract: [document 26](../contracts/26-signed-root-statements.md), SGN-KEY-4 to SGN-KEY-6.

Give a device store a new key set. The key set lists the signing keys that the store accepts for a root statement. It can also mark a key as compromised and change the root key.

The operation is a part of the profile `aavanam/signed-bundle/v1`. Only a device store has it.

## Request

| Field | Value |
|---|---|
| `key_set` | A key set document with a signature of the root key of the store. |

A key set document has these fields:

| Field | Value |
|---|---|
| `format` | `aavanam-statement-keys/v1` |
| `version` | An integer of 1 or more. It is higher than the version of the key set of the store. |
| `keys` | The signing keys. Each key has `key_id` and `public_key`. The list replaces the list of the store. |
| `compromised` | Optional. Key IDs that get a compromise mark. A mark stays for the life of the store. |
| `root` | Optional. The new root key. |
| `signature` | The base64 text of the Ed25519 signature of the signed bytes. |

The signed bytes are the value of `format`, one line feed byte, then the RFC 8785 encoding of the document without `signature` (SGN-SIG-1). A statement has the same rule. The function `aavanam.store.signed_bytes` returns these bytes.

## Example

The example continues the [quickstart](../../README.md#try-it). Run the quickstart first, in the same Python session, from the root of the repository. The example signs with the test signer of the conformance runner. An application uses a maintained Ed25519 library and keeps each seed secret.

```python
import sys
sys.path.insert(0, 'conformance')
import signer  # the test signer: do not use it for a real key
from aavanam.store import signed_bytes

def public(seed):
    return base64.b64encode(signer.public_key(seed)).decode()

def sign(seed, value):
    return {**value, 'signature': base64.b64encode(signer.sign(seed, signed_bytes(value))).decode()}

root_seed, key_seed = signer.seed_of('example root'), signer.seed_of('example key')
device = Store(role='device')
device.call('declare_statement_root', {'root_key': public(root_seed)})
key_set = sign(root_seed, {'format': 'aavanam-statement-keys/v1', 'version': 1,
                           'keys': [{'key_id': 'release-key-1', 'public_key': public(key_seed)}]})
print('key set', device.call('rotate_statement_keys', {'key_set': key_set})['status'])

# The application that releases a bundle makes the statement of the bundle and signs it.
bundle = store.call('export', {'context': agent, 'roots': [snap]})['bundle']
statement = sign(key_seed, {'format': 'aavanam-root-statement/v1', 'roots': bundle['roots'],
                            'time': '2026-05-01T08:00:00Z', 'key_id': 'release-key-1'})
out = device.call('import', {'bundle': {**bundle, 'statement': statement}})
print('signed bundle', out['status'], len(out['items']))

# A statement with the signature of a different key does not import.
bad = sign(root_seed, {k: v for k, v in statement.items() if k != 'signature'})
out = device.call('import', {'bundle': {**bundle, 'statement': bad}})
print('different key', out['status'], out['reasons'][0]['code'])

# Version 2 marks the key as compromised. The store refuses each later statement of that key ID.
key_set = sign(root_seed, {'format': 'aavanam-statement-keys/v1', 'version': 2, 'keys': [],
                           'compromised': ['release-key-1']})
print('key set', device.call('rotate_statement_keys', {'key_set': key_set})['status'])
out = device.call('import', {'bundle': {**bundle, 'statement': statement}})
print('marked key', out['status'], out['reasons'][0]['code'])
```

Output:

```text
key set ok
signed bundle ok 9
different key failed signature_invalid
key set ok
marked key failed compromised_key
```

## The statement of a bundle

A statement names the roots of its bundle. A root is the digest of a descriptor, and a descriptor names the digest of each payload. Thus one signature covers each descriptor and each payload byte that the roots reach.

- The statement has `roots`, and it has `base`, `filter` and `withheld` if the bundle has them, with the same values (SGN-STM-2).
- `time` is the UTC time of the export, in the form `YYYY-MM-DDTHH:MM:SSZ`. The store checks only its form.
- `key_id` names a signing key of the key set.
- For a raw bundle, put the statement in the manifest.
- The store refuses a bundle that has a descriptor or payload bytes outside the closure of the signed roots (SGN-IMP-4).

## Limits

- A statement does not show that a bundle is the newest one. An earlier bundle with a statement of a key in the key set imports again. An import adds content, and it does not remove content. Use `time` to select the roots that the application reads.
- To stop the use of a key, send a key set without it. To stop it for the life of the store, list its key ID in `compromised`. Do not use that key ID again.
- A compromise mark applies to later imports. It does not remove the content of an earlier import. Remove that content with [`gc_collect`](gc_collect.md) if necessary.
- A key set of a lower or equal version does not replace the key set of the store. Keep a record of the last version that you signed.

## Result

No items. A second call with the same document is `ok` and changes nothing.

## Typed reasons

- `trust_root_absent`: The store has no root key. Call [`declare_statement_root`](declare_statement_root.md) first.
- `signature_invalid`: The signature is not a signature of the root key of the store for the signed bytes.
- `key_set_version`: The version is not higher than the version of the key set of the store. The status is `incompatible`.
- `field_type`: The document does not have the form of a key set.
- `unsupported_role`: The store is a writer store or a local output store.
- `reserved_profile`: The store does not declare the profile. The status is `unsupported`.

Each operation can also give the reasons of a malformed request (STS-MAL-1). See [the index](README.md#typed-reasons).
