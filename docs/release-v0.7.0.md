# arca-fabric v0.7.0 release notes

English | [日本語](release-v0.7.0.ja.md)

v0.7.0 completes the Kubernetes and Neutron integration milestone: Fabric CNI works as a node-independent secondary CNI and as the primary CNI on k3s, Kubernetes Services and DNS coexist with Fabric Pod networking, NetworkPolicy is enforced through Fabric security groups, and a real Neutron ML2 mechanism driver drives Fabric VPC/subnet/port lifecycle.

## Included since v0.6.0

- **Node-independent CNI**: `fabric-cni` resolves the Fabric node from `KUBERNETES_NODE_NAME` or the host hostname using registered node hostnames; the unified `fabric-nad.yaml` has no `node` field.
- **Neutron-compatible API shim**: `/v2.0/networks`, `/v2.0/subnets`, and `/v2.0/ports` map directly to Fabric VPC/subnet/port resources.
- **Primary CNI on k3s**: k3s with `--flannel-backend=none` and `fabric-cni` as the only CNI; Pods receive Fabric IPs and reach Pods in another cluster over Fabric EVPN.
- **Service CIDR and DNS coexistence**: persistent KVM host TAP addressing (`host_ip`, `host_routes`), a host-TAP MASQUERADE rule for pod-to-service return traffic, and kube-proxy `--cluster-cidr` aligned with the Fabric Pod CIDR; CoreDNS resolves `kubernetes.default.svc.cluster.local` through ClusterIP `10.43.0.10:53`.
- **NetworkPolicy enforcement**: `scripts/netpol_to_fabric_sg.py` translates policy rules, `PUT /v1/ports/{id}` (`fabricctl port update`) updates security groups on live ports, and `scripts/netpol_controller.py` maps Kubernetes Pod IPs to Fabric ports and applies per-port security groups.
- **Real Neutron ML2 driver**: `neutron/arca_ml2.py` subclasses `neutron_lib.plugins.ml2.api.MechanismDriver`, implements port binding, and maps network/subnet/port post-commit events to the Fabric API. Verified loaded into `neutron-server` 26.0.3 with example configs in `deploy/neutron/`.
- **Ownership documentation**: IPAM and security-group ownership for standalone Fabric, Multus, primary-CNI k3s, and Neutron configurations is recorded in `docs/lab.md`.

## Verified in the lab

- EVPN Type 2/3 across three compute nodes, route withdrawal/recovery, and MAC move.
- arca-router external NAT44 gateway, automated router configuration, Floating IP create/delete.
- VPC peering connectivity and non-transitivity.
- Terraform apply / no-diff plan / destroy.
- CNI ADD/DEL/CHECK, rollback, IP reuse, node-independent NAD.
- Primary-CNI k3s Pod-to-Pod connectivity across clusters over Fabric EVPN.
- Primary-CNI Service ClusterIP DNS resolution through CoreDNS.
- Live NetworkPolicy test: default-deny Ingress blocked Pod-to-Pod ping; allowing `ipBlock 10.40.0.0/16` restored it (2/2 replies).
- Real Neutron ML2 lifecycle: Neutron network/subnet/port create produced Fabric VPC/subnet/port with matching UUID/IP/MAC and port binding `vif_type=other` (`bound_drivers={"0":"arca"}`).
- QEMU VM booted on a Neutron-created vhost port (`neutron-vm-port`, `10.61.0.84`), printed `VM_READY`, and reached the Fabric gateway (`PING_OK`).
- Neutron port/subnet/network delete removed Fabric ports/subnets/VPCs and the vhost socket; Neutron network list returned to empty.

## Known limitations and follow-ups

- Primary-CNI Service support requires kube-proxy and a Fabric host service-gateway port (`host_ip`/`host_routes`). In the lab the VPP VRF route for the Service CIDR to that host TAP was configured manually; automating Service CIDR route installation is a follow-up.
- `scripts/netpol_controller.py` translates `ipBlock`, TCP/UDP, and numeric ports, and resolves pod/namespace selectors to Pod `/32`s. SCTP, named ports, and `ipBlock.except` are skipped with warnings rather than silently widened.
- `neutron/arca_ml2.py` maps network/subnet/port lifecycle and port binding but does not translate the Neutron security-group API in v0.7; Fabric security groups remain authoritative (`enable_security_group = False` in the lab config).
- EVPN VXLAN dataplane is hub-and-spoke rather than full-mesh because VPP 26.10 CLI split-horizon groups were not effective.
- The arca-router gateway supports one gateway per router; the Linux LCP address may need manual resynchronization after a delete/recreate cycle.
- Multi-region, IPv6, and full BUM tuning are out of scope for v0.7.0.
