# arca-fabric ロードマップ案

[English](ROADMAP.md) | 日本語

**目標：セルフホスト環境で、KVM の VM と Kubernetes の Pod を同じ VPC に接続し、共通の経路・アクセス制御・運用 API で管理できるようにする。**

**進捗：** v0.1.0、v0.2.0、v0.3.0 をタグ付け済み。v0.3 のラボ範囲（Multus CNI、QEMU vhost-user）を実装・検証済みです。v0.4 として、Compute ノード上の FRR による BGP EVPN Type 2/3 を実装し、3 ノードで経路撤回・復旧・MAC 移動まで検証しました。VPP CLI のスプリットホライズンが効かなかったため、VXLAN データプレーンは BUM ループ回避のためハブ＆スポーク構成です。v0.5 は実装・検証済みです: `arca-router` 1.7.0 の NAT44 外部ゲートウェイ、router-agent による設定自動化、Floating IP（1:1 静的 NAT）。v0.6 も実装・検証済みです: 双方承認・明示ルート・CIDR 重複拒否・非推移のクロス VRF 転送を備えた VPC Peering と Terraform Provider（`arca_vpc`、`arca_subnet`、`arca_port`、`arca_security_group`、`arca_route_table`、`arca_peering`、`arca_floating_ip`）。v0.7 は実装・検証済みです: Multus CNI のノード非依存化、k3s ノード（`--flannel-backend=none`）で `fabric-cni` を主 CNI とした Pod 通信と EVPN 経由の他クラスタ到達、ホスト Service Gateway による Service ClusterIP／DNS 共存、Fabric Security Group による Kubernetes NetworkPolicy 適用、Neutron 互換の network/subnet/port API シム、実 `neutron-server` 26.0.3 にロードした Neutron ML2 メカニズムドライバ（network/subnet/port ライフサイクルと Neutron 作成 vhost port 上での QEMU VM 起動・削除）、および構成ごとの IPAM／Security Group 所有者の文書化。v1.0.0 をタグ付け済みで、v1.0 の運用基盤を実装・ラボ検証済みです: サイズローテーションと時間ベース保持対応の変更操作監査ログ、Prometheus メトリクス、直前リビジョンの状態バックアップ／復旧、フェンシングコマンド付きウォームスタンバイ、3 メンバー etcd クラスタ上のリーダー選出、keepalived 自動 VIP フェイルオーバー、エージェント／router-agent／CNI のクライアント側コントローラフェイルオーバー、インポートとバックアップ復旧を備えた PostgreSQL 状態バックエンド、冗長な VPP CLI 呼び出しを避けるインクリメンタルなエージェント再同期、HA パッケージ用テンプレート／インストーラ、およびテナント 50／VPC・Subnet 250／Port 120 と追加 TAP 80 個の高ファンアウト試験までの API レイテンシ・収束時間・分離・スループット・パケットロス・再起動時間を計測するラボハーネス（結果は [docs/scale.ja.md](docs/scale.ja.md)）。さらに大規模な試験は今後の課題です。[docs/lab.ja.md](docs/lab.ja.md) を参照してください。

v1.1.0 をタグ付け済みで、テナント単位の資格情報とサービス層認可、監査の操作主体記録、管理通信の mTLS、`arca-dns` の A／PTR アウトボックス再同期、`arca-lb` VirtualIP 再同期とロードバランサー API／CLI／Terraform 対応、Service CIDR 自動化のための KVM `vpp_routes`、SCTP／名前付きポート／`ipBlock.except` の NetworkPolicy 変換、router-agent の Linux LCP アドレス自動再同期を実装しました。詳細は [docs/release-v1.1.0.ja.md](docs/release-v1.1.0.ja.md) と [docs/roadmap-v1.1.ja.md](docs/roadmap-v1.1.ja.md) を参照してください。

v1.2.0 をタグ付け済みで、差し替え可能な DNS プロバイダを追加しました。能力検証付きプロバイダインターフェース、独立した障害分離を備えた複数プロバイダアウトボックス再同期、`--dns-config` プロバイダ設定、VPC ごとの `dns_provider`、プロバイダ対応の状態／メトリクス、AWS Route 53・Cloudflare DNS・Google Cloud DNS アダプタを実装しています。詳細は [docs/release-v1.2.0.ja.md](docs/release-v1.2.0.ja.md)、[docs/dns-providers.ja.md](docs/dns-providers.ja.md)、[docs/roadmap-v1.2.ja.md](docs/roadmap-v1.2.ja.md) を参照してください。

AWS VPC のリソースモデルを参考にする。初期対象は単一サイト、IPv4、管理者が用意した IP アンダーレイ。AWS API 互換、マルチリージョン、物理ネットワークの自動構築は v1.0 の範囲外とする。以下は開発順の提案で、各バージョンの公開は実機試験の合格を条件とする。

## 最初の公開デモ（v0.3）

2 台の Compute に、テナント A・B がそれぞれ `10.0.0.0/16` の VPC を持つ。両者で同じ IP を使い、接続先をアプリケーションの応答とパケットキャプチャで識別する。

1. A の KVM VM `10.0.1.10` から、別ホスト・別 Subnet にある A の Pod `10.0.2.20` へ接続する。初期状態では拒否される。
2. Pod の Security Group で VM からの TCP/443 を許可し、HTTPS の応答を確認する。戻り通信には個別の許可を要求しない。
3. B の同じ IP の VM から同じ宛先に送信しても、A 側の受信は 0 件。送信元 IP・MAC の偽装も拒否する。
4. Control Plane を停止しても設定済みの VM・Pod 間で新規接続できる。復旧後に Pod を再作成し、古い Port・経路・許可が残らない。

## 責務とデータモデル

| コンポーネント | 担当 |
|---|---|
| `fabric-controller` | テナント認可、VPC・Subnet・Port・経路・ポリシーの API、IPAM、VNI 割当、ノード別の目標状態と適用状況。永続化は PostgreSQL を候補とする |
| `fabric-agent` | Compute ごとに目標状態と実状態を比較。VPP の VRF・ブリッジ・TAP・ACL、FRR との EVPN 同期を管理。再起動後も再適用可能にする |
| KVM / CNI アダプター | VM の NIC と Pod のネットワーク接続を共通の `Port` に変換。接続先ノードやインターフェースの違いを吸収 |
| `arca-router` | 外部接続の境界。BGP と NAT の適用可否を検証し、Fabric 管理分の設定だけを更新する |

- `Tenant → VPC → Subnet → Port`。Port に固定 IP・MAC・Security Group を関連付ける。実際のホストへの接続情報は `Binding` として分離する。
- VPC ごとに VRF、Subnet ごとに L2 VNI とブリッジドメインを割り当てる。CIDR 重複は異なる VPC 間だけ許可。IP の予約・解放は競合と再試行に耐えること。
- 管理 API はテナント単位で認可し、ノード間の管理通信は mTLS を前提とする。Port は分離設定とポリシーの適用が完了してから開通させる。
- controller は割当と設定の正本、FRR は EVPN で学習した到達性の正本。Compute 上の同じ VPP・FRR 設定を `arca-routerd` と agent の双方から更新しない。

## マイルストーン

| 版 | 実装範囲 | リリース判定 |
|---|---|---|
| v0.0 技術検証 | Debian 13、VPP 26.10、FRR 10.3 を初期候補に、2 台の TAP と静的 VXLAN から開始。EVPN 同期とステートフル ACL も小規模に試す | MTU 1500 の IPv4 アンダーレイで内部 IP MTU 1450 の DF 付き疎通。VNI 間の漏洩なし。戻り通信・接続追跡の VPC 間分離を実測 |
| v0.1 KVM MVP | API・CLI、IPAM、Port、KVM TAP、静的 VXLAN、送信元検証。ゲストは固定 IP | 2 台・2 VPC・各 2 VM で同一 Subnet 内のホスト間通信と重複 CIDR の分離を確認。agent 再起動と作成・削除の再試行で残骸なし |
| v0.2 分散ルーティング | 各 Compute に同じゲートウェイ IP/MAC を配置。Subnet ごとの Route Table は local・blackhole から開始。Port 単位のステートフル SG は方向・CIDR・プロトコル・ポートを指定 | 別 Subnet 間を外部ルータ経由なしで転送。許可・拒否・戻り通信・ルール削除後の新規接続を試験。同じ 5 タプルの別 VPC に許可が波及しない |
| v0.3 VM・Pod 統合 | Multus 経由のセカンダリ CNI。Pod の追加 NIC を Port に接続し、対象 Subnet への経路を設定 | 上記の公開デモが自動で再現できる。CNI ADD 失敗時の巻き戻しと DEL の重複実行で IP が漏れない |
| v0.4 BGP EVPN | 静的な対向 VTEP 設定を Type 3、MAC 到達性を Type 2 に移行。3 台で検証 | 1 台の離脱時に該当経路だけ撤回。残り 2 台は通信継続。MAC 移動、BUM の重複、FRR 再起動時の損失と収束時間を記録 |
| v0.5 外部接続 | `arca-router` と VPC 別に接続。デフォルト経路、送信元 NAT、Floating IP の 1:1 NAT、外部への経路広告・撤回 | 同じ内部 IP を持つ 2 VPC に別の外部 IP で到達。付け替え後に旧 Port へ転送されず、解除後に広告が残らない |
| v0.6 VPC Peering・Terraform | 双方承認、明示経路、非推移、重複 CIDR 拒否。API の互換性方針を定め、Provider を公開 | A–B、B–C 接続時も A–C は到達不可。Terraform で作成後の再 plan は差分ゼロ。import・変更・destroy を試験 |
| v0.7 Kubernetes・Neutron | 主 CNI としての Pod 通信、Service との共存、NetworkPolicy の扱いを検証。別トラックで Neutron ML2 の network/subnet/port を対応付ける | Kubernetes のノード間通信・DNS・Service とポリシーを試験。Neutron 経由で VM 作成・削除を確認し、IPAM と SG の管理主体を構成ごとに明記 |
| v1.0 運用版 | controller 冗長化、DB 復元、監視、監査ログ、ローリング更新、対応規模と制限の公開 | 合意した規模で障害・復旧試験を反復。テナント漏洩ゼロ、収束時間・損失・スループット・更新時間の実測値と復旧手順を公開 |
| v1.1 マルチテナント運用・連携 | テナント単位の認可と mTLS、`arca-dns`・`arca-lb` 連携、Kubernetes／Neutron の残課題、規模・ソーク計測の拡張。詳細は [docs/roadmap-v1.1.ja.md](docs/roadmap-v1.1.ja.md) | クロステナント API アクセス拒否、障害をまたいだ DNS／LB 状態の収束、Service ゲートウェイ手動作業の解消、v1.1 計測値の公開 |
| v1.2 差し替え可能な DNS プロバイダ | v1.1 DNS アウトボックス向けのプロバイダ抽象化・能力検証と、任意の Route 53・Cloudflare・Google Cloud DNS アダプタ。詳細は [docs/roadmap-v1.2.ja.md](docs/roadmap-v1.2.ja.md) | 各プロバイダが実インフラ上で A／PTR ライフサイクル、IP 再利用、障害復旧、所有権、資格情報保護の試験を通過する |

`arca-dns` は Port の作成・削除に連動するプライベート DNS、`arca-lb` は VPC 内 VIP とバックエンド登録を連携候補とする。v0.3 以降に実際の API と障害時の再同期手段を確認し、個別にリリースする。

## 最初の 4 週間（1 人専任、検証用ホストを利用できる場合の目安）

| 週 | 作業 | 成果物 |
|---|---|---|
| 1 | [arca-router の VXLAN/EVPN ラボ](https://github.com/akam1o/arca-router/blob/main/docs/vxlan-lab.ja.md) を再現し、既存の同期処理と Compute 固有の処理を切り分ける | 再実行可能な 2 台構成、疎通・MTU・経路撤回のログ |
| 2 | VNI と VRF を分けて同じアドレスを再利用。ACL の接続追跡、ARP 偽装、Port 再利用時の旧セッションを検証 | 分離試験と設計判断の記録。分離できない場合は SG の実装方式を見直す |
| 3 | VPC・Subnet・Port・Binding の最小 API、IPAM、ノードへの配信と適用結果の記録を実装 | 同時割当・再試行・削除の自動テスト |
| 4 | KVM TAP 接続から 2 ホスト間の通信までを CLI で通す。agent の再起動と削除を試す | v0.1 候補のデモ、未達の判定項目と再現手順 |

## 早期に決める設計事項

1. **FRR と VPP の同期**：既存の arca-router ラボでは Linux VXLAN デバイスとブリッジを介して FRR に VNI を認識させている。Compute で複数の動的 Port を扱えるかを確認し、共有できる同期処理を決める。
2. **分散ルーティングの規模**：初期は送信元 Compute で宛先 Subnet にルーティングする方式を試す。全 Subnet の展開コストを測り、必要なら対称 IRB・L3 VNI を導入する。Type 5 はプレフィックス配布が必要な場合に追加する。
3. **重複 CIDR と NAT**：外部境界でも戻り先の VRF を一意に決められることを確認する。共有 NAT で分離を保証できない場合は VPC 別のゲートウェイで検証する。
4. **障害時の動作**：管理系断では適用済みの転送を維持し、未承認の新規 Port は閉じる。切断中のポリシー変更は適用待ちと表示し、復帰後に最新世代へ収束させる。
