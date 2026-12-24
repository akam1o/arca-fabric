# arca-fabric v0.7.0 リリースノート

[English](release-v0.7.0.md) | 日本語

v0.7.0 は Kubernetes／Neutron 統合マイルストーンを完了するリリースです。Fabric CNI はノード非依存のセカンダリ CNI および k3s の主 CNI として動作し、Kubernetes Service／DNS が Fabric Pod ネットワークと共存し、NetworkPolicy は Fabric Security Group で適用され、実 Neutron ML2 メカニズムドライバが Fabric の VPC／subnet／port ライフサイクルを駆動します。

## v0.6.0 以降の内容

- **ノード非依存 CNI**: `fabric-cni` は `KUBERNETES_NODE_NAME` またはホスト名から、登録済みノード hostname を使って Fabric ノードを解決します。統一 `fabric-nad.yaml` に `node` フィールドはありません。
- **Neutron 互換 API シム**: `/v2.0/networks`、`/v2.0/subnets`、`/v2.0/ports` を Fabric の VPC／subnet／port へ直接変換します。
- **k3s 主 CNI**: `--flannel-backend=none` と `fabric-cni` のみの構成で、Pod は Fabric IP を取得し、他クラスタの Pod へ Fabric EVPN 経由で到達します。
- **Service CIDR／DNS 共存**: KVM ホスト TAP の永続 IP／経路設定（`host_ip`、`host_routes`）、Pod→Service 戻り通信用のホスト TAP MASQUERADE、Fabric Pod CIDR に合わせた kube-proxy `--cluster-cidr` により、CoreDNS が ClusterIP `10.43.0.10:53` 経由で `kubernetes.default.svc.cluster.local` を解決します。
- **NetworkPolicy 適用**: `scripts/netpol_to_fabric_sg.py` によるルール変換、`PUT /v1/ports/{id}`（`fabricctl port update`）による稼働中 Port の Security Group 更新、`scripts/netpol_controller.py` による Kubernetes Pod IP の Fabric Port 対応付けと Port 単位 Security Group の適用を実装しました。
- **実 Neutron ML2 ドライバ**: `neutron/arca_ml2.py` は `neutron_lib.plugins.ml2.api.MechanismDriver` を継承し、ポートバインディングと network/subnet/port の post-commit イベントを Fabric API へ変換します。設定例 `deploy/neutron/` とともに実 `neutron-server` 26.0.3 へのロードを検証しました。
- **所有者の文書化**: 単体 Fabric、Multus、主 CNI k3s、Neutron 構成ごとの IPAM と Security Group の所有者を `docs/lab.ja.md` に記載しました。

## ラボ検証済み

- 3 ノードでの EVPN Type 2/3、経路撤回・復旧、MAC 移動
- arca-router 外部 NAT44 ゲートウェイ、ルータ設定自動化、Floating IP 作成・削除
- VPC Peering の通信と非推移性
- Terraform apply / 差分なし plan / destroy
- CNI ADD/DEL/CHECK、ロールバック、IP 再利用、ノード非依存 NAD
- 主 CNI k3s での Fabric EVPN 経由クラスタ間 Pod 間通信
- 主 CNI での CoreDNS による Service ClusterIP DNS 解決
- NetworkPolicy ライブ検証: Ingress デフォルト拒否で Pod 間 ping がブロックされ、`ipBlock 10.40.0.0/16` の許可で復旧（2/2 応答）
- 実 Neutron ML2 ライフサイクル: Neutron network/subnet/port 作成により、同じ UUID／IP／MAC の Fabric VPC／subnet／port が作成され、ポートバインディングは `vif_type=other`（`bound_drivers={"0":"arca"}`）になった
- Neutron 作成の vhost port（`neutron-vm-port`、`10.61.0.84`）で QEMU VM を起動し、`VM_READY` と Fabric ゲートウェイへの `PING_OK` を確認
- Neutron port/subnet/network 削除で Fabric の port/subnet/VPC と vhost ソケットが削除され、Neutron の network 一覧が空に戻った

## 既知の制限と今後の課題

- 主 CNI の Service 対応には kube-proxy と Fabric ホスト Service Gateway Port（`host_ip`／`host_routes`）が必要です。ラボでは Service CIDR をホスト TAP へ向ける VPP VRF ルートを手動設定しました。Service CIDR ルートの自動設定は今後の課題です。
- `scripts/netpol_controller.py` は `ipBlock`、TCP／UDP、数値ポートを変換し、pod/namespace セレクタを Pod の `/32` に解決します。SCTP、名前付きポート、`ipBlock.except` は黙って拡大せず警告付きでスキップします。
- `neutron/arca_ml2.py` は network/subnet/port ライフサイクルとポートバインディングを変換しますが、v0.7 では Neutron Security Group API を変換しません。Fabric Security Group が正本です（ラボ設定は `enable_security_group = False`）。
- EVPN の VXLAN データプレーンは VPP 26.10 CLI の SHG 挙動によりフルメッシュではなくハブ＆スポークです。
- arca-router ゲートウェイは 1 ルータあたり 1 ゲートウェイ対応です。削除・再作成後に Linux LCP アドレスの手動再同期が必要な場合があります。
- マルチリージョン、IPv6、BUM の完全な調整は v0.7.0 の対象外です。
