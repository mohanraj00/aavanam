# Write service

This example is a service in front of the write socket of a store. It gives each writer process a permission for a list of collections, and it writes a job record for each call. The store code does not change.

The write socket of `aavanam-server` (`--write-socket`, mode `0600`) has no access control of its own. Each process that can open the socket can call each write operation on each collection. The server keeps no record of a call after the call ends. This service adds these two controls, and it is the only client of the write socket.

## How it works

1. The service reads [writers.json](writers.json). The file gives each writer name and the collections that the writer can change. A writer name with no entry has no socket, so it can change no collection. The file can also give the user ID and the group ID of each writer process (see "The peer of a connection").
2. The service opens one Unix socket for each writer, `<socket-dir>/<writer>.sock`. The socket has mode `0600`, or mode `0666` for a writer with a user ID or a group ID. The service knows the writer from the socket of the connection. It ignores a writer name in a request body or in a header. Each writer has at most 8 open connections (`--connections`). The service closes a new connection over that limit at once, so one writer cannot use the threads of the other writers. The service waits at most 30 seconds for each read of a request (`--idle-timeout`).
3. Each socket has the paths, the request bodies and the result envelopes of the write socket: `POST /v1/op/<operation>`.
4. The service finds the collection of the call. If the writer has that collection, the service sends the request body to the write socket with no change, and gives the response of the store with no change.
5. If the writer does not have that collection, the service refuses the call with a typed reason, and it does not call the store.
6. For each call, permitted or refused, the service appends one job record to the job file before it sends the response.
7. At SIGTERM or Ctrl-C, the service takes no new call. It waits until each active call has its job record in the file, and then it closes the file.

The service does not decide acceptance, and it does not make an activation record. For a gated collection, the writer sends the activation record in its `publish` request, and the store checks it, as before.

## The peer of a connection

The value of a writer in `writers.json` is a list of collections, or an object with these fields:

| Field | Value |
|---|---|
| `collections` | The list of collections of the writer. It is necessary |
| `uid` | The user ID that the writer process must have. It is optional |
| `gid` | The group ID that the writer process must have. It is optional |
| `rate` | The calls each second of the writer, from 0 to 1000000. 0 gives no limit. It is optional. The default is the value of `--rate`, 50 |
| `operations` | The list of operations that the writer can call, from `put`, `create_snapshot`, `create_candidate`, `publish`, `import` and `build_inputs`, with no duplicate. It is optional. The default is `put`, `create_snapshot`, `create_candidate` and `publish` |

For example: `{"writers": {"catalog-loader": {"uid": 1001, "collections": ["sample-catalog"]}}}`.

The writer `importer` below can import a bundle of `notes`, then make a candidate on the imported snapshot and publish it (issue #275). It cannot call `put` or `create_snapshot`:

```json
{"writers": {"importer": {"collections": ["notes"], "operations": ["import", "create_candidate", "publish"]}}}
```

If a writer has a `uid` or a `gid`, the service reads the credentials of the peer process of each connection, before it reads a request. Linux gives them with `SO_PEERCRED`, and macOS with `LOCAL_PEERCRED`. The service compares the effective user ID and the effective group ID of the peer. If one of them is different, or if the service cannot read them, the service closes the connection with no response. It appends one job record with the reason `peer_not_permitted`.

Such a writer runs as a different user from the service, so its socket has mode `0666`, and the service checks the peer. A writer with no `uid` and no `gid` has a socket with mode `0600`, and the service does not check its peer. On a platform with no peer credentials, the service does not start if a writer has a `uid` or a `gid`.

## The collection of a call

| Operation | Collection |
|---|---|
| `put` | None. A `put` writes content-addressed objects and changes no collection until a snapshot names them. A writer with one or more collections can call `put`. A `put` of a snapshot or a layer descriptor gets the reason `descriptor_not_permitted`, because a snapshot names a collection and a layer names its base collection. A writer makes a snapshot with `create_snapshot`. A `put` of a removed object gets the reason `removed_object` (see "Removed objects") |
| `create_snapshot` | The field `collection` of the request |
| `create_candidate` | The collection of the snapshot in the field `snapshot`. The service does not check the collections of `expected_heads`: the store only compares their heads, and the call does not change them. The reason `other_head_moved` tells the writer that such a head is different |
| `publish` | The collection of the candidate in the field `candidate` |
| `import` | The one collection that the snapshot descriptors (`collection`) and the layer descriptors (`base`) of the bundle name. A bundle with no such descriptor has no collection, as a `put`. A bundle with descriptors of two or more collections gets the reason `mixed_collections`, because each job record has one collection. An import of a removed object gets the reason `removed_object` (see "Removed objects"). The service reads only the JSON request of BUN-IMP-1. The write socket does not take a raw bundle |
| `build_inputs` | None. The operation writes one `build-lock` (LCK-BLD-3). A lock is a content-addressed object, and it changes no collection. A writer can also write the same lock with `put`. A writer with one or more collections can call `build_inputs`. The writer opens the read context of the request with `open_context` on the read socket of the same store |

The service is the only client of the write socket. Thus each snapshot and each candidate of the store came from a job record of the service. The service reads the job file at start, and it gets the collection of each snapshot and each candidate from the records with status `ok`. A snapshot or a candidate that is not in the job file gets the reason `unknown_target`.

An `ok` import records each snapshot descriptor of its bundle in the field `refs` of its job record. Thus an imported snapshot is a known target of `create_candidate`, and its candidate is a known target of `publish`, for each writer with the collection of the snapshot.

The service refuses each operation that is not in the `operations` of the writer with the reason `operation_not_permitted`. It refuses each other operation of the store with the same reason, because such an operation is not a write of one collection. For example, `gc_collect` and `remove` change the whole store. An operator calls them on the write socket directly.

## Removed objects

An operator removes an object of the Evidence section with `remove` on the write socket (REL-RMV-1). A later `put` of the same descriptor adds the object again (REL-RMV-11), and the store does not refuse it. The object is then a member of each read context that opens later on a snapshot that reaches it, also a snapshot of a collection that the writer does not have.

An `import` of the same descriptor also adds the object again (REL-RMV-11). Thus the service refuses each `put` and each `import` that adds a removed object again, for each writer:

1. The service gets the revision of each descriptor of the `put` or of the bundle of the `import` (IDN-CAN-2) with the reference implementation of the checkout, in `src/`.
2. It reads the removal records of the store with `removals` (REL-RMV-6).
3. If a revision has a removal record, it refuses the call with the reason `removed_object`, and it does not call the store.

To add a removed object again, the operator calls `put` or `import` on the write socket directly.

## The rate of a writer

Each writer has a token bucket. It holds at most `rate` calls, and it gets `rate` new calls each second. A call when the bucket is empty gets the reason `rate_limited` (429). The service does not call the store, and it appends no job record for this call, so that a writer cannot make the job file grow at a high rate. The next record of that writer has the field `rate_limited`, with the number of such calls since its last record.

A refused peer (`peer_not_permitted`) has a different bucket with the same rate, so that a refused process does not use the calls of the writer. Over that rate, the service closes the connection with no record, and the next `peer_not_permitted` record counts it.

## Typed reasons of a refusal

A refusal is a JSON object `{"service": "write-service/v1", "refused": <reason>, "writer", "operation", "collection"}`. It is not a result envelope of the store, so a writer cannot read it as a store result.

| Reason | HTTP status | Meaning |
|---|---|---|
| `collection_not_permitted` | 403 | The writer does not have the collection of the call, or it has no collection |
| `operation_not_permitted` | 403 | The operation is not in the `operations` of the writer, or it is not in the table above |
| `descriptor_not_permitted` | 403 | A `put` request has a snapshot or a layer descriptor |
| `mixed_collections` | 403 | The snapshot and the layer descriptors of the bundle of an `import` name two or more collections |
| `removed_object` | 403 | A descriptor of a `put` or of the bundle of an `import` has the reference of a removal record of the store |
| `rate_limited` | 429 | The writer has more calls than its rate (see "The rate of a writer"). The service does not use the body. It sends the response, drops a body of at most 16 MiB, and closes the connection |
| `peer_not_permitted` | none | The user ID or the group ID of the peer process is not the ID of the writer. The service closes the connection with no response |
| `unknown_target` | 403 | The snapshot or the candidate of the call is not in the job file |
| `collection_absent` | 400 | A `create_snapshot` request has no collection name |
| `malformed_request` | 400 | The body is not a JSON object, it has a duplicate key, or it is nested past the limit of the JSON parser. Or a descriptor of a `put` is not a JSON object, it is nested past that limit, or its `kind` is not a string. Or an `import` request has no `bundle` object with a list of descriptor texts, a descriptor of the bundle has one of these defects, or a snapshot or a layer descriptor of the bundle has no collection name |
| `unknown_path` | 404 | The path is not `/v1/op/<operation>` |
| `method_not_allowed` | 405 | The method is `GET`. This refusal has only the fields `service` and `refused` |
| `length_required` | 411 | The request has no `Content-Length`, its `Content-Length` is not a number, or it has a `Transfer-Encoding` |
| `request_timeout` | 408 | The body did not arrive in the idle timeout |
| `body_too_large` | 413 | The body is larger than 16 MiB |
| `removals_unavailable` | 502 | The service could not read the removal records of the store. The service did not send the `put` or the `import` |
| `store_unavailable` | 502 | The write socket did not give a full response. The store can have the write. Read the store to check |

The service does not read the full body of a call with the reason `unknown_path`, `method_not_allowed`, `length_required`, `request_timeout`, `body_too_large` or `rate_limited`. It sends the response with the header `Connection: close`, it drops a body of at most 16 MiB, and then it closes the connection. Thus the bytes of a body never run as the next request, and a client that sends its body late can read the response. The service closes the connection at once if the body is larger than 16 MiB, if the request has no valid `Content-Length`, or after `request_timeout`. A client that still sends its body at that time can get a write error before it reads the response. After each other refusal in the table with an HTTP status, the connection stays open.

A duplicate key is refused because two JSON readers can read two different values for it.

## The job record

The job file is in JSON Lines, with one object for each call. The service appends each record and syncs the file to the disk before it sends the response.

When the records that the service appended since its start or its last rotation are more than `--jobs-max-bytes` (default 64 MiB), the service rotates the file:

1. It writes a new file with one record for each collection. Each record has the operation `rotate`, the status `ok` and the `refs` of each snapshot and each candidate of that collection. A restart needs only these records.
2. It replaces `<jobs>.1` with the current file, and the new file then replaces the current file. Each step keeps a complete job file at its path.

Thus the job file and `<jobs>.1` keep the records of each call since the last two rotations.

At start, the service reads each line of the job file. If the last line is not complete, because an append stopped before its end, the service removes it. Then it appends a record with the status `partial_line_ignored`, the SHA-256 digest of the removed bytes in `request_sha256`, and their number in `partial_bytes`. A record of the service itself has the writer null. A line that is not a record before the last line stops the start.

| Field | Value |
|---|---|
| `job` | A random job ID |
| `writer` | The writer name of the socket |
| `operation` | The operation of the path |
| `collection` | The collection of the call, or null |
| `request_sha256` | The SHA-256 digest of the request body, in lowercase hex |
| `status` | The status of the store result. A permitted call has it |
| `refused` | The reason of a refusal. A refused call has it |
| `refs` | The snapshot or the candidate that an `ok` result made, or the snapshots of the bundle of an `ok` import |
| `rate_limited` | The calls of the writer over its rate since its last record. A record has it only if the number is more than 0 |
| `peer_uid`, `peer_gid` | The effective user ID and group ID of the peer, or null if the service cannot read them. A record with the reason `peer_not_permitted` has them |
| `started`, `ended` | The start and the end time, in UTC |

## Run it from a clean checkout

You need Python 3.14 or later and Go 1.27 or later. Run this command from the root of the checkout:

```bash
python3 -B examples/write_service/run.py
```

The command does these steps:

1. It builds the backend driver `aavanam-conform` with `go build`. If `AAVANAM_CONFORM_BIN` gives the command of a built driver, it uses that driver.
2. It starts the driver with the storage in memory and a write socket (`-write-socket`). The write socket has the paths, the request bodies and the result envelopes of the write socket of `aavanam-server`.
3. It starts the service with [writers.json](writers.json). The writer `catalog-loader` has the collection `sample-catalog`, and the writer `hours-loader` has the collection `sample-hours`.
4. Each writer puts one note and makes a snapshot of its collection.
5. A defect in `hours-loader` makes a snapshot of `sample-catalog`. The service refuses the call, and the store does not change.
6. It prints the job file.

Output:

```text
catalog-loader create_snapshot sample-catalog: 200 ok
hours-loader create_snapshot sample-hours: 200 ok
hours-loader create_snapshot sample-catalog: 403 collection_not_permitted
catalog-loader put None ok
catalog-loader put None ok
catalog-loader put None ok
catalog-loader create_snapshot sample-catalog ok
hours-loader put None ok
hours-loader put None ok
hours-loader put None ok
hours-loader create_snapshot sample-hours ok
hours-loader put None ok
hours-loader put None ok
hours-loader put None ok
hours-loader create_snapshot sample-catalog collection_not_permitted
```

The puts of the defect are permitted, because a `put` changes no collection. The objects are not in a collection until a snapshot names them, and `gc_collect` can remove them.

## Run it on aavanam-server

Start the server with a write socket in a directory that only the user of the service can open. Then start the service with the same socket:

```bash
python3 -B examples/write_service/service.py --config examples/write_service/writers.json \
    --store-socket /srv/aavanam/write.sock --socket-dir /srv/writers --jobs /srv/writers/jobs.jsonl
```

The first line on stdout gives the socket of each writer. Give each writer process access only to its own socket, for example with the user or the group of the socket directory.

## Limits

- The example is a single process. Its job file is the only record of the snapshots and the candidates that it made. If you lose the file, the service refuses `create_candidate` and `publish` on the earlier snapshots and candidates.
- A writer that can open the write socket of the store can go around the service. Only the user of the service must have access to that socket.
- The rate of a writer limits the job records of its calls. The records of the snapshots and the candidates stay in each rotation, so their number grows with the number of snapshots and candidates.
- The rate of a writer is for each writer, not for all the writers. The service with `n` writers can append `n` times the rate.
- The check of removed objects and the write are not one transaction. If an operator calls `remove` between the check and the write of a `put` or an `import`, the call adds the object again. Stop the service before you remove objects, and start it again after the removal.
- The service reads all the removal records of the store for each `put` and each `import`.
- A removal record stays after the operator adds the object again (REL-RMV-11). Thus the service refuses a `put` or an `import` of that object also after that write.
- If two writers must not act as each other, run each writer as a different user, and give each writer a `uid` in `writers.json`. A writer with no `uid` and no `gid` has a socket with mode `0600`, and the service does not check its peer. Thus each process of the user of the service can act as that writer.
- A `gid` does not separate two writers that have the same group. Use a `uid` for each writer.
- Each local user can open a socket with mode `0666`. The service refuses each peer that is not the writer, and it appends a job record for each refusal. Give only the writer users search permission on the socket directory.
