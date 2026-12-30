# Read from a server with Python

This page describes the class `ReadClient` of the module `aavanam.client`. It is new after release 1.3.0. The class is not an operation of the contract. It uses these clauses: [document 08](../contracts/08-views-contexts-and-capabilities.md), CTX-LIF-1 to CTX-LIF-3, and [document 22](../contracts/22-network-read-binding.md), NET-TRN-1 to NET-TRN-4, NET-SCP-1 to NET-SCP-3.

## Problem

A library desk keeps its catalog in a store on `aavanam-server`. A Python program reads the catalog through the read socket of the server. Without a client, each program writes its own checks of the socket and of the response.

`ReadClient` does these checks. It has the method `call(operation, request)` of the reference store, and it uses only the standard library. It refuses an operation that the network read binding does not have, so a program with this client writes no content.

## Start the server

The server and the program run as the same user, on the same machine. That user owns the folder of the socket, and no other user can write to the folder:

```sh
install -d -m 0700 /run/desk
aavanam-server --read-socket /run/desk/read.sock
```

The DSN of PostgreSQL comes from `AAVANAM_PG_DSN`. The read socket replaces the TCP read listener.

## Open, list, read and close

The program opens a read context on the head of the collection `catalog`. It lists the items, reads one item and closes the context. A context with a `life` also ends if the program stops before the close.

```python
import base64

from aavanam.client import ReadClient

client = ReadClient('/run/desk/read.sock', timeout=60)


def call(operation, **request):
    result = client.call(operation, request)
    if result['status'] != 'ok':  # a status that is not `ok` is not an empty result
        raise RuntimeError(f"{operation}: {result['status']} {[r['code'] for r in result['reasons']]}")
    return result


context = call('open_context', heads=['catalog'], life=300)['context']
try:
    listed = call('list_items', context=context, kinds=['artifact'])['items']
    print([i['logical_id'] for i in listed])
    book, = call('read', context=context, ref=listed[0]['ref'])['items']
    print(base64.b64decode(book['data']).decode())
finally:
    call('close_context', context=context)
```

Output:

```text
['book:harbor-lights', 'book:river-maps']
Harbor Lights, shelf 4
```

## The refusals

The client raises an error before the connect in these cases:

| Error | Case |
|---|---|
| `SocketRefused` | The path of the socket does not pass the checks. They are the checks of [write-from-python.md](write-from-python.md#the-checks-of-the-socket), also for the mode 0600. A socket with a different `--read-socket-mode` is refused. |
| `OperationRefused` | The operation is in the operation table and not in the network read binding (NET-SCP-3), for example `put`, `publish` and `producer_get`. |

A name that the client does not know goes to the server, so a program can call an operation of a later server. If the server does not have the operation, the result has the status `unsupported` with the reason `unsupported_operation` (NET-SCP-2).

## Faults

The two errors of the table are a `TransportError`. Each other call with no result envelope also raises `TransportError`, for the reasons that [write-from-python.md](write-from-python.md#faults) gives. The default limits are the same: 512 MiB for a response and 120 seconds for a call.

If `TransportError.sent` is true, the operation can have run. A read changes no content, so the program can send the call again. After a fault of `open_context`, the store can have a read context that the program does not know. Its `life` ends it.

The client does not calculate a digest. It gives the envelope that the server sent.
