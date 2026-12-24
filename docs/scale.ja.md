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

| 指標 | ベースライン（テナント 10 / VPC 50 / Port 40） | 大規模（テナント 20 / VPC 100 / Port 80） |
|---|---|---|
| API 変更リクエスト数 | 164 | 314 |
| API レイテンシ平均 | 11.2 ms | 12.6 ms |
| API レイテンシ p50 | 11 ms | 12 ms |
| API レイテンシ p95 | 15 ms | 17 ms |
| API レイテンシ最大 | 22 ms | 56 ms |
| 収束時間（最終変更から全 3 ノードが `in sync` になるまで） | 4.572 秒 | 6.060 秒 |
| テナント間分離 | OK | OK |

大規模実行コマンド:

```bash
FABRIC_TOKEN=dev-token SCALE_TENANTS=20 SCALE_VPCS_PER_TENANT=5 SCALE_PORTS=80 \
  bash scripts/scale-test.sh
```

収束時間には node1/node2 の VPP TAP と、重複 CIDR の 2 VPC にまたがる netns エンドポイント 5 個の作成が含まれます。コントローラは変更ごとに state ファイルを fsync するため、API レイテンシにはその永続化コストも含まれます。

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

スループットは Fabric VXLAN 上の単一 TCP ストリームを Python 標準ライブラリのプローブで計測した値で、CPU スケジューリングや送信時間により変動します。

考察:

- エージェント再起動時はノードの目標状態を全体再適用するため、管理対象 VPP オブジェクトを一時的に再構築し、短時間の通信断が発生します（ベースライン約 2 秒、Port 40 追加時約 3 秒）。
- コントローラ再起動中もエージェントは最後の適用状態を維持するため、既存の転送は中断されません。
- コントローラの再起動復旧は高速（約 0.1 秒）です。ウォームスタンバイは利用可能ですが（後述）、合意形成／フェンシング層はまだありません。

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

注意: これはウォームスタンバイであり、コンセンサスクラスタではありません。クライアントにはコントローラ一覧（または VIP・ロードバランサ・DNS）が必要です。またスプリットブレイン防止は、昇格前に実行される運用側指定の `--fence-command` の成功に依存します。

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

- コントローラのウォームスタンバイとフェンシングコマンドフックは実装済みですが、合意形成／リーダー選出、自動 VIP はありません。スプリットブレイン防止は運用側指定のフェンスコマンドに依存します。
- 状態の永続化は単一 JSON ファイルと直前リビジョンの `.bak` で、外部データベースはまだありません。
- 監査ログはサイズによるローテーションと年齢による削除（`-audit-retain`）に対応していますが、保持するローテートファイル数は固定です。
- スケール計測は API 変更 314 件、VPC/Subnet 100、エンドポイント 85 の範囲です。さらに大規模な試験は今後必要です。
- スループットは単一ストリームの Python TCP プローブであり、チューニング済みのマルチストリームベンチマークではありません。
