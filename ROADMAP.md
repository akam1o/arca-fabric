# arca-fabric proposed roadmap

English | [日本語](ROADMAP.ja.md)

**Goal: Connect KVM virtual machines and Kubernetes Pods to the same self-hosted VPC and manage routing, access control, and operations through a shared API.**

**Status:** v0.1.0, v0.2.0 and v0.3.0 are tagged. The v0.3 lab scope (Multus CNI and QEMU vhost-user) is implemented and verified. v0.4 implements BGP EVPN Type 2/3 with FRR on compute nodes, verified on three nodes including route withdrawal, recovery, and MAC move. The VXLAN dataplane currently uses a hub-and-spoke topology to avoid BUM loops because VPP CLI split-horizon groups were not effective. v0.5 is implemented and verified: `arca-router` 1.7.0 NAT44 external gateway, automated router-agent configuration, and Floating IPs (1:1 static NAT). v0.6 is implemented and verified: VPC peering with bilateral approval, explicit routes, overlap rejection, non-transitive cross-VRF forwarding, and a Terraform provider (`arca_vpc`, `arca_subnet`, `arca_port`, `arca_security_group`, `arca_route_table`, `arca_peering`, `arca_floating_ip`). v0.7 is implemented and verified: node-independent Multus CNI, `fabric-cni` as the primary CNI on a k3s node (`--flannel-backend=none`) with Pods reaching other clusters over Fabric EVPN, Service ClusterIP/DNS coexistence through a host service gateway, Kubernetes NetworkPolicy enforcement through Fabric security groups, a Neutron-compatible network/subnet/port API shim, a real Neutron ML2 mechanism driver (`neutron/arca_ml2.py`) loaded into `neutron-server` 26.0.3 (network/subnet/port lifecycle plus QEMU VM boot and deletion on a Neutron-created vhost port), and documented IPAM/security-group ownership for each configuration. v1.0.0 is tagged and the v1.0 operations foundations are implemented and lab-verified: mutation audit logging with size rotation and time retention, Prometheus metrics, previous-revision state backup/recovery, a warm-standby follower with fencing command, etcd-backed leader election across a three-member etcd cluster, keepalived automatic VIP failover, client-side controller failover for agents/router-agent/CNI, a PostgreSQL state backend with import and backup recovery, incremental agent reconciliation without redundant VPP CLI calls, HA packaging templates/installer, and a lab scale/recovery harness with published API latency, convergence, isolation, throughput, packet-loss, and restart measurements at up to 50 tenants / 250 VPCs+subnets / 120 ports and an 80-extra-TAP high-fanout run in [docs/scale.md](docs/scale.md); still larger-scale testing remains a follow-up; see [docs/lab.md](docs/lab.md).

v1.1.0 is tagged and implements the multi-tenant operations and integration slice: per-tenant credentials and service-layer authorization, audit actor attribution, mTLS for management traffic, `arca-dns` A/PTR outbox reconciliation, `arca-lb` VirtualIP reconciliation with load-balancer API/CLI/Terraform support, KVM `vpp_routes` for Service CIDR automation, SCTP/named-port/`ipBlock.except` NetworkPolicy translation, and router-agent Linux LCP address resynchronization; see [docs/release-v1.1.0.md](docs/release-v1.1.0.md) and [docs/roadmap-v1.1.md](docs/roadmap-v1.1.md).

v1.2.0 is tagged and adds pluggable DNS providers: a provider interface with capability validation, multi-provider outbox reconciliation with independent failure isolation, `--dns-config` provider configuration, per-VPC `dns_provider`, provider-aware state/metrics, and AWS Route 53, Cloudflare DNS, and Google Cloud DNS adapters; see [docs/release-v1.2.0.md](docs/release-v1.2.0.md), [docs/dns-providers.md](docs/dns-providers.md), and [docs/roadmap-v1.2.md](docs/roadmap-v1.2.md).

The resource model draws on AWS VPC. The initial scope is a single site with IPv4 and an operator-provided IP underlay. AWS API compatibility, multiple regions, and automated physical network provisioning are outside the scope of v1.0. The milestones below propose a development sequence. Each release must pass its acceptance tests on real infrastructure.

## First public demo (v0.3)

Tenants A and B each have a `10.0.0.0/16` VPC spanning two compute nodes. Both tenants use the same IP addresses. Use application responses and packet captures to verify which endpoint receives the traffic.

1. Connect from tenant A's KVM VM `10.0.1.10` to tenant A's Pod `10.0.2.20` on a different host and subnet. The initial connection is denied.
2. Allow TCP/443 from the VM in the Pod's security group and verify the HTTPS response. Return traffic requires no separate rule.
3. Send traffic to the same destination from tenant B's VM with the same source IP. Tenant A receives zero packets. Verify that spoofed source IP and MAC addresses are rejected as well.
4. Stop the control plane and verify that the configured VM and Pod can still establish new connections. After recovery, recreate the Pod and verify that no stale ports, routes, or permissions remain.

## Responsibilities and data model

| Component | Responsibilities |
|---|---|
| `fabric-controller` | Enforce tenant authorization, expose APIs for VPCs, subnets, ports, routes, and policies, manage IPAM and VNI allocation, and track desired and applied state per node. PostgreSQL is a candidate for persistent storage. |
| `fabric-agent` | Reconcile desired and actual state on each compute node. Manage VPP VRFs, bridge domains, TAP interfaces, ACLs, and EVPN synchronization with FRR. Reapply configuration after a restart. |
| KVM / CNI adapters | Map VM NICs and Pod network attachments to a common `Port` resource, accounting for differences in host placement and interface types. |
| `arca-router` | Provide external connectivity. Validate BGP and NAT support and update only the configuration managed by Fabric. |

- `Tenant → VPC → Subnet → Port`. Associate fixed IPs, a MAC address, and security groups with each port. Store host attachment details in a separate `Binding`.
- Allocate a VRF per VPC and an L2 VNI and bridge domain per subnet. Allow overlapping CIDRs only across different VPCs. IP reservations and releases must handle concurrent requests and retries safely.
- Enforce tenant authorization on the management API and use mTLS for management traffic between nodes. Enable a port only after applying isolation settings and policies.
- The controller is authoritative for allocations and configuration. FRR is authoritative for reachability learned through EVPN. Assign a single owner to each VPP and FRR setting on compute nodes to prevent conflicting writes by `arca-routerd` and the agent.

## Milestones

| Release | Scope | Acceptance criteria |
|---|---|---|
| v0.0 Technical proof of concept | Start with TAP interfaces and static VXLAN on two nodes, initially targeting Debian 13, VPP 26.10, and FRR 10.3. Run small-scale EVPN synchronization and stateful ACL tests. | Verify connectivity with DF set at an inner IP MTU of 1450 over an IPv4 underlay with an MTU of 1500. Confirm zero traffic leakage between VNIs. Test return traffic and connection tracking isolation across VPCs. |
| v0.1 KVM MVP | API and CLI, IPAM, ports, KVM TAP interfaces, static VXLAN, and source address validation. Use static guest IPs. | On two nodes with two VPCs and two VMs per VPC, verify cross-host connectivity within each subnet and isolation with overlapping CIDRs. Agent restarts and retries of create and delete operations leave no stale resources. |
| v0.2 Distributed routing | Configure the same gateway IP and MAC on each compute node. Start with local and blackhole routes in per-subnet route tables. Support stateful security group rules per port by direction, CIDR, protocol, and port number. | Route between subnets without traversing an external router. Test allowed, denied, and return traffic, plus new connections after rule removal. A matching five-tuple in another VPC must not inherit access. |
| v0.3 VM and Pod integration | Provide a secondary CNI plugin through Multus. Attach an additional Pod NIC to a port and configure routes to the target subnets. | Automate the public demo above. Verify that rollback after a failed CNI ADD and repeated DEL calls leave no leaked IP allocations. |
| v0.4 BGP EVPN | Replace static peer VTEP configuration with Type 3 discovery and use Type 2 routes for MAC reachability. Test on three nodes. | When one node leaves, withdraw only its routes and maintain connectivity between the remaining nodes. Record MAC moves, duplicate BUM traffic, packet loss, and convergence time during FRR restarts. |
| v0.5 External connectivity | Connect each VPC to `arca-router`. Support default routes, source NAT, 1:1 NAT for floating IPs, and external route advertisement and withdrawal. | Reach identical internal IPs in two VPCs through distinct external IPs. After reassignment, traffic no longer reaches the old port. After disassociation, no stale advertisement remains. |
| v0.6 VPC peering and Terraform | Require bilateral approval and explicit routes. Reject overlapping CIDRs and prevent transitive routing. Define the API compatibility policy and release the provider. | With A–B and B–C peering, A and C remain isolated. A second Terraform plan after creation shows no changes. Test import, update, and destroy. |
| v0.7 Kubernetes and Neutron | Validate Pod networking as the primary CNI, coexistence with Services, and NetworkPolicy behavior. In parallel, map Neutron ML2 networks, subnets, and ports to Fabric resources. | Test cross-node Kubernetes traffic, DNS, Services, and policies. Verify VM creation and deletion through Neutron. Document which system owns IPAM and security groups in each configuration. |
| v1.0 Production operations | Controller redundancy, database recovery, monitoring, audit logs, rolling upgrades, and published scale limits. | Repeat failure and recovery tests at the agreed scale. Verify zero cross-tenant leakage. Publish measured convergence time, packet loss, throughput, upgrade duration, and recovery procedures. |
| v1.1 Multi-tenant operations and integrations | Per-tenant authorization and mTLS, `arca-dns` and `arca-lb` integration, Kubernetes/Neutron follow-ups, and extended scale/soak measurements. See [docs/roadmap-v1.1.md](docs/roadmap-v1.1.md). | Cross-tenant API access denied, DNS/LB state converges across outages, manual Service gateway step removed, and v1.1 measurements published. |
| v1.2 Pluggable DNS providers | Provider abstraction and capability validation, optional Route 53, Cloudflare, and Google Cloud DNS adapters for the v1.1 DNS outbox. See [docs/roadmap-v1.2.md](docs/roadmap-v1.2.md). | Each provider passes A/PTR lifecycle, IP reuse, outage recovery, ownership, and credential-security tests on real infrastructure. |

Potential integrations include `arca-dns` for private DNS records tied to port creation and deletion, and `arca-lb` for in-VPC VIPs and backend registration. From v0.3 onward, verify each project's API and recovery mechanisms for resynchronization, then release each integration independently.

## First four weeks

Estimates assume one full-time developer with access to test hosts.

| Week | Work | Deliverables |
|---|---|---|
| 1 | Reproduce the [arca-router VXLAN/EVPN lab](https://github.com/akam1o/arca-router/blob/main/docs/vxlan-lab.md). Identify which synchronization logic is reusable and which parts are specific to compute nodes. | A reproducible two-node setup and logs for connectivity, MTU, and route withdrawal tests. |
| 2 | Reuse the same addresses across separate VNIs and VRFs. Test ACL connection tracking, ARP spoofing, and stale sessions after port reuse. | Isolation tests and a record of design decisions. Revisit the security group implementation if isolation fails. |
| 3 | Implement a minimal API for VPCs, subnets, ports, and bindings, plus IPAM, configuration delivery to nodes, and reporting of applied state. | Automated tests for concurrent allocation, retries, and deletion. |
| 4 | Use the CLI to attach KVM TAP interfaces and establish connectivity across two hosts. Test agent restarts and resource deletion. | A v0.1 candidate demo and reproduction steps for any unmet acceptance criteria. |

## Early design decisions

1. **FRR and VPP synchronization:** The existing arca-router lab uses Linux VXLAN devices and bridges to expose VNIs to FRR. Verify support for multiple dynamic ports on a compute node and identify reusable synchronization logic.
2. **Distributed routing at scale:** Start by routing into the destination subnet on the source compute node. Measure the cost of provisioning every subnet on each node. Introduce symmetric IRB and L3 VNIs if needed. Add Type 5 routes when prefix distribution becomes necessary.
3. **Overlapping CIDRs and NAT:** Verify that the external gateway can unambiguously select the return VRF. If shared NAT cannot guarantee isolation, test a separate gateway per VPC.
4. **Failure behavior:** During a management outage, preserve existing forwarding state and keep unapproved new ports closed. Mark policy changes as pending during disconnection and reconcile to the latest revision after recovery.
