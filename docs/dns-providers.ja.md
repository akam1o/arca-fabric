# DNS プロバイダ（v1.2）

[English](dns-providers.md) | 日本語

v1.2 では v1.1 のプライベート DNS アウトボックスに差し替え可能な DNS プロバイダを追加しました。`arca-dns` はセルフホストのデフォルトとして維持しつつ、任意アダプタで Fabric 管理の A／PTR レコードを AWS Route 53、Cloudflare DNS、Google Cloud DNS へ公開できます。

## 設定

コントローラに `--dns-config <file.json>` を渡すと、複数プロバイダを設定できます。従来の `--dns-url`／`--dns-api-key`／DNS TLS フラグは、単一のデフォルト `arca-dns` プロバイダ指定として引き続き利用できます。

```json
{
  "default_provider": "arca-dns",
  "providers": [
    {
      "name": "arca-dns",
      "type": "arca-dns",
      "url": "http://127.0.0.1:8080",
      "api_key_file": "/etc/arca-fabric/dns-api-key",
      "tls_ca_file": "/etc/arca-fabric/dns-ca.crt"
    },
    {
      "name": "route53",
      "type": "route53",
      "region": "us-east-1",
      "credentials_file": "/etc/arca-fabric/route53-creds.json",
      "zone_creation": false
    },
    {
      "name": "cloudflare",
      "type": "cloudflare",
      "token_file": "/etc/arca-fabric/cloudflare-token"
    },
    {
      "name": "gcp",
      "type": "gcp",
      "project": "my-project",
      "service_account_file": "/etc/arca-fabric/gcp-service-account.json",
      "zone_creation": false
    }
  ]
}
```

資格情報はローカル試験用にインライン（`api_key`、`token`、`access_key_id`、`secret_access_key`、`session_token`、`access_token`）でも指定できますが、シークレットファイルまたは環境変数を推奨します。AWS 資格情報は省略時に `AWS_ACCESS_KEY_ID`、`AWS_SECRET_ACCESS_KEY`、`AWS_SESSION_TOKEN`、`AWS_REGION` へフォールバックします。`url` はプロバイダのエンドポイントを上書きします（ローカルのフェイクやプロキシ用）。Route 53 は `zone_ids`（ゾーン名からホストゾーン ID へのマップ）または単一の `zone_id` も受け付けます。

VPC ごとにプロバイダを選択します。

```bash
fabricctl vpc create vpc-a --tenant t1 --cidr 10.40.0.0/16 \
  --dns-zone vpc-a.internal. --dns-reverse-zone 1.40.10.in-addr.arpa. \
  --dns-provider route53
fabricctl dns status
```

`dns_provider` を省略した VPC は設定済みデフォルトプロバイダを使います。既存の v1.1 状態のレコード／ゾーンは、プロバイダ付きキーへ遅延移行されます。

## 対応能力

| プロバイダ | A | PTR | ゾーン作成／削除 | 所有情報 |
|---|---|---|---|---|
| `arca-dns` | 可 | 可 | 可 | コントローラ状態 |
| `route53` | 可 | 可 | `zone_creation` でオプトイン | コントローラ状態 |
| `cloudflare` | 可 | 不可 | 不可（既存ゾーン必須） | レコードコメント＋状態 |
| `gcp` | 可 | 可 | `zone_creation` でオプトイン | コントローラ状態 |

コントローラにプロバイダ設定がある場合、VPC 作成時に能力検証を行います。未知のプロバイダや PTR 非対応プロバイダでの逆引きゾーン指定は `400 invalid` になります。

## プロバイダごとの補足

- **arca-dns**: 既存のコントローラ API を使用し、PTR、ゾーン作成／削除は v1.1 と同じ挙動です。
- **Route 53**: SigV4 リクエスト、ゾーン名からのホストゾーン解決、`ChangeResourceRecordSets` のバッチ upsert／delete、`INSYNC` ポーリングを行います。既定では既存ホストゾーンを使用し、`zone_creation: true` でパブリックホストゾーンの作成と Fabric 作成ゾーンの削除を許可します。プライベートホストゾーンの自動作成／関連付けは行いません。
- **Cloudflare**: スコープ付き API トークンで API v4 を使用します。ゾーン名解決、A レコードの upsert／delete、レコードコメント（`managed-by-arca-fabric`）に対応します。通常の Cloudflare ゾーンは PTR 非対応のため逆引きゾーンは拒否されます。
- **Google Cloud DNS**: `access_token` または OAuth トークンに交換するサービスアカウント JSON キーで Cloud DNS API v1 を使用します。`dnsName` によるマネージドゾーン解決、change の additions／deletions バッチ、任意の `zone_creation`（パブリック、または `network` にネットワーク URL を指定した場合はプライベート）に対応します。

## 状態とメトリクス

`GET /v1/dns/status` と `fabricctl dns status` は各レコード／ゾーンに `provider` を含めます。Prometheus メトリクスには以下があります。

- `arca_fabric_dns_pending_records`
- `arca_fabric_dns_zone_errors`
- `arca_fabric_dns_provider_records{provider="...",status="..."}`
- `arca_fabric_dns_provider_zone_errors{provider="..."}`

プロバイダは独立して再同期されます。あるプロバイダの障害はそのプロバイダのレコードだけを `pending`／`error` にし、Port、転送、他プロバイダをブロックしません。

## 検証と制限

- 単体／契約テストは Cloudflare、Route 53、GCP 向けのローカルフェイク HTTP サーバーと、複数プロバイダ分離、能力検証、v1.1 状態移行テストで確認しています。
- 実クラウドプロバイダ（実 Route 53 ホストゾーン、Cloudflare ゾーン、GCP プロジェクト）でのライブ検証には運用者資格情報が必要で、今回のローカルラボでは未実施です。ライブ検証済みは `arca-dns` 経路のみです。
- プロバイダ設定は JSON です。資格情報ローテーションは現在コントローラ再起動が必要です。
- Cloudflare の PTR は非対応、Route 53 のゾーン作成はパブリックのみ、GCP のプライベートゾーン作成はネットワーク URL 指定が必要です。
- DNS TTL は `--dns-ttl` で全体設定します。
