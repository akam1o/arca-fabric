# v1.0 scale, recovery, and upgrade measurements

English | [日本語](scale.ja.md)

These are lab measurements from the v1.0.0-alpha.2 slice. They are a reproducible baseline on the three-node Debian 13 / VPP 26.10 lab, not a general performance guarantee.

## Scale test

Run on node1 (the controller host):

```bash
FABRIC_TOKEN=dev-token bash scripts/scale-test.sh
```

Workload:

- Control plane: 10 tenants, 50 VPCs, 50 subnets.
- Data plane: 40 `kvm` ports split across node1/node2 in one VPC/subnet.
- Isolation: two tenants with overlapping `10.204.0.0/16` VPCs and `10.204.1.0/24` subnets, using 5 `netns` endpoints across node1/node2.

Measured result (2026-12-24):

| Metric | Result |
|---|---|
| API mutation requests | 164 |
| API latency average | 11.2 ms |
| API latency p50 | 11 ms |
| API latency p95 | 15 ms |
| API latency max | 22 ms |
| Convergence (final mutation to all 3 nodes `in sync`) | 4.572 s |
| Cross-tenant isolation | OK (A-A and B-B reachable; A could not reach B-only address) |

`convergence` includes creating 40 VPP TAPs on node1/node2 and 5 netns endpoints across two overlapping-CIDR VPCs. The controller state file is fsynced on every mutation; the API numbers include that persistence cost.

## Rolling restart and failure recovery test

Run on node1:

```bash
FABRIC_TOKEN=dev-token bash scripts/upgrade-test.sh
```

It creates two `netns` endpoints on node1/node2, measures a single TCP stream over Fabric VXLAN, restarts node2's agent during continuous ping, then restarts the controller during continuous ping.

Measured result (2026-12-24):

| Scenario | Recovery / duration | Ping loss | Max reply gap |
|---|---|---|---|---|
| Agent restart on node2 until status `in sync` | 1.325 s | 34.0% | 1.984 s |
| Controller restart until `/healthz` returns 200 | 0.085 s | 0.0% | 0.104 s |

Throughput between the two `netns` endpoints before restarts was **47.9 Mbit/s** (single TCP stream, 3 s send, Python stdlib probe; server and client both measured 47.9 Mbit/s after the stream drained).

Interpretation:

- Restarting an agent reapplies the full node desired state and briefly rebuilds managed VPP objects, causing a short traffic interruption (~2 s in this lab).
- Restarting the controller does not interrupt established forwarding; agents keep the last applied state while the controller is down.
- Controller recovery after restart is fast (~0.1 s), but the controller is still a single instance (no HA yet).

## Controller warm standby

The controller can run as a warm standby that polls the primary's full state (`/v1/state`) and mirrors it to a local state file:

```bash
fabric-controller \
  --listen 0.0.0.0:8080 \
  --state /var/lib/arca-fabric/state.json \
  --token "$FABRIC_TOKEN" \
  --follow http://192.168.1.37:8080 \
  --follow-interval 1s \
  --failover-timeout 5s
```

While following, the standby does not listen on the API port. If the primary is unreachable for at least `--failover-timeout`, the standby promotes itself, starts serving the API from its local state, and logs `promoted from standby`. Use `--failover-timeout 0` for a warm standby that never auto-promotes (promote manually by restarting without `--follow`).

Lab verification (2026-12-24):

- Standby on node2 followed the primary on node1, synchronized state revision 1132 (3 tenants, 3 VPCs), and did not listen on port 8080 while the primary was healthy.
- Stopping the primary controller on node1 caused the standby to log `standby sync failed` and promote after the 3 s failover timeout; node2:8080 served `/healthz`, `/v1/state` (revision 1132), and `/v1/tenants`.
- A tenant create/delete on the promoted controller succeeded (`201`/`204`, revision 1134). The promoted state was copied back to node1 and the original controller restarted at revision 1134.

Caveat: this is a warm standby, not a full consensus cluster. Clients/agents must reach the active controller through a VIP/load balancer/DNS, and split-brain prevention requires operator fencing or stopping the old primary before promotion.

## Recovery procedures

### Corrupt or missing controller state

1. Check controller logs for the recovery warning:
   `journalctl -u arca-fabric-controller -n 50`.
2. `OpenStore` automatically loads `state.json.bak` when `state.json` is corrupt or missing, restores `state.json`, and sets `RecoveredFromBackup` internally (logged as a warning).
3. Verify with `GET /v1/state` and `GET /v1/nodes`.
4. Note that `.bak` is the previous revision: the last mutation before the failure may need to be re-applied. If both files are invalid, restore from an external backup or rebuild the state via the API/CLI.

### Controller restart or upgrade

1. `sudo systemctl restart arca-fabric-controller`.
2. Wait for `curl -s http://127.0.0.1:8080/healthz` to return `{"status":"ok"}`.
3. Verify `fabricctl node list` shows nodes `in sync` and check `GET /metrics`.
4. Data-plane traffic should continue during the restart (0% loss in the lab test).

### Rolling agent restart or upgrade

1. Pick one compute node at a time; verify all nodes are `in sync` first.
2. Restart the agent on that node:
   `sudo systemctl restart arca-fabric-agent`.
3. Wait until `fabricctl node list` reports the node `in sync` with the current revision.
4. Expect a brief traffic interruption while the agent reapplies managed VPP state (about 2 s / 34% loss for a 10 Hz ping in the lab). Use a maintenance window or avoid latency-sensitive traffic during the restart.
5. Repeat for the next node only after the previous node is `in sync`.

### Observability checks

- Metrics: `curl -s http://127.0.0.1:8080/metrics`
- Audit log: `curl -s -H "Authorization: Bearer $FABRIC_TOKEN" 'http://127.0.0.1:8080/v1/audit?limit=20'`
- Audit file: `/var/lib/arca-fabric/audit.log` (JSONL, mutation calls only; node status heartbeats excluded).

## Known limitations

- Controller warm standby is implemented, but there is no consensus/leader election, automatic VIP, or fencing; split-brain prevention is an operator responsibility.
- State persistence is a single JSON file plus previous-revision `.bak`; no external database yet.
- Audit log has no rotation/retention policy yet.
- Scale numbers cover 164 API mutations and 45 newly created endpoints; larger-scale testing is still needed.
- Throughput is a single-stream Python TCP probe, not a tuned multi-stream benchmark.
