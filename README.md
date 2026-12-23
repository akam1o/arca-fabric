# arca-fabric

English | [日本語](README.ja.md)

arca-fabric is a self-hosted VPC control plane and VPP data plane for KVM virtual machines and Kubernetes Pods. The long-term goal is a common resource model for VPCs, subnets, ports, routing, security groups, and external connectivity across VM and container workloads.

See [ROADMAP.md](ROADMAP.md) for the full plan.

## Current status: v0.1 lab MVP

The repository currently implements the first milestone from the roadmap:

- Controller with a versioned JSON state store, IPAM, VNI allocation, and HTTP API.
- Agent that reconciles node-local desired state into FD.io VPP.
- Static VXLAN tunnels between compute nodes, with one bridge domain and VNI per subnet.
- A shared `Port` model with `netns` (lab endpoint) and `kvm` (host TAP for QEMU) bindings.
- Overlapping IPv4 CIDRs across different VPCs, isolated by VNI/bridge domain.
- `fabricctl` CLI and systemd units.
- Verified on two Debian 13 VMs with VPP 26.10: cross-node connectivity, tenant isolation, MTU 1450, port deletion, and automatic recovery after a VPP restart. See [docs/lab.md](docs/lab.md).

FRR and BGP EVPN are not used by the v0.1 agent yet. Cross-subnet routing, security groups, floating IPs, peering, and Kubernetes CNI are next on the roadmap.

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

- Each subnet gets a unique VNI and a VPP bridge domain.
- A compute node creates VXLAN tunnels only to other nodes that have ports in the same subnet.
- Ports are created as VPP TAP interfaces. `netns` ports are configured inside a dedicated network namespace; `kvm` ports are left in the host namespace for QEMU.
- The agent owns VPP objects in reserved ranges: TAP IDs from 1000, bridge domains/VNIs from 10000, and netns names prefixed with `fabric-`.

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
| POST/GET, DELETE | `/v1/ports`, `/v1/ports/{id}` | Ports and IPAM |
| GET | `/v1/state` | Full controller state |

## E2E lab check

`scripts/e2e.sh` creates two VPCs with overlapping CIDRs, ports on two nodes, and checks connectivity, isolation, MTU, deletion, recreation, and recovery after a VPP restart. It is safe to rerun because resource IDs include the process ID and are cleaned up on exit.

```bash
FABRIC_TOKEN=change-me PEER_SSH=debian@192.168.1.38 ./scripts/e2e.sh
```

## Known limitations (v0.1)

- IPv4 only; no cross-subnet routing, route tables, or security groups yet.
- Static VXLAN full-mesh per subnet; no FRR/BGP EVPN yet.
- A desired-state change rebuilds all managed VPP objects on that node, which can briefly interrupt existing traffic.
- The controller stores state in a single JSON file; HA and a database are future work.
- KVM binding creates the host TAP, but the QEMU lifecycle is still managed manually.
- The management API has a single shared token, not per-tenant authorization.
