# Run the checks that AGENTS.md names. The null implementation must fail with exit 1.
PYTHON ?= python3

.PHONY: check
check:
	$(PYTHON) -B tools/check_spec.py
	$(PYTHON) -B -m unittest discover -s conformance
	$(PYTHON) -B -m unittest discover -s tests
	$(PYTHON) -B conformance/runner.py --adapter store_adapter:StoreAdapter
	$(PYTHON) -B conformance/runner.py --adapter null_adapter:NullAdapter >/dev/null 2>&1; \
	status=$$?; if [ "$$status" -ne 1 ]; then echo "The null implementation must fail with exit 1, not $$status."; exit 1; fi
	$(PYTHON) -B tools/check_project.py
	@if command -v go >/dev/null 2>&1; then $(MAKE) check-go check-backend-mem; \
	else echo "No go command. The Go checks did not run (make check-go check-backend-mem)."; fi

RUNNER = $(PYTHON) -B conformance/runner.py --adapter backend_adapter:BackendAdapter
BACKEND = AAVANAM_WRITER=backend AAVANAM_DEVICE=reference

# The format check, the vet and the tests of the two Go modules. They need no database.
.PHONY: check-go
check-go:
	cd backend && test -z "$$(gofmt -l .)" && go vet ./... && go test ./...
	cd reference && test -z "$$(gofmt -l .)" && go vet ./... && go test ./...

# The listed vectors on the backend with the storage in memory, the browse page of examples/browse_page/ and the
# write service of examples/write_service/ on the same storage. They need no database.
.PHONY: check-backend-mem
check-backend-mem:
	$(BACKEND) AAVANAM_STORAGE=mem $(RUNNER) \
		--expect backend/conformance/passing-mem-core.txt --expect backend/conformance/passing-mem-read.txt
	AAVANAM_BROWSE_EXAMPLE=1 $(PYTHON) -B -m unittest discover -s tests -p test_browse_page.py
	AAVANAM_WRITE_EXAMPLE=1 $(PYTHON) -B -m unittest discover -s tests -p test_write_service.py

# The vectors of backend/conformance/passing.txt on aavanam-server with --storage mem, less the vectors of
# backend/conformance/server-mem-skip.txt. The driver is the server with the build tag aavanam_conform: each write
# goes to the write socket and each read to the read listener of the server. It needs no database. A vector of
# the skip list that is not in passing.txt, or that passes, fails the run.
SERVER_SKIP = backend/conformance/server-mem-skip.txt
.PHONY: check-server-mem
check-server-mem:
	@work=$$(mktemp -d) && trap 'rm -f "$$work/driver" "$$work/skip" "$$work/expect" "$$work/out"; rmdir "$$work"' EXIT && \
	(cd backend && go vet -tags aavanam_conform ./cmd/aavanam-server && \
		go build -tags aavanam_conform -o "$$work/driver" ./cmd/aavanam-server) || exit 1; \
	grep -v '^#' $(SERVER_SKIP) | grep . > "$$work/skip"; \
	for id in $$(cat "$$work/skip"); do if ! grep -qxF "$$id" backend/conformance/passing.txt; then \
		echo "$(SERVER_SKIP): $$id is not in backend/conformance/passing.txt."; exit 1; fi; done; \
	grep -vxFf "$$work/skip" backend/conformance/passing.txt > "$$work/expect"; \
	$(BACKEND) AAVANAM_CONFORM_BIN="$$work/driver" $(RUNNER) --expect "$$work/expect" > "$$work/out"; status=$$?; \
	cat "$$work/out"; if [ "$$status" -ne 0 ]; then exit "$$status"; fi; \
	for id in $$(cat "$$work/skip"); do if grep -qxF "UNLISTED $$id" "$$work/out"; then \
		echo "$(SERVER_SKIP): $$id passes. Remove it from the list."; exit 1; fi; done

# The listed vectors on PostgreSQL, and the exchange of a backup file of a user store with the device driver. Set
# AAVANAM_PG_DSN to a PostgreSQL 17 database, for example a local container.
.PHONY: check-backend-pg
check-backend-pg:
	$(BACKEND) AAVANAM_STORAGE=pg $(RUNNER) --expect backend/conformance/passing.txt
	AAVANAM_USER_EXCHANGE=1 $(PYTHON) -B -m unittest discover -s tests -p test_user_exchange.py

# The step from the last release to this checkout on one database (tests/upgrade/check.py, document 25). The target
# installs aavanam-server of the release in tests/upgrade/last-release.json from its Go module tag. Set AAVANAM_PG_DSN to
# an empty test database, and AAVANAM_PG_DUMP to the command that prints its dump. AAVANAM_UPGRADE_BETWEEN is an optional
# command between the two servers.
.PHONY: check-upgrade
check-upgrade:
	@work=$$(mktemp -d) && trap 'rm -rf "$$work"' EXIT && \
	release=$$($(PYTHON) -B -c 'import json; print(json.load(open("tests/upgrade/last-release.json"))["release"])') && \
	GOBIN="$$work" go install "github.com/mohanraj00/aavanam/backend/cmd/aavanam-server@v$$release" && \
	(cd backend && go build -o "$$work/new" ./cmd/aavanam-server) && \
	$(PYTHON) -B tests/upgrade/check.py "$$work/aavanam-server" "$$work/new" --pg-dump "$$AAVANAM_PG_DUMP" \
		$${AAVANAM_UPGRADE_BETWEEN:+--between "$$AAVANAM_UPGRADE_BETWEEN"}

# The groundgate store vectors through the Python client of the write socket (src/aavanam/client.py), and each
# operation of the network read binding through the client of the read socket, on aavanam-server with the storage in
# memory and on PostgreSQL. The store vectors need the packages of tests/requirements-seam.txt.
# The PostgreSQL target needs AAVANAM_PG_DSN. It adds producer rows and content to the database and removes none. A
# skip fails.
.PHONY: check-client-mem check-client-pg
check-client-mem: CLIENT_TEST = test_the_store_vectors_pass_on_the_storage_in_memory
check-client-pg: CLIENT_TEST = test_the_store_vectors_pass_on_postgresql
check-client-mem: READ_TEST = test_each_read_operation_on_the_storage_in_memory
check-client-pg: READ_TEST = test_each_read_operation_on_postgresql
check-client-mem check-client-pg:
	@work=$$(mktemp -d) && trap 'rm -f "$$work/server" "$$work/out"; rmdir "$$work"' EXIT && \
	(cd backend && go build -o "$$work/server" ./cmd/aavanam-server) || exit 1; \
	AAVANAM_SEAM=1 AAVANAM_SEAM_SERVER="$$work/server" $(PYTHON) -B -m unittest discover -s tests \
		-p test_groundgate_seam.py -k $(CLIENT_TEST) -v > "$$work/out" 2>&1 && \
	AAVANAM_SEAM_SERVER="$$work/server" $(PYTHON) -B -m unittest discover -s tests \
		-p test_client.py -k $(READ_TEST) -v >> "$$work/out" 2>&1; status=$$?; \
	cat "$$work/out"; if [ "$$status" -ne 0 ]; then exit "$$status"; fi; \
	if grep -q skipped "$$work/out"; then echo "A client test skipped."; exit 1; fi

IMAGE ?= aavanam-server:check
IMAGE_OUTPUT ?= --load --provenance=false
.PHONY: build-image
build-image:
	@epoch=$$(git log -1 --format=%ct) && \
		docker buildx build --build-arg "SOURCE_DATE_EPOCH=$$epoch" --tag "$(IMAGE)" \
			--file backend/Containerfile $(IMAGE_OUTPUT) backend

# Use a test database. The PostgreSQL driver removes all store rows between vectors.
.PHONY: check-image
check-image: build-image
	$(PYTHON) -B backend/conformance/check_image.py "$(IMAGE)" $(MAKE) check-backend-pg

# The null storage refuses each call, so the run must fail with exit 1. The summary line shows that the run
# came to its end, because a driver that stops also gives a status other than 0.
.PHONY: check-null-driver
check-null-driver:
	@out=$$($(BACKEND) AAVANAM_STORAGE=null $(RUNNER) 2>&1); status=$$?; echo "$$out" | tail -n 3; \
	if [ "$$status" -ne 1 ]; then echo "The null driver must fail with exit 1, not $$status."; exit 1; fi; \
	if ! echo "$$out" | tail -n 1 | grep -Eq '^[0-9]+ passed, [0-9]+ failed$$'; then \
		echo "The run with the null driver did not come to its end."; exit 1; fi

.PHONY: check-backend
check-backend: check-backend-mem check-backend-pg check-null-driver

# The listed vectors on the device store, with the Python reference as the writer store. Then the vectors of the user store
# on its sealed form.
.PHONY: check-device
check-device:
	AAVANAM_WRITER=reference AAVANAM_DEVICE=go $(RUNNER) --expect reference/conformance/passing.txt
	AAVANAM_WRITER=reference AAVANAM_DEVICE=go AAVANAM_USER_FORM=sealed $(RUNNER) $$(grep '^user/' reference/conformance/passing.txt)

# The budget bench (docs/bench.md). It runs S0 on the storage in memory, on PostgreSQL if AAVANAM_PG_DSN
# is set, and on the device store, and prints each measured value. It fails only on a clear miss: a p95 that
# is more than BENCH_FACTOR times its target and is not in BENCH_KNOWN. Reason: the time of a shared CI
# runner varies. An entry of BENCH_KNOWN is `storage/measure=issue`: a miss of a recorded run, with the
# issue of its cause. The list is empty, because each measure met its target after #128. Remove an entry
# when its measure meets its target. BENCH_MAX_TIME limits each read measure, so the CI job ends in its
# time limit. The PostgreSQL run removes each row of the database of AAVANAM_PG_DSN.
BENCH_CALLS ?= 1000
BENCH_FACTOR ?= 3
BENCH_MAX_TIME ?= 10s
BENCH_KNOWN ?=
BENCH_CHECK = -calls $(BENCH_CALLS) -max-time $(BENCH_MAX_TIME) -check -factor $(BENCH_FACTOR) -known '$(BENCH_KNOWN)'
.PHONY: check-bench
check-bench:
	@storages=mem; if [ -n "$$AAVANAM_PG_DSN" ]; then storages=mem,pg; \
	else echo "No AAVANAM_PG_DSN. The budget bench does not run on PostgreSQL."; fi; \
	cd backend && go run ./bench -shape S0 -storage $$storages $(BENCH_CHECK)
	cd reference && go run ./bench -shape S0 $(BENCH_CHECK)

# The S1 bench on PostgreSQL, with one client and with 16 concurrent clients. It does not run in CI. It needs
# AAVANAM_PG_DSN. It writes the result file BENCH_OUT, outside the checkout by default. S1_MAX_TIME limits
# each read measure.
S1_MAX_TIME ?= 120s
.PHONY: bench-s1
bench-s1: BENCH_OUT ?= $(or $(TMPDIR),/tmp)/aavanam-bench-s1.json
bench-s1:
	cd backend && go run ./bench -shape S1 -storage pg -clients 16 -calls $(BENCH_CALLS) -max-time $(S1_MAX_TIME) \
		-out "$(abspath $(BENCH_OUT))"

# The S3 bench on the storage in memory and on PostgreSQL. It needs AAVANAM_PG_DSN and does not run in CI.
.PHONY: bench-s3
bench-s3: BENCH_OUT ?= $(or $(TMPDIR),/tmp)/aavanam-bench-s3.json
bench-s3:
	cd backend && go run ./bench -shape S3 -storage mem,pg -out "$(abspath $(BENCH_OUT))"

# The S2 bench on PostgreSQL. It needs AAVANAM_PG_DSN and does not run in CI.
S2_MAX_TIME ?= 120s
S2_CLIENT_STEPS ?= 1,16,100,1000
.PHONY: bench-s2
bench-s2: BENCH_OUT ?= $(or $(TMPDIR),/tmp)/aavanam-bench-s2.json
bench-s2:
	cd backend && go run ./bench -shape S2 -storage pg -client-steps "$(S2_CLIENT_STEPS)" -calls $(BENCH_CALLS) \
		-max-time $(S2_MAX_TIME) -out "$(abspath $(BENCH_OUT))"
