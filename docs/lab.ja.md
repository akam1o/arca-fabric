# 2 ノードでのラボ検証（v0.1・v0.2・v0.3）

[English](lab.md) | 日本語

2026-12-23 に、Debian 13 の 2 VM と FD.io VPP 26.10 で検証しました。v0.1 の記録の後に v0.2、v0.3 の追記があります。

## 環境

| 項目 | node1 | node2 |
|---|---|---|
| 管理 IP | 192.168.1.37 | 192.168.1.38 |
| ホスト名 | debian13fabric01 | debian13fabric02 |
| OS | Debian 13 (trixie)、カーネル 6.12.121 | 同左 |
| VPP | 26.10.0-50~gde40ce430 | 同左 |
| アンダーレイ NIC | 分離された Proxmox ブリッジ上の `ens19` | 同左 |
| アンダーレイ IP | 10.255.0.1/30 | 10.255.0.2/30 |

管理 NIC は Linux カーネルが保持します。VPP は `ens19` のホストインターフェースを作成し、VXLAN に `10.255.0.0/30` を使用します。

## トポロジ

```text
VPC A (10.0.0.0/16), Subnet 10.0.1.0/24, VNI 10000
  node1 fabric-1000  10.0.1.10  MAC 02:00:00:00:03:e8
  node2 fabric-1001  10.0.1.11  MAC 02:00:00:00:03:e9

VPC B (10.0.0.0/16), Subnet 10.0.1.0/24, VNI 10001
  node1 fabric-1002  10.0.1.10  MAC 02:00:00:00:03:ea
  node2 fabric-1003  10.0.1.11  MAC 02:00:00:00:03:eb
  node2 fabric-1004  10.0.1.12  MAC 02:00:00:00:03:ec
```

両 VPC は同じ CIDR を使用します。各 Subnet には個別の VNI とブリッジドメインがあります。

## 結果

| 確認項目 | 結果 |
|---|---|
| A: `fabric-1000` からノード間で `10.0.1.11` へ ping | 2/2 応答 |
| B: `fabric-1002` からノード間で `10.0.1.11` へ ping | 2/2 応答 |
| A から B 専用アドレス `10.0.1.12` へ ping | 0 応答（分離） |
| B: `fabric-1002` から `10.0.1.12` へ ping | 2/2 応答 |
| A が `10.0.1.11` で観測した ARP MAC | `02:00:00:00:03:e9`（B ではなく A の対向） |
| B が `10.0.1.11` で観測した ARP MAC | `02:00:00:00:03:eb`（B の対向） |
| DF 付き ping、ペイロード 1422（IP パケット 1450） | 成功 |
| DF 付き ping、ペイロード 1423（IP パケット 1451） | `Message too long` で失敗 |
| Port A2 を削除 | A から `10.0.1.11` へ到達不可。node2 の netns と VPP TAP を削除 |
| Port A2 を再作成 | A から再作成 Port へ到達可能 |
| node2 で VPP を再起動 | エージェントが欠落を検出して再適用し、A から到達可能に復旧 |
| KVM Port の作成・削除 | ホスト名前空間に TAP `fabric1005` を作成し VNI 10000 へブリッジ。削除時に除去 |

ユニットテスト（`go test ./...`）は、IPAM、CIDR が重複する VPC、VNI 割り当て、目標状態生成、ステートストア永続化、HTTP API のステータスコード、トークン認証を対象にしています。

## 再現方法

両ノードに VPP 26.10、`fabric-controller`／`fabric-agent`、systemd ユニットを [README.ja.md](../README.ja.md) の手順で導入します。`ens19` はホスト IP を持たない分離 L2 ブリッジに接続します。

```bash
# node1
FABRIC_TOKEN=dev-token PEER_SSH=debian@192.168.1.38 ./scripts/e2e.sh
```

スクリプトは一意なリソースを作成し、通信・復旧の全項目を確認した後、終了時に Port、Subnet、VPC を削除します。

## v0.2 の追記

同じ `scripts/e2e.sh` が、v0.1 の全項目に加えて Phase 2 を実行します。

### トポロジ

```text
VPC C (10.30.0.0/16), VRF 1000
  Subnet 10.30.1.0/24, VNI 10017, ゲートウェイ 10.30.1.1
    node1 fabric-...-c1  10.30.1.10  Security Group: Egress 全許可、Ingress なし
  Subnet 10.30.2.0/24, VNI 10018, ゲートウェイ 10.30.2.1
    node2 fabric-...-c2  10.30.2.10  Security Group: Ingress ICMP + TCP/8080、Egress 全許可
    node2 fabric-...-c4  10.30.2.11  Security Group なし
  Subnet 10.30.3.0/24, VNI 10019, Route Table rt-block（10.30.2.0/24 を blackhole）
    node1 fabric-...-c3  10.30.3.10  Security Group: Egress 全許可、Ingress なし

VPC D (10.30.0.0/16), VRF 1001, VPC C と同じ Subnet／CIDR
  node1 fabric-...-d1  10.30.1.10
  node2 fabric-...-d2  10.30.2.10
```

### 結果

| 確認項目 | 結果 |
|---|---|
| p-c1 (`10.30.1.10`) から p-c4 (`10.30.2.11`) へ Subnet・ノードをまたいで通信 | 応答あり（分散ゲートウェイによるルーティング） |
| p-c1 から p-c2 (`10.30.2.10`) へ ICMP 許可で ping | 応答あり |
| p-c1 から p-c2 の TCP/8080 へ HTTP GET | HTTP 200 |
| p-c2 から p-c1 へ ping（p-c1 に Ingress ルールなし） | 拒否 |
| 許可された HTTP の戻り通信 | ステートフル ACL セッションで成功 |
| sg-web の Ingress を TCP/8080 のみに更新 | 新規 ICMP ping は失敗、新規 HTTP GET は 200 |
| p-c1（メイン Route Table）から p-c4 へ ping | 応答あり |
| p-c3（rt-block で 10.30.2.0/24 を blackhole）から p-c4 へ ping | 拒否 |
| VPC D: d1 から d2 (`10.30.2.10`) へ ping | 応答あり |
| VPC D: d1 から VPC C 専用の `10.30.2.11` へ ping | 拒否（VRF／VNI 分離） |

Phase 2 後の VPP には、各ノードに VRF テーブル `1000`／`1001`、Subnet ごとのゲートウェイループバック、双方向の VXLAN トンネル、Port TAP のステートフル ACL が存在します。`scripts/e2e.sh` は終了時に作成した Port、Subnet、Route Table、Security Group、VPC、テナントを削除します。

## v0.3 の追記: CNI、Multus、KVM vhost-user

### ソフトウェア

| コンポーネント | バージョン |
|---|---|
| k3s | v1.37.4+k3s1（node1 が server、node2 が agent） |
| Multus | rke2-multus chart、hardened-multus-cni v4.3.2 |
| CNI プラグイン | 本リポジトリの `fabric-cni` |
| QEMU | 10.0.13、KVM 有効、`vhost-user` NIC |
| ゲスト | Debian 6.12.121 カーネル + busybox の最小 initramfs |

### CNI 単体確認

`scripts/e2e-cni.sh` は Kubernetes なしで、2 つの名前空間を Pod の代わりに使って確認します。

- node1 と node2 で ADD し、それぞれ `net1` と `10.50.1.0/24` の一意な IP を返す
- CNI エンドポイント間のノード間 ping が成功する
- Port が存在する間は CHECK が成功する
- DEL を 2 回実行しても成功し、次の ADD で解放された IP が再利用される
- 存在しない Subnet を指定した ADD は失敗し、Port を残さない

### Kubernetes + Multus

- 両ノードの `/var/lib/rancher/k3s/data/cni/fabric-cni` に `fabric-cni` を配置しました。
- Multus DaemonSet にホストの `/run/netns` を `/var/run/netns` と `/run/netns` へマウントするパッチを入れました。プラグインが Pod サンドボックスの名前付き名前空間エイリアスを作成し、Fabric エージェントがそのエイリアスを設定するためです。
- ノードごとの NetworkAttachmentDefinition `fabric-node1` と `fabric-node2` が同じ Fabric Subnet を使用します。
- node1 の Pod `fabric-pod-1` は `net1 10.40.1.4/24`、node2 の Pod `fabric-pod-2` は `net1 10.40.1.5/24` を取得しました。
- `kubectl exec fabric-pod-1 -- ping 10.40.1.5` がノード間で 3/3 成功しました。

### 同じ VPC への KVM VM 接続

- `10.40.1.50` に `type: vhost` の Port を作成しました。
- VPP は `/run/vpp/fabric-vhost-<tap_id>.sock` に vhost-user サーバソケットを作成しました。
- QEMU は `-object memory-backend-memfd,id=mem,size=256M,share=on -numa node,memdev=mem` と `-netdev vhost-user,chardev=char0,id=net0` で接続しました。VPP が virtio リングをマップするため、共有ゲストメモリが必要です。
- ゲストは `10.40.1.50/24` とデフォルトゲートウェイ `10.40.1.1` を設定しました。
- `fabric-pod-1`（node1）から VM への ping: 3/3 応答。
- `fabric-pod-2`（node2）から VM への ping: Fabric VXLAN を越えて 3/3 応答。

### v0.3 の補足

- 旧 `kvm` バインディングはホスト TAP を作成しますが、VPP が保持する TAP を QEMU が直接開くと `Device or resource busy` になります。実際の QEMU ゲストには `type: vhost` を使用してください。
- Multus は独自のマウント名前空間内で CNI プラグインを実行するため、DaemonSet にホストの netns ディレクトリのマウントが必要です。本ラボではパッチとして適用しています。
- hardened Multus イメージには iproute2 がないため、`fabric-cni` はコンテナ内で `ip` を実行せず、コントローラの適用リビジョンを待って完了を判定します。
- `arca-router` は v0.3 のデータプレーンでも未使用です。外部ゲートウェイ／NAT との統合は v0.5 のマイルストーンです。

## arca-router 外部ゲートウェイ（v0.5 初期スライス）

### トポロジ

```text
Fabric VPC vc (10.40.0.0/16), VRF 1009
  Pod fabric-pod-2 net1 10.40.1.5/24（node2）
  KVM VM vm-vhost      10.40.1.50/24（node1、vhost-user）
  トランジット Subnet 10.40.255.0/29、VNI 10034
    Fabric ゲートウェイ 10.40.255.1/29（node1/node2 の BVI loop10034）
    p-transit（kvm）    10.40.255.3  ホスト TAP を br-fabric-ext 経由でブリッジ
    arca-router 内側    10.40.255.2/29

arca-router VM（192.168.1.39、arca-router 1.7.0、VPP 26.10、FRR 10.3）
  ge-0/0/0 = 内側 10.40.255.2/29（vmbr111 -> node1 net2 -> br-fabric-ext）
  ge-0/0/1 = 外側 10.99.0.2/24（vmbr112、外側ピア 10.99.0.1）
  静的ルート 10.40.0.0/16 via 10.40.255.1
  静的デフォルト via 10.99.0.1
  NAT44 inside ge-0/0/0、outside ge-0/0/1、プール 10.99.0.100
```

ラボでは、VPP/LCP の外側インターフェース経由のデフォルトルートを有効にするため、ルータ VM の管理 NIC（`eth0`）のデフォルトルートを削除しました。`arca-routerd` は必要な VPP 起動プラグイン（`linux_cp`、`linux_nl`、LCP 同期）付きで実行しています。

### 結果

| 確認項目 | 結果 |
|---|---|
| `fabric-pod-2` から `10.40.1.50`（KVM vhost-user VM）へ ping | 2/2 応答 |
| `fabric-pod-2` から `10.99.0.1`（外側ピア）へ ping | 2/2 応答 |
| `arca show nat44 sessions` | ICMP セッション `10.40.1.5 -> 10.99.0.100 -> 10.99.0.1` |
| Fabric VRF デフォルトルート | `0.0.0.0/0 table 1009 via 10.40.255.2 loop10034` 解決済み |
| `p-transit` ホスト TAP + `br-fabric-ext` + `vmbr111` + ルータ `ens19` | Fabric VXLAN トランジット VNI とルータ内側ポートの L2 ハンドオフ |

### 補足

- Fabric コントローラが Gateway オブジェクト、トランジット IP の予約、VPC VRF のデフォルトルートを管理します。`fabric-router-agent` が `arca-router` の内側インターフェース、VPC への静的ルート、NAT44 設定を `arca` の restore／commit で適用します。Linux ブリッジへのハンドオフは Port の `bridge` バインディングで自動接続します。
- Fabric エージェントは `0.0.0.0/1` と `128.0.0.0/1` の 2 本のハーフルートを、トランジット Subnet のゲートウェイループバック上のルータ IP 向けに設定します。この VPP ビルドでは非デフォルト VRF の `0.0.0.0/0` ルートが VPP のデフォルトドロップ経路に当たったため、ハーフルートで回避し、次ホップを VPC VRF 内に保っています。
- Gateway の削除・再作成後、router-agent のコミットで内側インターフェース／NAT44 設定が削除・復元され、Fabric エージェントがトランジット TAP を `br-fabric-ext` へ自動再接続し、Pod から `10.99.0.1` への通信が復旧しました。
- ここでは `arca-router` をルーティングと NAT44 に使用しています。静的 VXLAN を FRR/BGP EVPN に置き換え、`arca-router` を EVPN スピーカとして使うのは v0.4 のマイルストーンです。

## BGP EVPN Type 3 学習スライス

- BGP ピア用に各ノードへ `management_ip`（`192.168.1.37` / `192.168.1.38`）を登録しました。VTEP アドレスはアンダーレイ IP（`10.255.0.1` / `10.255.0.2`）のままです。
- `fabricctl evpn enable --asn 65000` により、エージェントが Linux ヘルパーデバイス（`fabric-underlay`、`fbr<VNI>`、`fvx<VNI>`、`fdm<VNI>`）を作成し、FRR `bgpd` に `address-family l2vpn evpn` と `advertise-all-vni` を設定しました。
- FRR 10.3 が管理ネットワーク上で iBGP EVPN セッションを確立し、node1 で VNI `10032`／`10034` のリモート VTEP `10.255.0.2`、node2 でリモート VTEP `10.255.0.1` を認識しました。
- Fabric エージェントは静的な対向設定ではなく `show evpn vni <vni> json` から VPP の VXLAN トンネルを作成しました。node1 は `vni 10032`／`10034` を `10.255.0.2` へ、node2 は両 VNI を `10.255.0.1` へ持ちました。
- EVPN で学習したトンネル上で Pod 間通信（`10.40.1.5` → `10.40.1.4`）と arca-router ゲートウェイ経由の外部通信（`10.40.1.5` → `10.99.0.1`）が成功しました。
- node2 で FRR を停止すると Type 3 経路が撤回され、node1 は両 VPP トンネルを削除し、Pod 間通信が失敗しました。FRR を再起動するとポーリング間隔内に両トンネルと通信が復旧しました。

Type 2 の MAC 広告も検証しました。エージェントがローカル Port の MAC を `fdm<VNI>` の静的 FDB エントリへ反映し、FRR が Type 2 MAC/IP 経路を広告、対向ノードはリモート MAC を VXLAN トンネルインターフェース上の静的エントリとして VPP の L2 FIB に登録します。node2 の FRR を停止すると Type 3 と Type 2 の両方が撤回され、node1 はトンネルとリモート MAC を削除しました。FRR を再起動すると両方と Pod 通信が復旧しました。

### 3 ノード EVPN 試験

3 台目の Compute `node3`（`192.168.1.40`、アンダーレイ `10.255.0.3/24`）を追加し、node1/node2 のアンダーレイを `/24` に広げました。node3 に Port `p3`（`10.40.1.60`）を作成して Subnet `sc` に参加させました。

- 3 ノードすべてが iBGP EVPN セッション（各 2 ピア）を確立し、3 VTEP を相互学習しました。
- VXLAN フルメッシュでは BUM フラッディングループが発生しました（VPP の `shg` CLI フラグが SHG 列に反映されませんでした）。エージェントは名前順先頭ノードを EVPN ハブとし、スポークからハブへの VXLAN トンネルのみ作成する構成に変更しました。BGP EVPN 制御プレーンはフルメッシュのままです。
- Pod1（`10.40.1.4`）、Pod2（`10.40.1.5`）、node3 の `p3`（`10.40.1.60`）が相互に通信でき、Pod2 から arca-router 経由の外部 `10.99.0.1` への通信も成功しました。
- node2 の FRR を停止すると node1 から node2 向けのトンネルとリモート MAC だけが削除され、Pod1→`p3` は継続、Pod2 は到達不可となりました。FRR 再起動で node2 と Pod2→`p3` が復旧しました。
- MAC 移動: `p-move`（`10.40.1.70`、MAC `02:00:00:00:00:70`）を node1 に作成して node3 から ping 後、削除して同じ MAC/IP で node2 に再作成しました。node3 の FRR は MAC のリモート VTEP を `10.255.0.2` に変更し、`p3` からの ping が新しい配置先へ到達しました。

## VPC Peering スライス

- VPC `vpeer`（`10.41.0.0/16`、VRF 1012）と Subnet `speer`、node1 上の Port `ppeer`（`10.41.1.10`）を作成し、`vc` と `vpeer` 間の Peering `p1` を `pending` → `active` にしました。
- メイン Route Table に明示ルートを追加しました。`rt-vc` に `10.41.0.0/16` target `peering:p1`、`rt-vpeer` に `10.40.0.0/16` target `peering:p1` です。
- エージェントが VPC VRF 1009 に `via 10.41.1.1 next-hop-table 1012`、VRF 1012 に `via 10.40.1.1 next-hop-table 1009` のクロス VRF ルートを登録しました。
- `ppeer` から Pod1（`10.40.1.4`）、Pod2（`10.40.1.5`）、node3 の `p3`（`10.40.1.60`）へ到達しました。
- 非推移性: 3 つ目の VPC `vthird`（`10.42.0.0/16`）を `vpeer` と Peering `p2` で接続し、`vpeer`↔`vthird` のみルートを追加しました。`ppeer` は `vthird`（`10.42.1.10`）へ到達しましたが、`vc` の Pod1 は `rt-vc` に `10.42.0.0/16` のルートがないため到達できませんでした。

## Floating IP スライス

- 外部 `10.99.0.101` を Pod2 の Port `10.40.1.5` へ対応付ける `fip1` を作成しました。
- `fabric-router-agent` が arca-router に VPP NAT44 静的マッピング（`tcp`、`udp`、`icmp`）を登録しました。
- 外側ホスト `10.99.0.1` から `10.99.0.101` へ ping が成功しました（2/2）。
- `fip1` を削除すると静的マッピングが撤去され、`10.99.0.101` へ到達できなくなりました。

## Terraform Provider スライス

- `terraform-provider-arca/` から Provider をビルドし、Terraform 1.9.8 の `dev_overrides` で読み込みました。
- `terraform apply` で `arca_vpc`（`tf-vpc`、`10.43.0.0/16`）、`arca_subnet`（`tf-sub`）、`arca_port`（node3 の `tf-port`）、`arca_security_group`（`tf-sg`）を作成しました。
- 2 回目の `terraform plan -detailed-exitcode` は差分なし（exit 0）でした。
- `terraform destroy` で 4 リソースを削除し、コントローラから Terraform 作成の VPC／Subnet／Port／SG が消えたことを確認しました。

## ノード非依存 CNI スライス

- `fabricctl node update --hostname` で node1/node2/node3 に hostname（`debian13fabric01/02/03`）を登録しました。
- `node` フィールドなしの共通 `deploy/kubernetes/fabric-nad.yaml` を追加しました。
- `node` なしの CNI 設定と `KUBERNETES_NODE_NAME=debian13fabric01` で直接テストし、node1 を解決して `10.40.1.6` を割り当て、node1 上に `cni-54e031542878211c` を作成しました。DEL で Port と名前空間エイリアスが削除されました。

## Neutron 互換 API スライス

- `POST /v2.0/networks` で Fabric VPC `neutron-net`（`10.44.0.0/16`、VRF 1015、メイン Route Table `rt-neutron-net`）を作成しました。
- `POST /v2.0/subnets` で `neutron-sub`（`10.44.1.0/24`、VNI 10039、ゲートウェイ `10.44.1.1`）を作成しました。
- `binding:host_id=node3`、`binding:profile.type=netns` で `POST /v2.0/ports` し、`neutron-port`（`10.44.1.10`）を作成しました。GET で `status=ACTIVE` を確認しました。
- port/subnet/network の DELETE が 204 を返し、Fabric リソースが削除されました。

## 主 CNI ラボスライス

- node3 に `--flannel-backend=none --disable-kube-proxy` で k3s を導入し、`10-fabric.conflist` を `/etc/cni/net.d` と `/var/lib/rancher/k3s/agent/etc/cni/net.d` に配置しました（k3s の CNI バイナリは `/opt/cni/bin`）。
- `local-path-provisioner` が Fabric IP `10.40.1.11` を取得し、テスト Pod `primary-pod` が `10.40.1.12` を取得して、Fabric EVPN 経由で node2 クラスタの Pod2（`10.40.1.5`）へ到達しました（2/2 応答）。
- 主 CNI としての Pod 通信を確認しました。Service CIDR／DNS、NetworkPolicy、実 Neutron ML2 統合は以降のスライスで検証しています。

## Neutron ML2 ドライバスケルトンスライス

- `neutron/arca_ml2.py` に `ArcaMechanismDriver` を追加し、network/subnet/port の create/delete/update post-commit イベントを実装しました。
- 実コントローラに対してフェイクの Neutron コンテキストでドライバを直接実行し、`ml2-net`（`10.45.0.0/16`）、`ml2-sub`（`10.45.1.0/24`）、`ml2-port`（`10.45.1.10`、node3）を作成しました。`/v2.0/ports/ml2-port` で確認後、全リソースを削除しました。

## ホスト Service Gateway スライス

- KVM バインディングに `host_ip` と `host_routes` を追加しました。エージェントがホスト TAP 作成時に毎回適用するため、再適用後も設定が維持されます。
- `p-svc`（`10.40.1.200`、node3、`type=kvm`、`host_ip=10.40.1.200/32`、`host_route=10.40.0.0/16=10.40.1.1`）により、node3 ホストから Fabric Pod への経路を確保しました。
- kube-proxy に `--cluster-cidr=10.40.0.0/16` を設定すると API サーバーへの Service DNAT が動作し、CoreDNS が Ready になりました。
- エージェントが Pod／Service サブネット向けのホスト TAP MASQUERADE ルールを設定し、UDP Service DNAT の戻り通信を conntrack で逆変換できるようにしました。
- 主 CNI の Pod から ClusterIP `10.43.0.10:53` 経由で `kubernetes.default.svc.cluster.local` が `10.43.0.1` に解決されることを確認しました（BusyBox の `nslookup` は FQDN でないと検索ドメインを補完しない場合があります）。

## NetworkPolicy 変換スライス

- Kubernetes NetworkPolicy の ingress／egress ルールを Fabric Security Group ルールへ変換する `scripts/netpol_to_fabric_sg.py` を追加しました。
- サンプルポリシーで、`ipBlock` `10.0.0.0/16` の TCP/8080 ingress ルールが変換され、未解決の `podSelector` egress 対向は `0.0.0.0/0` へ拡大されず警告されることを確認しました。
- `PUT /v1/ports/{id}` と `fabricctl port update <id> --sg ...` を追加し、NetworkPolicy コントローラが既存 Port の Security Group を更新できるようにしました。エージェントは次回ポーリングで ACL を再適用します。
- `scripts/netpol_controller.py` を追加し、主 CNI の k3s クラスタでライブ検証しました。`app=target` を選択する Ingress デフォルト拒否ポリシーで `primary-pod-2` から `primary-pod` への ping がブロックされ、`ipBlock 10.40.0.0/16` を許可するよう変更して再実行すると ping が復旧しました（2/2 応答）。

## 実 Neutron ML2 スライス

- node1 に `neutron-server` 26.0.3 を導入し、ML2 を `mechanism_drivers = arca` に設定しました。スキーマ移行のため SQLite は MariaDB に変更し、スタンドアロン用の noauth ポリシーを使用しました。設定例は `deploy/neutron/` にあります。
- ドライバを `neutron.ml2.mechanism_drivers` のエントリーポイント（`arca = arca_ml2:ArcaMechanismDriver`）として登録しました。`ArcaMechanismDriver` は `neutron_lib.plugins.ml2.api.MechanismDriver` を継承し、`bind_port`（`vif_type=other`、`connectivity=l2`）を実装し、最初の Subnet で CIDR が得られた時点で Fabric VPC を作成して、network/subnet/port の create/delete を `/v2.0/*` へ変換します。
- Neutron network `neutron-e2e` と subnet `neutron-e2e-sub`（`10.60.0.0/24`）を作成すると、ドライバが Fabric VPC `04f9e5df-66b0-418c-8166-2693f60625bb`（VRF 1018）と subnet `8ab3c759-b7f8-41eb-bc46-09e7954b98ab`（VNI 10042）を作成しました。
- `binding:host_id=node3`、`binding:profile={"type":"kvm"}` で Neutron port `neutron-e2e-port` を作成すると、Neutron は `binding:vif_type=other`、`bound_drivers={"0":"arca"}` を返し、Fabric は同じ UUID／IP／MAC（`10.60.0.4`、`fa:16:3e:e1:1c:02`）を node3 の TAP 1109 として作成しました。
- Neutron network `neutron-vm-net`、subnet `10.61.0.0/24`、vhost port `neutron-vm-port`（`10.61.0.84`、`fa:16:3e:c5:09:91`）を node1 に作成しました。Fabric の vhost-user ソケットで QEMU ゲストを起動し、ゲストが `VM_READY` とゲートウェイ `10.61.0.1` への `PING_OK` を出力しました。
- Neutron の port／subnet／network を削除（すべて 204）すると、Fabric の port／subnet／VPC と vhost ソケットが削除され、Neutron の network 一覧も空になりました。

## IPAM と Security Group の所有者

| 構成 | IPAM の所有者 | Security Group／ポリシーの所有者 |
|---|---|---|
| 単体 Fabric（`fabricctl`／Terraform） | Fabric コントローラ | Fabric Security Group（VPP ACL へコンパイル） |
| Multus セカンダリ CNI（`fabric-cni`） | Fabric コントローラ（Subnet IPAM） | Fabric Security Group。Kubernetes NetworkPolicy は `netpol_controller.py` が同期した場合のみ Pod に反映 |
| 主 CNI k3s（`--flannel-backend=none`） | Pod IP は Fabric コントローラ。Service CIDR と ClusterIP／NodePort DNAT は kube-proxy、クラスタ DNS は CoreDNS | Fabric Security Group。`netpol_controller.py` が NetworkPolicy を Port 単位の Fabric SG へ変換 |
| Neutron ML2 | network/subnet/port の IP 割り当ては Fabric コントローラ。Neutron DB は API コピーを保持し、ドライバが最初の Subnet 作成時に Fabric VPC を作成 | Fabric Security Group。v0.7 の `arca_ml2.py` は Neutron Security Group API を変換しない（ラボ設定は `enable_security_group = False`） |

## v1.0 運用スライス

- 追記専用 JSONL の監査ログ（既定は state ファイル隣の `audit.log`、`-audit` で変更可）と `GET /v1/audit?limit=N` を追加しました。変更系 API 呼び出しとエラー応答について、時刻・メソッド・パス・ステータス・リモートアドレス・処理時間を記録します。エージェントの `/v1/nodes/{node}/status` ハートビートは除外し、Bearer トークンは記録しません。
- 認証不要の Prometheus メトリクス `GET /metrics` を追加しました。state リビジョン、リソース種別ごとの件数、ノード別の適用リビジョン／最終確認時刻／同期状態、メソッド・ステータス別 HTTP リクエスト数を出力します。
- 状態の永続化では、本体ファイルを置き換える前に直前の有効な状態を `state.json.bak` へ保存し、ディレクトリも fsync します。`OpenStore` は本体ファイルが欠損・破損している場合にバックアップから復旧して本体を書き戻し、`RecoveredFromBackup` を設定します。
- node1 でライブ検証しました: `/metrics` が state リビジョン、3 ノード、18 Port、ノード同期状態を報告し、テナント作成・削除がノード status ハートビートなしで `/v1/audit` と `audit.log` に記録されました。別のコントローラを一時 state で起動し、`state.json` を破損させた後に `t1`（リビジョン 2）を復旧し、警告ログ出力と有効な本体ファイルの書き戻しを確認しました。

## 補足

- VXLAN トンネルとテナント TAP の MTU は 1450 に設定し、1500 バイトのアウターパケットがアンダーレイに収まるようにしています。
- KVM バインディングの確認は TAP の作成と削除までです。QEMU ゲストの起動は自動テストに含めていません。ゲストには Port の MAC と MTU 1450 を設定してください。
- FRR はインストール済みですが未使用です。動的 EVPN は v0.4 のマイルストーンです。
- v0.2 では Subnet 内でゲートウェイ IP を共通にしつつ、ゲートウェイ MAC はノードごとに異なる値を使います。Anycast ゲートウェイ MAC は、ルーティングされたパケットがノード間の L2 VXLAN を通過する際に VPP の L2 MAC 移動でドロップされたため、L3 設計を含む今後の対応としました。
- Security Group を更新すると、そのノードの管理対象 VPP オブジェクトを再作成し ACL セッションをクリアしますが、既存の `netns` は保持するため、テスト用 HTTP サーバのようなテナントプロセスは継続します。
