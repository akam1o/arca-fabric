# Two-node v0.1 lab verification

English | [日本語](lab.ja.md)

Verified on 2026-12-23 with two Debian 13 VMs and FD.io VPP 26.10.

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

## Notes

- The VXLAN tunnel MTU and tenant TAP MTU are set to 1450 so that a 1500-byte outer packet fits the underlay.
- The KVM binding check verifies TAP creation and cleanup. Booting a QEMU guest is not part of the automated test yet; the guest must use the port MAC and MTU 1450.
- FRR is installed but unused in v0.1; dynamic EVPN is the v0.4 milestone.
