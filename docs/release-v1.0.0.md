# arca-fabric v1.0.0 release notes

English | [日本語](release-v1.0.0.ja.md)

v1.0.0 completes the production-operations milestone: HA controller deployment with etcd leader election and keepalived VIP failover, PostgreSQL state persistence, audit logging and metrics, incremental data-plane reconciliation, and published scale/recovery measurements.

## Included since v0.7.0

- **Audit logging**: append-only JSONL mutation audit log with `GET /v1/audit`, size-based rotation (`-audit-max-bytes`, `-audit-max-files`), and time-based retention (`-audit-retain`). Node status heartbeats are excluded and bearer tokens are never logged.
- **Monitoring**: unauthenticated Prometheus metrics at `GET /metrics` (state revision, resource counts, per-node applied revision/last-seen/in-sync, HTTP request counts).
- **State recovery**: previous-revision `state.json.bak` recovery for file persistence, and `arca_fabric_state_backup` recovery for PostgreSQL persistence.
- **PostgreSQL backend**: `--database <DSN>` stores the state JSONB with transactional backup updates; `--import-state <file>` migrates file-backed state.
- **Controller warm standby**: `--follow <primary-url>` with `--failover-timeout` and pre-promotion `--fence-command`.
- **etcd leader election**: `--etcd-endpoints` campaigns controller candidates in a three-member etcd cluster; only the elected leader serves the API and reloads shared state on leadership.
- **Automatic VIP failover**: keepalived health-checks local controller `/healthz` and moves a shared VIP to the healthy leader; parameterized templates, `scripts/install-ha-node.sh`, and `deploy/systemd/arca-fabric-controller-ha.service`.
- **Client failover**: `fabric-agent`, `fabric-router-agent`, and `fabric-cni` accept comma-separated controller URLs and fail over to the next endpoint.
- **Incremental agent reconciliation**: existing TAPs, loopbacks, bridge domains, VRFs, vhost sockets, and static tunnels are preserved; only stale objects are removed, changed routes are diffed, and redundant VPP CLI calls on existing objects are avoided.

## Verified in the lab

- Full regression: `scripts/e2e.sh` passed (overlapping-CIDR isolation, MTU 1450, port delete/recreate, VPP restart recovery, cross-subnet routing, stateful security groups, route-table blackhole, VRF isolation).
- Scale: 50 tenants / 250 VPCs+subnets / 120 ports — 684 API mutations, latency avg 15.7 ms / p50 15 ms / p95 27 ms / max 40 ms, convergence **2.558 s**, cross-tenant isolation OK, no VPP crash.
- High fanout: 80 extra kvm TAPs in the same broadcast domain with active traffic — throughput **99.3 Mbit/s**, agent restart **0.172 s / 0.0% loss**, controller restart/failover **3.477 s / 1.2% loss**, no VPP crash.
- HA controller: etcd leader failover and keepalived VIP failover restored API via VIP in **3.3–4.6 s**; agents pointing only at the VIP stayed `in sync`.
- Agent restart after incremental reconcile: **0.481 s / 0.0% ping loss** (previously ~34% loss with full teardown/recreate).
- PostgreSQL: file state import, persistence across leader failover, and recovery of a corrupted main JSONB row from the backup row.
- Audit log rotation/retention, metrics, warm-standby fencing failure/success paths, and client failover unit tests.

## Known limitations

- PostgreSQL stores the whole state as a single JSONB row rather than normalized tables.
- etcd/keepalived setup is provided as templates plus `scripts/install-ha-node.sh`; it is not a full distribution package.
- The arca-fabric controller API still uses a single shared bearer token, not per-tenant authorization.
- EVPN VXLAN dataplane is hub-and-spoke rather than full-mesh due to VPP 26.10 CLI split-horizon behavior.
- The arca-router gateway supports one gateway per router; the Linux LCP address may need manual resynchronization after delete/recreate.
- Throughput is a single-stream Python TCP probe, not a tuned multi-stream benchmark.
- Still larger-scale and longer-duration high-density testing is recommended beyond the published lab measurements.
