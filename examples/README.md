# Examples

Each example is one file or one folder in this folder. Each example uses only the public API of the `aavanam` package. The test [tests/test_examples.py](../tests/test_examples.py) runs each example and compares its output with the output in this file.

The folder [pdf_facts](pdf_facts/README.md) has the PDF example. It also needs groundgate, and its README gives the commands and its output. The test [tests/test_pdf_example.py](../tests/test_pdf_example.py) runs it.

The folder [library_hours](library_hours/README.md) has the library example. It moves one update from groundgate through an activation record to the head of a gated collection, and reads the head with a filter. It also needs the pinned groundgate package. The activation record comes from entelos v1.1.0. The test [tests/test_library_example.py](../tests/test_library_example.py) runs it.

The folder [browse_page](browse_page/README.md) has a read-only page that browses a store through the read API `aavanam-read/v1`. It needs Go, because one command starts the backend driver with a fixture store in memory. The test [tests/test_browse_page.py](../tests/test_browse_page.py) runs it, and `make check-backend-mem` runs that test.

The folder [write_service](write_service/README.md) has a service in front of the write socket of a store. It gives each writer a permission for a list of collections and writes a job record for each call. It needs Go, because one command starts the backend driver with a write socket and the storage in memory. The test [tests/test_write_service.py](../tests/test_write_service.py) runs it, and `make check-backend-mem` runs that test.

The folder [bundle_server](bundle_server/README.md) has a bundle server and its client. The server serves each bundle and its signed root statement by the SHA-256 digest of the bundle bytes, and it holds no signing key. The client checks the digest, and the device store checks the statement before the import (document 26). The test [tests/test_bundle_server.py](../tests/test_bundle_server.py) runs it.

## Run an example from a clean checkout

You need Python 3.14 or later. The [README](../README.md#try-it) gives the reason. This page describes release 1.3.0.

1. Clone the repository and go to its folder:

   ```bash
   git clone https://github.com/mohanraj00/aavanam && cd aavanam
   ```

2. Make a clean environment and install the pinned build tools:

   ```bash
   python3 -m venv ../aavanam-build
   ../aavanam-build/bin/python -m pip install --require-hashes --only-binary :all: --no-deps -r .github/requirements-build.txt
   ```

3. Build the wheel and the source archive. The command writes them to `../aavanam-dist`:

   ```bash
   ../aavanam-build/bin/python -m build --no-isolation --outdir ../aavanam-dist .
   ```

4. Make a second clean environment and install only the wheel:

   ```bash
   python3 -m venv ../aavanam-user
   ../aavanam-user/bin/python -m pip install --no-index --no-deps ../aavanam-dist/aavanam-1.3.0-py3-none-any.whl
   ```

5. Run the example:

   ```bash
   ../aavanam-user/bin/python -I examples/quickstart.py
   ```

The `-I` flag removes the script folder and `PYTHONPATH` from the import path. Thus the example imports `aavanam` from the wheel, not from `src/`.

The build writes `build/` and `src/aavanam.egg-info/` in the checkout. Remove them before you run `make check`, because the project check records each file in the checkout. The CI builds from a clean copy of the commit for this reason.

The package is not on a package index. A publication to an index needs a separate approval of the maintainer.

## quickstart.py

The example does these steps in an in-memory store:

1. It puts a source, a reading of the source and the evidence that links the reading to a binding set.
2. It creates a snapshot of the collection `pump-manual`.
3. It makes a publication candidate and publishes it with a receipt. The example gives the acceptance function, because the application owns the acceptance decision (PUB-RCP-2).
4. It opens a read context on the published head and finds the reading with a lexical search.
5. It reads all the bytes of the reading with the `read` operation (CRD-READ-3), and finds the quote in these bytes.
6. It reads only the bytes of the quote with a selector of profile `aavanam/bytes/v1` (CRD-SEL-3). Then it prints the quote and its citation.

The citation names the collection, the snapshot, the item and a byte range in the `aavanam/bytes/v1` selector form. The selector of the citation is the selector of the second read. Thus a consumer can read the quote again with the reference and the selector of the citation.

Output of `quickstart.py`:

```text
snapshot ok
publish ok published head is the snapshot True
text 'Replace the seal every 500 hours.'
citation {
  "collection": "pump-manual",
  "kind": "reading",
  "ref": "sha256:8ebe363e604602468b20713463e26473626830a7f02167c6914963edf4e123df",
  "selector": {
    "end": 43,
    "selector_profile": "aavanam/bytes/v1",
    "start": 10
  },
  "snapshot": "sha256:41b454e3249a0bdad455118479bd34ade91a652b2957e9b8cb3f6676ca6a431c"
}
```

## room_fees.py

The example keeps the fees of three rooms as one table (ADP-FTB-1 to ADP-FTB-6). It does these steps in an in-memory store:

1. It makes six admitted facts from a synthetic page, one for each room and day type. A real application gets them from a producer.
2. It declares the table: the key column `room`, the value columns `weekday` and `weekend`, and the fact that gives each cell.
3. `put_admitted_table` writes the table in a serving snapshot and one evidence record for each fee in an evidence snapshot.
4. It reads one row with `query_data`. Then `cell_evidence` gives the evidence of one fee, and the example prints the cited text.
5. It removes one cell from the declaration. The adapter refuses the table and writes nothing.

Output of `room_fees.py`:

```text
row {"room": "Reading room", "weekday": 8, "weekend": 12}
evidence of weekend 'weekend 12'
refused: a cell of a value column has no item
```
