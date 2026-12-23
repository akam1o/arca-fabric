# 2 ノードでのラボ検証（v0.1・v0.2）

[English](lab.md) | 日本語

2026-12-23 に、Debian 13 の 2 VM と FD.io VPP 26.10 で検証しました。v0.1 の記録の後に v0.2 の追記があります。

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

## 補足

- VXLAN トンネルとテナント TAP の MTU は 1450 に設定し、1500 バイトのアウターパケットがアンダーレイに収まるようにしています。
- KVM バインディングの確認は TAP の作成と削除までです。QEMU ゲストの起動は自動テストに含めていません。ゲストには Port の MAC と MTU 1450 を設定してください。
- FRR はインストール済みですが未使用です。動的 EVPN は v0.4 のマイルストーンです。
- v0.2 では Subnet 内でゲートウェイ IP を共通にしつつ、ゲートウェイ MAC はノードごとに異なる値を使います。Anycast ゲートウェイ MAC は、ルーティングされたパケットがノード間の L2 VXLAN を通過する際に VPP の L2 MAC 移動でドロップされたため、L3 設計を含む今後の対応としました。
- Security Group を更新すると、そのノードの管理対象 VPP オブジェクトを再作成し ACL セッションをクリアしますが、既存の `netns` は保持するため、テスト用 HTTP サーバのようなテナントプロセスは継続します。
