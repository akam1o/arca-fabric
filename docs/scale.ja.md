# v1.0 スケール・復旧・アップグレード計測

[English](scale.md) | 日本語

これは v1.0.0-alpha.2 スライス時点のラボ計測値です。3 ノードの Debian 13 / VPP 26.10 ラボにおける再現可能なベースラインであり、一般的な性能保証ではありません。

## スケール試験

node1（コントローラホスト）で実行します。

```bash
FABRIC_TOKEN=dev-token bash scripts/scale-test.sh
```

ワークロードは `SCALE_TENANTS`、`SCALE_VPCS_PER_TENANT`、`SCALE_PORTS` で変更できます。

- コントロールプレーン: `SCALE_TENANTS` テナント、各テナントに `SCALE_VPCS_PER_TENANT` 個の VPC／Subnet
- データプレーン: 1 つの VPC/Subnet に node1/node2 向け `kvm` Port `SCALE_PORTS` 個
- 分離: `10.204.0.0/16` VPC と `10.204.1.0/24` Subnet が重複する 2 テナント、node1/node2 に `netns` エンドポイント 5

計測結果（2026-12-24）:

| 指標 | ベースライン（テナント 10 / VPC 50 / Port 40） | 大規模（テナント 20 / VPC 100 / Port 80） | 最大規模（テナント 50 / VPC 250 / Port 120、インクリメンタル再同期） |
|---|---|---|---|
| API 変更リクエスト数 | 164 | 314 | 684 |
| API レイテンシ平均 | 11.2 ms | 12.6 ms | 15.7 ms |
| API レイテンシ p50 | 11 ms | 12 ms | 15 ms |
| API レイテンシ p95 | 15 ms | 17 ms | 27 ms |
| API レイテンシ最大 | 22 ms | 56 ms | 40 ms |
| 収束時間（最終変更から全 3 ノードが `in sync` になるまで） | 4.572 秒 | 6.060 秒 | 2.558 秒 |
| テナント間分離 | OK | OK | OK |

最大規模の実行コマンド（PostgreSQL バックエンドと VIP 経由）:

```bash
FABRIC_TOKEN=dev-token FABRIC_SERVER=http://192.168.1.250:8080 \
  SCALE_TENANTS=50 SCALE_VPCS_PER_TENANT=5 SCALE_PORTS=120 \
  bash scripts/scale-test.sh
```

収束時間には node1/node2 の VPP TAP と、重複 CIDR の 2 VPC にまたがる netns エンドポイント 5 個の作成が含まれます。最大規模の実行では PostgreSQL 永続化を使用したため、API レイテンシにはデータベーストランザクションのコストも含まれます。

エージェント再同期をインクリメンタル化（既存の TAP・loopback・ブリッジドメイン・VRF・静的トンネルを保持し、不要なオブジェクトだけを削除）した後に最大規模を再実行しました。収束時間は 9.215 秒から **2.558 秒**へ短縮され、120 Port のクリーンアップでも VPP クラッシュは発生しませんでした。

## ローリング再起動・障害復旧試験

node1 で実行します。

```bash
FABRIC_TOKEN=dev-token bash scripts/upgrade-test.sh
```

node1/node2 に `netns` エンドポイントを 2 つ作成し、Fabric VXLAN 上の単一 TCP ストリームでスループットを計測した後、連続 ping 中に node2 のエージェントを再起動し、続けてコントローラを再起動します。`EXTRA_KVM_PORTS=40` を指定すると、node1/node2 に `kvm` Port を 40 追加した状態で同じ試験を繰り返します。

計測結果（2026-12-24）:

| シナリオ | ベースライン | kvm Port 40 追加時 |
|---|---|---|
| node2 エージェント再起動から status `in sync` まで | 1.325 秒 | 2.788 秒 |
| エージェント再起動時の ping ロス率 | 34.0% | 43.3% |
| エージェント再起動時の最大応答間隔 | 1.984 秒 | 3.128 秒 |
| コントローラ再起動から `/healthz` 200 まで | 0.085 秒 | 0.089 秒 |
| コントローラ再起動時の ping ロス率 | 0.0% | 0.0% |
| コントローラ再起動時の最大応答間隔 | 0.104 秒 | 0.112 秒 |
| 再起動前のスループット | 47.9 Mbit/s | 75.7 Mbit/s |

etcd リーダー選出と keepalived VIP を組み合わせた HA コントローラ再起動／フェイルオーバー（2026-12-24）: リーダーコントローラのユニットを再起動すると、VIP 経由の `/healthz` が **3.358 秒**で復旧し、ping ロスは **0.0%**、最大応答間隔は 0.104 秒でした。

エージェント再同期をインクリメンタル化した後、連続 ping 中の node2 エージェント再起動は **0.481 秒**で `in sync` に復帰し、ping ロスは **0.0%**（最大応答間隔 0.112 秒）でした。etcd リーダーのコントローラ再起動／フェイルオーバーも VIP 経由で **4.242 秒**で復旧し、ping ロスは **0.0%**でした。従来の全削除・再作成方式ではエージェント再起動時に約 34% のロスが発生していました。

同一ブロードキャストドメインに追加 kvm TAP を 80 個置いた状態で通信を流した試験（既存オブジェクトへの冗長な L2 bridge／loopback CLI 呼び出しを省略した後）: スループット **99.3 Mbit/s**、エージェント再起動 **0.172 秒／ロス 0.0%**、コントローラ再起動／フェイルオーバー **3.477 秒／ロス 1.2%**（1 ping）、実行中・クリーンアップ中の VPP クラッシュなし。

スループットは Fabric VXLAN 上の単一 TCP ストリームを Python 標準ライブラリのプローブで計測した値で、CPU スケジューリングや送信時間により変動します。

考察:

- エージェント再起動時はノードの目標状態を全体再適用するため、管理対象 VPP オブジェクトを一時的に再構築し、短時間の通信断が発生します（このラボでは約 1〜3 秒）。
- コントローラの再起動／フェイルオーバー中もエージェントは最後の適用状態を維持するため、既存の転送は中断されません。
- コントローラの再起動復旧は高速です（単一インスタンス約 0.1 秒、etcd 選出＋VIP フェイルオーバーで約 3.4 秒）。

## コントローラのウォームスタンバイ

コントローラは、プライマリの全状態（`/v1/state`）をポーリングしてローカルの state ファイルへ複製するウォームスタンバイとして起動できます。

```bash
fabric-controller \
  --listen 0.0.0.0:8080 \
  --state /var/lib/arca-fabric/state.json \
  --token "$FABRIC_TOKEN" \
  --follow http://192.168.1.37:8080 \
  --follow-interval 1s \
  --failover-timeout 5s
```

フォロー中、スタンバイは API ポートをリッスンしません。プライマリへ `--failover-timeout` 以上到達できない場合、スタンバイは自動昇格してローカル状態で API を提供し、`promoted from standby` をログ出力します。自動昇格させないウォームスタンバイにする場合は `--failover-timeout 0` を指定し、`--follow` なしで再起動して手動昇格します。

`--fence-command "<shell command>"` を指定すると、昇格前にフェンシング処理を実行できます（例: SSH で旧プライマリのコントローラを停止、IPMI で電源切断）。コマンドが終了コード 0 の場合のみ昇格し、失敗した場合は `fence command failed (not promoting)` を記録して終了し、二重アクティブを避けます。

```bash
--fence-command "ssh -o BatchMode=yes old-primary 'sudo systemctl stop arca-fabric-controller'"
```

クライアント（`fabric-agent`、`fabric-router-agent`、`fabric-cni`）はカンマ区切りのコントローラ一覧を受け付けます（例: `--controller http://node1:8080,http://node2:8080`、`"controller": "http://node1:8080,http://node2:8080"`）。現在のアクティブなコントローラを優先し、エラー時に次の URL へフェイルオーバーし、成功したエンドポイントを障害発生まで使い続けます。

ラボ検証（2026-12-24）:

- node2 のスタンバイが node1 のプライマリをフォローし、state リビジョン 1132（テナント 3、VPC 3）を同期しました。プライマリ正常時はポート 8080 をリッスンしませんでした。
- node1 のプライマリコントローラを停止すると、スタンバイは `standby sync failed` を記録し、3 秒のフェイルオーバータイムアウト後に昇格しました。node2:8080 が `/healthz`、`/v1/state`（リビジョン 1132）、`/v1/tenants` を提供しました。
- 昇格したコントローラでテナント作成・削除が成功しました（`201`／`204`、リビジョン 1134）。昇格後の状態を node1 へコピーし、元のコントローラをリビジョン 1134 で再起動しました。
- node1/node2/node3 のエージェントを `FABRIC_CONTROLLER=http://192.168.1.37:8080,http://192.168.1.38:8080` で設定すると、`controller failover: switched to http://192.168.1.38:8080` を記録して昇格したスタンバイへ `in sync` を報告しました。スタンバイを停止して node1 を再起動すると、エージェントは自動的に `http://192.168.1.37:8080` へ戻りました。
- router-agent と CNI のフェイルオーバー経路はユニットテスト（`TestFetchDesiredFailsOverControllers`、`TestAPIClientFailsOverControllers`、`TestClientFailsOverControllers`）で検証しています。
- `--fence-command` によるフェンシングを検証しました。失敗するコマンド（`exit 7`）では昇格せず API ポートも閉じたままで、成功するコマンド（`touch /tmp/fence-ok`）は昇格前に実行され、その後 `/healthz` と `/v1/state` を提供しました。

注意: ウォームスタンバイモードはコンセンサスクラスタではありません。クライアントにはコントローラ一覧（または VIP・ロードバランサ・DNS）が必要です。またスプリットブレイン防止は、昇格前に実行される運用側指定の `--fence-command` の成功に依存します。

## PostgreSQL 状態バックエンド

`--database` を指定すると、JSON ファイルの代わりに PostgreSQL へ状態を保存します。

```bash
fabric-controller \
  --listen 0.0.0.0:8080 \
  --database "postgres://fabric:fabric@192.168.1.40:5432/arca_fabric?sslmode=disable" \
  --audit /var/lib/arca-fabric-etcd/audit.log \
  --token "$FABRIC_TOKEN"
```

- `arca_fabric_state`（id=1、revision、JSONB data）と `arca_fabric_state_backup`（直前リビジョンの JSONB）を自動作成します。
- `--import-state <state.json>` で既存のファイル状態を起動時にデータベースへ移行できます。
- 変更ごとに直前状態をバックアップ行へ保存し、新しい JSONB 状態を 1 トランザクションで upsert します。
- リーダー就任時に `Store.Reload` で PostgreSQL から最新状態を再読み込みするため、新リーダーは最新のコミット済み状態を参照します。
- メイン行の JSON が不正な場合は起動時にバックアップ行を読み込み、`warning: primary state was invalid; recovered from backup` を記録してメイン行を書き戻します。

ラボ検証（2026-12-24）:

- 既存のファイル状態（リビジョン 1852、テナント 3）を node3 の PostgreSQL へインポートし、コントローラ経由で提供しました。
- node1 リーダーでテナント `db-persist-test` を作成（リビジョン 1853）し、node1 を停止すると、新リーダー node2 が PostgreSQL から同テナントを提供しました。削除も成功しました（`204`）。
- 別データベースの復旧試験で `t1`／`t2` を作成し、SQL でメイン JSONB 行を破損させて再起動すると、`arca_fabric_state_backup` から `t1`（リビジョン 2）を復旧し、復旧警告をログ出力しました。

## etcd リーダー選出

`--etcd-endpoints` を指定すると、etcd ベースのリーダー選出でアクティブ／アクティブのコントローラ候補を起動できます。

```bash
fabric-controller \
  --listen 0.0.0.0:8080 \
  --database "postgres://fabric:fabric@192.168.1.40:5432/arca_fabric?sslmode=disable" \
  --etcd-endpoints http://192.168.1.37:2379,http://192.168.1.38:2379,http://192.168.1.40:2379 \
  --etcd-election-prefix /arca-fabric/controller \
  --etcd-lease-ttl 5 \
  --audit /var/lib/arca-fabric-etcd/audit.log \
  --token "$FABRIC_TOKEN"
```

- コントローラはリース TTL 付きの etcd concurrency election に参加します。
- 選出されたリーダーのみが API ポートをリッスンしてリクエストを処理し、他の候補は選出待ちになります。
- リーダーシップを失うと（プロセス停止やリース期限切れ）、リーダーは API リスナーを停止して選出へ再参加し、別の候補が選出されて PostgreSQL から状態を再読み込みしてから提供を開始します。
- 全候補で状態を共有するため、PostgreSQL バックエンドと併用します。

ラボ検証（2026-12-24）: node1/node2/node3 の 3 メンバー etcd クラスタが全エンドポイントで healthy でした。node1/node2 のコントローラが選出に参加し、最初は node1 がリーダーになりました。node1 のコントローラユニットを停止すると node2 がリーダーになり `/v1/state` と変更操作を提供しました。node2 を停止すると node1 へフェイルオーバーしました。

## 自動 VIP フェイルオーバー（keepalived）

`deploy/keepalived/` に node1/node2 用の keepalived 設定例とヘルスチェックスクリプト `check-fabric-controller.sh` があります。スクリプトは `http://127.0.0.1:8080/healthz` を確認し、ローカルコントローラが応答しない場合は keepalived が優先度を下げ、正常なコントローラを持つノードが VIP `192.168.1.250/24` を広告します。

パラメータ化テンプレートは `deploy/etcd/etcd.env.template` と `deploy/keepalived/keepalived.conf.template` で、`scripts/install-ha-node.sh` が環境変数から各ノードの etcd メンバーと keepalived 設定を行います。etcd＋PostgreSQL コントローラ用の systemd ユニットは `deploy/systemd/arca-fabric-controller-ha.service` と `controller-ha.env.example` です。インストーラスクリプトは実 3 メンバー etcd クラスタと keepalived VIP 構成の node1 で実行検証しました。

ラボ検証（2026-12-24）:

- node1/node2/node3 のエージェントを `FABRIC_CONTROLLER=http://192.168.1.250:8080` に設定し、VIP 経由で `in sync` を報告しました。
- node1 のリーダーコントローラを停止すると VIP が node2 へ移動し、VIP 経由の API が **4.598 秒**で復旧しました。node2 のリーダーを停止すると VIP が node1 へ **3.353 秒**で戻りました。
- keepalived はローカルコントローラのヘルスを追跡するため、VIP の所有者は常に etcd で選出されたリーダーと一致し、VIP のみを指定したエージェントもフェイルオーバー中にアクティブなコントローラへ接続し続けました。

## 復旧手順

### コントローラ state の破損・欠損

1. コントローラログで復旧警告を確認します:
   `journalctl -u arca-fabric-controller -n 50`
2. `state.json` が破損・欠損している場合、`OpenStore` は自動的に `state.json.bak` を読み込み、`state.json` を復元します（内部フラグ `RecoveredFromBackup` が立ち、警告ログが出ます）。
3. `GET /v1/state` と `GET /v1/nodes` で状態を確認します。
4. `.bak` は直前リビジョンであるため、障害直前の最後の変更は再適用が必要な場合があります。両ファイルが無効な場合は外部バックアップから復元するか、API/CLI で状態を再構築します。

### コントローラの再起動・アップグレード

1. `sudo systemctl restart arca-fabric-controller` を実行します。
2. `curl -s http://127.0.0.1:8080/healthz` が `{"status":"ok"}` を返すまで待ちます。
3. `fabricctl node list` で全ノードが `in sync` であること、`GET /metrics` を確認します。
4. ラボ試験では再起動中のデータプレーン通信は継続しました（ロス 0%）。

### エージェントのローリング再起動・アップグレード

1. 全ノードが `in sync` であることを確認してから、1 ノードずつ実施します。
2. 対象ノードで `sudo systemctl restart arca-fabric-agent` を実行します。
3. `fabricctl node list` で対象ノードが現在のリビジョンで `in sync` になるまで待ちます。
4. 管理対象 VPP 状態の再適用中に短時間の通信断があります（ラボの 10 Hz ping で約 2 秒、ロス 34%）。メンテナンス時間帯に実施するか、遅延に敏感な通信を避けてください。
5. 前のノードが `in sync` になってから次のノードへ進みます。

### 監視確認

- メトリクス: `curl -s http://127.0.0.1:8080/metrics`
- 監査ログ API: `curl -s -H "Authorization: Bearer $FABRIC_TOKEN" 'http://127.0.0.1:8080/v1/audit?limit=20'`
- 監査ログファイル: `/var/lib/arca-fabric/audit.log`（JSONL、変更系 API のみ。ノード status ハートビートは除外）。ローテーションは `-audit-max-bytes`（既定 10 MiB）と `-audit-max-files`（既定 5）で制御し、ローテートファイルは `audit.log.1` … `audit.log.N` です。時間ベースの保持は `-audit-retain`（既定 7 日、0 で無効）で制御し、起動時と 1 時間ごとに古いエントリを削除します。`/v1/audit` のメモリ内テイルは直近 1000 件を保持します。

## 既知の制限

- ウォームスタンバイ、etcd リーダー選出、keepalived VIP フェイルオーバーを実装済みです。etcd／keepalived 設定はラボ検証済みの例であり、パッケージ化されたインストーラではありません。
- 状態の永続化は PostgreSQL（`--database`）と JSON ファイル＋`.bak` のフォールバックに対応しています。PostgreSQL では状態全体を 1 つの JSONB 行として保存します（正規化テーブルではありません）。
- インクリメンタルなエージェント再同期を実装済みです（120 Port 収束 2.558 秒、エージェント再起動ロス 0%）。既存オブジェクトへの冗長な L2 bridge／loopback CLI 呼び出しを省略したことで、追加 TAP 80 個の高ファンアウト試験で観測されていた VPP 26.10 クラッシュは解消しました。高密度環境での継続的な検証は推奨されます。
- 監査ログはサイズによるローテーションと年齢による削除（`-audit-retain`）に対応していますが、保持するローテートファイル数は固定です。
- スケール計測は API 変更 684 件、VPC/Subnet 250、エンドポイント 125 の範囲です。さらに大規模な試験は今後必要です。
- スループットは単一ストリームの Python TCP プローブであり、チューニング済みのマルチストリームベンチマークではありません。
