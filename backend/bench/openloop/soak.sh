#!/bin/bash
# Long run (#348). Usage: soak.sh mem|pg SOURCE_SHA CACHE_BYTES FAULT_SECONDS
# The directory has the binaries `openloop` and `aavanam-check`, workload.json and frozen.sha256. With pg, the
# script stops the database without a warning each FAULT_SECONDS and starts it again. Each second fault is a
# pause of the database of 5 seconds. faults.jsonl has the start and the end of each fault.
set -u
cd "$(dirname "$0")"; S=$1; SRC=$2; CACHE=$3; EVERY=$4
PG=postgres@sha256:9d4105e2fcb1308961d4ee01f0ebc14fdd0497b11243982a4a0935fdb1a8f8dc; C=aavanam-348-soak-pg
say(){ echo "$(date -u +%FT%TZ) $*" >> status.txt; }
clean(){ docker rm -fv $C >/dev/null 2>&1; }
ready(){ for i in $(seq 240); do docker exec $C pg_isready -q -h 127.0.0.1 -U postgres && return 0; sleep 0.25; done; return 1; }
[ "$S" = pg ] && trap clean EXIT
sha256sum -c frozen.sha256 > freeze-check.log 2>&1 || { say "frozen files changed"; echo 9 > supervisor-exit.txt; exit 9; }
export GOMAXPROCS=4 GOMEMLIMIT=5GiB AAVANAM_PG_DSN="postgres://postgres@127.0.0.1:55436/postgres?sslmode=disable"
if [ "$S" = pg ]; then
	docker run -d --name $C --memory 6g --shm-size 512m -p 127.0.0.1:55436:5432 -e POSTGRES_HOST_AUTH_METHOD=trust $PG > /dev/null; ready
fi
say "starting $S"
./openloop -storage "$S" -source "$SRC" -manifest workload.json -descriptor-cache-bytes "$CACHE" -out "$S" > "$S.log" 2>&1 &
job=$!; n=0; next=$(($(date +%s) + EVERY))
while kill -0 $job 2>/dev/null; do
	sleep 5
	if [ "$S" = pg ] && [ "$(date +%s)" -ge $next ] && [ -s "$S/attempts.jsonl" ] && kill -0 $job 2>/dev/null; then
		n=$((n + 1)); a=$(date -u +%FT%T.%3NZ)
		if [ $((n % 2)) = 1 ]; then kind=kill; docker kill -s KILL $C > /dev/null; sleep 2; docker start $C > /dev/null
		else kind=pause; docker pause $C > /dev/null; sleep 5; docker unpause $C > /dev/null; fi
		ready; echo "{\"kind\":\"$kind\",\"start\":\"$a\",\"end\":\"$(date -u +%FT%T.%3NZ)\"}" >> faults.jsonl
		next=$(($(date +%s) + EVERY))
	fi
done
wait $job; rc=$?; echo $rc > "$S-exit.txt"; say "$S exit=$rc faults=$n"
if [ "$S" = pg ]; then
	./aavanam-check > check.log 2>&1; echo $? > check-exit.txt; say "check exit=$(cat check-exit.txt)"
	docker exec $C psql -U postgres -Atc "SELECT pg_database_size('postgres'), (SELECT count(*) FROM objects), (SELECT count(*) FROM publications)" > database.txt
	docker logs $C 2>&1 | gzip > postgres.log.gz
fi
gzip -k "$S/attempts.jsonl"
tar czf evidence.tar.gz --exclude=attempts.jsonl "$S" ./*.log ./*.txt ./*.json* ./*.gz soak.sh frozen.sha256 2>/dev/null
sha256sum evidence.tar.gz > evidence.sha256; echo 0 > supervisor-exit.txt; say done
