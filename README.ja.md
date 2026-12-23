# arca-fabric

[English](README.md) | 日本語

arca-fabric は、KVM 仮想マシンと Kubernetes Pod を収容するためのセルフホスト型 VPC コントロールプレーンおよび VPP データプレーンです。VPC、Subnet、Port、ルーティング、Security Group、外部接続を VM とコンテナで共通のリソースモデルとして扱うことを目指します。

全体計画は [ROADMAP.ja.md](ROADMAP.ja.md) を参照してください。

## 現在の状態: v0.2 ラボ

ロードマップの最初の 2 マイルストーンを実装しています。

- バージョン付き JSON ステートストア、IPAM、VNI／VRF 割り当て、HTTP API を備えたコントローラ
- ノードごとの目標状態を FD.io VPP に反映するエージェント
- Compute 間の静的 VXLAN トンネル。Subnet ごとに 1 つのブリッジドメインと VNI を割り当て
- 分散ルーティング: 各 Compute が VPC 用 VRF と稼働 Subnet ごとのゲートウェイ BVI を持ち、外部ルータなしで Subnet 間通信が可能
- VPP ACL の `permit+reflect` を使った、Port TAP 単位のステートフル Security Group
- `local` と `blackhole` を扱う Subnet ごとの Route Table
- VNI／ブリッジドメインと VPC VRF で分離された、異なる VPC 間での IPv4 CIDR 重複
- `netns`（ラボ用エンドポイント）と `kvm`（QEMU 用ホスト TAP）を扱う共通 `Port` モデル
- `fabricctl` CLI と systemd ユニット
- Debian 13 の 2 VM、VPP 26.10 で検証済み。v0.1 の通信・分離・復旧に加え、Subnet 間ルーティング、ステートフルな許可・拒否・戻り通信、Security Group 更新、Route Table の blackhole、VRF 分離を確認しています。詳細は [docs/lab.ja.md](docs/lab.ja.md) を参照してください。

エージェントはまだ FRR と BGP EVPN を使用しません。Floating IP、外部ゲートウェイ、VPC Peering、Kubernetes CNI は今後のマイルストーンです。

## アーキテクチャ

```text
  fabricctl / HTTP API
           │
  ┌────────┴─────────┐
  │ fabric-controller│  目標状態、IPAM、VNI 割り当て、リビジョン
  └────────┬─────────┘
           │ HTTP（ポーリング）
     ┌─────┴─────┐
     │           │
  agent n1    agent n2
     │           │
  VPP n1 ═══ 静的 VXLAN ═══ VPP n2
     │           │
  テナント TAP / netns または KVM TAP
```

- VPC ごとに VPP の VRF テーブルを割り当てます。Subnet ごとに一意の VNI、VPP ブリッジドメイン、分散ゲートウェイとして使うループバック BVI を作成します。
- ある VPC に Port を持つ Compute は、その VPC の VRF と、稼働する全 Subnet のゲートウェイ BVI を作成します。VXLAN トンネルはその VPC に参加する全ノード間に張ります。
- Port は VPP TAP インターフェースとして作成します。`netns` は専用ネットワーク名前空間内で設定し、`kvm` はホスト名前空間に残して QEMU に渡します。
- Security Group はステートフルな VPP ACL に変換します。Egress ルールは TAP input、Ingress ルールは TAP output に適用し、一致しない通信は拒否します。
- Route Table は Subnet ごとに持ちます。`blackhole` ルートは許可ルールより先に TAP input の拒否ルールへ変換します。`local` ルートは VPC CIDR を表します。
- エージェントは予約範囲の VPP オブジェクトを管理します。TAP ID は 1000 以降、VRF テーブルは 1000 以降、ブリッジドメイン／VNI とゲートウェイループバックは 10000 以降、netns 名は `fabric-` で始まります。

## ビルドとテスト

Go 1.24 以上が必要です。

```bash
make test
make build
```

`bin/` に `fabric-controller`、`fabric-agent`、`fabricctl` が生成されます。

## デプロイ

各 Compute の前提:

- Debian 13 x86_64
- FD.io VPP 26.10（`tap`、`vxlan`、`af_packet` プラグイン）
- ホストカーネルが使用しない専用アンダーレイ NIC（ラボでは分離 L2 ブリッジ上の `ens19`）
- `iproute2`、`jq`（E2E スクリプト用）

管理 NIC はホストカーネルが保持します。VPP は `af_packet` ホストインターフェース経由でアンダーレイ NIC を所有し、VXLAN に使用します。

node1 へのインストール例:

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

node2 には `fabric-agent` をインストールし、`FABRIC_NODE=node2` とした `agent.env` を作成して `arca-fabric-agent` を有効化します。

エージェントは root で実行する必要があります（VPP、TAP、ネットワーク名前空間を設定するため）。コントローラは非特権の `arca-fabric` ユーザーで実行します。

## 最初の VPC

```bash
export FABRIC_TOKEN=change-me
F="fabricctl --server http://127.0.0.1:8080"

$F node add node1 --ip 10.255.0.1 --prefix 30
$F node add node2 --ip 10.255.0.2 --prefix 30

$F tenant create t1
$F vpc create vpc-a --tenant t1 --cidr 10.0.0.0/16
$F subnet create sub-a --vpc vpc-a --cidr 10.0.1.0/24

# node1: ネットワーク名前空間 fabric-1000 に Port を作成
$F port create vm-a1 --subnet sub-a --ip 10.0.1.10 --node node1 --type netns

# node2: ネットワーク名前空間 fabric-1001 に Port を作成
$F port create vm-a2 --subnet sub-a --ip 10.0.1.11 --node node2 --type netns

sudo ip netns exec fabric-1000 ping -c 2 10.0.1.11
```

QEMU 仮想マシンには `--type kvm` で Port を作成します。エージェントは `fabric<TapID>` というホスト TAP を作成し、Port の VNI にブリッジ接続します。

```bash
qemu-system-x86_64 ... \
  -netdev tap,id=net0,ifname=fabric1005,script=no,downscript=no \
  -device virtio-net-pci,netdev=net0,mac=02:00:00:00:03:ed
```

ゲスト NIC には Port の MAC アドレスを設定し、ゲストの MTU を 1450 に設定してください。

## ルーティング、Security Group、Route Table

```bash
export FABRIC_TOKEN=change-me
F="fabricctl --server http://127.0.0.1:8080"

# 同じ VPC の 2 つの Subnet は分散ゲートウェイでルーティングされます。
$F subnet create web --vpc vpc-a --cidr 10.0.1.0/24
$F subnet create db  --vpc vpc-a --cidr 10.0.2.0/24

# ステートフル Security Group: 受信は HTTP/ICMP、送信はすべて許可。
$F security-group create web-sg --tenant t1 --vpc vpc-a \
  --ingress "icmp:0:0.0.0.0/0,tcp:80:0.0.0.0/0" \
  --egress "all:0:0.0.0.0/0"

$F port create vm-web --subnet web --node node1 --type netns --sg web-sg
$F port create vm-db  --subnet db  --node node2 --type netns

# Security Group の Ingress/Egress ルールを全体置換。
$F security-group update web-sg --ingress "tcp:80:0.0.0.0/0" --egress "all:0:0.0.0.0/0"

# blackhole を持つ Route Table を Subnet に割り当て。
$F route-table create rt-block --vpc vpc-a --blackhole 10.0.9.0/24
$F subnet create restricted --vpc vpc-a --cidr 10.0.3.0/24 --route-table rt-block
```

CLI のルール形式は `protocol:port[-port]:cidr` のカンマ区切りです。プロトコルは `tcp`、`udp`、`icmp`、`all`、TCP/UDP のポート `0` は全ポートを意味します。Security Group の更新は全ルールの置換です。Security Group を付けない Port は v0.1 と同じく全通信を許可します。

## API

トークンを設定した場合、`/healthz` 以外のエンドポイントは `Authorization: Bearer <token>` が必要です。

| Method | Path | 用途 |
|---|---|---|
| GET | `/healthz` | 死活確認 |
| POST/GET | `/v1/nodes` | Compute ノードの登録・一覧 |
| GET | `/v1/nodes/{node}/desired` | ノードごとの目標状態 |
| POST | `/v1/nodes/{node}/status` | エージェントの適用リビジョンと状態 |
| POST/GET | `/v1/tenants` | テナント |
| POST/GET, DELETE | `/v1/vpcs`, `/v1/vpcs/{id}` | VPC |
| POST/GET, DELETE | `/v1/subnets`, `/v1/subnets/{id}` | Subnet と VNI 割り当て |
| POST/GET, DELETE | `/v1/ports`, `/v1/ports/{id}` | Port、IPAM、Security Group の関連付け |
| POST/GET, PUT, DELETE | `/v1/security-groups`, `/v1/security-groups/{id}` | ステートフル Security Group |
| POST/GET, PUT, DELETE | `/v1/route-tables`, `/v1/route-tables/{id}` | Subnet ごとの local／blackhole Route Table |
| GET | `/v1/state` | コントローラの全状態 |

## E2E ラボ検証

`scripts/e2e.sh` は両マイルストーンを確認します。Phase 1 は CIDR が重複する 2 つの VPC を作成し、同一 Subnet の通信、分離、MTU、削除、再作成、VPP 再起動後の復旧を確認します。Phase 2 は Subnet 間ルーティング、ステートフル Security Group（許可・拒否・戻り通信・ルール更新）、Subnet ごとの blackhole Route Table、同一 CIDR を持つ VPC の VRF 分離を確認します。リソース ID にプロセス ID を含め、終了時に削除するため繰り返し実行できます。

```bash
FABRIC_TOKEN=change-me PEER_SSH=debian@192.168.1.38 ./scripts/e2e.sh
```

## 既知の制限（v0.2）

- IPv4 のみ。外部ゲートウェイ、Floating IP、VPC Peering、Kubernetes CNI は未実装です。
- Subnet ごとの静的な VXLAN フルメッシュです。FRR／BGP EVPN は未導入です。
- ゲートウェイ IP は Subnet 内で共通ですが、ゲートウェイ MAC は L2 VXLAN の MAC 移動によるドロップを避けるためノードごとに異なります。Anycast ゲートウェイ MAC は今後対応します。
- 目標状態が変わるたびに、そのノードの管理対象 VPP オブジェクトを再作成するため通信が一時的に中断します。既存の `netns` は保持するため、ポリシー更新でテナントプロセスは停止しません。
- Route Table のターゲットは `local` と `blackhole` のみです。blackhole は Subnet 専用 VRF ではなく Port TAP の input ACL で適用します。
- Security Group の更新時に VPP ACL セッションをクリアするため、新規接続には新ルールが適用され、既存接続は中断される場合があります。
- コントローラの永続化は単一 JSON ファイルです。HA とデータベース対応は今後です。
- KVM バインディングはホスト TAP を作成しますが、QEMU の起動・停止は手動管理です。
- 管理 API は単一の共有トークンで、テナント単位の認可は未実装です。
