#!/usr/bin/env bash
# End-to-end lab check for the v0.1 dataplane.
#
# Run on node1 (the node with the controller). node2 is reached over SSH.
# Required on both nodes: VPP 26.10, arca-fabric agent running as root, jq.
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
NS_A1="fabric-e2e-${RUN}-a1"
NS_A2="fabric-e2e-${RUN}-a2"
NS_B1="fabric-e2e-${RUN}-b1"
NS_B2="fabric-e2e-${RUN}-b2"
NS_B3="fabric-e2e-${RUN}-b3"
TENANT="t-${RUN}"
VPC_A="vpc-a-${RUN}"
VPC_B="vpc-b-${RUN}"
SUB_A="sub-a-${RUN}"
SUB_B="sub-b-${RUN}"

created_ports=()
cleanup() {
  set +e
  for p in "${created_ports[@]}"; do
    "${CTL[@]}" port delete "$p" >/dev/null 2>&1
  done
  "${CTL[@]}" subnet delete "$SUB_A" >/dev/null 2>&1
  "${CTL[@]}" subnet delete "$SUB_B" >/dev/null 2>&1
  "${CTL[@]}" vpc delete "$VPC_A" >/dev/null 2>&1
  "${CTL[@]}" vpc delete "$VPC_B" >/dev/null 2>&1
  "${CTL[@]}" tenant delete "$TENANT" >/dev/null 2>&1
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

"${CTL[@]}" node add "$NODE1" --ip "$NODE1_UNDERLAY" --prefix "$UNDERLAY_PREFIX" >/dev/null 2>&1 || true
"${CTL[@]}" node add "$NODE2" --ip "$NODE2_UNDERLAY" --prefix "$UNDERLAY_PREFIX" >/dev/null 2>&1 || true

say "create overlapping VPCs and subnets"
"${CTL[@]}" tenant create "$TENANT" >/dev/null
"${CTL[@]}" vpc create "$VPC_A" --tenant "$TENANT" --cidr 10.0.0.0/16 >/dev/null
"${CTL[@]}" vpc create "$VPC_B" --tenant "$TENANT" --cidr 10.0.0.0/16 >/dev/null
"${CTL[@]}" subnet create "$SUB_A" --vpc "$VPC_A" --cidr 10.0.1.0/24 >/dev/null
"${CTL[@]}" subnet create "$SUB_B" --vpc "$VPC_B" --cidr 10.0.1.0/24 >/dev/null

say "create ports (same IPs in both VPCs, plus a B-only address)"
port_create "p-a1-${RUN}" --subnet "$SUB_A" --ip 10.0.1.10 --node "$NODE1" --type netns --netns "$NS_A1" >/tmp/e2e-a1.json
port_create "p-a2-${RUN}" --subnet "$SUB_A" --ip 10.0.1.11 --node "$NODE2" --type netns --netns "$NS_A2" >/tmp/e2e-a2.json
port_create "p-b1-${RUN}" --subnet "$SUB_B" --ip 10.0.1.10 --node "$NODE1" --type netns --netns "$NS_B1" >/dev/null
port_create "p-b2-${RUN}" --subnet "$SUB_B" --ip 10.0.1.11 --node "$NODE2" --type netns --netns "$NS_B2" >/dev/null
port_create "p-b3-${RUN}" --subnet "$SUB_B" --ip 10.0.1.12 --node "$NODE2" --type netns --netns "$NS_B3" >/dev/null

wait_ready "$NODE1" || fail "node1 did not converge"
wait_ready "$NODE2" || fail "node2 did not converge"

say "same-subnet connectivity across nodes"
local_ping "$NS_A1" -c 2 -W 2 10.0.1.11 >/dev/null || fail "A VM cannot reach A peer"
remote_ping "$NS_B2" -c 2 -W 2 10.0.1.11 >/dev/null || fail "B peer cannot reach B peer"
echo "A-A and B-B connectivity: OK"

say "overlapping-CIDR isolation"
if local_ping "$NS_A1" -c 1 -W 1 10.0.1.12 >/dev/null 2>&1; then
  fail "A reached B-only address 10.0.1.12"
fi
remote_ping "$NS_B2" -c 1 -W 2 10.0.1.12 >/dev/null || fail "B cannot reach B-only address"
mac_a2=$(jq -r .mac /tmp/e2e-a2.json)
mac_seen=$(sudo ip netns exec "$NS_A1" ip neigh show 10.0.1.11 | awk '{print $5}')
[ "$mac_seen" = "$mac_a2" ] || fail "A resolved 10.0.1.11 to $mac_seen, want $mac_a2"
echo "A cannot reach B-only address; A resolves A peer MAC: OK"

say "MTU 1450 with DF"
local_ping "$NS_A1" -c 1 -M do -s 1422 -W 2 10.0.1.11 >/dev/null || fail "1450-byte DF ping failed"
if local_ping "$NS_A1" -c 1 -M do -s 1423 -W 1 10.0.1.11 >/dev/null 2>&1; then
  fail "1451-byte DF ping unexpectedly succeeded"
fi
echo "MTU 1450 boundary: OK"

say "delete a port and verify cleanup"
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

say "recreate the port"
port_create "p-a2-${RUN}" --subnet "$SUB_A" --ip 10.0.1.11 --node "$NODE2" --type netns --netns "$NS_A2" >/dev/null
wait_ready "$NODE2" || fail "node2 did not converge after recreate"
local_ping "$NS_A1" -c 2 -W 2 10.0.1.11 >/dev/null || fail "recreated port is unreachable"
echo "recreated port reachable: OK"

say "restart VPP on node2 and verify automatic recovery"
ssh "${SSH_OPTS[@]}" "$PEER_SSH" "sudo systemctl restart vpp"
for _ in $(seq 1 30); do
  if local_ping "$NS_A1" -c 1 -W 1 10.0.1.11 >/dev/null 2>&1; then break; fi
  sleep 1
done
local_ping "$NS_A1" -c 2 -W 2 10.0.1.11 >/dev/null || fail "agent did not recover after VPP restart"
echo "VPP restart recovery: OK"

echo
echo "All e2e checks passed."
