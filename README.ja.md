# arca-fabric

[English](README.md) | 日本語

arca-fabric は、KVM 仮想マシンと Kubernetes Pod を同じ VPC に接続できるセルフホスト型のネットワーク基盤です。コントローラが IP アドレスとネットワーク設定を管理し、各ノードの FD.io VPP がパケットを転送します。

**v1.2.0** では VPC ごとに DNS プロバイダを選べます。既定の `arca-dns` に加え、AWS Route 53、Cloudflare DNS、Google Cloud DNS に対応しています。

## Debian 13 (amd64)

[GitHub Releases](https://github.com/akam1o/arca-fabric/releases/latest) から必要な `.deb` と `SHA256SUMS-deb` を空のディレクトリに保存します。コントローラと CLI を導入する例です。

```sh
sha256sum --ignore-missing -c SHA256SUMS-deb &&
  sudo apt install ./arca-fabric-controller_*_amd64.deb ./arca-fabric-cli_*_amd64.deb
sudoedit /etc/arca-fabric/controller.env
sudo systemctl enable --now arca-fabric-controller
```

起動前に、各サービスで共有する推測困難な `FABRIC_TOKEN` を設定してください。コントローラの初期設定はローカル接続専用です。別ノードから接続する場合は `FABRIC_LISTEN` に管理用アドレスを指定し、各エージェントの `FABRIC_CONTROLLER` に接続先を設定します。

| パッケージ | 設定・配置先 |
| --- | --- |
| `arca-fabric-controller` | `/etc/arca-fabric/controller.env` |
| `arca-fabric-cli` | `/usr/bin/fabricctl` |
| `arca-fabric-agent` | VPP と iproute2 を別途導入し、`/etc/arca-fabric/agent.env` に `FABRIC_NODE` と `FABRIC_UNDERLAY_IF` を設定 |
| `arca-fabric-router-agent` | arca-router 上の `/etc/arca-fabric/router-agent.env` に外部アドレス、ゲートウェイ、NAT プールを設定 |
| `arca-fabric-cni` | `/opt/cni/bin/fabric-cni` に配置。`/usr/share/doc/arca-fabric-cni/10-arca-fabric.conf.example` を参考にランタイムを設定 |

サービス名はパッケージ名と同じです。設定後に各サービスを有効化し、更新後は手動で再起動してください。`apt remove` は設定を保持し、`apt purge` はパッケージの設定を削除します。コントローラの状態データは残ります。手動導入から移行する場合は、優先される `/etc/systemd/system` の既存ユニットを確認してください。

## tar.gz（Linux x86_64）

[v1.2.0 のバイナリをダウンロード](https://github.com/akam1o/arca-fabric/releases/download/v1.2.0/arca-fabric-v1.2.0-linux-amd64.tar.gz) · [SHA256SUMS](https://github.com/akam1o/arca-fabric/releases/download/v1.2.0/SHA256SUMS) · [リリース一覧](https://github.com/akam1o/arca-fabric/releases)

両方のファイルを同じディレクトリに保存し、次のコマンドでチェックサムを検証してから、5 つの実行ファイルを `bin/` に展開します。

```sh
sha256sum -c SHA256SUMS && tar -xzf arca-fabric-v1.2.0-linux-amd64.tar.gz
```

展開後は[デプロイ](#デプロイ)に進んでください。Compute ノードには別途 VPP が必要です。

## 目的別ガイド

- **初めて試す**：[ビルドとテスト](#ビルドとテスト) → [デプロイ](#デプロイ) → [最初の VPC](#最初の-vpc) → [E2E ラボ検証](#e2e-ラボ検証)
- **DNS を設定する**：[プロバイダの設定例・必要な認証情報・PTR 対応表](docs/dns-providers.ja.md)
- **構成を検討する**：[ラボ構成と再現手順](docs/lab.ja.md) · [性能・障害復旧の測定結果](docs/scale.ja.md) · [実装と検証の詳細](docs/features.ja.md)
- **変更点を確認する**：[v1.2.0](docs/release-v1.2.0.ja.md) · [v1.1.0](docs/release-v1.1.0.ja.md) · [v1.0.0](docs/release-v1.0.0.ja.md) · [ロードマップ](ROADMAP.ja.md)

## 主な機能

- **VPC ネットワーク**：VXLAN、FRR による BGP EVPN Type 2/3、分散ルーティング、ステートフルなセキュリティグループ。別々の VPC で同じ IPv4 アドレス範囲を使えます。
- **外部接続**：VPC ピアリング、`arca-router` による NAT44 と Floating IP。`fabric-router-agent` がルーター設定を同期します。
- **ワークロード連携**：QEMU vhost-user、Multus、k3s でのプライマリ CNI、Kubernetes NetworkPolicy の変換、Neutron ML2、Terraform。
- **運用**：監査ログ、Prometheus メトリクス、JSON ファイルまたは PostgreSQL への状態保存、etcd によるリーダー選出と keepalived による仮想 IP の切り替え。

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
  VPP n1 ═════ VXLAN ═════ VPP n2
     │           │
  テナント TAP / netns または KVM TAP
```

- VPC ごとに VPP の VRF テーブルを割り当てます。Subnet ごとに一意の VNI、VPP ブリッジドメイン、分散ゲートウェイとして使うループバック BVI を作成します。
- ある VPC に Port を持つ Compute は、その VPC の VRF と、稼働する全 Subnet のゲートウェイ BVI を作成します。VXLAN トンネルはその VPC に参加する全ノード間に張ります。
`netns` は専用ネットワーク名前空間内で設定し、`kvm` はホスト名前空間に残し、`vhost` は QEMU 用の VPP vhost-user サーバソケットを作成します。
- Security Group はステートフルな VPP ACL に変換します。Egress ルールは TAP input、Ingress ルールは TAP output に適用し、一致しない通信は拒否します。
- Route Table は Subnet ごとに持ちます。`blackhole` ルートは許可ルールより先に TAP input の拒否ルールへ変換します。`local` ルートは VPC CIDR を表します。
- エージェントは予約範囲の VPP オブジェクトを管理します。TAP ID は 1000 以降、VRF テーブルは 1000 以降、ブリッジドメイン／VNI とゲートウェイループバックは 10000 以降、netns 名は `fabric-` で始まります。

## ビルドとテスト

5 つの実行ファイルをまとめてビルドするには Linux と Go 1.24 以上が必要です。

```bash
make test
make build
```

`bin/` に `fabric-controller`、`fabric-agent`、`fabricctl`、`fabric-cni`、`fabric-router-agent` が生成されます。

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

QEMU 仮想マシンには `--type vhost` で Port を作成します。エージェントは `/run/vpp/fabric-vhost-<TapID>.sock` に VPP の vhost-user サーバソケットを作成し、インターフェースを Port の VNI にブリッジ接続します。VPP がゲストメモリをマップするため、共有メモリバックエンドが必要です。

```bash
qemu-system-x86_64 -enable-kvm -cpu host -m 256M \
  -object memory-backend-memfd,id=mem,size=256M,share=on -numa node,memdev=mem \
  -chardev socket,id=char0,path=/run/vpp/fabric-vhost-1073.sock \
  -netdev vhost-user,chardev=char0,id=net0 \
  -device virtio-net-pci,netdev=net0,mac=02:00:00:00:04:31 ...
```

ゲスト NIC には Port の MAC アドレスを設定し、ゲストの MTU を 1450 に設定してください。`--type kvm` は確認用のホスト TAP `fabric<TapID>` を作成しますが、VPP が保持する TAP を QEMU が直接開くと `Device or resource busy` になるため、実運用の QEMU 接続には `vhost` を使用します。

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

## Kubernetes CNI（Multus）

`fabric-cni` は CNI の ADD/DEL/CHECK/VERSION を実装します。Pod の接続ごとに Port を作成し、Pod の netns を `/var/run/netns` 配下の名前付きエイリアスへバインドマウントし、エージェントの適用リビジョンを待ってインターフェースと IP の結果を返します。DEL は冪等で IP を再利用可能にし、ADD が失敗した場合は Port とエイリアスをロールバックします。

コンテナランタイムが CNI バイナリを探す場所にプラグインを配置します。k3s の例:

```bash
sudo install -m 0755 bin/fabric-cni /var/lib/rancher/k3s/data/cni/fabric-cni
```

各ノードの hostname を登録し（`fabricctl node update node1 --hostname <hostname>`）、共通の `deploy/kubernetes/fabric-nad.yaml` をトークンと Subnet を置き換えて適用し、Pod に `k8s.v1.cni.cncf.io/networks: fabric` を指定します。CNI プラグインは Multus の `KUBERNETES_NODE_NAME` 環境変数またはホスト名からノードを解決します。従来のノード別 `fabric-nad-node1.yaml`／`fabric-nad-node2.yaml` も残しています。プラグインが作成する名前付きエイリアスをエージェントから参照できるよう、Multus にはホストの `/run/netns` をマウントする必要があります。

Kubernetes なしでも `scripts/e2e-cni.sh` で CNI プラグインを直接検証できます。

## BGP EVPN Type 3 による VTEP 自動学習

各ノードに BGP ピア用の管理 IP を登録してから EVPN を有効化します（VTEP アドレスはアンダーレイ IP のままです）。

```bash
F="fabricctl --server http://127.0.0.1:8080"
$F node update node1 --management-ip 192.168.1.37
$F node update node2 --management-ip 192.168.1.38
$F evpn enable --asn 65000
```

エージェントは Subnet VNI ごとに Linux のダミー VXLAN ヘルパーを作成し、FRR `bgpd` に `address-family l2vpn evpn` と `advertise-all-vni` を設定します。`show evpn vni <vni> json` と `show evpn mac vni <vni> json` をポーリングし、学習したリモート VTEP に合わせて VPP の VXLAN トンネルを作成・削除し、ローカル Port の MAC を Linux ブリッジのダミーポートへ登録して Type 2 広告し、リモート Type 2 MAC を VPP の L2 FIB に登録・削除します。ノードで FRR を停止すると EVPN 経路が撤回され、対向ノードは対応する VPP トンネルとリモート MAC を削除します。

BGP EVPN の制御プレーンはフルメッシュです。ラボの VPP 26.10 CLI では VXLAN トンネルポートへスプリットホライズングループを適用できなかったため、3 ノードでの BUM ループを避ける目的で VXLAN データプレーンはハブ＆スポーク構成（名前順の先頭ノードをハブ）にしています。

無効化は `fabricctl evpn disable` です。

## arca-router による外部ゲートウェイ

VPC はトランジット Subnet を介して外部の `arca-router` に接続できます。

```bash
F="fabricctl --server http://127.0.0.1:8080"
$F subnet create transit --vpc vpc-a --cidr 10.40.255.0/29
$F port create p-transit --subnet transit --ip 10.40.255.3 --node node1 --type kvm
$F gateway create gw1 --vpc vpc-a --transit-subnet transit --router-ip 10.40.255.2
```

ルータの内側インターフェースは `10.40.255.2/29`、Fabric のゲートウェイ BVI は `10.40.255.1/29` を使用します。Fabric エージェントは VPC VRF に `0.0.0.0/1` と `128.0.0.0/1` の 2 本のハーフルートを `10.40.255.2`（`loop<VNI>`）向けに設定します。`p-transit` のホスト TAP は Port の `bridge` フィールド（`--bridge br-fabric-ext`）で `br-fabric-ext` に接続します。

`arca-router` 側では内側／外側インターフェース、VPC CIDR への静的ルート、NAT44 を設定します。

```text
set interfaces ge-0/0/0 unit 0 family inet address 10.40.255.2/29
set interfaces ge-0/0/1 unit 0 family inet address 10.99.0.2/24
set routing-options static route 0.0.0.0/0 next-hop 10.99.0.1
set routing-options static route 10.40.0.0/16 next-hop 10.40.255.1
set forwarding-options nat44 inside-interface ge-0/0/0
set forwarding-options nat44 outside-interface ge-0/0/1
set forwarding-options nat44 pool-address 10.99.0.100
```

arca-router VM に `fabric-router-agent` をインストールして実行します（systemd ユニットは `deploy/systemd/`）。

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

検証したラボ構成と結果は [docs/lab.ja.md](docs/lab.ja.md) を参照してください。

## Floating IP

```bash
F="fabricctl --server http://127.0.0.1:8080"
$F floating-ip create fip1 --external-ip 10.99.0.101 --port <port-id>
$F floating-ip list
$F floating-ip delete fip1
```

`fabric-router-agent` が Floating IP ごとに VPP NAT44 静的マッピング（`tcp`、`udp`、`icmp`）を登録し、削除時に撤去します。外部アドレスは arca-router の外側インターフェース経由で到達可能である必要があります。

## VPC Peering

```bash
F="fabricctl --server http://127.0.0.1:8080"
$F peering create p1 --requester vpc-a --accepter vpc-b
$F peering accept p1

# 各 VPC のメイン Route Table に明示ルートが必要です。
$F route-table update rt-vpc-a --route 10.0.0.0/16=local --route 10.41.0.0/16=peering:p1
$F route-table update rt-vpc-b --route 10.41.0.0/16=local --route 10.0.0.0/16=peering:p1
```

CIDR が重複する VPC の Peering は拒否されます。ルートは対向 VPC のゲートウェイ BVI を `next-hop-table` に指定して各 VPC VRF に登録されます。明示的にルートした対向 VPC のみ到達可能なため、Peering は非推移です（A–B、B–C でも A–C は到達不可）。

## Terraform Provider

Provider は `terraform-provider-arca/` に独立した Go モジュールとしてあります。

```bash
cd terraform-provider-arca
go build -o terraform-provider-arca .
```

設定例:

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

リソース: `arca_vpc`、`arca_subnet`、`arca_port`、`arca_security_group`、`arca_route_table`、`arca_peering`、`arca_floating_ip`、`arca_load_balancer`。Terraform 予約語の `id` はリソース引数 `name` で指定します。

## Neutron 互換 API

コントローラは Neutron v2.0 互換の小さな API を公開しています。

- `GET/POST /v2.0/networks`、`GET/DELETE /v2.0/networks/{id}`（Fabric VPC。`cidr` は Fabric 拡張として必須）
- `GET/POST /v2.0/subnets`、`GET/DELETE /v2.0/subnets/{id}`（Fabric Subnet）
- `GET/POST /v2.0/ports`、`GET/DELETE /v2.0/ports/{id}`（Fabric Port。`binding:host_id` は Fabric ノード、`binding:profile` は `type`／`netns`／`ifname`／`bridge` を受け付け）

Fabric の Neutron ML2 メカニズムドライバ（`neutron/arca_ml2.py`）がこれらのエンドポイントを使用し、実 `neutron-server` 26.0.3 のラボで検証済みです。詳細は [docs/lab.ja.md](docs/lab.ja.md) を参照してください。

## API

`/healthz` と `/metrics` 以外のエンドポイントは `Authorization: Bearer <token>` が必要です。`--token`（または `FABRIC_TOKEN`）はブートストラップ用の admin 資格情報です。保存された資格情報には `admin`、1 テナントに限定される `tenant`、ノード単位で目標状態／状態報告と CNI の Port 操作に限定される `agent` のロールがあります。トークンは SHA-256 ハッシュで保存され、作成時とローテーション時にのみ返されます。admin 資格情報を作成した後、コントローラに `--disable-shared-token` を渡すとブートストラップトークンを拒否できます。

```bash
# 共有トークンで admin 資格情報を作成し、テナント資格情報を作成する
fabricctl credential create admin1 --role admin
fabricctl credential create cred-a --role tenant --tenant t1
fabricctl credential rotate cred-a
fabricctl credential delete cred-a
```

テナント資格情報は自テナントの VPC、Subnet、Port、Security Group、Route Table、Gateway、Floating IP、Peering のみ閲覧・変更できます。監査エントリには操作した資格情報、ロール、テナント、`X-Request-ID` が記録されます。

### プライベート DNS 連携（`arca-dns`）

VPC に `dns_zone`／`dns_reverse_zone`／`dns_provider`、Port に `dns_name` を設定できます。コントローラを `--dns-config <providers.json>`（または v1.1 の省略形 `--dns-url <arca-dns URL>`）で起動すると、A／PTR レコードのアウトボックスを変更時と定期（`--dns-interval`、`--dns-ttl`）に `arca-dns` または任意の Route 53／Cloudflare／Google Cloud DNS プロバイダへ同期します。Fabric が作成したゾーンは VPC 削除時に削除し、既存ゾーンは保持して Fabric 管理レコードだけを削除します。プロバイダ停止中はレコードを `pending` のままにし、Port や転送をロールバックしません。状態は `GET /v1/dns/status` と `fabricctl dns status` で確認できます。設定・対応能力・制限は [docs/dns-providers.ja.md](docs/dns-providers.ja.md) を参照してください。

```bash
fabricctl vpc create vpc-a --tenant t1 --cidr 10.40.0.0/16 \
  --dns-zone vpc-a.internal. --dns-reverse-zone 1.40.10.in-addr.arpa.
fabricctl port create web --subnet sub-a --ip 10.40.1.10 --node node1 --dns-name web
fabricctl dns status
```

### VPC 内ロードバランサー連携（`arca-lb`）

ロードバランサーは Fabric Subnet の IPAM から VIP を割り当て、リスナーとバックエンドを arca-lb Controller v2 の mTLS REST API 経由で `VirtualIP` に変換します。バックエンドは Fabric Port を参照し、Port を削除するとロードバランサーから外れ、同じ IP で Port を再作成しても古いバックエンド同一性を引き継ぎません。コントローラを `--lb-url https://<arca-lb-rest>:9444`（と `--lb-tls-ca`／`--lb-tls-cert`／`--lb-tls-key`）で起動すると、変更時と定期（`--lb-interval`）に再同期します。障害中は VirtualIP を `pending` のままにし、Fabric Port をロールバックしません。arca-lb のヘルス状態は `GET /v1/lb/status` と Prometheus メトリクスで公開します。

```bash
fabricctl lb create web --vpc vpc-a --subnet sub-a \
  --listener 80/TCP --backend web-1:1 --backend web-2:1 \
  --hc-type tcp --hc-port 8080
fabricctl lb list
fabricctl lb status
```

HTTPS／mTLS は、コントローラに `--tls-cert`、`--tls-key`、必要ならクライアント証明書を要求する `--tls-client-ca` を指定して有効化します。クライアントは `--tls-ca`、`--tls-cert`、`--tls-key`（または `FABRIC_TLS_CA`／`FABRIC_TLS_CERT`／`FABRIC_TLS_KEY`、`fabric-cni` は設定ファイルの `tlsCA`／`tlsCert`／`tlsKey` も可）を受け付けます。コントローラの `--follow` クライアントは `--tls-ca`、`--tls-client-cert`、`--tls-client-key` を使用します。

| Method | Path | 用途 |
|---|---|---|
| GET | `/healthz` | 死活確認 |
| GET | `/metrics` | Prometheus メトリクス（認証不要） |
| GET | `/v1/audit` | 最近の変更操作の監査ログ（`?limit=N`、admin のみ） |
| POST/GET | `/v1/credentials` | API 資格情報の作成・一覧（admin のみ） |
| POST, DELETE | `/v1/credentials/{id}/rotate`, `/v1/credentials/{id}` | 資格情報のローテーション・失効（admin のみ） |
| GET | `/v1/dns/status` | プライベート DNS のアウトボックス／ゾーン収束状態（admin のみ） |
| POST/GET | `/v1/load-balancers` | VPC 内ロードバランサーの作成・一覧 |
| GET/PUT/DELETE | `/v1/load-balancers/{id}` | ロードバランサーの取得・更新・削除 |
| GET | `/v1/lb/status` | arca-lb VirtualIP の収束／ヘルス状態（admin のみ） |
| POST/GET | `/v1/nodes` | Compute ノードの登録・一覧 |
| GET | `/v1/nodes/{node}/desired` | ノードごとの目標状態 |
| POST | `/v1/nodes/{node}/status` | エージェントの適用リビジョンと状態 |
| POST/GET | `/v1/tenants` | テナント |
| POST/GET, DELETE | `/v1/vpcs`, `/v1/vpcs/{id}` | VPC |
| POST/GET, DELETE | `/v1/subnets`, `/v1/subnets/{id}` | Subnet と VNI 割り当て |
| POST/GET, DELETE | `/v1/ports`, `/v1/ports/{id}` | Port、IPAM、Security Group の関連付け |
| GET | `/v1/nodes/{node}`, `/v1/subnets/{id}`, `/v1/ports/{id}` | CNI プラグインが使う単一リソース取得 |
| POST/GET, PUT, DELETE | `/v1/security-groups`, `/v1/security-groups/{id}` | ステートフル Security Group |
| POST/GET, PUT, DELETE | `/v1/route-tables`, `/v1/route-tables/{id}` | Subnet ごとの local／blackhole Route Table |
| POST/GET, DELETE | `/v1/gateways`, `/v1/gateways/{id}` | 外部 arca-router への VPC 接続 |
| GET/PUT | `/v1/evpn` | BGP EVPN Type 2/3 の有効化・無効化 |
| POST/GET, DELETE | `/v1/floating-ips`, `/v1/floating-ips/{id}` | Floating IP（1:1 静的 NAT） |
| POST/GET, DELETE | `/v1/peerings`, `/v1/peerings/{id}`, `POST /v1/peerings/{id}/accept` | 承認付き VPC Peering |
| GET | `/v1/state` | コントローラの全状態 |

## E2E ラボ検証

`scripts/e2e.sh` は両マイルストーンを確認します。Phase 1 は CIDR が重複する 2 つの VPC を作成し、同一 Subnet の通信、分離、MTU、削除、再作成、VPP 再起動後の復旧を確認します。Phase 2 は Subnet 間ルーティング、ステートフル Security Group（許可・拒否・戻り通信・ルール更新）、Subnet ごとの blackhole Route Table、同一 CIDR を持つ VPC の VRF 分離を確認します。リソース ID にプロセス ID を含め、終了時に削除するため繰り返し実行できます。

```bash
FABRIC_TOKEN=change-me PEER_SSH=debian@192.168.1.38 ./scripts/e2e.sh
```

## 既知の制限

- v1.2.0 のクラウド DNS アダプタはローカルの HTTP サーバーで検証しています。実際のクラウド環境での検証状況とゾーン作成の制約は[リリースノート](docs/release-v1.2.0.ja.md#既知の制限)を参照してください。
- EVPN Type 2/3 は 3 ノードで検証済みで、経路撤回・復旧・MAC 移動時の転送先切替を確認しています。VPP 26.10 CLI のスプリットホライズンが効かなかったため VXLAN データプレーンはハブ＆スポークです。フルメッシュ化・BUM 調整・重複 MAC 抑制は今後の課題です。`arca-router` は外部ゲートウェイとして使用していますが、まだ EVPN ルートサーバとしては使っていません。
- QEMU 接続は共有ゲストメモリを使う `vhost`（vhost-user）です。旧 `kvm`／TAP バインディングは QEMU に直接接続できません。
- ゲートウェイ IP は Subnet 内で共通ですが、ゲートウェイ MAC は L2 VXLAN の MAC 移動によるドロップを避けるためノードごとに異なります。Anycast ゲートウェイ MAC は今後対応します。
- Security Group の更新時に VPP ACL セッションをクリアするため、新規接続には新ルールが適用され、既存接続は中断される場合があります。
- KVM バインディングはホスト TAP を作成しますが、QEMU の起動・停止は手動管理です。
