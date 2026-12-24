# v1.0 scale, recovery, and upgrade measurements

English | [日本語](scale.ja.md)

These are lab measurements from the v1.0.0-alpha.2 slice. They are a reproducible baseline on the three-node Debian 13 / VPP 26.10 lab, not a general performance guarantee.

## Scale test

Run on node1 (the controller host):

```bash
FABRIC_TOKEN=dev-token bash scripts/scale-test.sh
```

Workload is configurable with `SCALE_TENANTS`, `SCALE_VPCS_PER_TENANT`, and `SCALE_PORTS`:

- Control plane: `SCALE_TENANTS` tenants, each with `SCALE_VPCS_PER_TENANT` VPCs and subnets.
- Data plane: `SCALE_PORTS` `kvm` ports split across node1/node2 in one VPC/subnet.
- Isolation: two tenants with overlapping `10.204.0.0/16` VPCs and `10.204.1.0/24` subnets, using 5 `netns` endpoints across node1/node2.

Measured results (2026-12-24):

| Metric | Baseline (10 tenants / 50 VPCs / 40 ports) | Larger (20 tenants / 100 VPCs / 80 ports) |
|---|---|---|
| API mutation requests | 164 | 314 |
| API latency average | 11.2 ms | 12.6 ms |
| API latency p50 | 11 ms | 12 ms |
| API latency p95 | 15 ms | 17 ms |
| API latency max | 22 ms | 56 ms |
| Convergence (final mutation to all 3 nodes `in sync`) | 4.572 s | 6.060 s |
| Cross-tenant isolation | OK | OK |

Larger run command:

```bash
FABRIC_TOKEN=dev-token SCALE_TENANTS=20 SCALE_VPCS_PER_TENANT=5 SCALE_PORTS=80 \
  bash scripts/scale-test.sh
```

`convergence` includes creating the VPP TAPs on node1/node2 and 5 netns endpoints across two overlapping-CIDR VPCs. The controller state file is fsynced on every mutation; the API numbers include that persistence cost.

## Rolling restart and failure recovery test

Run on node1:

```bash
FABRIC_TOKEN=dev-token bash scripts/upgrade-test.sh
```

It creates two `netns` endpoints on node1/node2, measures a single TCP stream over Fabric VXLAN, restarts node2's agent during continuous ping, then restarts the controller during continuous ping. Set `EXTRA_KVM_PORTS=40` to repeat the test with 40 additional `kvm` ports on node1/node2.

Measured results (2026-12-24):

| Scenario | Baseline | With 40 extra kvm ports |
|---|---|---|
| Agent restart on node2 until status `in sync` | 1.325 s | 2.788 s |
| Agent restart ping loss | 34.0% | 43.3% |
| Agent restart max reply gap | 1.984 s | 3.128 s |
| Controller restart until `/healthz` returns 200 | 0.085 s | 0.089 s |
| Controller restart ping loss | 0.0% | 0.0% |
| Controller restart max reply gap | 0.104 s | 0.112 s |
| Throughput before restarts | 47.9 Mbit/s | 75.7 Mbit/s |

Throughput is a single TCP stream over Fabric VXLAN measured by the Python stdlib probe; values vary with CPU scheduling and stream duration.

Interpretation:

- Restarting an agent reapplies the full node desired state and briefly rebuilds managed VPP objects, causing a short traffic interruption (~2 s baseline, ~3 s with 40 extra ports on each node).
- Restarting the controller does not interrupt established forwarding; agents keep the last applied state while the controller is down.
- Controller recovery after restart is fast (~0.1 s). A warm standby follower is available (see below), but there is no consensus/fencing layer yet.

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

Add `--fence-command "<shell command>"` to run a fencing step before promotion (for example stopping the old primary over SSH or cutting its power via IPMI). The standby promotes only when the command exits 0; if it fails, the standby logs `fence command failed (not promoting)` and exits instead of starting a second active controller.

```bash
--fence-command "ssh -o BatchMode=yes old-primary 'sudo systemctl stop arca-fabric-controller'"
```

Clients (`fabric-agent`, `fabric-router-agent`, and `fabric-cni`) accept a comma-separated controller list (for example `--controller http://node1:8080,http://node2:8080` or `"controller": "http://node1:8080,http://node2:8080"`). They try the active controller first and fail over to the next URL on error, staying on the last working endpoint until it fails.

Lab verification (2026-12-24):

- Standby on node2 followed the primary on node1, synchronized state revision 1132 (3 tenants, 3 VPCs), and did not listen on port 8080 while the primary was healthy.
- Stopping the primary controller on node1 caused the standby to log `standby sync failed` and promote after the 3 s failover timeout; node2:8080 served `/healthz`, `/v1/state` (revision 1132), and `/v1/tenants`.
- A tenant create/delete on the promoted controller succeeded (`201`/`204`, revision 1134). The promoted state was copied back to node1 and the original controller restarted at revision 1134.
- Agents on node1/node2/node3 configured with `FABRIC_CONTROLLER=http://192.168.1.37:8080,http://192.168.1.38:8080` logged `controller failover: switched to http://192.168.1.38:8080` and reported `in sync` to the promoted standby. After stopping the standby and restarting node1, the agents automatically switched back to `http://192.168.1.37:8080`.
- Router-agent and CNI failover paths are covered by unit tests (`TestFetchDesiredFailsOverControllers`, `TestAPIClientFailsOverControllers`, `TestClientFailsOverControllers`).
- Fencing was verified with `--fence-command`: a failing command (`exit 7`) prevented promotion and left the API port closed; a succeeding command (`touch /tmp/fence-ok`) ran before the standby promoted and served `/healthz` and `/v1/state`.

Caveat: this is a warm standby, not a full consensus cluster. Clients need the controller list (or a VIP/load balancer/DNS), and split-brain prevention depends on the operator-provided `--fence-command` succeeding before promotion.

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
- Audit file: `/var/lib/arca-fabric/audit.log` (JSONL, mutation calls only; node status heartbeats excluded). Rotation is controlled by `-audit-max-bytes` (default 10 MiB) and `-audit-max-files` (default 5); rotated files are named `audit.log.1` … `audit.log.N`. Time-based retention is controlled by `-audit-retain` (default 7 days, 0 disables) and prunes old entries on startup and hourly. The in-memory `/v1/audit` tail keeps the most recent 1000 entries.

## Known limitations

- Controller warm standby and a fencing-command hook are implemented, but there is no consensus/leader election or automatic VIP; split-brain prevention depends on the operator-provided fence command.
- State persistence is a single JSON file plus previous-revision `.bak`; no external database yet.
- Audit log rotates by size and prunes entries by age (`-audit-retain`); it keeps a fixed number of rotated files.
- Scale numbers cover up to 314 API mutations, 100 VPCs/subnets, and 85 endpoints; still larger-scale testing is needed.
- Throughput is a single-stream Python TCP probe, not a tuned multi-stream benchmark.
