#!/usr/bin/env bash
# v1.0 rolling-restart and failure-recovery lab check.
#
# Creates two netns endpoints across node1/node2, measures TCP throughput,
# restarts node2's agent during continuous ping, then restarts the controller
# during continuous ping. Reports loss, max reply gap, and recovery duration.
set -euo pipefail

FABRIC_SERVER=${FABRIC_SERVER:-http://127.0.0.1:8080}
FABRIC_TOKEN=${FABRIC_TOKEN:-dev-token}
NODE1=${NODE1:-node1}
NODE2=${NODE2:-node2}
PEER_SSH=${PEER_SSH:-debian@192.168.1.38}
SSH_OPTS=(-o BatchMode=yes -o StrictHostKeyChecking=accept-new)
RUN=${RUN:-$$}
ROOT=$(cd "$(dirname "$0")/.." && pwd)
EXTRA_KVM_PORTS=${EXTRA_KVM_PORTS:-0}
CONTROLLER_RESTART_CMD=${CONTROLLER_RESTART_CMD:-"sudo systemctl restart arca-fabric-controller"}
CONTROLLER_HEALTH_URL=${CONTROLLER_HEALTH_URL:-http://127.0.0.1:8080/healthz}

export FABRIC_TOKEN
CTL=(fabricctl --server "$FABRIC_SERVER" --token "$FABRIC_TOKEN")

NS1="fabric-upg-${RUN}-1"
NS2="fabric-upg-${RUN}-2"
TENANT="upg-t-${RUN}"
VPC="upg-v-${RUN}"
SUBNET="upg-s-${RUN}"
P1="upg-p1-${RUN}"
P2="upg-p2-${RUN}"
created_ports=()
created_subnets=()
created_vpcs=()
created_tenants=()
ping_pid=""
server_pid=""
cleanup() {
  set +e
  [ -n "$ping_pid" ] && kill -INT "$ping_pid" >/dev/null 2>&1
  [ -n "$server_pid" ] && kill "$server_pid" >/dev/null 2>&1
  for p in "${created_ports[@]}"; do "${CTL[@]}" port delete "$p" >/dev/null 2>&1; done
  for s in "${created_subnets[@]}"; do "${CTL[@]}" subnet delete "$s" >/dev/null 2>&1; done
  for v in "${created_vpcs[@]}"; do "${CTL[@]}" vpc delete "$v" >/dev/null 2>&1; done
  for t in "${created_tenants[@]}"; do "${CTL[@]}" tenant delete "$t" >/dev/null 2>&1; done
}
trap cleanup EXIT

say() { printf '\n== %s\n' "$*"; }
fail() { echo "FAIL: $*" >&2; exit 1; }

wait_revision() {
  local rev=$1 timeout=${2:-120} start now
  start=$(date +%s%N)
  for _ in $(seq 1 $((timeout * 10))); do
    if "${CTL[@]}" node list | jq -e --argjson r "$rev" 'length > 0 and all(.[]; .applied_revision >= $r and .message == "in sync")' >/dev/null; then
      now=$(date +%s%N)
      awk -v s="$start" -v e="$now" 'BEGIN { printf "%.3f\n", (e-s)/1000000000 }'
      return 0
    fi
    sleep 0.1
  done
  return 1
}

wait_node_status_after() {
  local prev=$1 timeout=${2:-120} start now
  start=$(date +%s%N)
  for _ in $(seq 1 $((timeout * 10))); do
    if "${CTL[@]}" node list | jq -e --arg n "$NODE2" --arg p "$prev" '.[] | select(.name == $n and .last_seen != $p and .message == "in sync")' >/dev/null; then
      now=$(date +%s%N)
      awk -v s="$start" -v e="$now" 'BEGIN { printf "%.3f\n", (e-s)/1000000000 }'
      return 0
    fi
    sleep 0.1
  done
  return 1
}

parse_ping() {
  local file=$1
  python3 - "$file" <<'PY'
import re, sys
text = open(sys.argv[1], errors="replace").read()
sent = recv = 0
m = re.search(r"(\d+) packets transmitted, (\d+) received", text)
if m:
    sent, recv = int(m.group(1)), int(m.group(2))
loss = 100.0 if sent == 0 else (sent - recv) * 100.0 / sent
ts = [float(x) for x in re.findall(r"^\[(\d+\.\d+)\] 64 bytes from", text, re.M)]
gaps = [b - a for a, b in zip(ts, ts[1:])]
max_gap = max(gaps) if gaps else 0.0
print(f"sent={sent} received={recv} loss_pct={loss:.1f} max_gap_s={max_gap:.3f}")
PY
}

"${CTL[@]}" tenant create "$TENANT" >/dev/null; created_tenants+=("$TENANT")
"${CTL[@]}" vpc create "$VPC" --tenant "$TENANT" --cidr 10.202.0.0/16 >/dev/null; created_vpcs+=("$VPC")
"${CTL[@]}" subnet create "$SUBNET" --vpc "$VPC" --cidr 10.202.1.0/24 >/dev/null; created_subnets+=("$SUBNET")
"${CTL[@]}" port create "$P1" --subnet "$SUBNET" --ip 10.202.1.10 --node "$NODE1" --type netns --netns "$NS1" >/dev/null; created_ports+=("$P1")
"${CTL[@]}" port create "$P2" --subnet "$SUBNET" --ip 10.202.1.11 --node "$NODE2" --type netns --netns "$NS2" >/dev/null; created_ports+=("$P2")
if [ "$EXTRA_KVM_PORTS" -gt 0 ]; then
  say "creating $EXTRA_KVM_PORTS extra kvm ports for scale"
  for n in $(seq 1 "$EXTRA_KVM_PORTS"); do
    if [ $((n % 2)) -eq 1 ]; then node=$NODE1; else node=$NODE2; fi
    p="upg-kvm-${RUN}-${n}"
    "${CTL[@]}" port create "$p" --subnet "$SUBNET" --node "$node" --type kvm >/dev/null
    created_ports+=("$p")
  done
fi
rev=$("${CTL[@]}" state | jq -r .revision)
wait_revision "$rev" 120 >/dev/null || fail "endpoints did not converge"
sudo ip netns exec "$NS1" ping -c 2 -W 2 10.202.1.11 >/dev/null || fail "initial connectivity failed"

say "throughput: before restarts"
ssh "${SSH_OPTS[@]}" "$PEER_SSH" "cat > /tmp/tcp_throughput.py" < "$ROOT/scripts/tcp_throughput.py"
srv_out=$(mktemp)
ssh "${SSH_OPTS[@]}" "$PEER_SSH" "sudo ip netns exec $NS2 python3 /tmp/tcp_throughput.py --server --port 5201" >"$srv_out" 2>&1 &
server_pid=$!
for _ in $(seq 1 50); do grep -q READY "$srv_out" && break; sleep 0.1; done
sudo ip netns exec "$NS1" python3 "$ROOT/scripts/tcp_throughput.py" --client --host 10.202.1.11 --port 5201 --seconds 3
wait "$server_pid" || true
server_pid=""
cat "$srv_out" | tail -1
rm -f "$srv_out"

say "rolling agent restart: $NODE2 during continuous ping"
ping1=$(mktemp)
sudo ip netns exec "$NS1" ping -i 0.1 -D 10.202.1.11 >"$ping1" 2>&1 &
ping_pid=$!
sleep 2
prev_seen=$("${CTL[@]}" node list | jq -r --arg n "$NODE2" '.[] | select(.name == $n) | .last_seen')
t0=$(date +%s%N)
ssh "${SSH_OPTS[@]}" "$PEER_SSH" "sudo systemctl restart arca-fabric-agent"
wait_node_status_after "$prev_seen" 120 >/dev/null || { kill -INT "$ping_pid" || true; fail "node2 did not report status after agent restart"; }
t1=$(date +%s%N)
upgrade_s=$(awk -v s="$t0" -v e="$t1" 'BEGIN { printf "%.3f", (e-s)/1000000000 }')
sleep 2
kill -INT "$ping_pid" >/dev/null 2>&1 || true
wait "$ping_pid" 2>/dev/null || true
ping_pid=""
echo "agent_restart_duration_s=$upgrade_s"
parse_ping "$ping1"
rm -f "$ping1"

say "controller restart/failover during continuous ping"
ping2=$(mktemp)
sudo ip netns exec "$NS1" ping -i 0.1 -D 10.202.1.11 >"$ping2" 2>&1 &
ping_pid=$!
sleep 2
t0=$(date +%s%N)
bash -c "$CONTROLLER_RESTART_CMD"
for _ in $(seq 1 400); do
  if curl -s -m 0.5 -o /dev/null "$CONTROLLER_HEALTH_URL"; then break; fi
  sleep 0.05
done
t1=$(date +%s%N)
controller_s=$(awk -v s="$t0" -v e="$t1" 'BEGIN { printf "%.3f", (e-s)/1000000000 }')
sleep 3
kill -INT "$ping_pid" >/dev/null 2>&1 || true
wait "$ping_pid" 2>/dev/null || true
ping_pid=""
echo "controller_restart_duration_s=$controller_s"
parse_ping "$ping2"
rm -f "$ping2"

say "summary"
echo "extra_kvm_ports=$EXTRA_KVM_PORTS agent_restart_duration_s=$upgrade_s controller_restart_duration_s=$controller_s"
