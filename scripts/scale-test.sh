#!/usr/bin/env bash
# v1.0 scale and isolation lab check for arca-fabric.
#
# Creates a configurable number of tenants/VPCs/subnets for control-plane API
# scale, a set of kvm ports for data-plane convergence, and overlapping-CIDR
# netns endpoints for cross-tenant isolation. Prints API latency percentiles,
# convergence time, and isolation results, then cleans up.
set -euo pipefail

FABRIC_SERVER=${FABRIC_SERVER:-http://127.0.0.1:8080}
FABRIC_TOKEN=${FABRIC_TOKEN:-dev-token}
NODE1=${NODE1:-node1}
NODE2=${NODE2:-node2}
PEER_SSH=${PEER_SSH:-debian@192.168.1.38}
SSH_OPTS=(-o BatchMode=yes -o StrictHostKeyChecking=accept-new)
RUN=${RUN:-$$}
SCALE_TENANTS=${SCALE_TENANTS:-10}
SCALE_VPCS_PER_TENANT=${SCALE_VPCS_PER_TENANT:-5}
SCALE_PORTS=${SCALE_PORTS:-40}

export FABRIC_TOKEN
CTL=(fabricctl --server "$FABRIC_SERVER" --token "$FABRIC_TOKEN")

created_ports=()
created_subnets=()
created_vpcs=()
created_tenants=()
lat_file=$(mktemp)
cleanup() {
  set +e
  for p in "${created_ports[@]}"; do "${CTL[@]}" port delete "$p" >/dev/null 2>&1; done
  for s in "${created_subnets[@]}"; do "${CTL[@]}" subnet delete "$s" >/dev/null 2>&1; done
  for v in "${created_vpcs[@]}"; do "${CTL[@]}" vpc delete "$v" >/dev/null 2>&1; done
  for t in "${created_tenants[@]}"; do "${CTL[@]}" tenant delete "$t" >/dev/null 2>&1; done
  rm -f "$lat_file"
}
trap cleanup EXIT

say() { printf '\n== %s\n' "$*"; }
fail() { echo "FAIL: $*" >&2; exit 1; }
remote_ping() {
  local ns=$1; shift
  ssh "${SSH_OPTS[@]}" "$PEER_SSH" "sudo ip netns exec $ns ping $*"
}

timed() {
  local start end
  start=$(date +%s%N)
  "$@" >/dev/null
  end=$(date +%s%N)
  echo $(( (end - start) / 1000000 )) >>"$lat_file"
}

wait_revision() {
  local rev=$1 timeout=${2:-180} start now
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

say "control-plane scale: tenants=$SCALE_TENANTS vpcs/tenant=$SCALE_VPCS_PER_TENANT"
for i in $(seq 1 "$SCALE_TENANTS"); do
  tenant="scale-t-${RUN}-${i}"
  timed "${CTL[@]}" tenant create "$tenant" --name "scale $i"
  created_tenants+=("$tenant")
  for j in $(seq 1 "$SCALE_VPCS_PER_TENANT"); do
    vpc="scale-v-${RUN}-${i}-${j}"
    timed "${CTL[@]}" vpc create "$vpc" --tenant "$tenant" --cidr "10.$((100 + i)).0.0/16"
    created_vpcs+=("$vpc")
    subnet="scale-s-${RUN}-${i}-${j}"
    timed "${CTL[@]}" subnet create "$subnet" --vpc "$vpc" --cidr "10.$((100 + i)).${j}.0/24"
    created_subnets+=("$subnet")
  done
done

say "data-plane scale: $SCALE_PORTS kvm ports across $NODE1/$NODE2"
data_tenant="scale-data-t-${RUN}"
timed "${CTL[@]}" tenant create "$data_tenant"
created_tenants+=("$data_tenant")
data_vpc="scale-data-v-${RUN}"
timed "${CTL[@]}" vpc create "$data_vpc" --tenant "$data_tenant" --cidr 10.203.0.0/16
created_vpcs+=("$data_vpc")
data_sub="scale-data-s-${RUN}"
timed "${CTL[@]}" subnet create "$data_sub" --vpc "$data_vpc" --cidr 10.203.1.0/24
created_subnets+=("$data_sub")
for n in $(seq 1 "$SCALE_PORTS"); do
  if [ $((n % 2)) -eq 1 ]; then node=$NODE1; else node=$NODE2; fi
  port="scale-p-${RUN}-${n}"
  timed "${CTL[@]}" port create "$port" --subnet "$data_sub" --node "$node" --type kvm
  created_ports+=("$port")
done

say "isolation: overlapping-CIDR tenants at scale"
for side in a b; do
  tenant="scale-iso-t-${side}-${RUN}"
  timed "${CTL[@]}" tenant create "$tenant"
  created_tenants+=("$tenant")
  vpc="scale-iso-v-${side}-${RUN}"
  timed "${CTL[@]}" vpc create "$vpc" --tenant "$tenant" --cidr 10.204.0.0/16
  created_vpcs+=("$vpc")
  subnet="scale-iso-s-${side}-${RUN}"
  timed "${CTL[@]}" subnet create "$subnet" --vpc "$vpc" --cidr 10.204.1.0/24
  created_subnets+=("$subnet")
done
iso_ns_a1="fabric-scale-iso-${RUN}-a1"
iso_ns_a2="fabric-scale-iso-${RUN}-a2"
iso_ns_b1="fabric-scale-iso-${RUN}-b1"
iso_ns_b2="fabric-scale-iso-${RUN}-b2"
iso_ns_b3="fabric-scale-iso-${RUN}-b3"
timed "${CTL[@]}" port create "scale-iso-p-a1-${RUN}" --subnet "scale-iso-s-a-${RUN}" --ip 10.204.1.10 --node "$NODE1" --type netns --netns "$iso_ns_a1"
created_ports+=("scale-iso-p-a1-${RUN}")
timed "${CTL[@]}" port create "scale-iso-p-a2-${RUN}" --subnet "scale-iso-s-a-${RUN}" --ip 10.204.1.11 --node "$NODE2" --type netns --netns "$iso_ns_a2"
created_ports+=("scale-iso-p-a2-${RUN}")
timed "${CTL[@]}" port create "scale-iso-p-b1-${RUN}" --subnet "scale-iso-s-b-${RUN}" --ip 10.204.1.10 --node "$NODE1" --type netns --netns "$iso_ns_b1"
created_ports+=("scale-iso-p-b1-${RUN}")
timed "${CTL[@]}" port create "scale-iso-p-b2-${RUN}" --subnet "scale-iso-s-b-${RUN}" --ip 10.204.1.11 --node "$NODE2" --type netns --netns "$iso_ns_b2"
created_ports+=("scale-iso-p-b2-${RUN}")
timed "${CTL[@]}" port create "scale-iso-p-b3-${RUN}" --subnet "scale-iso-s-b-${RUN}" --ip 10.204.1.12 --node "$NODE2" --type netns --netns "$iso_ns_b3"
created_ports+=("scale-iso-p-b3-${RUN}")

rev=$("${CTL[@]}" state | jq -r .revision)
say "convergence: waiting for revision $rev on all nodes"
conv=$(wait_revision "$rev" 180) || fail "nodes did not converge"
echo "convergence_seconds=$conv"

say "isolation checks"
sudo ip netns exec "$iso_ns_a1" ping -c 2 -W 2 10.204.1.11 >/dev/null || fail "A-A connectivity failed"
remote_ping "$iso_ns_b2" -c 2 -W 2 10.204.1.12 >/dev/null || fail "B-B connectivity failed"
if sudo ip netns exec "$iso_ns_a1" ping -c 1 -W 1 10.204.1.12 >/dev/null 2>&1; then
  fail "A reached B-only address 10.204.1.12"
fi
echo "isolation=OK (A-A and B-B reachable, A cannot reach B-only address)"

say "summary"
python3 - "$lat_file" <<'PY'
import sys
vals = sorted(int(x) for x in open(sys.argv[1]) if x.strip())
n = len(vals)
def pct(p):
    return vals[min(n - 1, max(0, int(round((p / 100.0) * (n - 1)))))] if n else 0
print(f"api_requests={n} api_avg_ms={sum(vals)/n:.1f} api_p50_ms={pct(50)} api_p95_ms={pct(95)} api_max_ms={vals[-1]}")
PY
echo "resources_created=$((SCALE_TENANTS + SCALE_TENANTS * SCALE_VPCS_PER_TENANT * 2 + 1 + 1 + 1 + SCALE_PORTS + 2 * 3 + 5))"
