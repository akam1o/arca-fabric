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

| Metric | Baseline (10 tenants / 50 VPCs / 40 ports) | Larger (20 tenants / 100 VPCs / 80 ports) | Largest (50 tenants / 250 VPCs / 120 ports, incremental agent) |
|---|---|---|---|
| API mutation requests | 164 | 314 | 684 |
| API latency average | 11.2 ms | 12.6 ms | 15.7 ms |
| API latency p50 | 11 ms | 12 ms | 15 ms |
| API latency p95 | 15 ms | 17 ms | 27 ms |
| API latency max | 22 ms | 56 ms | 40 ms |
| Convergence (final mutation to all 3 nodes `in sync`) | 4.572 s | 6.060 s | 2.558 s |
| Cross-tenant isolation | OK | OK | OK |

Largest run command (with the controller behind the PostgreSQL backend and VIP):

```bash
FABRIC_TOKEN=dev-token FABRIC_SERVER=http://192.168.1.250:8080 \
  SCALE_TENANTS=50 SCALE_VPCS_PER_TENANT=5 SCALE_PORTS=120 \
  bash scripts/scale-test.sh
```

`convergence` includes creating the VPP TAPs on node1/node2 and 5 netns endpoints across two overlapping-CIDR VPCs. The largest run used PostgreSQL persistence, so the API numbers include the database transaction cost.

The largest run was repeated after making agent reconciliation incremental (existing TAPs, loopbacks, bridge domains, VRFs, and static tunnels are preserved; only stale objects are removed). Convergence dropped from 9.215 s to **2.558 s**, and cleanup of the 120-port run completed without a VPP crash.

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

HA controller restart/failover with etcd leader election and keepalived VIP (2026-12-24): restarting the leader controller unit recovered `/healthz` through the VIP in **3.358 s** with **0.0%** ping loss and max reply gap 0.104 s.

After incremental agent reconciliation, restarting node2's agent during continuous ping took **0.481 s** to report `in sync` with **0.0%** ping loss (max gap 0.112 s), and an etcd leader controller restart/failover recovered through the VIP in **4.242 s** with **0.0%** ping loss. The previous teardown/recreate behavior caused ~34% loss during agent restart.

With 80 extra kvm TAPs in the same broadcast domain and active traffic (after avoiding redundant L2 bridge/loopback CLI calls on already-configured objects): throughput **99.3 Mbit/s**, agent restart **0.172 s / 0.0% loss**, controller restart/failover **3.477 s / 1.2% loss** (1 ping), and no VPP crash during the run or cleanup.

Throughput is a single TCP stream over Fabric VXLAN measured by the Python stdlib probe; values vary with CPU scheduling and stream duration.

Interpretation:

- Restarting an agent reapplies the full node desired state and briefly rebuilds managed VPP objects, causing a short traffic interruption (~1-3 s in this lab).
- Restarting/failing over the controller does not interrupt established forwarding; agents keep the last applied state while leadership moves.
- Controller recovery after restart is fast (~0.1 s single-instance, ~3.4 s with etcd election + VIP failover).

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

Caveat: the warm-standby mode is not a consensus cluster. Clients need the controller list (or a VIP/load balancer/DNS), and split-brain prevention depends on the operator-provided `--fence-command` succeeding before promotion.

## PostgreSQL state backend

Pass `--database` to store controller state in PostgreSQL instead of the JSON file:

```bash
fabric-controller \
  --listen 0.0.0.0:8080 \
  --database "postgres://fabric:fabric@192.168.1.40:5432/arca_fabric?sslmode=disable" \
  --audit /var/lib/arca-fabric-etcd/audit.log \
  --token "$FABRIC_TOKEN"
```

- Tables `arca_fabric_state` (id=1, revision, JSONB data) and `arca_fabric_state_backup` (previous revision JSONB) are created automatically.
- `--import-state <state.json>` migrates an existing file-backed state into the database on startup.
- Every mutation persists the previous state to the backup row and upserts the new JSONB state in one transaction.
- On leadership acquisition the controller reloads state from PostgreSQL (`Store.Reload`), so a newly elected leader sees the latest committed state.
- If the main row is invalid JSON, startup loads the backup row, logs `warning: primary state was invalid; recovered from backup`, and rewrites the main row.

Lab verification (2026-12-24):

- Imported the existing file state (revision 1852, 3 tenants) into PostgreSQL on node3 and served it through the controllers.
- Created tenant `db-persist-test` on leader node1 (revision 1853), stopped node1, and verified the newly elected leader node2 served the tenant from PostgreSQL; deleting it succeeded (`204`).
- A separate database recovery test created tenants `t1`/`t2`, corrupted the main JSONB row with SQL, and restarted the controller: it recovered `t1` (revision 2) from `arca_fabric_state_backup` and logged the recovery warning.

## etcd leader election

Set `--etcd-endpoints` to run active/active controller candidates with etcd-backed leader election:

```bash
fabric-controller \
  --listen 0.0.0.0:8080 \
  --database "postgres://fabric:fabric@192.168.1.40:5432/arca_fabric?sslmode=disable" \
  --etcd-endpoints http://192.168.1.37:2379,http://192.168.1.38:2379,http://192.168.1.40:2379 \
  --etcd-election-prefix /arca-fabric/controller \
  --etcd-lease-ttl 5 \
  --audit /var/lib/arca-fabric-etcd/audit.log \
  --token "$FABRIC_TOKEN"
```

- Controllers campaign on an etcd concurrency election using a lease TTL.
- Only the elected leader listens on the API port and serves requests; other candidates wait in the election.
- When leadership is lost (process stop or lease expiry), the leader shuts down its API listener and re-enters the election; another candidate is elected and reloads state from PostgreSQL before serving.
- Combine with the PostgreSQL backend so all candidates share state.

Lab verification (2026-12-24): a three-member etcd cluster on node1/node2/node3 was healthy on all three endpoints. Controllers on node1 and node2 joined the election; node1 was elected first, and after stopping node1's controller unit, node2 was elected leader and served `/v1/state` and mutations. Stopping node2 failed over back to node1.

## Automatic VIP failover (keepalived)

`deploy/keepalived/` contains example keepalived configs for node1/node2 and the health-check script `check-fabric-controller.sh`. The script checks `http://127.0.0.1:8080/healthz`; keepalived lowers priority when the local controller is not serving and advertises the VIP `192.168.1.250/24` from the node whose controller is healthy.

`deploy/etcd/etcd.env.template` and `deploy/keepalived/keepalived.conf.template` are the parameterized templates, and `scripts/install-ha-node.sh` configures the etcd member and keepalived participant on a node from environment variables. `deploy/systemd/arca-fabric-controller-ha.service` plus `controller-ha.env.example` provide a systemd unit for the etcd+PostgreSQL controller. The installer script was exercised on node1 against the live three-member etcd cluster and keepalived VIP configuration.

Lab verification (2026-12-24):

- Agents on node1/node2/node3 were pointed at `FABRIC_CONTROLLER=http://192.168.1.250:8080` and reported `in sync` through the VIP.
- Stopping the leader controller on node1 moved the VIP to node2 and restored API via the VIP in **4.598 s**; stopping the node2 leader moved the VIP back to node1 in **3.353 s**.
- The VIP owner always matched the etcd-elected leader because keepalived tracks local controller health; agents pointing only at the VIP stayed on the active controller through failover.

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

- Warm standby, etcd leader election, and keepalived VIP failover are implemented; the etcd/keepalived configs are lab-verified examples rather than a packaged installer.
- State persistence supports PostgreSQL (`--database`) and the JSON file + `.bak` fallback. PostgreSQL stores the whole state as one JSONB row (not normalized tables).
- Incremental agent reconciliation is implemented (120-port convergence 2.558 s, agent restart 0% loss). Avoiding redundant L2 bridge/loopback CLI calls on existing objects removed the observed VPP 26.10 high-fanout crashes in an 80-extra-TAP run; continued high-density testing is recommended.
- Audit log rotates by size and prunes entries by age (`-audit-retain`); it keeps a fixed number of rotated files.
- Scale numbers cover up to 684 API mutations, 250 VPCs/subnets, and 125 endpoints; still larger-scale testing is needed.
- Throughput is a single-stream Python TCP probe, not a tuned multi-stream benchmark.
