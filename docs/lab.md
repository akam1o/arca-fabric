# Two-node lab verification (v0.1, v0.2 and v0.3)

English | [日本語](lab.ja.md)

Verified on 2026-12-23 with two Debian 13 VMs and FD.io VPP 26.10. The v0.1 section is preserved below, followed by the v0.2 and v0.3 additions.

## Environment

| Item | node1 | node2 |
|---|---|---|
| Management IP | 192.168.1.37 | 192.168.1.38 |
| Hostname | debian13fabric01 | debian13fabric02 |
| OS | Debian 13 (trixie), kernel 6.12.121 | same |
| VPP | 26.10.0-50~gde40ce430 | same |
| Underlay NIC | `ens19` on an isolated Proxmox bridge | same |
| Underlay IP | 10.255.0.1/30 | 10.255.0.2/30 |

The management NIC stays with the Linux kernel. VPP creates a host interface for `ens19` and uses `10.255.0.0/30` for VXLAN.

## Topology

```text
VPC A (10.0.0.0/16), subnet 10.0.1.0/24, VNI 10000
  node1 fabric-1000  10.0.1.10  MAC 02:00:00:00:03:e8
  node2 fabric-1001  10.0.1.11  MAC 02:00:00:00:03:e9

VPC B (10.0.0.0/16), subnet 10.0.1.0/24, VNI 10001
  node1 fabric-1002  10.0.1.10  MAC 02:00:00:00:03:ea
  node2 fabric-1003  10.0.1.11  MAC 02:00:00:00:03:eb
  node2 fabric-1004  10.0.1.12  MAC 02:00:00:00:03:ec
```

Both VPCs use the same CIDR. Each subnet has its own VNI and bridge domain.

## Results

| Check | Result |
|---|---|
| A: `fabric-1000` ping `10.0.1.11` across nodes | 2/2 replies |
| B: `fabric-1002` ping `10.0.1.11` across nodes | 2/2 replies |
| A ping B-only address `10.0.1.12` | 0 replies (isolated) |
| B: `fabric-1002` ping `10.0.1.12` | 2/2 replies |
| ARP MAC observed by A for `10.0.1.11` | `02:00:00:00:03:e9` (A's peer, not B's) |
| ARP MAC observed by B for `10.0.1.11` | `02:00:00:00:03:eb` (B's peer) |
| DF ping, payload 1422 (IP packet 1450) | succeeds |
| DF ping, payload 1423 (IP packet 1451) | fails with `Message too long` |
| Delete port A2 | A cannot reach `10.0.1.11`; node2 namespace and VPP TAP removed |
| Recreate port A2 | A reaches the recreated port again |
| Restart VPP on node2 | agent detects missing objects and reapplies; A reaches node2 again |
| KVM port create/delete | host TAP `fabric1005` created in the host namespace and bridged to VNI 10000, then removed on delete |

Unit tests (`go test ./...`) cover IPAM, overlapping VPCs, VNI allocation, desired-state generation, store persistence, HTTP API status codes, and token authentication.

## Reproduce

On both nodes, install VPP 26.10, `fabric-controller`/`fabric-agent`, and the systemd units as described in [README.md](../README.md). Ensure `ens19` is an isolated L2 bridge with no host IP.

```bash
# node1
FABRIC_TOKEN=dev-token PEER_SSH=debian@192.168.1.38 ./scripts/e2e.sh
```

The script creates unique resources, runs all connectivity and recovery checks, and removes its ports, subnets, and VPCs on exit.

## v0.2 additions

The same `scripts/e2e.sh` now runs a second phase in addition to all v0.1 checks.

### Topology

```text
VPC C (10.30.0.0/16), VRF 1000
  subnet 10.30.1.0/24, VNI 10017, gateway 10.30.1.1
    node1 fabric-...-c1  10.30.1.10  security group: egress all, no ingress
  subnet 10.30.2.0/24, VNI 10018, gateway 10.30.2.1
    node2 fabric-...-c2  10.30.2.10  security group: ingress ICMP + TCP/8080, egress all
    node2 fabric-...-c4  10.30.2.11  no security group
  subnet 10.30.3.0/24, VNI 10019, route table rt-block (blackhole 10.30.2.0/24)
    node1 fabric-...-c3  10.30.3.10  security group: egress all, no ingress

VPC D (10.30.0.0/16), VRF 1001, same subnets/CIDRs as VPC C
  node1 fabric-...-d1  10.30.1.10
  node2 fabric-...-d2  10.30.2.10
```

### Results

| Check | Result |
|---|---|
| p-c1 (`10.30.1.10`) to p-c4 (`10.30.2.11`) across subnets and nodes | replies (distributed gateway routing) |
| p-c1 ping p-c2 (`10.30.2.10`) with ICMP ingress allowed | replies |
| p-c1 HTTP GET to p-c2 TCP/8080 | HTTP 200 |
| p-c2 initiating ping to p-c1 (no ingress rule on p-c1) | blocked |
| Return traffic for the allowed HTTP flow | succeeds through the stateful ACL session |
| Update sg-web ingress to TCP/8080 only | new ICMP ping fails; new HTTP GET still returns 200 |
| p-c1 (main route table) ping p-c4 | replies |
| p-c3 (rt-block blackhole for 10.30.2.0/24) ping p-c4 | blocked |
| VPC D: d1 ping d2 (`10.30.2.10`) | replies |
| VPC D: d1 ping VPC C-only `10.30.2.11` | blocked (VRF/VNI isolation) |

VPP state after phase 2: each node has VRF tables `1000` and `1001`, per-subnet gateway loopbacks, bidirectional VXLAN tunnels, and stateful ACLs on port TAPs. `scripts/e2e.sh` removes all created ports, subnets, route tables, security groups, VPCs, and tenants on exit.

## v0.3 additions: CNI, Multus and KVM vhost-user

### Software

| Component | Version |
|---|---|
| k3s | v1.37.4+k3s1 (server on node1, agent on node2) |
| Multus | rke2-multus chart, hardened-multus-cni v4.3.2 |
| CNI plugin | `fabric-cni` from this repository |
| QEMU | 10.0.13, KVM enabled, `vhost-user` NIC |
| Guest | Debian 6.12.121 kernel with a minimal busybox initramfs |

### Direct CNI checks

`scripts/e2e-cni.sh` runs without Kubernetes using two named namespaces as Pod stand-ins:

- ADD on node1 and node2, each returning `net1` and a unique IP from `10.50.1.0/24`
- cross-node ping between the two CNI endpoints
- CHECK succeeds while the port exists
- DEL succeeds twice; the next ADD reuses the released IP
- ADD with a missing subnet fails and leaves no port behind

### Kubernetes + Multus

- `fabric-cni` installed in `/var/lib/rancher/k3s/data/cni/fabric-cni` on both nodes.
- The Multus DaemonSet mounts the host `/run/netns` at `/var/run/netns` and `/run/netns` so the plugin can create a named namespace alias for the Pod sandbox; the alias is what the Fabric agent configures.
- Per-node NetworkAttachmentDefinitions `fabric-node1` and `fabric-node2` use the same Fabric subnet.
- Pod `fabric-pod-1` on node1 received `net1 10.40.1.4/24`; Pod `fabric-pod-2` on node2 received `net1 10.40.1.5/24`.
- `kubectl exec fabric-pod-1 -- ping 10.40.1.5` succeeded 3/3 across nodes.

### KVM VM in the same VPC

- A port with binding `type: vhost` was created for `10.40.1.50`.
- VPP created a vhost-user server socket at `/run/vpp/fabric-vhost-<tap_id>.sock`.
- QEMU attached with `-object memory-backend-memfd,id=mem,size=256M,share=on -numa node,memdev=mem` and `-netdev vhost-user,chardev=char0,id=net0`; shared guest memory is required for VPP to map the virtio rings.
- The guest configured `10.40.1.50/24` and default gateway `10.40.1.1`.
- Ping from `fabric-pod-1` (node1) to the VM: 3/3 replies.
- Ping from `fabric-pod-2` (node2) to the VM: 3/3 replies across the Fabric VXLAN.

### Notes for v0.3

- The old `kvm` binding creates a host TAP and is still useful for inspection, but QEMU cannot open the VPP-held TAP directly (`Device or resource busy`). Use `type: vhost` for real QEMU guests.
- Multus runs CNI plugins inside its own mount namespace, so the DaemonSet must mount the host netns directory; the repository documents this as a lab patch.
- `fabric-cni` waits for the controller's applied revision rather than running `ip` inside the Multus container, because the hardened Multus image has no iproute2.
- `arca-router` is still not part of the dataplane in v0.3; external gateway/NAT integration remains the v0.5 milestone.

## arca-router external gateway (early v0.5 slice)

### Topology

```text
Fabric VPC vc (10.40.0.0/16), VRF 1009
  Pod fabric-pod-2 net1 10.40.1.5/24 (node2)
  KVM VM vm-vhost      10.40.1.50/24 (node1, vhost-user)
  transit subnet       10.40.255.0/29, VNI 10034
    Fabric gateway     10.40.255.1/29 (BVI loop10034 on node1/node2)
    p-transit (kvm)    10.40.255.3   host TAP bridged via br-fabric-ext
    arca-router inside 10.40.255.2/29

arca-router VM (192.168.1.39, arca-router 1.7.0, VPP 26.10, FRR 10.3)
  ge-0/0/0 = inside  10.40.255.2/29  (vmbr111 -> node1 net2 -> br-fabric-ext)
  ge-0/0/1 = outside 10.99.0.2/24    (vmbr112, outside peer 10.99.0.1)
  static route 10.40.0.0/16 via 10.40.255.1
  static default via 10.99.0.1
  NAT44 inside ge-0/0/0, outside ge-0/0/1, pool 10.99.0.100
```

The router VM's default route on its management NIC (`eth0`) was removed for the lab so that the VPP/LCP default route through the outside interface is the active one. `arca-routerd` runs with the required VPP startup plugins (`linux_cp`, `linux_nl`, and LCP sync).

### Results

| Check | Result |
|---|---|
| `fabric-pod-2` ping `10.40.1.50` (KVM vhost-user VM) | 2/2 replies |
| `fabric-pod-2` ping `10.99.0.1` (outside peer) | 2/2 replies |
| `arca show nat44 sessions` | ICMP session `10.40.1.5 -> 10.99.0.100 -> 10.99.0.1` |
| Fabric VRF default route | `0.0.0.0/0 table 1009 via 10.40.255.2 loop10034` resolved |
| `p-transit` host TAP + `br-fabric-ext` + `vmbr111` + router `ens19` | L2 handoff between Fabric VXLAN transit VNI and router inside port |

### Notes

- The Fabric controller owns the gateway object, transit IP reservation, and VPC VRF default route. `fabric-router-agent` applies the `arca-router` inside interface, static VPC route, and NAT44 configuration through `arca` restore/commit; the Linux bridge handoff is attached automatically via the port's `bridge` binding field.
- The Fabric agent installs two half-routes (`0.0.0.0/1` and `128.0.0.0/1`) via the router IP on the transit subnet's gateway loopback. A literal `0.0.0.0/0` route in a non-default VPP VRF hit the VPP default drop path in this build; half-routes avoid it and keep the next hop in the VPC VRF.
- After a gateway delete/recreate, the router-agent commit removed and restored the inside interface/NAT44 configuration, and the Fabric agent reattached the transit host TAP to `br-fabric-ext` automatically; Pod access to `10.99.0.1` recovered.
- This uses `arca-router` for routing and NAT44. Replacing static VXLAN with FRR/BGP EVPN and using `arca-router` as an EVPN speaker remains the v0.4 milestone.

## BGP EVPN Type 3 discovery slice

- Nodes registered `management_ip` (`192.168.1.37` / `192.168.1.38`) for BGP peering; VTEP addresses remain the underlay IPs (`10.255.0.1` / `10.255.0.2`).
- `fabricctl evpn enable --asn 65000` made the agent create Linux helper devices (`fabric-underlay`, `fbr<VNI>`, `fvx<VNI>`, `fdm<VNI>`) and configure FRR `bgpd` with `address-family l2vpn evpn` and `advertise-all-vni`.
- FRR 10.3 established an iBGP EVPN session over the management network and showed remote VTEPs `10.255.0.2` on node1 and `10.255.0.1` on node2 for VNIs `10032` and `10034`.
- The Fabric agent created VPP VXLAN tunnels from `show evpn vni <vni> json` instead of static peers: node1 had `vni 10032` and `vni 10034` to `10.255.0.2`; node2 had both VNIs to `10.255.0.1`.
- Pod-to-Pod (`10.40.1.5` to `10.40.1.4`) and Pod-to-outside (`10.40.1.5` to `10.99.0.1` through the arca-router gateway) worked with EVPN-discovered tunnels.
- Stopping FRR on node2 withdrew its Type 3 routes; node1 removed both VPP tunnels and Pod-to-Pod failed. Starting FRR again restored both tunnels and connectivity within the poll interval.

Type 2 MAC advertisement is also verified: the agent mirrors local port MACs into `fdm<VNI>` as static FDB entries, FRR advertises Type 2 MAC/IP routes, and peers install remote MACs into the VPP L2 FIB as static entries on the VXLAN tunnel interface. Stopping FRR on node2 withdrew both Type 3 and Type 2 state; node1 removed tunnels and remote MACs, and restarting FRR restored both and Pod connectivity.

### Three-node EVPN test

A third compute node `node3` was added at `192.168.1.40` with underlay `10.255.0.3/24`; node1/node2 underlay prefixes were widened to `/24`. A port `p3` (`10.40.1.60`) on node3 joined subnet `sc`.

- All three nodes established iBGP EVPN sessions (2 peers each) and learned all three VTEPs.
- A full VXLAN mesh caused a BUM flooding loop (VPP `shg` CLI flag did not change the split-horizon group column). The agent now uses the first node as an EVPN hub and creates spoke-to-hub VXLAN tunnels only; BGP EVPN control plane remains full-mesh.
- Pod1 (`10.40.1.4`), Pod2 (`10.40.1.5`), and node3 `p3` (`10.40.1.60`) reached each other; Pod2 also reached outside `10.99.0.1` via the arca-router gateway.
- Stopping FRR on node2 removed node1's tunnels and remote MACs for node2 only; Pod1-to-`p3` continued to work, while Pod2 was unreachable. Restarting FRR restored node2 and Pod2-to-`p3` connectivity.
- MAC move: port `p-move` (`10.40.1.70`, MAC `02:00:00:00:00:70`) was created on node1, pinged from node3, deleted, and recreated on node2 with the same MAC/IP. FRR on node3 moved the MAC to remote VTEP `10.255.0.2` and ping from `p3` reached the new location.

## VPC peering slice

- Created VPC `vpeer` (`10.41.0.0/16`, VRF 1012) with subnet `speer` and port `ppeer` (`10.41.1.10`) on node1, and peering `p1` between `vc` and `vpeer` (`pending` -> `active`).
- Explicit routes were added to the main route tables: `rt-vc` route `10.41.0.0/16` target `peering:p1`, and `rt-vpeer` route `10.40.0.0/16` target `peering:p1`.
- The agent installed cross-VRF routes in VPC VRF 1009 (`via 10.41.1.1 next-hop-table 1012`) and VRF 1012 (`via 10.40.1.1 next-hop-table 1009`).
- `ppeer` reached Pod1 (`10.40.1.4`), Pod2 (`10.40.1.5`), and node3 `p3` (`10.40.1.60`).
- Non-transitivity: a third VPC `vthird` (`10.42.0.0/16`) was peered with `vpeer` (`p2`) and routes added only for `vpeer`<->`vthird`. `ppeer` reached `vthird` (`10.42.1.10`), while Pod1 in `vc` could not reach `vthird` because `rt-vc` has no route for `10.42.0.0/16`.

## Floating IP slice

- Created `fip1` mapping external `10.99.0.101` to Pod2's port `10.40.1.5`.
- `fabric-router-agent` installed VPP NAT44 static mappings (`tcp`, `udp`, `icmp`) on the arca-router.
- Outside host `10.99.0.1` pinged `10.99.0.101` successfully (2/2).
- Deleting `fip1` removed the static mapping and `10.99.0.101` became unreachable.

## Terraform provider slice

- Built `terraform-provider-arca` from `terraform-provider-arca/` and loaded it with Terraform 1.9.8 using `dev_overrides`.
- `terraform apply` created `arca_vpc` (`tf-vpc`, `10.43.0.0/16`), `arca_subnet` (`tf-sub`), `arca_port` (`tf-port` on node3), and `arca_security_group` (`tf-sg`).
- A second `terraform plan -detailed-exitcode` reported no changes (exit 0).
- `terraform destroy` removed all four resources; the controller no longer had the Terraform-created VPC/subnet/port/SG.

## Node-independent CNI slice

- Registered node hostnames (`debian13fabric01/02/03`) on nodes node1/node2/node3 via `fabricctl node update --hostname`.
- Added the unified `deploy/kubernetes/fabric-nad.yaml` without a `node` field.
- Direct CNI test with no `node` in the config and `KUBERNETES_NODE_NAME=debian13fabric01` resolved node1, allocated `10.40.1.6`, created `cni-54e031542878211c` on node1, and DEL removed the port and namespace alias.

## Neutron-compatible API slice

- `POST /v2.0/networks` created Fabric VPC `neutron-net` (`10.44.0.0/16`, VRF 1015, main route table `rt-neutron-net`).
- `POST /v2.0/subnets` created `neutron-sub` (`10.44.1.0/24`, VNI 10039, gateway `10.44.1.1`).
- `POST /v2.0/ports` with `binding:host_id=node3` and `binding:profile.type=netns` created `neutron-port` (`10.44.1.10`); GET returned `status=ACTIVE`.
- DELETE port/subnet/network returned 204 and removed the Fabric resources.

## Primary CNI lab slice

- Installed k3s on node3 with `--flannel-backend=none --disable-kube-proxy` and placed `10-fabric.conflist` in `/etc/cni/net.d` and `/var/lib/rancher/k3s/agent/etc/cni/net.d` (with the k3s CNI binaries in `/opt/cni/bin`).
- `local-path-provisioner` received Fabric IP `10.40.1.11`; a test Pod `primary-pod` received `10.40.1.12` and reached Pod2 (`10.40.1.5`, node2 cluster) over Fabric EVPN (2/2 replies).
- This verified primary CNI Pod networking; later slices below add Service CIDR/DNS, NetworkPolicy, and real Neutron ML2 integration.

## Neutron ML2 driver skeleton slice

- Added `neutron/arca_ml2.py` with `ArcaMechanismDriver` methods for network/subnet/port create/delete/update post-commit events.
- Exercised the driver directly with fake Neutron contexts against the live controller: created `ml2-net` (`10.45.0.0/16`), `ml2-sub` (`10.45.1.0/24`), and `ml2-port` (`10.45.1.10`, node3), verified the port via `/v2.0/ports/ml2-port`, then deleted all resources.

## Host service gateway slice

- Added KVM binding fields `host_ip` and `host_routes`; the agent applies them whenever it creates the host TAP, so the configuration survives reconciles.
- `p-svc` (`10.40.1.200`, node3, `type=kvm`, `host_ip=10.40.1.200/32`, `host_route=10.40.0.0/16=10.40.1.1`) gives the node3 host a Fabric path to Pods.
- With kube-proxy `--cluster-cidr=10.40.0.0/16`, Service DNAT to the API server works and CoreDNS becomes Ready.
- The agent also installs a host-TAP MASQUERADE rule for the pod/service subnet so conntrack can reverse UDP service DNAT replies.
- Primary CNI Pod query through ClusterIP `10.43.0.10:53` resolves `kubernetes.default.svc.cluster.local` to `10.43.0.1`. (BusyBox `nslookup` without the FQDN search suffix may not append the cluster search domain.)

## NetworkPolicy translation slice

- Added `scripts/netpol_to_fabric_sg.py` to translate Kubernetes NetworkPolicy ingress/egress rules into Fabric security-group rules.
- Verified with a sample policy: an `ipBlock` `10.0.0.0/16` TCP/8080 ingress rule was translated, while an unresolved `podSelector` egress peer was reported as a warning instead of being widened to `0.0.0.0/0`.
- Added `PUT /v1/ports/{id}` and `fabricctl port update <id> --sg ...` so a NetworkPolicy controller can update security groups on existing ports; the agent reconciles the ACLs on the next poll.
- Added `scripts/netpol_controller.py` and verified it live on the primary-CNI k3s cluster: a default-deny Ingress policy selecting `app=target` blocked ping from `primary-pod-2` to `primary-pod`; changing the policy to allow `ipBlock 10.40.0.0/16` and rerunning restored ping (2/2 replies).

## Real Neutron ML2 slice

- Installed `neutron-server` 26.0.3 on node1 with ML2 `mechanism_drivers = arca`, SQLite replaced by MariaDB for schema migrations, and standalone noauth policy; example configs are in `deploy/neutron/`.
- Registered the driver as a `neutron.ml2.mechanism_drivers` entry point (`arca = arca_ml2:ArcaMechanismDriver`). `ArcaMechanismDriver` subclasses `neutron_lib.plugins.ml2.api.MechanismDriver`, implements `bind_port` (`vif_type=other`, `connectivity=l2`), creates the Fabric VPC when the first subnet supplies a CIDR, and maps network/subnet/port create/delete events to `/v2.0/*`.
- Created Neutron network `neutron-e2e` and subnet `neutron-e2e-sub` (`10.60.0.0/24`): the driver created Fabric VPC `04f9e5df-66b0-418c-8166-2693f60625bb` (VRF 1018) and subnet `8ab3c759-b7f8-41eb-bc46-09e7954b98ab` (VNI 10042).
- Created Neutron port `neutron-e2e-port` with `binding:host_id=node3` and `binding:profile={"type":"kvm"}`: Neutron reported `binding:vif_type=other` with `bound_drivers={"0":"arca"}`, and Fabric created the same UUID/IP/MAC (`10.60.0.4`, `fa:16:3e:e1:1c:02`) on node3 as TAP 1109.
- Created Neutron network `neutron-vm-net`, subnet `10.61.0.0/24`, and vhost port `neutron-vm-port` (`10.61.0.84`, `fa:16:3e:c5:09:91`) on node1. Booted a QEMU guest with the Fabric vhost-user socket; the guest printed `VM_READY` and `PING_OK` to gateway `10.61.0.1`.
- Deleted the Neutron ports, subnets, and networks (all 204): Fabric ports, subnets, VPCs, and the vhost socket were removed, and the Neutron network list became empty.

## IPAM and security group ownership

| Configuration | IPAM owner | Security group / policy owner |
|---|---|---|
| Standalone Fabric (`fabricctl` / Terraform) | Fabric controller | Fabric security groups compiled to VPP ACLs |
| Multus secondary CNI (`fabric-cni`) | Fabric controller (subnet IPAM) | Fabric security groups; Kubernetes NetworkPolicy affects Pods only when `netpol_controller.py` syncs it to Fabric |
| Primary CNI k3s (`--flannel-backend=none`) | Fabric controller for Pod IPs; kube-proxy owns Service CIDR and ClusterIP/NodePort DNAT; CoreDNS owns cluster DNS | Fabric security groups; `netpol_controller.py` translates NetworkPolicy into per-port Fabric SGs |
| Neutron ML2 | Fabric controller for network/subnet/port IP allocation; Neutron DB keeps the API copy and the driver creates the Fabric VPC when the first subnet is created | Fabric security groups; `arca_ml2.py` does not translate Neutron security-group API calls in v0.7 (`enable_security_group = False` in the lab config) |

## v1.0 operations slice

- Added an append-only JSONL audit log (default `audit.log` next to the state file, `-audit` to override) and `GET /v1/audit?limit=N`. It records mutating API calls and error responses with timestamp, method, path, status, remote address, and duration; agent `/v1/nodes/{node}/status` heartbeats are excluded and bearer tokens are never written.
- Added unauthenticated Prometheus metrics at `GET /metrics`: state revision, resource counts by type, per-node applied revision/last-seen/in-sync, and HTTP request counts by method/status.
- State persistence now writes the previous valid state to `state.json.bak` before replacing the primary file and fsyncs the directory. `OpenStore` recovers from the backup when the primary file is missing or corrupt, restores the primary file, and sets `RecoveredFromBackup`.
- Verified live on node1: `/metrics` reported state revision, 3 nodes, 18 ports, and node sync state; creating/deleting a tenant appeared in `/v1/audit` and `audit.log` without node status heartbeats. A separate controller instance with a temp state recovered `t1` (revision 2) after corrupting `state.json`, logged the recovery warning, and rewrote a valid primary state.

## Notes

- The VXLAN tunnel MTU and tenant TAP MTU are set to 1450 so that a 1500-byte outer packet fits the underlay.
- The KVM binding check verifies TAP creation and cleanup. Booting a QEMU guest is not part of the automated test yet; the guest must use the port MAC and MTU 1450.
- FRR is installed but unused; dynamic EVPN is the v0.4 milestone.
- v0.2 uses a node-specific gateway MAC with the same gateway IP per subnet. An anycast gateway MAC caused VPP L2 MAC-move drops when routed packets crossed the L2 VXLAN between nodes; anycast MAC is deferred to a later L3 design.
- Updating a security group rebuilds managed VPP objects on the node and clears ACL sessions, but keeps existing `netns` namespaces so tenant processes (such as the test HTTP server) survive the update.
