# 実装とラボ検証の詳細（v1.0 まで）

[README](../README.ja.md) · [English](features.md) | [日本語](features.ja.md)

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
- 単体 Fabric、Multus、主 CNI k3s、Neutron 構成それぞれの IPAM と Security Group の所有者を [docs/lab.ja.md](lab.ja.md) に記載しています。
- v1.0 運用基盤: サイズローテーション（`-audit-max-bytes`、`-audit-max-files`）と時間ベース保持（`-audit-retain`）対応の監査ログ（`GET /v1/audit`）、Prometheus メトリクス（`GET /metrics`）、直前リビジョンの状態バックアップ／復旧（`state.json.bak`）。
- v1.0 ラボ計測ハーネス: `scripts/scale-test.sh` と `scripts/upgrade-test.sh`。テナント 50／VPC・Subnet 250／Port 120 までの API レイテンシ、収束時間、テナント間分離、スループット、パケットロス、再起動時間の計測結果は [docs/scale.ja.md](scale.ja.md) に記載しています。インクリメンタルなエージェント再同期により 120 Port 収束 2.558 秒、エージェント再起動ロス 0% を達成しました。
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
- Debian 13 の 2 VM、VPP 26.10 で検証済み。v0.1 の通信・分離・復旧、v0.2 の Subnet 間ルーティング・Security Group・Route Table・VRF 分離、v0.3 の k3s + Multus による Pod 通信と同じ VPC への KVM vhost-user VM 接続を確認しています。詳細は [docs/lab.ja.md](lab.ja.md) を参照してください。
