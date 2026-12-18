#!/bin/sh
# Checks that a run cut off by a restart comes back, on a compose stack you can
# afford to restart (a test copy, never the live one).
#
#   STACK=test BASE=https://host:8443 TOKEN=<ma_session token> \
#     sh scripts/restart-recovery-check.sh graceful|kill
#
# graceful: docker restart (what a deploy does: SIGTERM, then the grace period)
# kill:     docker kill -s KILL (a crash or a power cut)
#
# It starts a single-agent run on the mock model (no cost), cuts the server off
# while the run is going, and prints what became of the run. With the restart
# setting on auto, both modes should end with run.resumed by 平台（服务重启）
# and, a little later, the run finished.
set -eu
MODE=${1:?graceful or kill}
STACK=${STACK:?compose project name, e.g. test}
BASE=${BASE:?base URL of that stack}
TOKEN=${TOKEN:?an ma_session token for an operator of that stack}
DB="$STACK-postgres-1"
SERVER="$STACK-server-1"
q() { docker exec "$DB" sh -c "psql -U \"\$POSTGRES_USER\" -d \"\$POSTGRES_DB\" -At -c \"$1\""; }

TAG="restart-check-$(date +%s)"
P=$(q "select id from projects order by created_at limit 1")
curl -sk -o /dev/null -X POST "$BASE/api/runs" -H "Cookie: ma_session=$TOKEN" -H 'X-Requested-With: fetch' \
  -H 'Content-Type: application/json' \
  -d "{\"prompt\":\"$TAG：调研固态电池进展\",\"endpoint\":\"mock\",\"model\":\"mock-researcher\",\"project_id\":\"$P\"}"
sleep 1
RUN=$(q "select id from runs where prompt like '$TAG%' order by created_at desc limit 1")
echo "run $RUN: $(q "select status from runs where id='$RUN'") before the $MODE"

case "$MODE" in
graceful) docker restart "$SERVER" >/dev/null ;;
kill) docker kill -s KILL "$SERVER" >/dev/null && docker start "$SERVER" >/dev/null ;;
*) echo "mode: graceful or kill" >&2; exit 2 ;;
esac

sleep 25
echo "25s later: $(q "select status || ' ' || coalesce(error, '') from runs where id='$RUN'")"
echo "events: $(q "select string_agg(type || coalesce(':' || (payload->>'status'), '') || coalesce(' by ' || (payload->>'by'), ''), ', ' order by id) from events where run_id='$RUN' and type in ('run.created', 'run.interrupted', 'run.finished', 'run.resumed')")"
docker logs --since 60s "$SERVER" 2>&1 | grep -E 'interrupted|recover|held|startup notice recorded' | cut -c1-200 || true
