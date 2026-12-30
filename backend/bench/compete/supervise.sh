#!/bin/bash
# Trial of competing publishers, aavanam issue 348. Usage: supervise.sh mem|pg
set -u
cd "$(dirname "$0")"; D=$PWD; S=$1
PG=postgres@sha256:9d4105e2fcb1308961d4ee01f0ebc14fdd0497b11243982a4a0935fdb1a8f8dc
C=aavanam-348-compete-pg; V=aavanam-348-compete-pg-data
say(){ echo "$(date -u +%FT%TZ) $*" >> status.txt; }
clean(){ docker rm -f $C >/dev/null 2>&1; docker volume rm $V >/dev/null 2>&1; }
[ $S = pg ] && trap clean EXIT
sha256sum -c frozen.sha256 > freeze-check.log 2>&1 || { say "frozen files changed"; echo 9 > supervisor-exit.txt; exit 9; }
export GOMAXPROCS=4 GOMEMLIMIT=5GiB AAVANAM_PG_DSN="postgres://postgres@127.0.0.1:55433/postgres?sslmode=disable"
bad=0
if [ $S = pg ]; then lanes="1-release 2-release"; else lanes="1-release 2-candidate 3-candidate 4-release"; fi
for l in $lanes; do
	n=$S-$l; v=${l#*-}; say "starting $n"
	if [ $S = pg ]; then
		docker run -d --name $C -v $V:/var/lib/postgresql/data --memory 4g --shm-size 256m -p 127.0.0.1:55433:5432 -e POSTGRES_HOST_AUTH_METHOD=trust $PG >/dev/null
		for i in $(seq 60); do docker exec $C pg_isready -q -h 127.0.0.1 -U postgres && break; sleep 1; done
	fi
	timeout 1200 ./$v -storage $S -manifest workload.json -out $n.json > $n.log 2>&1
	rc=$?; echo $rc > $n-exit.txt; say "$n exit=$rc"; [ $rc = 0 ] || bad=1
	[ $S = pg ] && clean
done
echo $bad > supervisor-exit.txt
tar czf evidence.tar.gz $S-*.json $S-*.log *-exit.txt status.txt frozen.sha256 supervise.sh workload.json host.txt
sha256sum evidence.tar.gz > evidence.sha256
say done
