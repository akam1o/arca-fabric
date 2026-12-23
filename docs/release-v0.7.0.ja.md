# arca-fabric v0.7.0 リリースノート

[English](release-v0.7.0.md) | 日本語

v0.7.0 は、2 ノードの VPC データプレーンから、3 ノード EVPN Fabric、arca-router 外部ゲートウェイ、Terraform 自動化、ノード非依存 CNI、Kubernetes／Neutron 統合の土台へ拡張したリリースです。

## v0.3.0 以降の内容

- **v0.4.0**: Compute ノード上の FRR による BGP EVPN Type 2/3。3 ノードでの経路撤回・復旧・MAC 移動を検証。VPP 26.10 CLI のスプリットホライズンが効かなかったため、VXLAN データプレーンはハブ＆スポーク構成です。
- **v0.5.0**: `arca-router` 1.7.0 の NAT44 外部ゲートウェイ、`arca` の候補検証／コミットを使う `fabric-router-agent`、Floating IP（VPP NAT44 静的マッピングによる 1:1 静的 NAT）。
- **v0.6.0**: 双方承認・CIDR 重複拒否・明示ルート・非推移クロス VRF 転送を備えた VPC Peering、Terraform Provider（`arca_vpc`、`arca_subnet`、`arca_port`、`arca_security_group`、`arca_route_table`、`arca_peering`、`arca_floating_ip`）。
- **v0.7.0**:
  - ノード非依存 Multus CNI（`fabric-cni` が `KUBERNETES_NODE_NAME` または hostname からノードを解決）。
  - Neutron 互換 `/v2.0/networks`、`/v2.0/subnets`、`/v2.0/ports` API シム。
  - Neutron ML2 メカニズムドライバスケルトン（`neutron/arca_ml2.py`）。
  - 主 CNI ラボ: k3s を `--flannel-backend=none` とし `fabric-cni` のみを CNI に使用。Pod が Fabric IP を取得し、他クラスタの Pod へ Fabric EVPN 経由で到達。

## ラボ検証済み

- 3 ノードでの EVPN Type 2/3、撤回・復旧、MAC 移動
- arca-router 外部 NAT44 ゲートウェイ、ルータ設定自動化、Floating IP 作成・削除
- VPC Peering の通信と非推移性
- Terraform apply / 差分なし plan / destroy
- CNI ADD/DEL/CHECK、ロールバック、IP 再利用、ノード非依存 NAD
- Neutron 互換 API の作成・削除と ML2 ドライバスケルトンのフェイクコンテキスト試験
- 主 CNI でのクラスタ間 Pod 間通信

## 既知の制限と今後の課題

- 主 CNI での Service CIDR／DNS 共存と NetworkPolicy の挙動は未検証です。主 CNI ラボは `--disable-kube-proxy` で実施しました。
- Neutron ML2 ドライバスケルトンはフェイクコンテキストでのみ検証し、実 Neutron サーバーにはロードしていません。
- EVPN の VXLAN データプレーンは VPP CLI の SHG 挙動によりフルメッシュではなくハブ＆スポークです。
- arca-router ゲートウェイは 1 ルータあたり 1 ゲートウェイ対応です。削除・再作成後に Linux LCP アドレスの手動再同期が必要な場合があります。
- KVM 統合は QEMU vhost-user を使用します。旧 `kvm` TAP バインディングは確認用です。
- マルチリージョン、IPv6、BUM の完全な調整は v0.7.0 の対象外です。
