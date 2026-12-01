#!/bin/sh
# syncpoke: wake a follow-mode algod whose catchup gave up on a late round.
#
# The conduit exporter POSTs /v2/ledger/sync/<r> once per round; that queues one catchup sync. When the next
# round is late (slow agreement, e.g. 5 MB blocks), that sync polls every peer, ranks them all "no block",
# exits with "no peer pools available", and algod only retries on its idle timer (BigLambda + SmallLambda =
# 17 s). The exporter cannot re-POST while it waits for the round, so blocksrv gets the round ~20 s late.
#
# This loop re-POSTs the CURRENT sync round (never a higher one) when the follower has not advanced for
# STALL_MS and is still below the sync round. Re-setting the same sync round only triggers a resync
# (catchup.Service.SetDisableSyncRound -> triggerSync, a 1-slot channel), so repeated pokes are harmless.
#
# Env: ALGOD_URL (http://127.0.0.1:28180), ADMIN_TOKEN_FILE (/run/algod.admin.token), STALL_MS (4000),
# INTERVAL (1, seconds), DRY_RUN (1 = log decisions, do not POST). Needs only busybox (sh, wget, sed).
set -u
API=${ALGOD_URL:-http://127.0.0.1:28180}
TOKFILE=${ADMIN_TOKEN_FILE:-/run/algod.admin.token}
STALL_MS=${STALL_MS:-4000}
INTERVAL=${INTERVAL:-1}
DRY_RUN=${DRY_RUN:-0}
STALL_NS=$((STALL_MS * 1000000))
T=$(cat "$TOKFILE") || { echo "syncpoke: cannot read $TOKFILE"; exit 1; }

get() { wget -q -T 3 -O - --header "X-Algo-API-Token: $T" "$API$1" 2>/dev/null; }
num() { sed -n "s/.*\"$1\": *\([0-9]*\).*/\1/p"; }
now() { date -u +%Y-%m-%dT%H:%M:%SZ; }

echo "$(now) syncpoke: $API stall>${STALL_MS}ms every ${INTERVAL}s dry_run=$DRY_RUN"
n=0
while sleep "$INTERVAL"; do
	st=$(get /v2/status) || continue
	last=$(echo "$st" | num last-round)
	since=$(echo "$st" | num time-since-last-round)
	[ -n "$last" ] && [ -n "$since" ] || continue
	[ "$since" -gt "$STALL_NS" ] || continue
	sr=$(get /v2/ledger/sync | num round)
	[ -n "$sr" ] || continue # sync round not set: exporter not running
	[ "$last" -lt "$sr" ] || continue # follower already has what the exporter waits for
	if [ "$DRY_RUN" = 1 ]; then
		echo "$(now) would poke sync=$sr last=$last stalled=$((since / 1000000))ms"
		continue
	fi
	if wget -q -T 3 -O /dev/null --post-data '' --header "X-Algo-API-Token: $T" "$API/v2/ledger/sync/$sr" 2>/dev/null; then
		n=$((n + 1))
		echo "$(now) poke sync=$sr last=$last stalled=$((since / 1000000))ms total=$n"
	else
		echo "$(now) poke sync=$sr last=$last failed"
	fi
done
