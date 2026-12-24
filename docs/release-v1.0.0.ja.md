# arca-fabric v1.0.0 リリースノート

[English](release-v1.0.0.md) | 日本語

v1.0.0 は本番運用マイルストーンを完了するリリースです。etcd リーダー選出と keepalived VIP フェイルオーバーを備えた HA コントローラ構成、PostgreSQL 状態永続化、監査ログとメトリクス、インクリメンタルなデータプレーン再同期、公開済みのスケール／復旧計測を提供します。

## v0.7.0 以降の内容

- **監査ログ**: `GET /v1/audit` を持つ追記専用 JSONL の変更操作監査ログ。サイズローテーション（`-audit-max-bytes`、`-audit-max-files`）と時間ベース保持（`-audit-retain`）に対応。ノード status ハートビートは除外し、Bearer トークンは記録しません。
- **監視**: 認証不要の Prometheus メトリクス `GET /metrics`（state リビジョン、リソース件数、ノード別適用リビジョン／最終確認時刻／同期状態、HTTP リクエスト数）。
- **状態復旧**: ファイル永続化の直前リビジョン `state.json.bak` 復旧と、PostgreSQL の `arca_fabric_state_backup` 復旧。
- **PostgreSQL バックエンド**: `--database <DSN>` で状態 JSONB をトランザクション付きバックアップ更新で保存。`--import-state <file>` でファイル状態を移行。
- **コントローラのウォームスタンバイ**: `--follow <primary-url>`、`--failover-timeout`、昇格前の `--fence-command`。
- **etcd リーダー選出**: `--etcd-endpoints` で 3 メンバー etcd クラスタ上のコントローラ候補が選出に参加。選出されたリーダーのみが API を提供し、リーダー就任時に共有状態を再読み込み。
- **自動 VIP フェイルオーバー**: keepalived がローカルコントローラの `/healthz` を監視し、正常なリーダーへ共有 VIP を移動。パラメータ化テンプレート、`scripts/install-ha-node.sh`、`deploy/systemd/arca-fabric-controller-ha.service` を提供。
- **クライアント側フェイルオーバー**: `fabric-agent`、`fabric-router-agent`、`fabric-cni` がカンマ区切りのコントローラ URL を受け付け、障害時に次のエンドポイントへ切り替え。
- **インクリメンタルなエージェント再同期**: 既存の TAP・loopback・ブリッジドメイン・VRF・vhost ソケット・静的トンネルを保持し、不要なオブジェクトだけを削除、ルート差分を適用、既存オブジェクトへの冗長な VPP CLI 呼び出しを省略。

## ラボ検証済み

- 全体回帰: `scripts/e2e.sh` が全項目合格（重複 CIDR 分離、MTU 1450、Port 削除／再作成、VPP 再起動復旧、Subnet 間ルーティング、ステートフル Security Group、Route Table blackhole、VRF 分離）。
- スケール: テナント 50 / VPC・Subnet 250 / Port 120 — API 変更 684 件、レイテンシ平均 15.7 ms / p50 15 ms / p95 27 ms / 最大 40 ms、収束 **2.558 秒**、テナント間分離 OK、VPP クラッシュなし。
- 高ファンアウト: 同一ブロードキャストドメインに追加 kvm TAP 80 個＋通信中 — スループット **99.3 Mbit/s**、エージェント再起動 **0.172 秒／ロス 0.0%**、コントローラ再起動／フェイルオーバー **3.477 秒／ロス 1.2%**、VPP クラッシュなし。
- HA コントローラ: etcd リーダーフェイルオーバーと keepalived VIP フェイルオーバーで VIP 経由 API が **3.3〜4.6 秒**で復旧。VIP のみを指定したエージェントは `in sync` を維持。
- インクリメンタル再同期後のエージェント再起動: **0.481 秒／ping ロス 0.0%**（従来の全削除・再作成では約 34% ロス）。
- PostgreSQL: ファイル状態のインポート、リーダーフェイルオーバーをまたぐ永続化、破損したメイン JSONB 行のバックアップ行からの復旧。
- 監査ログのローテーション／保持、メトリクス、ウォームスタンバイのフェンシング失敗／成功経路、クライアントフェイルオーバーのユニットテスト。

## 既知の制限

- PostgreSQL は状態全体を正規化テーブルではなく 1 つの JSONB 行として保存します。
- etcd／keepalived 構成はテンプレートと `scripts/install-ha-node.sh` の提供で、完全な配布パッケージではありません。
- コントローラ API は引き続き単一の共有 Bearer トークンで、テナント単位の認可は未実装です。
- EVPN の VXLAN データプレーンは VPP 26.10 CLI のスプリットホライズン挙動によりハブ＆スポーク構成です。
- arca-router ゲートウェイは 1 ルータあたり 1 ゲートウェイ対応で、削除・再作成後に Linux LCP アドレスの手動再同期が必要な場合があります。
- スループットは単一ストリームの Python TCP プローブであり、チューニング済みのマルチストリームベンチマークではありません。
- 公開済みのラボ計測を超える、さらに大規模・長時間の高密度試験が推奨されます。
