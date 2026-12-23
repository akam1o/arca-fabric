# Two-node lab verification (v0.1 and v0.2)

English | [日本語](lab.ja.md)

Verified on 2026-12-23 with two Debian 13 VMs and FD.io VPP 26.10. The v0.1 section is preserved below; the v0.2 additions follow it.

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

## Notes

- The VXLAN tunnel MTU and tenant TAP MTU are set to 1450 so that a 1500-byte outer packet fits the underlay.
- The KVM binding check verifies TAP creation and cleanup. Booting a QEMU guest is not part of the automated test yet; the guest must use the port MAC and MTU 1450.
- FRR is installed but unused; dynamic EVPN is the v0.4 milestone.
- v0.2 uses a node-specific gateway MAC with the same gateway IP per subnet. An anycast gateway MAC caused VPP L2 MAC-move drops when routed packets crossed the L2 VXLAN between nodes; anycast MAC is deferred to a later L3 design.
- Updating a security group rebuilds managed VPP objects on the node and clears ACL sessions, but keeps existing `netns` namespaces so tenant processes (such as the test HTTP server) survive the update.
