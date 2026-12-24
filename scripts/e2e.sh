#!/usr/bin/env bash
# End-to-end lab check for arca-fabric v0.2.
#
# Run on node1 (the node with the controller). node2 is reached over SSH.
# Required on both nodes: VPP 26.10, arca-fabric agent running as root, jq,
# python3 (for the HTTP server used by the security-group check).
# The nodes "node1" and "node2" must already exist in the controller, or this
# script creates them with the default underlay addresses below.
set -euo pipefail

FABRIC_SERVER=${FABRIC_SERVER:-http://127.0.0.1:8080}
FABRIC_TOKEN=${FABRIC_TOKEN:-dev-token}
NODE1=${NODE1:-node1}
NODE2=${NODE2:-node2}
NODE1_UNDERLAY=${NODE1_UNDERLAY:-10.255.0.1}
NODE2_UNDERLAY=${NODE2_UNDERLAY:-10.255.0.2}
UNDERLAY_PREFIX=${UNDERLAY_PREFIX:-30}
PEER_SSH=${PEER_SSH:-debian@192.168.1.38}
RUN=${RUN:-$$}
SSH_OPTS=(-o BatchMode=yes -o StrictHostKeyChecking=accept-new)

export FABRIC_TOKEN
CTL=(fabricctl --server "$FABRIC_SERVER" --token "$FABRIC_TOKEN")
HTTP_UNIT="e2e-http-${RUN}"

# Phase 1: same-subnet, overlapping-CIDR isolation and VPP recovery.
NS_A1="fabric-e2e-${RUN}-a1"
NS_A2="fabric-e2e-${RUN}-a2"
NS_B1="fabric-e2e-${RUN}-b1"
NS_B2="fabric-e2e-${RUN}-b2"
NS_B3="fabric-e2e-${RUN}-b3"
TENANT1="t1-${RUN}"
VPC_A="vpc-a-${RUN}"
VPC_B="vpc-b-${RUN}"
SUB_A="sub-a-${RUN}"
SUB_B="sub-b-${RUN}"

# Phase 2: cross-subnet routing, security groups, route tables, VRF isolation.
TENANT2="t2-${RUN}"
VPC_C="vpc-c-${RUN}"
VPC_D="vpc-d-${RUN}"
SUB_C1="sub-c1-${RUN}"
SUB_C2="sub-c2-${RUN}"
SUB_C3="sub-c3-${RUN}"
SUB_D1="sub-d1-${RUN}"
SUB_D2="sub-d2-${RUN}"
RT_BLOCK="rt-block-${RUN}"
SG_CLIENT="sg-client-${RUN}"
SG_WEB="sg-web-${RUN}"
NS_C1="fabric-e2e-${RUN}-c1"
NS_C2="fabric-e2e-${RUN}-c2"
NS_C3="fabric-e2e-${RUN}-c3"
NS_C4="fabric-e2e-${RUN}-c4"
NS_D1="fabric-e2e-${RUN}-d1"
NS_D2="fabric-e2e-${RUN}-d2"

created_ports=()
created_sgs=()
created_rts=()
created_subnets=()
created_vpcs=()
created_tenants=()

cleanup() {
  set +e
  ssh "${SSH_OPTS[@]}" "$PEER_SSH" "sudo systemctl stop $HTTP_UNIT.service >/dev/null 2>&1; sudo systemctl reset-failed $HTTP_UNIT.service >/dev/null 2>&1" >/dev/null 2>&1
  for p in "${created_ports[@]}"; do
    "${CTL[@]}" port delete "$p" >/dev/null 2>&1
  done
  for s in "${created_subnets[@]}"; do
    "${CTL[@]}" subnet delete "$s" >/dev/null 2>&1
  done
  for rt in "${created_rts[@]}"; do
    "${CTL[@]}" route-table delete "$rt" >/dev/null 2>&1
  done
  for sg in "${created_sgs[@]}"; do
    "${CTL[@]}" security-group delete "$sg" >/dev/null 2>&1
  done
  for v in "${created_vpcs[@]}"; do
    "${CTL[@]}" vpc delete "$v" >/dev/null 2>&1
  done
  for t in "${created_tenants[@]}"; do
    "${CTL[@]}" tenant delete "$t" >/dev/null 2>&1
  done
}
trap cleanup EXIT

say() { printf '\n== %s\n' "$*"; }
fail() { echo "FAIL: $*" >&2; exit 1; }
port_create() {
  local id=$1; shift
  local out
  out=$("${CTL[@]}" port create "$id" "$@")
  created_ports+=("$id")
  printf '%s\n' "$out"
}
wait_ready() {
  local node=$1 rev
  rev=$("${CTL[@]}" state | jq -r .revision)
  for _ in $(seq 1 30); do
    if "${CTL[@]}" node list | jq -e --arg n "$node" --argjson r "$rev" '.[] | select(.name==$n and .message=="in sync" and .applied_revision >= $r)' >/dev/null; then
      return 0
    fi
    sleep 1
  done
  return 1
}
local_ping() {
  local ns=$1; shift
  sudo ip netns exec "$ns" ping "$@"
}
remote_ping() {
  local ns=$1; shift
  ssh "${SSH_OPTS[@]}" "$PEER_SSH" "sudo ip netns exec $ns ping $*"
}
local_curl() {
  local ns=$1 url=$2
  sudo ip netns exec "$ns" curl -s -m 3 -o /dev/null -w '%{http_code}' "$url"
}

"${CTL[@]}" node add "$NODE1" --ip "$NODE1_UNDERLAY" --prefix "$UNDERLAY_PREFIX" >/dev/null 2>&1 || true
"${CTL[@]}" node add "$NODE2" --ip "$NODE2_UNDERLAY" --prefix "$UNDERLAY_PREFIX" >/dev/null 2>&1 || true

# ---------------------------------------------------------------------------
say "phase 1: create overlapping VPCs and same-subnet ports"
"${CTL[@]}" tenant create "$TENANT1" >/dev/null; created_tenants+=("$TENANT1")
"${CTL[@]}" vpc create "$VPC_A" --tenant "$TENANT1" --cidr 10.0.0.0/16 >/dev/null; created_vpcs+=("$VPC_A")
"${CTL[@]}" vpc create "$VPC_B" --tenant "$TENANT1" --cidr 10.0.0.0/16 >/dev/null; created_vpcs+=("$VPC_B")
"${CTL[@]}" subnet create "$SUB_A" --vpc "$VPC_A" --cidr 10.0.1.0/24 >/dev/null; created_subnets+=("$SUB_A")
"${CTL[@]}" subnet create "$SUB_B" --vpc "$VPC_B" --cidr 10.0.1.0/24 >/dev/null; created_subnets+=("$SUB_B")

port_create "p-a1-${RUN}" --subnet "$SUB_A" --ip 10.0.1.10 --node "$NODE1" --type netns --netns "$NS_A1" >/tmp/e2e-a1.json
port_create "p-a2-${RUN}" --subnet "$SUB_A" --ip 10.0.1.11 --node "$NODE2" --type netns --netns "$NS_A2" >/tmp/e2e-a2.json
port_create "p-b1-${RUN}" --subnet "$SUB_B" --ip 10.0.1.10 --node "$NODE1" --type netns --netns "$NS_B1" >/dev/null
port_create "p-b2-${RUN}" --subnet "$SUB_B" --ip 10.0.1.11 --node "$NODE2" --type netns --netns "$NS_B2" >/dev/null
port_create "p-b3-${RUN}" --subnet "$SUB_B" --ip 10.0.1.12 --node "$NODE2" --type netns --netns "$NS_B3" >/dev/null

wait_ready "$NODE1" || fail "node1 did not converge (phase 1)"
wait_ready "$NODE2" || fail "node2 did not converge (phase 1)"

say "phase 1: same-subnet connectivity across nodes"
local_ping "$NS_A1" -c 2 -W 2 10.0.1.11 >/dev/null || fail "A cannot reach A peer"
remote_ping "$NS_B2" -c 2 -W 2 10.0.1.11 >/dev/null || fail "B peer cannot reach B peer"
echo "A-A and B-B connectivity: OK"

say "phase 1: overlapping-CIDR isolation"
if local_ping "$NS_A1" -c 1 -W 1 10.0.1.12 >/dev/null 2>&1; then
  fail "A reached B-only address 10.0.1.12"
fi
remote_ping "$NS_B2" -c 1 -W 2 10.0.1.12 >/dev/null || fail "B cannot reach B-only address"
mac_a2=$(jq -r .mac /tmp/e2e-a2.json)
mac_seen=$(sudo ip netns exec "$NS_A1" ip neigh show 10.0.1.11 | awk '{print $5}')
[ "$mac_seen" = "$mac_a2" ] || fail "A resolved 10.0.1.11 to $mac_seen, want $mac_a2"
echo "A cannot reach B-only address; A resolves A peer MAC: OK"

say "phase 1: MTU 1450 with DF"
local_ping "$NS_A1" -c 1 -M do -s 1422 -W 2 10.0.1.11 >/dev/null || fail "1450-byte DF ping failed"
if local_ping "$NS_A1" -c 1 -M do -s 1423 -W 1 10.0.1.11 >/dev/null 2>&1; then
  fail "1451-byte DF ping unexpectedly succeeded"
fi
echo "MTU 1450 boundary: OK"

say "phase 1: delete a port and verify cleanup"
"${CTL[@]}" port delete "p-a2-${RUN}" >/dev/null
for _ in $(seq 1 20); do
  if ! local_ping "$NS_A1" -c 1 -W 1 10.0.1.11 >/dev/null 2>&1; then break; fi
  sleep 1
done
if local_ping "$NS_A1" -c 1 -W 1 10.0.1.11 >/dev/null 2>&1; then
  fail "deleted port is still reachable"
fi
ssh "${SSH_OPTS[@]}" "$PEER_SSH" "! sudo ip netns list | grep -q '^$NS_A2 '"
echo "deleted port unreachable and namespace removed: OK"

say "phase 1: recreate the port"
port_create "p-a2-${RUN}" --subnet "$SUB_A" --ip 10.0.1.11 --node "$NODE2" --type netns --netns "$NS_A2" >/dev/null
wait_ready "$NODE2" || fail "node2 did not converge after recreate"
# Recreating a port assigns a new MAC; flush the stale neighbor entry in the
# peer namespace before checking connectivity.
sudo ip netns exec "$NS_A1" ip neigh del 10.0.1.11 dev eth0 2>/dev/null || true
local_ping "$NS_A1" -c 2 -W 2 10.0.1.11 >/dev/null || fail "recreated port is unreachable"
echo "recreated port reachable: OK"

say "phase 1: restart VPP on node2 and verify automatic recovery"
ssh "${SSH_OPTS[@]}" "$PEER_SSH" "sudo systemctl restart vpp"
for _ in $(seq 1 30); do
  if local_ping "$NS_A1" -c 1 -W 1 10.0.1.11 >/dev/null 2>&1; then break; fi
  sleep 1
done
local_ping "$NS_A1" -c 2 -W 2 10.0.1.11 >/dev/null || fail "agent did not recover after VPP restart"
echo "VPP restart recovery: OK"

# ---------------------------------------------------------------------------
say "phase 2: create routed VPC, security groups and a blackhole route table"
"${CTL[@]}" tenant create "$TENANT2" >/dev/null; created_tenants+=("$TENANT2")
"${CTL[@]}" vpc create "$VPC_C" --tenant "$TENANT2" --cidr 10.30.0.0/16 >/dev/null; created_vpcs+=("$VPC_C")
"${CTL[@]}" vpc create "$VPC_D" --tenant "$TENANT2" --cidr 10.30.0.0/16 >/dev/null; created_vpcs+=("$VPC_D")
"${CTL[@]}" route-table create "$RT_BLOCK" --vpc "$VPC_C" --blackhole 10.30.2.0/24 >/dev/null; created_rts+=("$RT_BLOCK")
"${CTL[@]}" subnet create "$SUB_C1" --vpc "$VPC_C" --cidr 10.30.1.0/24 >/dev/null; created_subnets+=("$SUB_C1")
"${CTL[@]}" subnet create "$SUB_C2" --vpc "$VPC_C" --cidr 10.30.2.0/24 >/dev/null; created_subnets+=("$SUB_C2")
"${CTL[@]}" subnet create "$SUB_C3" --vpc "$VPC_C" --cidr 10.30.3.0/24 --route-table "$RT_BLOCK" >/dev/null; created_subnets+=("$SUB_C3")
"${CTL[@]}" subnet create "$SUB_D1" --vpc "$VPC_D" --cidr 10.30.1.0/24 >/dev/null; created_subnets+=("$SUB_D1")
"${CTL[@]}" subnet create "$SUB_D2" --vpc "$VPC_D" --cidr 10.30.2.0/24 >/dev/null; created_subnets+=("$SUB_D2")
"${CTL[@]}" security-group create "$SG_CLIENT" --tenant "$TENANT2" --vpc "$VPC_C" --egress all:0:0.0.0.0/0 >/dev/null; created_sgs+=("$SG_CLIENT")
"${CTL[@]}" security-group create "$SG_WEB" --tenant "$TENANT2" --vpc "$VPC_C" --ingress "icmp:0:0.0.0.0/0,tcp:8080:0.0.0.0/0" --egress all:0:0.0.0.0/0 >/dev/null; created_sgs+=("$SG_WEB")

port_create "p-c1-${RUN}" --subnet "$SUB_C1" --ip 10.30.1.10 --node "$NODE1" --netns "$NS_C1" --sg "$SG_CLIENT" >/dev/null
port_create "p-c2-${RUN}" --subnet "$SUB_C2" --ip 10.30.2.10 --node "$NODE2" --netns "$NS_C2" --sg "$SG_WEB" >/dev/null
port_create "p-c3-${RUN}" --subnet "$SUB_C3" --ip 10.30.3.10 --node "$NODE1" --netns "$NS_C3" --sg "$SG_CLIENT" >/dev/null
port_create "p-c4-${RUN}" --subnet "$SUB_C2" --ip 10.30.2.11 --node "$NODE2" --netns "$NS_C4" >/dev/null
port_create "p-d1-${RUN}" --subnet "$SUB_D1" --ip 10.30.1.10 --node "$NODE1" --netns "$NS_D1" >/dev/null
port_create "p-d2-${RUN}" --subnet "$SUB_D2" --ip 10.30.2.10 --node "$NODE2" --netns "$NS_D2" >/dev/null

wait_ready "$NODE1" || fail "node1 did not converge (phase 2)"
wait_ready "$NODE2" || fail "node2 did not converge (phase 2)"

say "phase 2: cross-subnet routing across nodes"
local_ping "$NS_C1" -c 3 -W 2 10.30.2.11 >/dev/null || fail "p-c1 cannot reach p-c4 across subnets"
echo "p-c1 to p-c4 (subnet 1 to subnet 2, different nodes): OK"

say "phase 2: stateful security group allow, deny and return traffic"
ssh "${SSH_OPTS[@]}" "$PEER_SSH" "sudo systemctl stop $HTTP_UNIT.service >/dev/null 2>&1 || true; sudo systemd-run --unit=$HTTP_UNIT --working-directory=/tmp /usr/sbin/ip netns exec $NS_C2 python3 -m http.server 8080 --bind 10.30.2.10 >/dev/null"
for _ in $(seq 1 20); do
  if ssh "${SSH_OPTS[@]}" "$PEER_SSH" "sudo ip netns exec $NS_C2 ss -ltn | grep -q ':8080 '" >/dev/null 2>&1; then break; fi
  sleep 1
done
local_ping "$NS_C1" -c 3 -W 2 10.30.2.10 >/dev/null || fail "p-c1 cannot ping p-c2 (icmp allowed)"
[ "$(local_curl "$NS_C1" http://10.30.2.10:8080/)" = "200" ] || fail "p-c1 cannot reach p-c2 TCP/8080"
if remote_ping "$NS_C2" -c 1 -W 1 10.30.1.10 >/dev/null 2>&1; then
  fail "p-c2 reached p-c1 although sg-client has no ingress rules"
fi
echo "allowed inbound TCP returns through stateful ACL; reverse initiation denied: OK"

say "phase 2: update security group and verify new connections use new rules"
"${CTL[@]}" security-group update "$SG_WEB" --ingress "tcp:8080:0.0.0.0/0" --egress "all:0:0.0.0.0/0" >/dev/null
wait_ready "$NODE2" || fail "node2 did not converge after SG update"
if local_ping "$NS_C1" -c 1 -W 1 10.30.2.10 >/dev/null 2>&1; then
  fail "ICMP still works after removing the ICMP rule"
fi
[ "$(local_curl "$NS_C1" http://10.30.2.10:8080/)" = "200" ] || fail "TCP/8080 failed after SG update"
echo "ICMP removed for new connections; TCP/8080 still allowed: OK"

say "phase 2: per-subnet route table blackhole"
local_ping "$NS_C1" -c 2 -W 2 10.30.2.11 >/dev/null || fail "main-table port cannot reach p-c4"
if local_ping "$NS_C3" -c 2 -W 1 10.30.2.11 >/dev/null 2>&1; then
  fail "blackhole table port reached 10.30.2.11"
fi
echo "main route table reaches subnet 2; blackhole route table does not: OK"

say "phase 2: VPC VRF isolation with identical CIDRs"
local_ping "$NS_D1" -c 3 -W 2 10.30.2.10 >/dev/null || fail "VPC D peers cannot reach each other"
if local_ping "$NS_D1" -c 1 -W 1 10.30.2.11 >/dev/null 2>&1; then
  fail "VPC D reached VPC C-only address 10.30.2.11"
fi
echo "VPC D reaches its own 10.30.2.10; VPC C-only address is isolated: OK"

echo
echo "All e2e checks passed."
