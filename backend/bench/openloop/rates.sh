#!/bin/bash
# Paired trial of the rates (#348). Usage: rates.sh mem|pg RELEASE_SHA CANDIDATE_SHA
# The directory has the binaries `release` and `candidate`, workload.json and frozen.sha256.
set -u
cd "$(dirname "$0")"; S=$1; B=$2; N=$3
PG=postgres@sha256:9d4105e2fcb1308961d4ee01f0ebc14fdd0497b11243982a4a0935fdb1a8f8dc; C=aavanam-348-rates-pg
say(){ echo "$(date -u +%FT%TZ) $*" >> status.txt; }
clean(){ docker rm -fv $C >/dev/null 2>&1; }
[ "$S" = pg ] && trap clean EXIT
sha256sum -c frozen.sha256 > freeze-check.log 2>&1 || { say "frozen files changed"; echo 9 > supervisor-exit.txt; exit 9; }
export GOMAXPROCS=4 GOMEMLIMIT=5GiB AAVANAM_PG_DSN="postgres://postgres@127.0.0.1:55435/postgres?sslmode=disable"
for l in 1-release 2-candidate 3-candidate 4-release; do
	n=$S-$l; v=${l#*-}; src=$B; [ $v = candidate ] && src=$N; say "starting $n"
	if [ "$S" = pg ]; then
		docker run -d --name $C --memory 4g --shm-size 256m -p 127.0.0.1:55435:5432 -e POSTGRES_HOST_AUTH_METHOD=trust $PG > /dev/null
		for i in $(seq 60); do docker exec $C pg_isready -q -h 127.0.0.1 -U postgres && break; sleep 1; done
	fi
	timeout 3000 ./$v -storage "$S" -source "$src" -manifest workload.json -out $n > $n.log 2>&1
	rc=$?; echo $rc > $n-exit.txt; say "$n exit=$rc"
	[ "$S" = pg ] && clean
done
tar czf evidence.tar.gz "$S"-* status.txt frozen.sha256 rates.sh workload.json freeze.log host.txt
sha256sum evidence.tar.gz > evidence.sha256; echo 0 > supervisor-exit.txt; say done
