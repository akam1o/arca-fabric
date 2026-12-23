# arca-fabric

[English](README.md) | 日本語

arca-fabric は、KVM 仮想マシンと Kubernetes Pod を収容するためのセルフホスト型 VPC コントロールプレーンおよび VPP データプレーンです。VPC、Subnet、Port、ルーティング、Security Group、外部接続を VM とコンテナで共通のリソースモデルとして扱うことを目指します。

全体計画は [ROADMAP.ja.md](ROADMAP.ja.md) を参照してください。

## 現在の状態: v0.1 ラボ MVP

現在はロードマップの最初のマイルストーンを実装しています。

- バージョン付き JSON ステートストア、IPAM、VNI 割り当て、HTTP API を備えたコントローラ
- ノードごとの目標状態を FD.io VPP に反映するエージェント
- Compute 間の静的 VXLAN トンネル。Subnet ごとに 1 つのブリッジドメインと VNI を割り当て
- `netns`（ラボ用エンドポイント）と `kvm`（QEMU 用ホスト TAP）を扱う共通 `Port` モデル
- VNI／ブリッジドメインで分離された、異なる VPC 間での IPv4 CIDR 重複
- `fabricctl` CLI と systemd ユニット
- Debian 13 の 2 VM、VPP 26.10 で検証済み。ノード間通信、テナント分離、MTU 1450、Port 削除、VPP 再起動後の自動復旧を確認しています。詳細は [docs/lab.ja.md](docs/lab.ja.md) を参照してください。

v0.1 のエージェントはまだ FRR と BGP EVPN を使用しません。Subnet 間ルーティング、Security Group、Floating IP、VPC Peering、Kubernetes CNI は今後のマイルストーンです。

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

- Subnet ごとに一意の VNI と VPP ブリッジドメインを割り当てます。
- Compute は、同じ Subnet に Port を持つ他ノードに対してだけ VXLAN トンネルを作成します。
- Port は VPP TAP インターフェースとして作成します。`netns` は専用ネットワーク名前空間内で設定し、`kvm` はホスト名前空間に残して QEMU に渡します。
- エージェントは予約範囲の VPP オブジェクトを管理します。TAP ID は 1000 以降、ブリッジドメイン／VNI は 10000 以降、netns 名は `fabric-` で始まります。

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
| POST/GET, DELETE | `/v1/ports`, `/v1/ports/{id}` | Port と IPAM |
| GET | `/v1/state` | コントローラの全状態 |

## E2E ラボ検証

`scripts/e2e.sh` は CIDR が重複する 2 つの VPC と 2 ノード上の Port を作成し、通信、分離、MTU、削除、再作成、VPP 再起動後の復旧を確認します。リソース ID にプロセス ID を含め、終了時に削除するため繰り返し実行できます。

```bash
FABRIC_TOKEN=change-me PEER_SSH=debian@192.168.1.38 ./scripts/e2e.sh
```

## 既知の制限（v0.1）

- IPv4 のみ。Subnet 間ルーティング、Route Table、Security Group は未実装です。
- Subnet ごとの静的な VXLAN フルメッシュです。FRR／BGP EVPN は未導入です。
- 目標状態が変わるたびに、そのノードの管理対象 VPP オブジェクトをすべて再作成するため、既存通信が一時的に中断することがあります。
- コントローラの永続化は単一 JSON ファイルです。HA とデータベース対応は今後です。
- KVM バインディングはホスト TAP を作成しますが、QEMU の起動・停止は手動管理です。
- 管理 API は単一の共有トークンで、テナント単位の認可は未実装です。
