# syncpoke

Sidecar for a blocksrv write chain (`follower` algod in follow mode -> `blkexport` conduit -> `blksrv`). It wakes
the follower when its catchup gave up on a late round, so blocksrv does not get that round ~20 s late.

Why: on 2026-12-01 (5.3 MB blocks, rounds 67478407..67479170) agreement slowed to 10-11 s per round four times. Each
time the follower's catchup sync exited with `no peer pools available` and the next try came only from algod's
17 s idle timer (`It's been too long since our ledger advanced`), so blocksrv got the round 23-28 s after its
timestamp instead of ~4 s. blocksrv's PUT and GET took ~0.1 s; consumers long-polling blocksrv with a 5 s client
timeout (conduit `ndly_blksrv`) logged retries. Details in `syncpoke.sh`.

It only ever re-POSTs the sync round already set (never raises it), and only while the follower is below it and has
not advanced for `STALL_MS` (4 s).

## Compose service (add to the stack's docker-compose.yaml)

```yaml
  syncpoke:
    container_name: syncpoke-main
    image: alpine:3.20
    restart: always
    network_mode: host
    environment:
      - ALGOD_URL=http://127.0.0.1:28180   # follower EndpointAddress
    volumes:
      - /home/docker/blksrv-mainnet/syncpoke.sh:/syncpoke.sh:ro
      - /home/docker/blksrv-mainnet/follower/cfg/algod.admin.token:/run/algod.admin.token:ro
    entrypoint: ["/bin/sh", "/syncpoke.sh"]
```

Try first with `DRY_RUN=1` (logs `would poke`, no POST). Log lines: `poke sync=<r> last=<r-1> stalled=<ms>`.
