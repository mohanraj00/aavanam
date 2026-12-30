# Write to a server from Python

This page describes the module `aavanam.client`. It is new in release 1.3.0. The module is not an operation of the contract. It uses these clauses: [document 19](../contracts/19-producer-storage.md), PRD-PRO-1 to PRD-PRO-4, and [document 22](../contracts/22-network-read-binding.md), NET-TRN-1 to NET-TRN-5.

## Problem

A capture tool is a Python program. It keeps its receipts, its review tasks and its logs in the producer section of a store. `ChainedLogStore` gives the tool a store protocol on that section. The store is on `aavanam-server`, which accepts a write only on its write socket.

`WriteClient` is a client of that socket. It has the method `call(operation, request)` of the reference store, so `ChainedLogStore` takes it in place of a store. It uses only the standard library. For the read socket, use `ReadClient` of the same module ([read-from-python.md](read-from-python.md)).

## Start the server

The server and the tool run as the same user, on the same machine. That user owns the folder of the socket, and no other user can write to the folder:

```sh
install -d -m 0700 /run/capture
aavanam-server --write-socket /run/capture/write.sock
```

The DSN of PostgreSQL comes from `AAVANAM_PG_DSN`. For a test with no database, use `--storage mem`. The data is then lost when the server stops.

## Write and read

The tool gives its rules to `ChainedLogStore`: the key of an object, the check of its bytes, the canonical JSON text, the log names and the error classes.

```python
import hashlib
import json
from types import SimpleNamespace

from aavanam.chained import ChainedLogStore
from aavanam.client import WriteClient


class StoreError(Exception):
    pass


class NotFound(StoreError):
    pass


def key(kind, data):
    return 'sha256:' + hashlib.sha256(kind.encode() + b'\0' + data).hexdigest()


def jcs(value):  # sufficient for the records of this example
    return json.dumps(value, sort_keys=True, separators=(',', ':'), ensure_ascii=False)


rules = SimpleNamespace(key=key, check_bytes=lambda kind, data: None, jcs=jcs,
                        LOGS={'events': 1, 'deleted': 0}, NotFound=NotFound, StoreError=StoreError)

client = WriteClient('/run/capture/write.sock', timeout=60)
store = ChainedLogStore(client, 'capture-tool', rules)

receipt = store.put('receipt@1', b'{"page":1,"result":"admitted"}')
store.append(('events', receipt), {'step': 'capture'})
store.append(('events', receipt), {'step': 'review'})

print(store.get('receipt@1', receipt).decode())
print([(r['sequence'], r['step']) for r in store.read(('events', receipt))])
print(store.object_keys() == ([receipt], []))
```

Output:

```text
{"page":1,"result":"admitted"}
[(1, 'capture'), (2, 'review')]
True
```

## The checks of the socket

The client does the checks of the server on the path of the socket before each connect:

1. The path is absolute. The client follows each symbolic link of the folder path.
2. The root or the user of the process owns each folder and each link on the path.
3. A folder above the socket folder that a group or other users can write to has the sticky bit.
4. The user owns the socket folder, and a group or other users have no write permission on it.
5. The socket is a socket file, not a link. The user owns it, and its mode is 0600.

If a check fails, the call raises `SocketRefused` and does not connect. `SocketRefused` is a `TransportError`.

## Faults

A call returns only a result envelope that the server sent. A status that is not `ok` is also a result, and `ChainedLogStore` gives it as an error of the rules. Each other outcome raises `TransportError`, which goes through `ChainedLogStore` with no change:

- there is no socket, or no server listens on it;
- the connection closes before the end of the response;
- the HTTP status is not 200, or the body is not JSON with the envelope of the operation;
- the body is larger than `max_response_bytes`, 512 MiB by default;
- the call does not end in `timeout` seconds, 120 by default. The limit is for the full call: the connect, the send and the read of the response.

A request that is larger than the limit of the server (`--write-max-body-bytes`) also gives this error. The server can close the connection before it reads the full request.

`TransportError.sent` tells what is known about the write:

| `sent` | Meaning |
|---|---|
| `False` | The client sent no byte of the request. The operation did not run. |
| `True` | The store can have the write. The error does not tell if the operation ran. |

The client never sends a request again. If `sent` is true, examine the store before you do the write again:

| Call | After an error with `sent` true |
|---|---|
| `put` | Do the call again. The same key with the same bytes does not change the store (PRD-OBJ-2). |
| `append` | Read the log first. If the last records have your record, the append is complete. If you append again with no read, the log can have the record two times. |
| `forget` | Read the log `('deleted',)` first. If it has a new record of your key, the removal is complete. |
