#!/usr/bin/env bash
# Direct CNI plugin check (no Kubernetes required).
#
# Run on node1 with the controller and agents running. The script creates two
# named namespaces as Pod stand-ins and drives fabric-cni ADD/DEL/CHECK directly.
set -euo pipefail

FABRIC_SERVER=${FABRIC_SERVER:-http://127.0.0.1:8080}
FABRIC_TOKEN=${FABRIC_TOKEN:-dev-token}
FABRIC_URL=${FABRIC_URL:-http://192.168.1.37:8080}
NODE1=${NODE1:-node1}
NODE2=${NODE2:-node2}
PEER_SSH=${PEER_SSH:-debian@192.168.1.38}
RUN=${RUN:-$$}
SSH_OPTS=(-o BatchMode=yes -o StrictHostKeyChecking=accept-new)
export FABRIC_TOKEN
CTL=(fabricctl --server "$FABRIC_SERVER" --token "$FABRIC_TOKEN")

TENANT="t-cni-${RUN}"
VPC="vpc-cni-${RUN}"
SUBNET="sub-cni-${RUN}"
NS1="pod-cni-${RUN}-1"
NS2="pod-cni-${RUN}-2"
NSBAD="pod-cni-${RUN}-bad"
CFG1="/tmp/cni-cfg1-${RUN}.json"
CFG2="/tmp/cni-cfg2-${RUN}.json"
CFGBAD="/tmp/cni-cfgbad-${RUN}.json"
OUT1="/tmp/cni-out1-${RUN}.json"
OUT2="/tmp/cni-out2-${RUN}.json"

cleanup() {
  set +e
  cfg1=$(cat "$CFG1" 2>/dev/null)
  if [ -n "$cfg1" ]; then
    printf '%s' "$cfg1" | sudo env CNI_COMMAND=DEL CNI_CONTAINERID="$NS1" CNI_NETNS="/run/netns/$NS1" CNI_IFNAME=net1 fabric-cni >/dev/null 2>&1
  fi
  ssh "${SSH_OPTS[@]}" "$PEER_SSH" "test -f $CFG2 && cat $CFG2 | sudo env CNI_COMMAND=DEL CNI_CONTAINERID=$NS2 CNI_NETNS=/run/netns/$NS2 CNI_IFNAME=net1 fabric-cni >/dev/null 2>&1" >/dev/null 2>&1
  sudo ip netns del "$NS1" >/dev/null 2>&1
  ssh "${SSH_OPTS[@]}" "$PEER_SSH" "sudo ip netns del $NS2 >/dev/null 2>&1; sudo ip netns del $NSBAD >/dev/null 2>&1; sudo rm -f $CFG2" >/dev/null 2>&1
  sudo ip netns del "$NSBAD" >/dev/null 2>&1
  sudo rm -f "$CFG1" "$CFGBAD" "$OUT1" "$OUT2"
  "${CTL[@]}" subnet delete "$SUBNET" >/dev/null 2>&1
  "${CTL[@]}" vpc delete "$VPC" >/dev/null 2>&1
  "${CTL[@]}" tenant delete "$TENANT" >/dev/null 2>&1
}
trap cleanup EXIT

say() { printf '\n== %s\n' "$*"; }
fail() { echo "FAIL: $*" >&2; exit 1; }

"${CTL[@]}" tenant create "$TENANT" >/dev/null
"${CTL[@]}" vpc create "$VPC" --tenant "$TENANT" --cidr 10.50.0.0/16 >/dev/null
"${CTL[@]}" subnet create "$SUBNET" --vpc "$VPC" --cidr 10.50.1.0/24 >/dev/null

cat >"$CFG1" <<EOF
{"cniVersion":"1.0.0","name":"fabric-cni","type":"fabric-cni","controller":"$FABRIC_URL","token":"$FABRIC_TOKEN","subnet":"$SUBNET","node":"$NODE1"}
EOF
cat >"$CFG2" <<EOF
{"cniVersion":"1.0.0","name":"fabric-cni","type":"fabric-cni","controller":"$FABRIC_URL","token":"$FABRIC_TOKEN","subnet":"$SUBNET","node":"$NODE2"}
EOF
cat >"$CFGBAD" <<EOF
{"cniVersion":"1.0.0","name":"fabric-cni","type":"fabric-cni","controller":"$FABRIC_URL","token":"$FABRIC_TOKEN","subnet":"missing-subnet","node":"$NODE1"}
EOF

say "CNI ADD on node1 and node2"
sudo ip netns add "$NS1"
sudo env CNI_COMMAND=ADD CNI_CONTAINERID="$NS1" CNI_NETNS="/run/netns/$NS1" CNI_IFNAME=net1 fabric-cni <"$CFG1" >"$OUT1"
cat "$OUT1" | jq -c .
IP1=$(jq -r '.ips[0].address' "$OUT1" | cut -d/ -f1)
[ -n "$IP1" ] || fail "no IP in node1 CNI result"
ssh "${SSH_OPTS[@]}" "$PEER_SSH" "cat > $CFG2" <"$CFG2"
ssh "${SSH_OPTS[@]}" "$PEER_SSH" "sudo ip netns add $NS2; cat $CFG2 | sudo env CNI_COMMAND=ADD CNI_CONTAINERID=$NS2 CNI_NETNS=/run/netns/$NS2 CNI_IFNAME=net1 fabric-cni" >"$OUT2"
cat "$OUT2" | jq -c .
IP2=$(jq -r '.ips[0].address' "$OUT2" | cut -d/ -f1)
[ -n "$IP2" ] || fail "no IP in node2 CNI result"
[ "$IP1" != "$IP2" ] || fail "CNI assigned the same IP to both endpoints"

say "Pod stand-ins can reach each other across nodes"
sudo ip netns exec "$NS1" ping -c 3 -W 2 "$IP2" >/dev/null || fail "CNI endpoints cannot ping"
echo "CNI ADD and cross-node connectivity: OK"

say "CNI CHECK"
printf '%s' "$(cat "$CFG1")" | sudo env CNI_COMMAND=CHECK CNI_CONTAINERID="$NS1" CNI_NETNS="/run/netns/$NS1" CNI_IFNAME=net1 fabric-cni >/dev/null || fail "CNI CHECK failed"

say "CNI DEL is idempotent and frees the IP"
printf '%s' "$(cat "$CFG1")" | sudo env CNI_COMMAND=DEL CNI_CONTAINERID="$NS1" CNI_NETNS="/run/netns/$NS1" CNI_IFNAME=net1 fabric-cni
printf '%s' "$(cat "$CFG1")" | sudo env CNI_COMMAND=DEL CNI_CONTAINERID="$NS1" CNI_NETNS="/run/netns/$NS1" CNI_IFNAME=net1 fabric-cni
sudo env CNI_COMMAND=ADD CNI_CONTAINERID="$NS1" CNI_NETNS="/run/netns/$NS1" CNI_IFNAME=net1 fabric-cni <"$CFG1" >"$OUT1"
IP1_AGAIN=$(jq -r '.ips[0].address' "$OUT1" | cut -d/ -f1)
[ "$IP1_AGAIN" = "$IP1" ] || fail "IP $IP1 was not reused after DEL (got $IP1_AGAIN)"
echo "repeated DEL succeeds and next ADD reused $IP1: OK"

say "CNI ADD failure rolls back the port and netns alias"
sudo ip netns add "$NSBAD"
before=$("${CTL[@]}" port list | jq length)
if printf '%s' "$(cat "$CFGBAD")" | sudo env CNI_COMMAND=ADD CNI_CONTAINERID="$NSBAD" CNI_NETNS="/run/netns/$NSBAD" CNI_IFNAME=net1 fabric-cni >/dev/null 2>&1; then
  fail "ADD with a missing subnet unexpectedly succeeded"
fi
after=$("${CTL[@]}" port list | jq length)
[ "$before" = "$after" ] || fail "failed ADD leaked a port"
echo "failed ADD left no port: OK"

echo
echo "All CNI checks passed."
