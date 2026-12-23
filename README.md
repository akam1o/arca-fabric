# arca-fabric

English | [日本語](README.ja.md)

arca-fabric is a self-hosted VPC control plane and VPP data plane for KVM virtual machines and Kubernetes Pods. The long-term goal is a common resource model for VPCs, subnets, ports, routing, security groups, and external connectivity across VM and container workloads.

See [ROADMAP.md](ROADMAP.md) for the full plan.

## Current status: v0.2 lab

The repository implements the first two milestones from the roadmap:

- Controller with a versioned JSON state store, IPAM, VNI and VRF allocation, and HTTP API.
- Agent that reconciles node-local desired state into FD.io VPP.
- Static VXLAN tunnels between compute nodes, with one bridge domain and VNI per subnet.
- Distributed routing: each compute node has a VPC VRF and a gateway BVI per active subnet, so VMs and Pods can reach other subnets without an external router.
- Stateful security groups implemented with VPP ACL `permit+reflect` rules on each port TAP.
- Per-subnet route tables with `local` and `blackhole` routes.
- Overlapping IPv4 CIDRs across different VPCs, isolated by VNI/bridge domain and VPC VRF.
- A shared `Port` model with `netns` (lab endpoint) and `kvm` (host TAP for QEMU) bindings.
- `fabricctl` CLI and systemd units.
- Verified on two Debian 13 VMs with VPP 26.10: v0.1 connectivity/isolation/recovery plus cross-subnet routing, stateful allow/deny/return traffic, security-group updates, route-table blackholes, and VRF isolation. See [docs/lab.md](docs/lab.md).

FRR and BGP EVPN are not used by the agent yet. Floating IPs, external gateways, peering, and Kubernetes CNI are next on the roadmap.

## Architecture

```text
  fabricctl / HTTP API
           │
  ┌────────┴─────────┐
  │ fabric-controller│  desired state, IPAM, VNI allocation, revision
  └────────┬─────────┘
           │ HTTP (poll)
     ┌─────┴─────┐
     │           │
  agent n1    agent n2
     │           │
  VPP n1 ═══ static VXLAN ═══ VPP n2
     │           │
  tenant TAPs / netns or KVM TAPs
```

- Each VPC gets a VPP VRF table. Each subnet gets a unique VNI, a VPP bridge domain, and a loopback BVI used as the distributed gateway.
- A compute node with any port in a VPC creates the VPC VRF and a gateway BVI for every active subnet in that VPC. VXLAN tunnels connect all nodes that participate in the VPC.
- Ports are created as VPP TAP interfaces. `netns` ports are configured inside a dedicated network namespace; `kvm` ports are left in the host namespace for QEMU.
- Security groups are compiled to stateful VPP ACLs: egress rules on the TAP input, ingress rules on the TAP output. Unmatched traffic is denied when a port has a security group.
- Route tables are per subnet. `blackhole` routes are compiled to deny rules on the TAP input, before any permit rule. `local` routes represent the VPC CIDR.
- The agent owns VPP objects in reserved ranges: TAP IDs from 1000, VRF tables from 1000, bridge domains/VNIs and gateway loopbacks from 10000, and netns names prefixed with `fabric-`.

## Build and test

Requires Go 1.24 or newer.

```bash
make test
make build
```

Binaries are written to `bin/`: `fabric-controller`, `fabric-agent`, and `fabricctl`.

## Deploy

Prerequisites on each compute node:

- Debian 13 x86_64
- FD.io VPP 26.10 with `tap`, `vxlan`, and `af_packet` plugins
- A dedicated underlay NIC not used by the host kernel (the lab uses `ens19` on an isolated L2 bridge)
- `iproute2`, `jq` (for the e2e script)

The host kernel keeps its management NIC. VPP owns the underlay NIC through an `af_packet` host interface and uses it for VXLAN.

Example installation on node1:

```bash
sudo install -m 0755 bin/fabric-controller bin/fabric-agent bin/fabricctl /usr/local/bin/
sudo useradd --system --home-dir /var/lib/arca-fabric --shell /usr/sbin/nologin arca-fabric
sudo mkdir -p /etc/arca-fabric
sudo tee /etc/arca-fabric/controller.env >/dev/null <<'EOF'
FABRIC_LISTEN=0.0.0.0:8080
FABRIC_STATE=/var/lib/arca-fabric/state.json
FABRIC_TOKEN=change-me
EOF
sudo tee /etc/arca-fabric/agent.env >/dev/null <<'EOF'
FABRIC_NODE=node1
FABRIC_CONTROLLER=http://192.168.1.37:8080
FABRIC_TOKEN=change-me
FABRIC_UNDERLAY_IF=ens19
FABRIC_POLL=1s
EOF
sudo install -m 0644 deploy/systemd/arca-fabric-controller.service /etc/systemd/system/
sudo install -m 0644 deploy/systemd/arca-fabric-agent.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now arca-fabric-controller arca-fabric-agent
```

On node2, install `fabric-agent`, create `agent.env` with `FABRIC_NODE=node2`, and enable `arca-fabric-agent`.

The agent must run as root (it configures VPP, TAP interfaces, and network namespaces). The controller runs as the unprivileged `arca-fabric` user.

## First VPC

```bash
export FABRIC_TOKEN=change-me
F="fabricctl --server http://127.0.0.1:8080"

$F node add node1 --ip 10.255.0.1 --prefix 30
$F node add node2 --ip 10.255.0.2 --prefix 30

$F tenant create t1
$F vpc create vpc-a --tenant t1 --cidr 10.0.0.0/16
$F subnet create sub-a --vpc vpc-a --cidr 10.0.1.0/24

# node1: a port in network namespace fabric-1000
$F port create vm-a1 --subnet sub-a --ip 10.0.1.10 --node node1 --type netns

# node2: a port in network namespace fabric-1001
$F port create vm-a2 --subnet sub-a --ip 10.0.1.11 --node node2 --type netns

sudo ip netns exec fabric-1000 ping -c 2 10.0.1.11
```

For a QEMU VM, create a port with `--type kvm`. The agent creates a host TAP named `fabric<TapID>` and bridges it into the port's VNI. Attach it with:

```bash
qemu-system-x86_64 ... \
  -netdev tap,id=net0,ifname=fabric1005,script=no,downscript=no \
  -device virtio-net-pci,netdev=net0,mac=02:00:00:00:03:ed
```

Use the port's MAC address for the guest NIC and set the guest MTU to 1450.

## Routing, security groups and route tables

```bash
export FABRIC_TOKEN=change-me
F="fabricctl --server http://127.0.0.1:8080"

# Two subnets in the same VPC are routed by the distributed gateways.
$F subnet create web --vpc vpc-a --cidr 10.0.1.0/24
$F subnet create db  --vpc vpc-a --cidr 10.0.2.0/24

# Stateful security group: allow inbound HTTP/ICMP, allow all egress.
$F security-group create web-sg --tenant t1 --vpc vpc-a \
  --ingress "icmp:0:0.0.0.0/0,tcp:80:0.0.0.0/0" \
  --egress "all:0:0.0.0.0/0"

$F port create vm-web --subnet web --node node1 --type netns --sg web-sg
$F port create vm-db  --subnet db  --node node2 --type netns

# Replace all ingress/egress rules of a security group.
$F security-group update web-sg --ingress "tcp:80:0.0.0.0/0" --egress "all:0:0.0.0.0/0"

# Route table with a blackhole, attached to one subnet.
$F route-table create rt-block --vpc vpc-a --blackhole 10.0.9.0/24
$F subnet create restricted --vpc vpc-a --cidr 10.0.3.0/24 --route-table rt-block
```

Rule syntax for the CLI is `protocol:port[-port]:cidr`, comma-separated. Protocols are `tcp`, `udp`, `icmp`, and `all`; `0` means all ports for TCP/UDP. Security-group updates replace the full rule set. A port with no security group allows all traffic, preserving v0.1 behavior.

## API

All endpoints except `/healthz` require `Authorization: Bearer <token>` when a token is configured.

| Method | Path | Purpose |
|---|---|---|
| GET | `/healthz` | Liveness |
| POST/GET | `/v1/nodes` | Register/list compute nodes |
| GET | `/v1/nodes/{node}/desired` | Node-local desired state |
| POST | `/v1/nodes/{node}/status` | Agent applied revision and status |
| POST/GET | `/v1/tenants` | Tenants |
| POST/GET, DELETE | `/v1/vpcs`, `/v1/vpcs/{id}` | VPCs |
| POST/GET, DELETE | `/v1/subnets`, `/v1/subnets/{id}` | Subnets and VNI allocation |
| POST/GET, DELETE | `/v1/ports`, `/v1/ports/{id}` | Ports, IPAM, security-group attachments |
| POST/GET, PUT, DELETE | `/v1/security-groups`, `/v1/security-groups/{id}` | Stateful security groups |
| POST/GET, PUT, DELETE | `/v1/route-tables`, `/v1/route-tables/{id}` | Per-subnet local/blackhole route tables |
| GET | `/v1/state` | Full controller state |

## E2E lab check

`scripts/e2e.sh` covers both milestones. Phase 1 creates two VPCs with overlapping CIDRs and checks same-subnet connectivity, isolation, MTU, deletion, recreation, and recovery after a VPP restart. Phase 2 checks cross-subnet routing, stateful security groups (allow, deny, return traffic, rule update), per-subnet blackhole route tables, and VRF isolation with identical CIDRs. It is safe to rerun because resource IDs include the process ID and are cleaned up on exit.

```bash
FABRIC_TOKEN=change-me PEER_SSH=debian@192.168.1.38 ./scripts/e2e.sh
```

## Known limitations (v0.2)

- IPv4 only; no external gateway, floating IP, VPC peering, or Kubernetes CNI yet.
- Static VXLAN full-mesh per subnet; no FRR/BGP EVPN yet.
- The gateway IP is shared per subnet, but the gateway MAC is node-specific to avoid L2 VXLAN MAC-move drops. Anycast gateway MAC is future work.
- A desired-state change rebuilds managed VPP objects on that node and briefly interrupts traffic; existing `netns` namespaces are preserved so tenant processes survive policy updates.
- Route tables support `local` and `blackhole` targets only. Blackholes are enforced on port TAP input ACLs, not by a separate per-subnet VRF.
- Security-group updates clear existing VPP ACL sessions, so new connections use the new rules; existing connections may be interrupted.
- The controller stores state in a single JSON file; HA and a database are future work.
- KVM binding creates the host TAP, but the QEMU lifecycle is still managed manually.
- The management API has a single shared token, not per-tenant authorization.
