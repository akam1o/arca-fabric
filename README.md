# arca-fabric

English | [日本語](README.ja.md)

arca-fabric is a self-hosted VPC control plane and VPP data plane for KVM virtual machines and Kubernetes Pods. The long-term goal is a common resource model for VPCs, subnets, ports, routing, security groups, and external connectivity across VM and container workloads.

See [ROADMAP.md](ROADMAP.md) for the full plan.

## Current status: v1.2.0

See [v1.2.0 release notes](docs/release-v1.2.0.md) for pluggable DNS providers and known limitations, [v1.1.0 release notes](docs/release-v1.1.0.md) for multi-tenant operations and integrations, and [v1.0.0 release notes](docs/release-v1.0.0.md) for the operations foundation. The v1.2 plan is in the [v1.2 DNS provider roadmap](docs/roadmap-v1.2.md).

## Capabilities

`v1.2.0` is tagged. The repository implements all milestones through v1.2:

- BGP EVPN Type 3 (IMET) remote-VTEP discovery and Type 2 MAC advertisement using FRR on the compute nodes. When enabled, the agent stops creating static VXLAN tunnels, creates/removes VPP VXLAN tunnels from learned VTEPs, advertises local tenant MACs through the Linux dummy/bridge helper, and installs/removes remote MACs in the VPP L2 FIB from FRR state.
- `Gateway` resource attaching a VPC transit subnet to an `arca-router` inside interface; the agent installs the VPC VRF default route through the router.
- `fabric-router-agent` runs on the `arca-router` VM, reads `/v1/router/desired`, renders the full router configuration, and applies it through `arca` candidate validation and commit (`restore configuration` + `commit check` + `commit`). It also keeps the inside Linux LCP interface IPv4 address synchronized with the Fabric gateway after gateway delete/recreate cycles (`--lcp-resync`, enabled by default).
- VPC peering with bilateral approval (`pending` -> `active`), overlapping-CIDR rejection, explicit peering routes in the VPC main route table, and non-transitive forwarding across VPC VRFs.
- Floating IPs (1:1 static NAT) applied by `fabric-router-agent` as VPP NAT44 static mappings on the arca-router outside interface.
- Terraform provider `terraform-provider-arca` for VPCs, subnets, ports, security groups, route tables, peerings, floating IPs, and load balancers.
- Node-independent CNI: a single NetworkAttachmentDefinition without a `node` field; `fabric-cni` resolves the Fabric node from `KUBERNETES_NODE_NAME` or the hostname using the controller's registered node hostnames.
- Neutron-compatible API shim (`/v2.0/networks`, `/v2.0/subnets`, `/v2.0/ports`) translating network/subnet/port requests to Fabric VPC/subnet/port resources for an ML2 driver or integration tests.
- Primary CNI lab: k3s on node3 with `--flannel-backend=none` and `fabric-cni` as the only CNI. Pods receive Fabric IPs, reach Pods on other clusters over Fabric EVPN, resolve Kubernetes Services through CoreDNS via the Service ClusterIP, and enforce Kubernetes NetworkPolicy through Fabric security groups.
- KVM port bindings support persistent host TAP addressing (`host_ip` and `host_routes`), a host-TAP MASQUERADE rule for pod-to-service return traffic, and `vpp_routes` (CIDRs routed in the VPC VRF via the host TAP's `host_ip`, used to automate the Kubernetes Service CIDR route to a host service gateway).
- Primary CNI lab verified Service ClusterIP DNS resolution (`kubernetes.default.svc.cluster.local` -> `10.43.0.1`) via CoreDNS at `10.43.0.10`.
- `neutron/arca_ml2.py`: Neutron ML2 mechanism driver mapping network/subnet/port post-commit events to the Fabric Neutron-compatible API, including port binding. Verified loaded into a real `neutron-server` 26.0.3: Neutron network/subnet/port create/delete drove Fabric VPC/subnet/port lifecycle, and a QEMU VM booted on a Neutron-created vhost port reached the Fabric gateway. Example standalone configs are in `deploy/neutron/`.
- `scripts/netpol_to_fabric_sg.py`: translates Kubernetes NetworkPolicy ipBlock/protocol/port rules into Fabric security-group rules, including SCTP, named ports (via `--named-port`), and `ipBlock.except` expansion into multiple CIDRs; unresolved selector peers are reported instead of being widened silently.
- Port security-group updates (`PUT /v1/ports/{id}`, `fabricctl port update <id> --sg ...`) allow a NetworkPolicy controller to change rules on live ports.
- `scripts/netpol_controller.py`: polls Kubernetes NetworkPolicies and Pods via kubectl, maps Pod IPs to Fabric ports, translates selected policies (including pod/namespace selectors resolved to pod `/32`s, SCTP, named ports resolved from Pod container ports, and `ipBlock.except`) into per-port Fabric security groups, and updates live ports. Verified live on the primary-CNI k3s cluster: default-deny Ingress blocked Pod-to-Pod ping, and allowing `ipBlock 10.40.0.0/16` restored it.
- IPAM and security-group ownership for standalone Fabric, Multus, primary-CNI k3s, and Neutron configurations is documented in [docs/lab.md](docs/lab.md).
- v1.0 operations foundations: append-only mutation audit log (`GET /v1/audit`) with size-based rotation (`-audit-max-bytes`, `-audit-max-files`) and time-based retention (`-audit-retain`), Prometheus metrics (`GET /metrics`), and previous-revision state backup/recovery (`state.json.bak`).
- v1.0 lab scale/recovery harness: `scripts/scale-test.sh` and `scripts/upgrade-test.sh` with measured API latency, convergence, cross-tenant isolation, throughput, packet loss, and restart durations at up to 50 tenants / 250 VPCs+subnets / 120 ports in [docs/scale.md](docs/scale.md). Incremental agent reconciliation brought 120-port convergence to 2.558 s and agent restart loss to 0%.
- v1.0 controller warm standby: `fabric-controller --follow <primary-url> --failover-timeout <duration>` mirrors primary state and promotes itself when the primary is unreachable; `--fence-command` runs an operator fencing step before promotion (promotion is aborted if fencing fails). Verified failover, fencing, and mutation on the promoted standby.
- v1.0 etcd leader election: `--etcd-endpoints` campaigns controllers in a three-member etcd cluster; only the elected leader serves the API, reloads state on leadership, and steps down when the lease is lost.
- v1.0 automatic VIP failover: `deploy/keepalived/` configs track local controller `/healthz` and move a shared VIP to the healthy leader; verified VIP failover in 3.3-4.6 s with agents pointing only at the VIP. Parameterized templates, `scripts/install-ha-node.sh`, and `deploy/systemd/arca-fabric-controller-ha.service` package the etcd+keepalived+controller setup.
- Incremental agent reconciliation: existing TAPs, loopbacks, bridge domains, VRFs, and static tunnels are preserved across reconciles; only stale objects are removed and changed routes are diffed, avoiding redundant VPP CLI calls on existing objects. Verified 120-port convergence 2.558 s, zero-loss agent restart, and an 80-extra-TAP high-fanout run without VPP crashes.
- v1.0 PostgreSQL state backend: `--database <dsn>` stores the state JSONB in PostgreSQL with a previous-revision backup row, `--import-state` migrates file state, and startup recovers a corrupt main row from the backup. Verified persistence across leader failover and SQL corruption recovery.
- Client failover: `fabric-agent`, `fabric-router-agent`, and `fabric-cni` accept comma-separated controller URLs and switch to the next endpoint on failure; verified live agent failover to a promoted standby and automatic switch-back.
- Verified `arca-router` 1.7.0 NAT44 external gateway: a Fabric Pod reaches an outside endpoint through the router with source translation to the configured pool address. Gateway delete/recreate through the controller updates the router configuration automatically.

- Controller with a versioned JSON state store, IPAM, VNI and VRF allocation, and HTTP API.
- Agent that reconciles node-local desired state into FD.io VPP.
- VXLAN tunnels between compute nodes (static or EVPN-discovered), with one bridge domain and VNI per subnet.
- Distributed routing: each compute node has a VPC VRF and a gateway BVI per active subnet, so VMs and Pods can reach other subnets without an external router.
- Stateful security groups implemented with VPP ACL `permit+reflect` rules on each port TAP.
- Per-subnet route tables with `local` and `blackhole` routes.
- Overlapping IPv4 CIDRs across different VPCs, isolated by VNI/bridge domain and VPC VRF.
- A shared `Port` model with `netns` (lab endpoint and CNI Pod namespace), `kvm` (host TAP), and `vhost` (QEMU vhost-user) bindings.
- `fabric-cni` CNI plugin for Multus secondary networks, with ADD/DEL/CHECK, idempotent deletion, and rollback on failure.
- `fabricctl` CLI and systemd units.
- Verified on two Debian 13 VMs with VPP 26.10: v0.1 connectivity/isolation/recovery, v0.2 cross-subnet routing/security groups/route tables/VRF isolation, and v0.3 k3s + Multus Pod networking plus a KVM vhost-user VM in the same VPC. See [docs/lab.md](docs/lab.md).

From v0.4 the Fabric dataplane uses FRR BGP EVPN for remote VTEP/MAC discovery, and from v0.5 `arca-router` provides the external NAT44 gateway and Floating IPs.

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
- Ports are created as VPP TAP interfaces. `netns` ports are configured inside a dedicated network namespace; `kvm` ports are left in the host namespace; `vhost` ports are VPP vhost-user server sockets for QEMU.
- Security groups are compiled to stateful VPP ACLs: egress rules on the TAP input, ingress rules on the TAP output. Unmatched traffic is denied when a port has a security group.
- Route tables are per subnet. `blackhole` routes are compiled to deny rules on the TAP input, before any permit rule. `local` routes represent the VPC CIDR.
- The agent owns VPP objects in reserved ranges: TAP IDs from 1000, VRF tables from 1000, bridge domains/VNIs and gateway loopbacks from 10000, and netns names prefixed with `fabric-`.

## Build and test

Requires Go 1.24 or newer.

```bash
make test
make build
```

Binaries are written to `bin/`: `fabric-controller`, `fabric-agent`, `fabricctl`, and `fabric-cni`.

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

For a QEMU VM, create a port with `--type vhost`. The agent creates a VPP vhost-user server socket at `/run/vpp/fabric-vhost-<TapID>.sock` and bridges the interface into the port's VNI. Attach it with shared guest memory (required by VPP):

```bash
qemu-system-x86_64 -enable-kvm -cpu host -m 256M \
  -object memory-backend-memfd,id=mem,size=256M,share=on -numa node,memdev=mem \
  -chardev socket,id=char0,path=/run/vpp/fabric-vhost-1073.sock \
  -netdev vhost-user,chardev=char0,id=net0 \
  -device virtio-net-pci,netdev=net0,mac=02:00:00:00:04:31 ...
```

Use the port's MAC address for the guest NIC and set the guest MTU to 1450. The `--type kvm` binding creates a host TAP named `fabric<TapID>` for inspection, but QEMU cannot open a VPP-held TAP directly (`Device or resource busy`).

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

## Kubernetes CNI (Multus)

`fabric-cni` implements the CNI ADD/DEL/CHECK/VERSION commands. It creates a Port for each Pod attachment, bind-mounts the Pod netns to a named namespace alias under `/var/run/netns`, waits for the agent to apply the desired revision, and returns the interface/IP result. DEL is idempotent and frees the IP for reuse; a failed ADD rolls back the Port and alias.

Install the plugin where the container runtime looks for CNI binaries. On k3s:

```bash
sudo install -m 0755 bin/fabric-cni /var/lib/rancher/k3s/data/cni/fabric-cni
```

Register each node's hostname (`fabricctl node update node1 --hostname <hostname>`), then apply the unified `deploy/kubernetes/fabric-nad.yaml` (replace the token and subnet) and annotate Pods with `k8s.v1.cni.cncf.io/networks: fabric`. The CNI plugin resolves the node from Multus's `KUBERNETES_NODE_NAME` environment variable or the hostname. The older per-node examples `fabric-nad-node1.yaml`/`fabric-nad-node2.yaml` remain available. Multus must have the host `/run/netns` directory mounted so the plugin can create the named alias visible to the agent.

The CNI plugin is also tested directly without Kubernetes by `scripts/e2e-cni.sh`.

## BGP EVPN Type 3 discovery

Enable EVPN after registering a management IP on each node (used for BGP peering; the underlay IP remains the VTEP address):

```bash
F="fabricctl --server http://127.0.0.1:8080"
$F node update node1 --management-ip 192.168.1.37
$F node update node2 --management-ip 192.168.1.38
$F evpn enable --asn 65000
```

The agent creates a Linux dummy VXLAN helper per subnet VNI and configures FRR `bgpd` with `address-family l2vpn evpn` and `advertise-all-vni`. It polls `show evpn vni <vni> json` and `show evpn mac vni <vni> json`, reconciles VPP VXLAN tunnels to learned remote VTEPs, mirrors local port MACs into the Linux bridge dummy for Type 2 advertisement, and installs/removes remote Type 2 MACs in the VPP L2 FIB. When FRR stops on a node, its EVPN routes are withdrawn and the peer removes the corresponding VPP tunnels and remote MACs.

The BGP EVPN control plane is full-mesh. Because the VPP 26.10 CLI in the lab did not apply split-horizon groups to VXLAN tunnel ports, the VXLAN dataplane uses a hub-and-spoke topology (lexicographically first node as hub) to prevent BUM flooding loops across three nodes.

Disable with `fabricctl evpn disable`.

## External gateway with arca-router

A VPC can be attached to an external `arca-router` through a transit subnet:

```bash
F="fabricctl --server http://127.0.0.1:8080"
$F subnet create transit --vpc vpc-a --cidr 10.40.255.0/29
$F port create p-transit --subnet transit --ip 10.40.255.3 --node node1 --type kvm
$F gateway create gw1 --vpc vpc-a --transit-subnet transit --router-ip 10.40.255.2
```

The router inside interface uses `10.40.255.2/29`; the Fabric gateway BVI uses `10.40.255.1/29`. The Fabric agent installs two half-routes (`0.0.0.0/1` and `128.0.0.0/1`) in the VPC VRF via `10.40.255.2` on `loop<VNI>`. The `p-transit` host TAP is attached to `br-fabric-ext` through the port's `bridge` binding field (`--bridge br-fabric-ext`).

On the `arca-router` side, configure the inside/outside interfaces, static route to the VPC CIDR, and NAT44, for example:

```text
set interfaces ge-0/0/0 unit 0 family inet address 10.40.255.2/29
set interfaces ge-0/0/1 unit 0 family inet address 10.99.0.2/24
set routing-options static route 0.0.0.0/0 next-hop 10.99.0.1
set routing-options static route 10.40.0.0/16 next-hop 10.40.255.1
set forwarding-options nat44 inside-interface ge-0/0/0
set forwarding-options nat44 outside-interface ge-0/0/1
set forwarding-options nat44 pool-address 10.99.0.100
```

Install and run `fabric-router-agent` on the arca-router VM (systemd unit in `deploy/systemd/`):

```bash
sudo install -m 0755 bin/fabric-router-agent /usr/local/bin/
sudo tee /etc/arca-fabric/router-agent.env >/dev/null <<'EOF'
FABRIC_CONTROLLER=http://192.168.1.37:8080
FABRIC_TOKEN=change-me
FABRIC_OUTSIDE_ADDRESS=10.99.0.2/24
FABRIC_OUTSIDE_GATEWAY=10.99.0.1
FABRIC_NAT_POOL=10.99.0.100
FABRIC_POLL=2s
EOF
sudo install -m 0644 deploy/systemd/arca-fabric-router-agent.service /etc/systemd/system/
sudo systemctl daemon-reload && sudo systemctl enable --now arca-fabric-router-agent
```

See [docs/lab.md](docs/lab.md) for the verified lab topology and results.

## Floating IPs

```bash
F="fabricctl --server http://127.0.0.1:8080"
$F floating-ip create fip1 --external-ip 10.99.0.101 --port <port-id>
$F floating-ip list
$F floating-ip delete fip1
```

`fabric-router-agent` installs VPP NAT44 static mappings (`tcp`, `udp`, `icmp`) for each floating IP and removes them when the resource is deleted. The external address must be reachable through the arca-router outside interface.

## VPC peering

```bash
F="fabricctl --server http://127.0.0.1:8080"
$F peering create p1 --requester vpc-a --accepter vpc-b
$F peering accept p1

# Explicit routes are required in each VPC's main route table.
$F route-table update rt-vpc-a --route 10.0.0.0/16=local --route 10.41.0.0/16=peering:p1
$F route-table update rt-vpc-b --route 10.41.0.0/16=local --route 10.0.0.0/16=peering:p1
```

Overlapping VPC CIDRs are rejected. Routes are installed in each VPC VRF via the peer VPC's gateway BVI (`next-hop-table`). Only explicitly routed peer VPCs are reachable, so peering is non-transitive (A–B and B–C does not make A–C reachable).

## Terraform provider

The provider lives in `terraform-provider-arca/` as a separate Go module:

```bash
cd terraform-provider-arca
go build -o terraform-provider-arca .
```

Example configuration:

```hcl
terraform {
  required_providers {
    arca = { source = "akam1o/arca" }
  }
}

provider "arca" {
  controller = "http://127.0.0.1:8080"
  token      = "change-me"
}

resource "arca_vpc" "app" {
  name      = "vpc-a"
  tenant_id = "t1"
  cidr      = "10.40.0.0/16"
}

resource "arca_subnet" "web" {
  name   = "sub-a"
  vpc_id = arca_vpc.app.name
  cidr   = "10.40.1.0/24"
}

resource "arca_port" "vm" {
  name      = "vm-a1"
  subnet_id = arca_subnet.web.name
  node      = "node1"
  type      = "netns"
}
```

Resources: `arca_vpc`, `arca_subnet`, `arca_port`, `arca_security_group`, `arca_route_table`, `arca_peering`, `arca_floating_ip`, `arca_load_balancer`. Terraform's reserved `id` attribute is represented by the resource argument `name`.

## Neutron-compatible API

The controller exposes a small Neutron v2.0-compatible surface:

- `GET/POST /v2.0/networks`, `GET/DELETE /v2.0/networks/{id}` (Fabric VPC; `cidr` is required as a Fabric extension)
- `GET/POST /v2.0/subnets`, `GET/DELETE /v2.0/subnets/{id}` (Fabric subnet)
- `GET/POST /v2.0/ports`, `GET/DELETE /v2.0/ports/{id}` (Fabric port; `binding:host_id` is the Fabric node and `binding:profile` accepts `type`/`netns`/`ifname`/`bridge`)

The Fabric Neutron ML2 mechanism driver (`neutron/arca_ml2.py`) targets these endpoints and is verified in a real `neutron-server` 26.0.3 lab; see [docs/lab.md](docs/lab.md).

## API

All endpoints except `/healthz` and `/metrics` require `Authorization: Bearer <token>`. The `--token` (or `FABRIC_TOKEN`) value is a bootstrap admin credential; stored credentials have roles `admin`, `tenant` (scoped to one tenant), or `agent` (scoped to one node for desired state/status and CNI port operations). Tokens are stored as SHA-256 hashes and returned only on creation or rotation. Pass `--disable-shared-token` to the controller once admin credentials exist to reject the bootstrap token.

```bash
# Bootstrap an admin credential with the shared token, then create a tenant credential
fabricctl credential create admin1 --role admin
fabricctl credential create cred-a --role tenant --tenant t1
fabricctl credential rotate cred-a
fabricctl credential delete cred-a
```

Tenant credentials only see and mutate their own tenant's VPCs, subnets, ports, security groups, route tables, gateways, floating IPs, and peerings. Audit entries record the acting credential, role, tenant, and `X-Request-ID`.

### Private DNS integration (`arca-dns`)

VPCs may set `dns_zone`, `dns_reverse_zone`, and `dns_provider`; ports may set `dns_name`. When the controller is started with `--dns-config <providers.json>` (or the v1.1 shorthand `--dns-url <arca-dns URL>`), it reconciles an outbox of A/PTR records to `arca-dns` or optional Route 53 / Cloudflare / Google Cloud DNS providers, triggered by mutations and periodically (`--dns-interval`, `--dns-ttl`). Fabric-created zones are removed when the VPC is deleted; pre-existing zones are preserved and only Fabric-managed records are removed. Provider outages leave records `pending` without rolling back ports or forwarding, and `GET /v1/dns/status` / `fabricctl dns status` expose provider-aware state. See [docs/dns-providers.md](docs/dns-providers.md) for provider configuration, capabilities, and limitations.

```bash
fabricctl vpc create vpc-a --tenant t1 --cidr 10.40.0.0/16 \
  --dns-zone vpc-a.internal. --dns-reverse-zone 1.40.10.in-addr.arpa.
fabricctl port create web --subnet sub-a --ip 10.40.1.10 --node node1 --dns-name web
fabricctl dns status
```

### In-VPC load balancer integration (`arca-lb`)

Load balancers allocate a VIP from a Fabric subnet through IPAM and map listeners/backends to arca-lb Controller v2 `VirtualIP` objects over its mTLS REST API. Backends reference Fabric ports; deleting a port removes it from the load balancer, and recreating a port with the same IP does not inherit the old backend identity. When the controller is started with `--lb-url https://<arca-lb-rest>:9444` (plus `--lb-tls-ca`/`--lb-tls-cert`/`--lb-tls-key`), it reconciles on mutations and periodically (`--lb-interval`). Outages leave VirtualIPs `pending` without rolling back Fabric ports, and health/readiness from arca-lb is surfaced through `GET /v1/lb/status` and Prometheus metrics.

```bash
fabricctl lb create web --vpc vpc-a --subnet sub-a \
  --listener 80/TCP --backend web-1:1 --backend web-2:1 \
  --hc-type tcp --hc-port 8080
fabricctl lb list
fabricctl lb status
```

For HTTPS/mTLS, start the controller with `--tls-cert`, `--tls-key`, and optionally `--tls-client-ca` to require client certificates. Clients accept `--tls-ca`, `--tls-cert`, `--tls-key` (or `FABRIC_TLS_CA`/`FABRIC_TLS_CERT`/`FABRIC_TLS_KEY`; `fabric-cni` also accepts `tlsCA`/`tlsCert`/`tlsKey` in its config). The controller `--follow` client accepts `--tls-ca`, `--tls-client-cert`, `--tls-client-key`.

| Method | Path | Purpose |
|---|---|---|
| GET | `/healthz` | Liveness |
| GET | `/metrics` | Prometheus metrics (unauthenticated) |
| GET | `/v1/audit` | Recent mutation audit entries (`?limit=N`, admin only) |
| POST/GET | `/v1/credentials` | Create/list API credentials (admin only) |
| POST, DELETE | `/v1/credentials/{id}/rotate`, `/v1/credentials/{id}` | Rotate/revoke credentials (admin only) |
| GET | `/v1/dns/status` | Private DNS outbox/zone convergence status (admin only) |
| POST/GET | `/v1/load-balancers` | Create/list in-VPC load balancers |
| GET/PUT/DELETE | `/v1/load-balancers/{id}` | Get/update/delete a load balancer |
| GET | `/v1/lb/status` | arca-lb VirtualIP convergence/health status (admin only) |
| POST/GET | `/v1/nodes` | Register/list compute nodes |
| GET | `/v1/nodes/{node}/desired` | Node-local desired state |
| POST | `/v1/nodes/{node}/status` | Agent applied revision and status |
| POST/GET | `/v1/tenants` | Tenants |
| POST/GET, DELETE | `/v1/vpcs`, `/v1/vpcs/{id}` | VPCs |
| POST/GET, DELETE | `/v1/subnets`, `/v1/subnets/{id}` | Subnets and VNI allocation |
| POST/GET, DELETE | `/v1/ports`, `/v1/ports/{id}` | Ports, IPAM, security-group attachments |
| GET | `/v1/nodes/{node}`, `/v1/subnets/{id}`, `/v1/ports/{id}` | Single-resource reads used by the CNI plugin |
| POST/GET, PUT, DELETE | `/v1/security-groups`, `/v1/security-groups/{id}` | Stateful security groups |
| POST/GET, PUT, DELETE | `/v1/route-tables`, `/v1/route-tables/{id}` | Per-subnet local/blackhole route tables |
| POST/GET, DELETE | `/v1/gateways`, `/v1/gateways/{id}` | VPC attachment to an external arca-router |
| GET/PUT | `/v1/evpn` | Enable/disable BGP EVPN Type 2/3 |
| POST/GET, DELETE | `/v1/floating-ips`, `/v1/floating-ips/{id}` | Floating IPs (1:1 static NAT) |
| POST/GET, DELETE | `/v1/peerings`, `/v1/peerings/{id}`, `POST /v1/peerings/{id}/accept` | VPC peering with approval |
| GET | `/v1/state` | Full controller state |

## E2E lab check

`scripts/e2e.sh` covers both milestones. Phase 1 creates two VPCs with overlapping CIDRs and checks same-subnet connectivity, isolation, MTU, deletion, recreation, and recovery after a VPP restart. Phase 2 checks cross-subnet routing, stateful security groups (allow, deny, return traffic, rule update), per-subnet blackhole route tables, and VRF isolation with identical CIDRs. It is safe to rerun because resource IDs include the process ID and are cleaned up on exit.

```bash
FABRIC_TOKEN=change-me PEER_SSH=debian@192.168.1.38 ./scripts/e2e.sh
```

## Known limitations (v0.3)

- IPv4 only; no floating IP or VPC peering yet.
- External gateway is a first slice: the Fabric controller installs the VPC default route and reserves the router transit IP, but `arca-router` configuration and the L2 handoff bridge are still applied manually in the lab.
- EVPN Type 2/3 is verified on three compute nodes, including route withdrawal, recovery, and MAC move redirection. The VXLAN dataplane is hub-and-spoke rather than full-mesh because VPP 26.10 CLI split-horizon groups were not effective; full-mesh/BUM tuning and duplicate-MAC suppression remain future work. `arca-router` is used for the external gateway, not yet as an EVPN route server.
- CNI is a secondary network through Multus; Pods still need a primary CNI for cluster networking. Making Fabric the primary CNI and Neutron ML2 integration remain for v0.7.0.
- A single node-independent NetworkAttachmentDefinition is available; legacy node-specific NADs are still kept as examples.
- QEMU integration uses `vhost` (vhost-user) with shared guest memory; the legacy `kvm`/TAP binding cannot be attached directly to QEMU.
- The gateway IP is shared per subnet, but the gateway MAC is node-specific to avoid L2 VXLAN MAC-move drops. Anycast gateway MAC is future work.
- A desired-state change rebuilds managed VPP objects on that node and briefly interrupts traffic; existing `netns` namespaces are preserved so tenant processes survive policy updates.
- Route tables support `local` and `blackhole` targets only. Blackholes are enforced on port TAP input ACLs, not by a separate per-subnet VRF.
- Security-group updates clear existing VPP ACL sessions, so new connections use the new rules; existing connections may be interrupted.
- The controller stores state in a single JSON file with previous-revision `.bak` recovery; HA and a database are future work.
- KVM binding creates the host TAP, but the QEMU lifecycle is still managed manually.
- Management traffic uses bearer credentials over HTTP; mTLS between controller and agents/CNI is not yet implemented (planned for v1.1).
