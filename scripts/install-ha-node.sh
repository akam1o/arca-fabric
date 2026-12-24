#!/usr/bin/env bash
# Configure an etcd member and keepalived VIP participant on the current node.
#
# Run as root on each node, for example:
#   sudo ETCD_NAME=node1 ETCD_IP=192.168.1.37 \
#     ETCD_PEERS=node1=192.168.1.37,node2=192.168.1.38,node3=192.168.1.40 \
#     KEEPALIVED_PRIORITY=150 KEEPALIVED_PEER_IP=192.168.1.38 \
#     KEEPALIVED_VIP=192.168.1.250 \
#     bash scripts/install-ha-node.sh
set -euo pipefail

if [ "$(id -u)" -ne 0 ]; then
  echo "install-ha-node.sh must run as root" >&2
  exit 1
fi

: "${ETCD_NAME:?ETCD_NAME is required (node1/node2/node3)}"
: "${ETCD_IP:?ETCD_IP is required}"
: "${ETCD_PEERS:?ETCD_PEERS is required (name=ip,name=ip,...)}"
: "${KEEPALIVED_PEER_IP:?KEEPALIVED_PEER_IP is required}"
: "${KEEPALIVED_VIP:?KEEPALIVED_VIP is required}"
KEEPALIVED_INTERFACE=${KEEPALIVED_INTERFACE:-eth0}
KEEPALIVED_PRIORITY=${KEEPALIVED_PRIORITY:-100}
KEEPALIVED_ROUTER_ID=${KEEPALIVED_ROUTER_ID:-FABRIC_${ETCD_NAME^^}}
ROOT=$(cd "$(dirname "$0")/.." && pwd)

if ! command -v etcd >/dev/null 2>&1 || ! command -v keepalived >/dev/null 2>&1; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq
  apt-get install -y -qq etcd-server keepalived curl
fi

cluster=""
IFS=',' read -ra peers <<<"$ETCD_PEERS"
for peer in "${peers[@]}"; do
  name=${peer%%=*}
  ip=${peer#*=}
  [ -n "$cluster" ] && cluster+=","
  cluster+="${name}=http://${ip}:2380"
done

mkdir -p /var/lib/etcd/arca
chown -R etcd:etcd /var/lib/etcd /var/lib/etcd/arca
cat >/etc/default/etcd <<EOF
ETCD_NAME=${ETCD_NAME}
ETCD_DATA_DIR=/var/lib/etcd/arca
ETCD_LISTEN_PEER_URLS=http://0.0.0.0:2380
ETCD_LISTEN_CLIENT_URLS=http://0.0.0.0:2379
ETCD_INITIAL_ADVERTISE_PEER_URLS=http://${ETCD_IP}:2380
ETCD_INITIAL_ADVERTISE_CLIENT_URLS=http://${ETCD_IP}:2379
ETCD_ADVERTISE_CLIENT_URLS=http://${ETCD_IP}:2379
ETCD_INITIAL_CLUSTER=${cluster}
ETCD_INITIAL_CLUSTER_STATE=new
ETCD_INITIAL_CLUSTER_TOKEN=arca-fabric-etcd
EOF
systemctl enable etcd >/dev/null
systemctl restart etcd

install -m 0755 "${ROOT}/deploy/keepalived/check-fabric-controller.sh" /usr/local/bin/check-fabric-controller.sh
sed \
  -e "s|ROUTER_ID|${KEEPALIVED_ROUTER_ID}|g" \
  -e "s|INTERFACE|${KEEPALIVED_INTERFACE}|g" \
  -e "s|PRIORITY|${KEEPALIVED_PRIORITY}|g" \
  -e "s|NODE_IP|${ETCD_IP}|g" \
  -e "s|PEER_IP|${KEEPALIVED_PEER_IP}|g" \
  -e "s|VIP|${KEEPALIVED_VIP}|g" \
  "${ROOT}/deploy/keepalived/keepalived.conf.template" >/etc/keepalived/keepalived.conf
if command -v keepalived >/dev/null 2>&1; then
  keepalived -t -f /etc/keepalived/keepalived.conf >/dev/null 2>&1 || true
fi
systemctl enable keepalived >/dev/null
systemctl restart keepalived
echo "configured etcd ${ETCD_NAME} (${ETCD_IP}) and keepalived VIP ${KEEPALIVED_VIP}"
