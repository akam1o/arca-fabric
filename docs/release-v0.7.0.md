# arca-fabric v0.7.0 release notes

English | [日本語](release-v0.7.0.ja.md)

v0.7.0 extends arca-fabric from a two-node VPC dataplane to a three-node EVPN fabric with an arca-router external gateway, Terraform automation, node-independent CNI, and Kubernetes/Neutron integration building blocks.

## Included since v0.3.0

- **v0.4.0**: BGP EVPN Type 2/3 with FRR on compute nodes; three-node route withdrawal, recovery, and MAC move verification. VXLAN dataplane uses a hub-and-spoke topology because VPP 26.10 CLI split-horizon groups were not effective.
- **v0.5.0**: `arca-router` 1.7.0 NAT44 external gateway, `fabric-router-agent` configuration through `arca` candidate/commit, and Floating IPs (1:1 static NAT via VPP NAT44 static mappings).
- **v0.6.0**: VPC peering with bilateral approval, overlapping-CIDR rejection, explicit peering routes, non-transitive cross-VRF forwarding, and the Terraform provider (`arca_vpc`, `arca_subnet`, `arca_port`, `arca_security_group`, `arca_route_table`, `arca_peering`, `arca_floating_ip`).
- **v0.7.0**:
  - Node-independent Multus CNI (`fabric-cni` resolves the node from `KUBERNETES_NODE_NAME` or hostname).
  - Neutron-compatible `/v2.0/networks`, `/v2.0/subnets`, `/v2.0/ports` API shim.
  - Neutron ML2 mechanism driver skeleton (`neutron/arca_ml2.py`).
  - Primary CNI lab: k3s with `--flannel-backend=none` and `fabric-cni` as the only CNI; Pods receive Fabric IPs and reach Pods in another cluster over Fabric EVPN.

## Verified in the lab

- EVPN Type 2/3 across three compute nodes, withdrawal/recovery, and MAC move.
- arca-router external NAT44 gateway, automated router configuration, Floating IP create/delete.
- VPC peering connectivity and non-transitivity.
- Terraform apply / no-diff plan / destroy.
- CNI ADD/DEL/CHECK, rollback, IP reuse, node-independent NAD.
- Neutron-compatible API create/delete and ML2 driver skeleton against fake contexts.
- Primary CNI Pod-to-Pod connectivity across clusters.

## Known limitations and follow-ups

- Primary CNI Service CIDR/DNS coexistence and NetworkPolicy behavior were not validated; the primary CNI lab used `--disable-kube-proxy`.
- The Neutron ML2 driver skeleton was exercised with fake contexts, not loaded into a real Neutron server.
- EVPN VXLAN dataplane is hub-and-spoke rather than full-mesh due to VPP CLI SHG behavior.
- The arca-router gateway supports one gateway per router; the Linux LCP address may need manual resynchronization after a delete/recreate cycle.
- KVM integration uses QEMU vhost-user; the legacy `kvm` TAP binding is inspection-only.
- Multi-region, IPv6, and full BUM tuning are out of scope for v0.7.0.
