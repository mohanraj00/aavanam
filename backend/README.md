# Aavanam backend

## Container image

The image name is `ghcr.io/mohanraj00/aavanam-server`. The Git tag `backend/vX.Y.Z` gives the image tag `X.Y.Z`. The owner runs **Publish backend image** from `main` and supplies the Git tag. The workflow tests the tagged source on PostgreSQL 17 before it publishes the Linux amd64 image. A tag push does not start publication.

The image runs `aavanam-server` as `nonroot` and accepts the same flags and environment as the binary. Set `AAVANAM_PG_DSN` to a PostgreSQL 17 or 18 database that the container can reach. The default read address is `127.0.0.1:8437` inside the container. Set `--read-addr 0.0.0.0:8437` to accept connections on the container network. Put access control in front of the read listener. See [document 22](../docs/contracts/22-network-read-binding.md).

Use `--write-socket` to enable the optional Unix socket for writes. Use a private directory that the container user owns. See [Socket directory](#socket-directory). The image adds no network listener for writes.

### Verify a release

The publication job summary records the image digest and the source commit. Compare the `Digest` from `imagetools inspect` with the digest in the summary. Use that digest to pin a deployment. The following commands use an example version and a placeholder digest.

```sh
image=ghcr.io/mohanraj00/aavanam-server
docker buildx imagetools inspect "$image:1.0.0"
digest='sha256:<64-hex-digits>'
docker buildx imagetools inspect "$image@$digest" --format '{{ json .SBOM }}'
docker buildx imagetools inspect "$image@$digest" --format '{{ json .Provenance }}'
gh attestation verify "oci://$image@$digest" --repo mohanraj00/aavanam \
  --signer-workflow mohanraj00/aavanam/.github/workflows/image.yml
```

Buildx attaches the SBOM and build provenance to the image index. GitHub signs a separate provenance attestation for that index digest. The `gh` command checks the signature and workflow identity. Sign in to GHCR if the package requires authentication.

### Run the image check

Run `make check-image` from the repository root with `AAVANAM_PG_DSN` set to a PostgreSQL 17 test database. The conformance driver removes all store rows between vectors. The image serves the HTTP read calls for the active profile. The driver handles fixture writes and calls that need the test clock or fall outside the read binding. The reference implementation handles the device and output stores.

For a URL with a loopback host, the check uses `host.docker.internal` from the container. If the container needs a different address, set `AAVANAM_IMAGE_PG_DSN`. To use an existing Docker network, set `AAVANAM_IMAGE_NETWORK`.

## Read listener

The service uses TCP address `127.0.0.1:8437` by default. Use `--read-addr` to set a different TCP address.

On Unix, use `--read-socket` with an absolute path to serve the same read API on a Unix socket. This option replaces the TCP listener. If you set `--read-socket`, omit `--read-addr`. Set `--read-socket-mode` to an octal file mode. The default mode is `0600`.

```sh
aavanam-server --read-socket /run/library-catalog/read.sock --read-socket-mode 0660 \
  --max-result-bytes 33554432
curl --unix-socket /run/library-catalog/read.sock http://localhost/v1/about
```

NET-TRN-1 specifies HTTP/1.1 over TCP. NET-TRN-5 sets the default TCP address and requires a separate listener for writes. The Unix socket is a service option outside the transport defined by the binding. It uses the same HTTP paths, request bodies, limits and result envelopes. `--write-socket` can still set a separate socket for writes. Its mode is `0600`.

On Linux, the socket mode can prevent other local users from reading the store. Use `0660` to give access to the socket owner and members of its group. Set the group through the service account or the socket directory. Give permitted clients search permission on the directories in the path. Use directory permissions to restrict access on systems that do not check socket modes on connect.

### Body limit

Use `--max-body-bytes` to set the limit of a request body on the read listener. The default is 1048576 bytes (1 MiB). In release 1.4.0 and earlier, it was 16 MiB. A larger body gives the HTTP status 413 and no envelope (NET-LIM-1). `GET /v1/about` gives the value in `max_body_bytes`. Increase it only if your clients send larger requests, because a call can need much more memory than the size of its body. The write listener has a separate limit, `--write-max-body-bytes`.

### Call limit

Use `--max-calls` to set one limit for all operations on the read listener. The default is 64. After the handler reads the body and checks its size, the call waits if all places are in use. The wait counts in `--deadline`. If the deadline ends during the wait, the call gives `deadline_exceeded` and the operation does not start. A call can still hold its place after it gives `deadline_exceeded`. The place becomes free when the operation ends.

The limit excludes request bodies and connections. Each waiting call can hold a body of up to `--max-body-bytes`. The host or the proxy in front of the server owns the rate limit for each client, the queue design and authentication.

### Result limit

Use `--max-result-bytes` to set a byte limit for the JSON result of a call on the read listener. With no value, the limit is off. A result above the limit gives status `failed`, reason `incomplete_result` and no items. A result of exactly the limit passes. The client can send a smaller `limit` if the operation has that field.

The limit excludes `open_context`, `close_context`, an `export` with status `ok`, and the envelopes for the deadline and result limits (NET-LIM-4).

Set a value larger than the largest result that a client needs. Multiply `--max-calls` by the result limit to get a rough guide for the bytes of the responses that the server can hold at one time. This number excludes the working memory of a call. The value 33554432 in the start command is an example. It is not a measured recommendation.

### Diagnostics

With `--diagnostics`, the service writes one JSON line for each request and for each call to the standard error output, and one line with the counts when it stops. A line has names of closed sets, size buckets and times. It has no content of the store, no reference, no query and no context identity. [The design](../docs/design/diagnostics.md) gives the schema. An application that embeds the store sets `ops.Store.Observer`. The option is experimental.

### Peer user

On Linux, the service reads the user of the process at the other end of each connection on a socket whose mode gives access only to the owner. Each write socket has such a mode, and a read socket has it with the default mode `0600`. The service closes a connection from a different user before it reads a request. This rule also applies to the root user. A client must thus run as the service user. If the mode of the read socket gives access to a group or to other users, the service does not do this check on the read socket.

On the other Unix systems, the service does not read the peer user. The mode of the socket file and the directory permissions control access on those systems.

### Socket directory

The service checks the directory of each socket path before it creates the lock file or the socket. If the directory does not pass the check, the service does not start. The check has these rules:

- The service user must own the socket directory.
- A group or other users must not have write permission on the socket directory.
- The root user or the service user must own each directory and each symbolic link on the path.
- A directory above the socket directory that a group or other users can write to must have the sticky bit, for example `/tmp`.

These rules stop a different local user from making the lock file first or from replacing the socket. Thus `/tmp` and a directory that a group can write to are not permitted as the socket directory. Make a private directory for the socket, for example with `install -d -m 0750 -o <service user> /run/library-catalog`. A new shared volume that all users can write to does not pass the check. Make a private directory in that volume before the service starts.

Do not put an inheritable ACL on the socket directory. On systems other than Linux, the service checks only the mode bits of the socket file. On macOS, a new socket file inherits the entries of an inheritable ACL of its directory. Such an entry can give a different local account access to a socket with mode `0600`. Only the owner of the directory or an administrator can set that ACL. On macOS, `ls -lde <directory>` shows the ACL of a directory.

On AIX and on Solaris other than illumos, the service refuses to start if a socket file already exists at the specified path. After an unclean stop, make sure that no service uses the socket. Then remove the socket file by hand before you restart the service.

On the other supported Unix systems, the service adds `.lock` to each socket path and creates a private lock file with mode `0600`. The service holds the lock from its start until its listener closes. If the lock is in use, a second start waits up to two seconds, then fails. Thus a second start on the same socket path cannot remove the socket of a service that runs. The lock file stays in place after the service stops. Do not remove the lock file while a service runs. The service replaces a socket left by an earlier run only if it gets the lock and the operating system refuses a connection. If the connection check gives a permission error, the service stops and keeps the socket.

A service of version 0.5.0 does not hold the lock while it runs. Stop that service before you start a later version on the same socket path.

## Storage in memory

For a local run, an example or a test of a different application, use `--storage mem` (issue #274). The service then keeps the store in memory and needs no PostgreSQL. The data is lost when the process stops, and the start log says this in one line. The default is `--storage pg`.

```sh
aavanam-server --storage mem --gate notes --section notes=serving \
  --policy accept=http://127.0.0.1:9001/accept --write-socket /tmp/w.sock --read-addr 127.0.0.1:8080
```

Each other flag has the same behavior as with PostgreSQL: `--gate`, `--require-head`, `--section`, `--policy`, `--profile`, the read listener and `--write-socket`. These rules apply:

- If `AAVANAM_PG_DSN` is set, `--storage mem` is an error at start. An empty value also counts as set. Thus one run has one storage.
- The storage in memory has no context life: a read context does not expire. It stays until the process stops. `--context-life` with `--storage mem` is an error, also with the value `0`.
- Each write adds to the memory of the process. Do not use `--storage mem` for production data.

`make check-server-mem` runs the vectors of `conformance/passing.txt` on the server with `--storage mem`. A write goes to the write socket, and a read goes to the read listener. The driver is the server built with the tag `aavanam_conform`. The command without the tag does not have the driver, and it has no setter of the store clock. The image build uses no build tag. [conformance/server-mem-skip.txt](conformance/server-mem-skip.txt) names each vector that the run does not require, with the reason. CI runs this target.

## User stores

The Go package [userpg](userpg/userpg.go) keeps user stores (document 28, #322) in PostgreSQL 17 or 18. It is experimental, and it is an API for a Go application. `aavanam-server` has no operation of this profile. One database holds the stores of many users:

```go
database, err := userpg.Open(ctx, dsn)          // applies the schema changes in the schema aavanam_user
storage, err := database.Create(ctx, "user 17") // or database.Store for a store that exists
store := &user.Store{Storage: storage}          // package backend/core/user
result := store.Call(ctx, jsontext.S("user_info"), []byte(`{}`))
```

- The name of a store is a name of the application. It stays after an erase, so it must not have a personal value. `Delete` removes the store with all its rows.
- The application decides which user can use which store. A `Store` reads and changes only the rows of its own store.
- Each write transaction locks its store first. Thus one store has one serial order and one writer, also from different server processes. Two stores do not wait for each other.
- A connection or a process that ends does not end a grant (USR-WRT-5). The role is free at `user_release` or at the end of its life. The life uses the clock of the process that makes the call, so keep the clocks of the servers in agreement.
- After `storage_error` of a commit, the application does not know if the commit is in the database. Send the same commit again. If it is there, the result has `repeated` equal to `true` (USR-CMT-4).
- After the first erase of a store, the field `cleanup` is `pending` and stays `pending`, because the files of PostgreSQL can keep the erased bytes. No operation does a vacuum: the cleanup is a duty of the operator (USR-SEA-10), and the command `aavanam-user-cleanup` does a part of it. [The guide](../docs/how-to/back-up-and-restore.md#the-cleanup-after-an-erase) gives the steps. The image does not have this command.
- The content is not encrypted: the package has no sealed form. [The guide](../docs/how-to/back-up-and-restore.md#encryption) gives the duty of the operator for each place.
- `user_export` and `user_restore` keep the full content of a store in memory, up to 256 MiB and some copies of it (USR-BAK-4). A server that gives the two operations to its users must limit the number of calls at one time.

[The backup guide](../docs/how-to/back-up-and-restore.md#user-stores) gives the duties of the operator after an erase. `memstore.NewUser` gives a user store in memory for a test.

## A condition on other collections

A candidate can have a condition on the heads of other collections (PUB-CND-6). The service gives the condition to the validator of the policy. The request of the validator then has the field `expected_heads`, an object from a collection name to a reference or null:

```json
{"policy": "accept", "candidate": "sha256:...", "receipt": "sha256:...", "activation": null, "expected_heads": {"terms": "sha256:..."}}
```

An answer that accepts such a candidate must have the heads that the validator read, in the same form: `{"accepted": true, "heads": {"terms": "sha256:..."}}`. If the answer has no `heads`, `publish` gives `condition_mismatch`. A validator that does not know the condition gives no `heads`, so it cannot accept the candidate.

With `--require-head handbook=terms`, each candidate of `handbook` needs a condition that has the name `terms` (PUB-REQ-1). The flag can occur more than one time. The store keeps the name, also if a later start does not have the flag.

CAUTION: Stop each service of a release before 1.4.0 on the same database before you use `--require-head`. Such a service does not know the required names.

## Integrity check

`aavanam-check` checks the payload bytes and the snapshot references of the PostgreSQL storage. It reads the DSN from `AAVANAM_PG_DSN`, it opens the database for reads only, and it applies no schema change. The image does not have this command. Build it from this folder:

```sh
go build -o aavanam-check ./cmd/aavanam-check
AAVANAM_PG_DSN='postgres://...' ./aavanam-check --collection sample-catalog
```

The exit status is 0 if the report has no problem, 1 if it has a problem, and 2 if the check did not run. The guide [docs/how-to/check-a-store.md](../docs/how-to/check-a-store.md) gives the rules, the report and the limits.

The guide [docs/how-to/back-up-and-restore.md](../docs/how-to/back-up-and-restore.md) gives the data of a backup, the consistent point and the restore steps. A restore ends with this check.

## Profiles

By default, the store of the service declares only the base profile. Use `--profile` to declare a profile. The option can occur more than one time.

```sh
aavanam-server --profile aavanam/layer/v1 --profile aavanam/semantic-index/v1
```

`aavanam/layer/v1` is the layer profile of document 23. `aavanam/semantic-index/v1` is the retrieval index profile of document 24. A store that does not declare a profile refuses its kinds, its fields and its operation (LYR-PRF-1, IDX-PRF-1). From `api_minor` 3, the read listener has `semantic_search` if the store declares this profile (NET-SCP-1). If the store does not declare it, the read listener gives HTTP 404.

The store keeps parsed descriptors in a cache with a default limit of 67108864 (64 MiB) canonical descriptor bytes and 65536 descriptors. When the sum would go above the limit, the store takes out descriptors that only earlier calls used, the oldest use first. It does not take out a descriptor that the current call or a later call used. Thus a call that needs more than the limit keeps its first descriptors, and the store does not retain the other ones. A later call can read and check a descriptor again. A Go application that opens a store can set `Store.DescriptorCacheBytes` before the first call. Zero gives the default. A negative value disables retention. `Store.DescriptorCacheUsage()` gives the sum of the canonical byte lengths of the retained descriptors. This is a cache weight; the parsed representation, database driver buffers and work of an active call also use memory.

A `read_many` call loads at most 16 new descriptor references of its list in a part. It applies the payload and descriptor checks and counts each request entry in the result limits (CRD-MANY-4). After the first part that exceeds a limit, it gives `incomplete_result` with no items and reads no later part. A duplicate entry counts each time. A descriptor that the shared cache cannot retain is still available to that call after the check.

A search with the method `aavanam/supplied-vectors/v1` reads the `vectors` payload of its index. The service keeps these payloads in memory, so a later search does not read them from PostgreSQL again. A result does not depend on this memory: each search first examines the membership of the index in its context. Use `--vectors-cache-bytes` to set the limit of this memory. The default is 134217728 (128 MiB). The smallest value is 67108864 (64 MiB), which is the largest size of one payload (IDX-VEC-2). These rules apply:

- The limit includes the payloads that a search loads or uses at that time. If there is no space, a search waits for a different search to end. The wait counts in the time of `--deadline`.
- The limit does not include the buffers of the database driver. During a load, the driver can hold one more copy of the payload.
- The searches of one payload at the same time use one load.

A known limit of `semantic_search` is its memory for each call, which is outside this limit:

- With the method `aavanam/supplied-vectors/v1`, a search keeps 8 bytes for the score of each item of the index.
- In one score, the logical ID gives the order (IDX-SRC-6). Thus a search reads each item of that score. It reads blocks of 1024 items or fewer.
- The needed candidates are `offset` + `limit` + 1. A search keeps the needed candidates, the same number again or one block (the larger of the two), and the block that it reads. For example, a search of 9000 items with one score and 1026 needed candidates keeps 3074 candidates or fewer at the same time.
- With no `limit`, a search keeps each candidate that gives an item.

Use a small `offset` and a `limit` to keep this memory small.

`aavanam/signed-bundle/v1` is the signed bundle profile of document 26. The store of the service is a writer store, so it has no root key (SGN-PRF-4). With this profile, it gives `unsupported_role` for `declare_statement_root` and `rotate_statement_keys`, and it gives `trust_root_absent` for an import of a bundle with a statement. The checks of a signed bundle are for a device store.

`aavanam/filter-metadata/v1` is the filter metadata profile of document 27. With this profile, a root of `open_context` or of `activate_set` can have kind `overlay-set` (FMD-ROT-1), and a filtered `export` permits the field `with_filter_metadata` (FMD-EXP-1). If the field is `true`, the bundle also has one OverlaySet with the overlays that give the filter values of the matched units. The export does not write this OverlaySet to the store (FMD-EXP-2). A store that does not declare the profile refuses the root kind and the field (FMD-PRF-1).
