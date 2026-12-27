# arca-fabric v1.2.0 リリースノート

[English](release-v1.2.0.md) | 日本語

v1.2.0 は v1.1 のプライベート DNS アウトボックスを差し替え可能にしました。`arca-dns` をセルフホストのデフォルトとして維持しつつ、任意アダプタで Fabric 管理の A／PTR レコードを AWS Route 53、Cloudflare DNS、Google Cloud DNS へ公開できます。

## v1.1.0 からの追加

- **DNS プロバイダ抽象化**: `internal/dnsprovider` に、能力メタデータ（PTR、ゾーン作成／削除、所有情報）を持つプロバイダインターフェース、複数プロバイダ再同期、プロバイダ単位の障害分離を追加しました。
- **プロバイダ設定**: `--dns-config <file.json>` で複数の名前付きプロバイダをシークレットファイル参照・任意のエンドポイント上書き付きで設定できます。v1.1 の `--dns-url`／`--dns-api-key`／DNS TLS フラグは単一デフォルト `arca-dns` プロバイダの省略形として維持します。
- **VPC ごとのプロバイダ選択**: VPC に `dns_provider` を追加し（未指定時は設定済みデフォルト）、`fabricctl vpc create --dns-provider` で指定できます。未知のプロバイダや PTR 非対応プロバイダでの逆引きゾーン指定は能力検証で拒否します。
- **AWS Route 53 アダプタ**: SigV4 署名、ゾーン名からのホストゾーン解決（明示的な `zone_ids`／`zone_id` も可）、`ChangeResourceRecordSets` のバッチ upsert／delete、`INSYNC` ポーリング、オプトインの `zone_creation`（パブリックホストゾーン）に対応しました。
- **Cloudflare DNS アダプタ**: スコープ付きトークンで API v4 を使用し、ゾーン名解決、A レコードの upsert／delete、所有情報としてのレコードコメント、PTR 非対応の明示に対応しました。
- **Google Cloud DNS アダプタ**: `access_token` またはサービスアカウント JSON キー（RS256 JWT トークン交換）、`dnsName` からのマネージドゾーン解決、change の additions／deletions バッチ、オプトインの `zone_creation`（パブリック、またはネットワーク URL 指定でプライベート）に対応しました。
- **状態・メトリクス・CLI**: プロバイダ付き DNS 状態キーと v1.1 状態の遅延移行、DNS 状態レコード／ゾーンの `provider`、Prometheus メトリクス `arca_fabric_dns_provider_records` と `arca_fabric_dns_provider_zone_errors` を追加しました。
- **ドキュメント**: プロバイダ設定、能力表、資格情報、制限を [docs/dns-providers.ja.md](docs/dns-providers.ja.md) に記載しました。

## ラボ検証結果

- ローカル作業環境と 3 ノード検証 VM 上の全 Go テスト、Terraform Provider テスト、Python NetworkPolicy 変換テストが成功。
- Cloudflare、Route 53（SigV4 ヘッダー確認を含む）、GCP（Bearer トークンと change の additions／deletions を含む）向けのローカルフェイク HTTP サーバーによるプロバイダ契約テストが成功。
- 複数プロバイダ分離テスト: 片方のプロバイダが失敗してもそのレコードだけが pending となり、もう片方は収束することを確認。
- 能力検証テストと実コントローラ確認: Cloudflare プロバイダでの逆引きゾーン指定が `400` で拒否され、正引きのみの Cloudflare VPC 作成は成功することを確認。
- 既存 `arca-dns` アウトボックスの v1.1 状態キー移行テストが成功。
- 実 `arca-dns` を使った `--dns-config` ライブ検証: A／PTR が `applied` に収束し、VPC 削除で Fabric 作成ゾーンが削除されることを確認。

## 既知の制限

- 実 AWS Route 53、Cloudflare、Google Cloud DNS のアカウント／ゾーンでのライブ検証は、クラウド資格情報が利用できないため未実施です。これらのアダプタはローカル HTTP 契約テストのみで確認しています。
- プロバイダ設定は JSON です（YAML 非対応）。資格情報ローテーションはコントローラ再起動が必要です。
- Cloudflare は通常ゾーンで PTR 非対応のため、逆引きゾーン指定は拒否されます。
- Route 53 のホストゾーン作成はパブリックのみで、プライベート VPC 関連付けは行いません。プライベートホストゾーンは事前作成が必要です。
- GCP のプライベートマネージドゾーン作成はネットワーク URL 指定が必要です。`zone_creation` は Route 53・GCP とも既定で無効です。
- DNS TTL は `--dns-ttl` の全体設定で、プロバイダ別 TTL 上書きは未実装です。
- クラウドロードバランサー（AWS NLB／ALB、GCP LB）は v1.2 の対象外です。
