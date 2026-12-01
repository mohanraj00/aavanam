# `declare_statement_root`

This page describes release 1.1.0. Contract: [document 26](../contracts/26-signed-root-statements.md), SGN-KEY-2, SGN-KEY-3.

Give a device store its root key. After this call, the device store and its local output store import only a bundle with a signed root statement.

The operation is a part of the profile `aavanam/signed-bundle/v1`. Only a device store has it. The Python reference declares the profile by default.

## Request

| Field | Value |
|---|---|
| `root_key` | The root key: the base64 text of the 32 bytes of an Ed25519 public key. |

The store cannot check that the key is the correct one. Get the key through a channel that you trust, for example the install package of the application.

## Example

The example continues the [quickstart](../../README.md#try-it). Run the quickstart first, in the same Python session, from the root of the repository. The store does not sign, and it keeps no private key. The example makes its key with the test signer of the conformance runner. An application uses a maintained Ed25519 library and keeps its seed secret.

```python
import sys
sys.path.insert(0, 'conformance')
import signer  # the test signer: do not use it for a real key

root_seed = signer.seed_of('example root')
root_key = base64.b64encode(signer.public_key(root_seed)).decode()
device = Store(role='device')
print(device.call('declare_statement_root', {'root_key': root_key})['status'])
bundle = store.call('export', {'context': agent, 'roots': [snap]})['bundle']
out = device.call('import', {'bundle': bundle})
print(out['status'], out['reasons'][0]['code'])
```

Output:

```text
ok
failed statement_required
```

The store has a root key and no key set. Thus no statement passes until [`rotate_statement_keys`](rotate_statement_keys.md) gives the store a key set.

## Result

No items. A second call with the same key is `ok` and changes nothing.

Only a key set that the root key signed changes the root key. If you lose the private root key, or a different party gets it, make a new device store.

## Typed reasons

- `root_mismatch`: The store has a different root key. The status is `incompatible`.
- `field_type`: The key is not a valid public key. A point of small order is not valid (SGN-SIG-3).
- `unsupported_role`: The store is a writer store or a local output store.
- `reserved_profile`: The store does not declare the profile. The status is `unsupported`.

Each operation can also give the reasons of a malformed request (STS-MAL-1). See [the index](README.md#typed-reasons).
