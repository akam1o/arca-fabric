# arca-fabric v1.1.0 release notes

English | [日本語](release-v1.1.0.ja.md)

v1.1.0 builds on the v1.0.0 operations foundation with multi-tenant authorization and mTLS, private DNS integration (`arca-dns`), in-VPC load balancer integration (`arca-lb`), automated Kubernetes Service CIDR routing, extended NetworkPolicy translation, and automatic arca-router Linux LCP address resynchronization.

## Included since v1.0.0

- **Per-tenant credentials and authorization**: stored API credentials with roles `admin`, `tenant` (scoped to one tenant), and `agent` (scoped to one node / CNI operations); SHA-256 token hashes; create/list/rotate/delete APIs and `fabricctl credential`; authorization enforced in the controller service layer for the REST API and Neutron shim; cross-tenant reads/mutations rejected. The shared `--token` remains a bootstrap admin credential and can be disabled with `--disable-shared-token`.
- **Audit actor attribution**: mutation audit entries now include actor, role, tenant, credential ID, and `X-Request-ID`.
- **mTLS management traffic**: controller HTTPS server flags (`--tls-cert`, `--tls-key`, optional `--tls-client-ca` requiring client certificates), TLS/mTLS flags or environment variables for `fabric-agent`, `fabric-router-agent`, `fabricctl`, and `fabric-cni` (plus `tlsCA`/`tlsCert`/`tlsKey` CNI config fields), and TLS for controller `--follow` standby traffic.
- **Private DNS integration (`arca-dns`)**: optional VPC `dns_zone` / `dns_reverse_zone` and Port `dns_name`; A/PTR outbox reconciled on mutations, startup/leadership, and periodically (`--dns-url`, `--dns-interval`, `--dns-ttl`); status at `GET /v1/dns/status` and `fabricctl dns status`; metrics; Fabric-created zones removed on VPC delete while pre-existing zones are preserved; outages leave records `pending` without rolling back ports.
- **In-VPC load balancer integration (`arca-lb`)**: `LoadBalancer` resource with subnet IPAM VIP allocation, listeners, Fabric-port backends, health checks, encapsulation/DSCP, cluster/namespace, and same-VPC security-group references; deterministic arca-lb Controller v2 `VirtualIP` reconciliation over the mTLS REST API (`--lb-url`, `--lb-interval`); backend ports are removed on deletion so recreated ports do not inherit old backend identity; health/readiness surfaced at `GET /v1/lb/status` and metrics; `fabricctl lb` commands; Terraform `arca_load_balancer` resource with import support.
- **Kubernetes / Neutron follow-ups**: KVM binding `vpp_routes` installs Service CIDR routes in the VPC VRF via the host service-gateway TAP `host_ip`; Fabric security groups and VPP ACLs support SCTP (`proto 132`); `scripts/netpol_to_fabric_sg.py` and `scripts/netpol_controller.py` support SCTP, named ports (resolved from Pod container ports or `--named-port`), and `ipBlock.except` expansion into multiple CIDRs.
- **Router LCP resynchronization**: `fabric-router-agent` keeps the inside Linux LCP interface IPv4 address aligned with the Fabric gateway after gateway delete/recreate (`--lcp-resync`, enabled by default).

## Verified in the lab

- Full Go unit tests on the three-node lab VMs; Python NetworkPolicy translation tests; Terraform provider load-balancer lifecycle test (create/read/update/import/delete).
- Live mTLS controller: client without a certificate failed the TLS handshake; client with a certificate authenticated and served requests.
- Live `arca-dns` 1.0.1-next controller integration: port creation produced A/PTR records and `applied` status; stopping arca-dns left records `pending` while ports remained; restart converged without duplicates; port deletion removed records; VPC deletion removed Fabric-created zones.
- Live `arca-lb` Controller v2 (PostgreSQL backend, mTLS REST) integration: Fabric allocated VIP `10.50.1.2` and created the `VirtualIP` with TCP/80, two backends, and a TCP health check; stopping arca-lb and deleting a backend left the VIP `pending`; restart converged to one backend; deleting the load balancer removed the arca-lb VirtualIP.
- Router-agent LCP resync tests cover stale-address removal, desired-address replacement, gateway deletion, and missing LCP interface handling.

## Known limitations

- The arca-lb dataplane Agents/VPP traffic distribution path was not lab-verified in this slice; verification covered the Fabric↔arca-lb control-plane REST integration, status aggregation, and outage convergence.
- `LoadBalancer.security_group_ids` is validated against the VPC and stored, but automatic backend-port security-group mutation or dataplane SG programming is not implemented.
- The Terraform provider lifecycle is covered by a unit test against a fake API; a full Terraform CLI plan/apply run was not performed for the new resources.
- Scale and soak measurements were not repeated for the v1.1 DNS/LB/authorization features; the published v1.0 measurements remain the baseline in [docs/scale.md](docs/scale.md).
- The EVPN VXLAN dataplane remains hub-and-spoke; full-mesh/BUM tuning is still open.
- arca-lb requires pre-created target/LBCluster placement objects in arca-lb; Fabric does not create LBCluster/target resources.
