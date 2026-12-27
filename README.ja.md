# arca-fabric

[English](README.md) | 日本語

arca-fabric は、KVM 仮想マシンと Kubernetes Pod を収容するためのセルフホスト型 VPC コントロールプレーンおよび VPP データプレーンです。VPC、Subnet、Port、ルーティング、Security Group、外部接続を VM とコンテナで共通のリソースモデルとして扱うことを目指します。

全体計画は [ROADMAP.ja.md](ROADMAP.ja.md) を参照してください。

## 現在の状態: v1.2.0

差し替え可能な DNS プロバイダと既知の制限は [v1.2.0 リリースノート](docs/release-v1.2.0.ja.md)、マルチテナント運用と連携は [v1.1.0 リリースノート](docs/release-v1.1.0.ja.md)、運用基盤は [v1.0.0 リリースノート](docs/release-v1.0.0.ja.md) を参照してください。v1.2 の計画は [v1.2 DNS プロバイダロードマップ](docs/roadmap-v1.2.ja.md) にあります。

## 機能

`v1.2.0` をタグ付け済みです。ロードマップの v1.2 までの全マイルストーンを実装しています。

- Compute ノード上の FRR を使った BGP EVPN Type 3（IMET）のリモート VTEP 学習と Type 2 の MAC 広告。有効化すると静的 VXLAN トンネルを作成せず、学習した VTEP に応じて VPP の VXLAN トンネルを作成・削除し、ローカル MAC を Linux ダミー／ブリッジ経由で広告、リモート MAC を FRR の状態から VPP の L2 FIB に登録・削除します。
- VPC のトランジット Subnet を `arca-router` の内側インターフェースへ接続する `Gateway` リソース。エージェントが VPC VRF にルータ経由のデフォルトルートを設定します。
- `fabric-router-agent` が arca-router VM 上で `/v1/router/desired` を読み、ルータの全設定を生成し、`arca` の候補検証とコミット（`restore configuration` + `commit check` + `commit`）で適用します。ゲートウェイ削除・再作成後も、内側 Linux LCP インターフェースの IPv4 アドレスを Fabric ゲートウェイに合わせて自動再同期します（`--lcp-resync`、既定で有効）。
- VPC Peering（双方承認 `pending` → `active`、CIDR 重複拒否、VPC メイン Route Table への明示ルート、非推移フォワーディング）。
- Floating IP（1:1 静的 NAT）。`fabric-router-agent` が arca-router の外側インターフェースに VPP NAT44 静的マッピングを登録・削除します。
- Terraform Provider `terraform-provider-arca`（VPC、Subnet、Port、Security Group、Route Table、Peering、Floating IP、Load Balancer）。
- ノード非依存 CNI: `node` フィールドなしの単一 NetworkAttachmentDefinition。`fabric-cni` は `KUBERNETES_NODE_NAME` またはホスト名から、コントローラに登録したノード hostname を使って Fabric ノードを解決します。
- Neutron 互換 API シム（`/v2.0/networks`、`/v2.0/subnets`、`/v2.0/ports`）。ML2 ドライバや結合試験向けに、network/subnet/port を Fabric の VPC/Subnet/Port へ変換します。
- 主 CNI ラボ: node3 の k3s を `--flannel-backend=none` とし、`fabric-cni` のみを CNI として構成。Pod は Fabric IP を取得し、EVPN 経由で他クラスタの Pod へ到達し、Service ClusterIP 経由の CoreDNS 名前解決と、Fabric Security Group による Kubernetes NetworkPolicy を動作させます。
- KVM Port バインディングでホスト TAP の IP・経路（`host_ip`、`host_routes`）、Pod→Service 戻り通信用の MASQUERADE ルール、および VPC VRF でホスト TAP の `host_ip` 経由に設定する経路（`vpp_routes`、Kubernetes Service CIDR のホスト Service Gateway 向けルート自動化）を永続設定します。
- 主 CNI ラボで Service ClusterIP 経由の DNS 解決（`kubernetes.default.svc.cluster.local` → `10.43.0.1`）を確認しました（CoreDNS `10.43.0.10`）。
- `neutron/arca_ml2.py`: Neutron ML2 メカニズムドライバ。network/subnet/port の post-commit イベントとポートバインディングを Fabric の Neutron 互換 API へ変換します。実 `neutron-server` 26.0.3 にロードして検証済みです。Neutron の network/subnet/port 作成・削除が Fabric の VPC/subnet/port ライフサイクルを駆動し、Neutron が作成した vhost port で起動した QEMU VM が Fabric ゲートウェイへ到達しました。スタンドアロン設定例は `deploy/neutron/` にあります。
- `scripts/netpol_to_fabric_sg.py`: Kubernetes NetworkPolicy の ipBlock／プロトコル／ポートルールを Fabric Security Group ルールへ変換します。SCTP、名前付きポート（`--named-port`）、`ipBlock.except`（複数 CIDR へ展開）に対応します。未解決のセレクタ対向は黙って広げず警告します。
- Port の Security Group 更新 API（`PUT /v1/ports/{id}`、`fabricctl port update <id> --sg ...`）により、NetworkPolicy コントローラが稼働中 Port のルールを変更できます。
- `scripts/netpol_controller.py`: kubectl で Kubernetes NetworkPolicy と Pod を取得し、Pod IP を Fabric Port へ対応付け、選択されたポリシー（pod/namespace セレクタを Pod の `/32` に解決、SCTP、Pod の containerPort から解決する名前付きポート、`ipBlock.except` に対応）を Port 単位の Fabric Security Group に変換して稼働中 Port を更新します。主 CNI の k3s クラスタでライブ検証済みで、Ingress デフォルト拒否で Pod 間 ping がブロックされ、`ipBlock 10.40.0.0/16` の許可で復旧しました。
- 単体 Fabric、Multus、主 CNI k3s、Neutron 構成それぞれの IPAM と Security Group の所有者を [docs/lab.ja.md](docs/lab.ja.md) に記載しています。
- v1.0 運用基盤: サイズローテーション（`-audit-max-bytes`、`-audit-max-files`）と時間ベース保持（`-audit-retain`）対応の監査ログ（`GET /v1/audit`）、Prometheus メトリクス（`GET /metrics`）、直前リビジョンの状態バックアップ／復旧（`state.json.bak`）。
- v1.0 ラボ計測ハーネス: `scripts/scale-test.sh` と `scripts/upgrade-test.sh`。テナント 50／VPC・Subnet 250／Port 120 までの API レイテンシ、収束時間、テナント間分離、スループット、パケットロス、再起動時間の計測結果は [docs/scale.ja.md](docs/scale.ja.md) に記載しています。インクリメンタルなエージェント再同期により 120 Port 収束 2.558 秒、エージェント再起動ロス 0% を達成しました。
- v1.0 コントローラのウォームスタンバイ: `fabric-controller --follow <primary-url> --failover-timeout <duration>` がプライマリ状態を複製し、プライマリ到達不能時に自動昇格します。`--fence-command` で昇格前のフェンシング処理を実行し、失敗時は昇格を中止します。昇格・フェンシング・昇格後の変更操作を検証済みです。
- v1.0 etcd リーダー選出: `--etcd-endpoints` で 3 メンバー etcd クラスタ上のコントローラ候補が選出に参加し、選出されたリーダーのみが API を提供します。リーダー就任時に状態を再読み込みし、リース喪失時にステップダウンします。
- v1.0 自動 VIP フェイルオーバー: `deploy/keepalived/` の設定がローカルコントローラの `/healthz` を監視し、正常なリーダーへ共有 VIP を移動します。VIP のみを指定したエージェントで 3.3〜4.6 秒の VIP フェイルオーバーを検証済みです。パラメータ化テンプレート、`scripts/install-ha-node.sh`、`deploy/systemd/arca-fabric-controller-ha.service` で etcd＋keepalived＋コントローラ構成をパッケージ化しています。
- インクリメンタルなエージェント再同期: 既存の TAP・loopback・ブリッジドメイン・VRF・静的トンネルを再同期間で保持し、不要なオブジェクトだけを削除、ルート差分も適用し、既存オブジェクトへの冗長な VPP CLI 呼び出しを省略します。120 Port 収束 2.558 秒、エージェント再起動ロス 0%、追加 TAP 80 個の高ファンアウト試験での VPP クラッシュなしを検証済みです。
- v1.0 PostgreSQL 状態バックエンド: `--database <dsn>` で状態 JSONB を PostgreSQL に保存し、直前リビジョンのバックアップ行を保持します。`--import-state` でファイル状態を移行でき、起動時に破損したメイン行をバックアップから復旧します。リーダーフェイルオーバーをまたぐ永続化と SQL 破損からの復旧を検証済みです。
- クライアント側フェイルオーバー: `fabric-agent`、`fabric-router-agent`、`fabric-cni` がカンマ区切りのコントローラ URL を受け付け、障害時に次のエンドポイントへ切り替えます。昇格したスタンバイへのエージェント実フェイルオーバーと自動復帰を検証済みです。
- `arca-router` 1.7.0 の NAT44 外部ゲートウェイを検証済み。Fabric の Pod がルータ経由で外部エンドポイントへ到達し、送信元がプールアドレスへ変換されます。コントローラからの Gateway 削除・再作成に追従してルータ設定も自動更新されます。

- バージョン付き JSON ステートストア、IPAM、VNI／VRF 割り当て、HTTP API を備えたコントローラ
- ノードごとの目標状態を FD.io VPP に反映するエージェント
- Compute 間の VXLAN トンネル（静的または EVPN 学習）。Subnet ごとに 1 つのブリッジドメインと VNI を割り当て
- 分散ルーティング: 各 Compute が VPC 用 VRF と稼働 Subnet ごとのゲートウェイ BVI を持ち、外部ルータなしで Subnet 間通信が可能
- VPP ACL の `permit+reflect` を使った、Port TAP 単位のステートフル Security Group
- `local` と `blackhole` を扱う Subnet ごとの Route Table
- VNI／ブリッジドメインと VPC VRF で分離された、異なる VPC 間での IPv4 CIDR 重複
- `netns`（ラボ用エンドポイント／CNI Pod 名前空間）、`kvm`（ホスト TAP）、`vhost`（QEMU vhost-user）を扱う共通 `Port` モデル
- Multus セカンダリネットワーク用の `fabric-cni` CNI プラグイン（ADD/DEL/CHECK、冪等な DEL、失敗時のロールバック）
- `fabricctl` CLI と systemd ユニット
- Debian 13 の 2 VM、VPP 26.10 で検証済み。v0.1 の通信・分離・復旧、v0.2 の Subnet 間ルーティング・Security Group・Route Table・VRF 分離、v0.3 の k3s + Multus による Pod 通信と同じ VPC への KVM vhost-user VM 接続を確認しています。詳細は [docs/lab.ja.md](docs/lab.ja.md) を参照してください。

v0.4 以降、Fabric のデータプレーンは FRR の BGP EVPN をリモート VTEP／MAC 学習に使用し、v0.5 以降は `arca-router` が外部 NAT44 ゲートウェイと Floating IP を提供します。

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
- Port は VPP TAP インターフェースとして作成します。`netns` は専用ネットワーク名前空間内で設定し、`kvm` はホスト名前空間に残し、`vhost` は QEMU 用の VPP vhost-user サーバソケットを作成します。
- Security Group はステートフルな VPP ACL に変換します。Egress ルールは TAP input、Ingress ルールは TAP output に適用し、一致しない通信は拒否します。
- Route Table は Subnet ごとに持ちます。`blackhole` ルートは許可ルールより先に TAP input の拒否ルールへ変換します。`local` ルートは VPC CIDR を表します。
- エージェントは予約範囲の VPP オブジェクトを管理します。TAP ID は 1000 以降、VRF テーブルは 1000 以降、ブリッジドメイン／VNI とゲートウェイループバックは 10000 以降、netns 名は `fabric-` で始まります。

## ビルドとテスト

Go 1.24 以上が必要です。

```bash
make test
make build
```

`bin/` に `fabric-controller`、`fabric-agent`、`fabricctl`、`fabric-cni` が生成されます。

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

## 既知の制限（v0.3）

- IPv4 のみ。Floating IP、VPC Peering は未実装です。
- 外部ゲートウェイは初期スライスです。Fabric コントローラは VPC のデフォルトルート設定とルータ用トランジット IP の予約を行いますが、`arca-router` の設定と L2 ハンドオフ用ブリッジはラボでは手動です。
- EVPN Type 2/3 は 3 ノードで検証済みで、経路撤回・復旧・MAC 移動時の転送先切替を確認しています。VPP 26.10 CLI のスプリットホライズンが効かなかったため VXLAN データプレーンはハブ＆スポークです。フルメッシュ化・BUM 調整・重複 MAC 抑制は今後の課題です。`arca-router` は外部ゲートウェイとして使用していますが、まだ EVPN ルートサーバとしては使っていません。
- CNI は Multus 経由のセカンダリネットワークです。Pod のクラスタ通信には別途プライマリ CNI が必要で、Fabric の主 CNI 化と Neutron ML2 連携は v0.7.0 向けの残課題です。
- ノード非依存の単一 NetworkAttachmentDefinition を追加しました（従来のノード別 NAD も例として残しています）。
- QEMU 接続は共有ゲストメモリを使う `vhost`（vhost-user）です。旧 `kvm`／TAP バインディングは QEMU に直接接続できません。
- ゲートウェイ IP は Subnet 内で共通ですが、ゲートウェイ MAC は L2 VXLAN の MAC 移動によるドロップを避けるためノードごとに異なります。Anycast ゲートウェイ MAC は今後対応します。
- 目標状態が変わるたびに、そのノードの管理対象 VPP オブジェクトを再作成するため通信が一時的に中断します。既存の `netns` は保持するため、ポリシー更新でテナントプロセスは停止しません。
- Route Table のターゲットは `local` と `blackhole` のみです。blackhole は Subnet 専用 VRF ではなく Port TAP の input ACL で適用します。
- Security Group の更新時に VPP ACL セッションをクリアするため、新規接続には新ルールが適用され、既存接続は中断される場合があります。
- コントローラの永続化は単一 JSON ファイルと直前リビジョンの `.bak` 復旧です。HA とデータベース対応は今後です。
- KVM バインディングはホスト TAP を作成しますが、QEMU の起動・停止は手動管理です。
- 管理通信は HTTP 上の bearer 資格情報です。コントローラとエージェント／CNI 間の mTLS は未実装です（v1.1 で対応予定）。
