# arca-fabric v1.1.0 リリースノート

[English](release-v1.1.0.md) | 日本語

v1.1.0 は v1.0.0 の運用基盤の上に、テナント単位の認可と mTLS、プライベート DNS 連携（`arca-dns`）、VPC 内ロードバランサー連携（`arca-lb`）、Kubernetes Service CIDR ルート自動化、NetworkPolicy 変換の拡張、および arca-router Linux LCP アドレスの自動再同期を追加しました。

## v1.0.0 からの追加

- **テナント単位の資格情報と認可**: `admin`、1 テナントに限定される `tenant`、ノード／CNI 操作に限定される `agent` ロールの API 資格情報を保存時に SHA-256 ハッシュで保持。作成・一覧・ローテーション・削除 API と `fabricctl credential` を追加。REST API と Neutron シムの両方でコントローラのサービス層が認可を強制し、クロステナントの参照・変更を拒否します。共有 `--token` はブートストラップ用 admin として残し、`--disable-shared-token` で無効化できます。
- **監査ログの操作主体**: 変更監査エントリに操作主体、ロール、テナント、資格情報 ID、`X-Request-ID` を記録します。
- **管理通信の mTLS**: コントローラの HTTPS サーバー設定（`--tls-cert`、`--tls-key`、任意でクライアント証明書を必須化する `--tls-client-ca`）、`fabric-agent`／`fabric-router-agent`／`fabricctl`／`fabric-cni` の TLS／mTLS 設定（CNI 設定ファイルの `tlsCA`／`tlsCert`／`tlsKey` を含む）、および `--follow` スタンバイ通信の TLS に対応しました。
- **プライベート DNS 連携（`arca-dns`）**: VPC の任意の `dns_zone`／`dns_reverse_zone` と Port の `dns_name` から A／PTR レコードを生成し、変更時・起動／リーダー就任時・定期（`--dns-url`、`--dns-interval`、`--dns-ttl`）にアウトボックスを再同期します。`GET /v1/dns/status`、`fabricctl dns status`、メトリクスで状態を公開し、VPC 削除時は Fabric 作成ゾーンを削除、既存ゾーンは保持して管理レコードのみ削除します。障害中はレコードを `pending` のままにし、Port をロールバックしません。
- **VPC 内ロードバランサー連携（`arca-lb`）**: Subnet IPAM による VIP 割当、リスナー、Fabric Port バックエンド、ヘルスチェック、カプセル化／DSCP、クラスタ／ネームスペース、同一 VPC の Security Group 参照を持つ `LoadBalancer` リソースを追加しました。mTLS REST API 経由で arca-lb Controller v2 の `VirtualIP` を決定的に再同期し（`--lb-url`、`--lb-interval`）、バックエンド Port 削除時は参照を除去して再作成 Port が古い同一性を継承しないようにします。`GET /v1/lb/status`、メトリクス、`fabricctl lb`、Import 対応の Terraform `arca_load_balancer` リソースを追加しました。
- **Kubernetes／Neutron の残課題**: KVM バインディングの `vpp_routes` により、ホスト Service Gateway の TAP `host_ip` 経由で Service CIDR ルートを VPC VRF に自動設定します。Fabric Security Group と VPP ACL で SCTP（`proto 132`）に対応し、`scripts/netpol_to_fabric_sg.py` と `scripts/netpol_controller.py` が SCTP、名前付きポート（Pod の containerPort または `--named-port` から解決）、`ipBlock.except` の複数 CIDR 展開に対応しました。
- **ルーター LCP 再同期**: `fabric-router-agent` がゲートウェイ削除・再作成後も内側 Linux LCP インターフェースの IPv4 アドレスを Fabric ゲートウェイに合わせて自動再同期します（`--lcp-resync`、既定で有効）。

## ラボ検証結果

- 3 ノード検証 VM 上の全 Go テスト、Python NetworkPolicy 変換テスト、Terraform Provider のロードバランサーライフサイクルテスト（create/read/update/import/delete）が成功。
- mTLS コントローラの実機検証: クライアント証明書なしは TLS ハンドシェイク拒否、証明書ありは認証・API 応答成功。
- 実 `arca-dns` 1.0.1-next コントローラ連携: Port 作成で A／PTR レコードが `applied` に収束。`arca-dns` 停止中は `pending` のまま Port を保持し、再起動後に重複なく収束。Port 削除でレコード削除、VPC 削除で Fabric 作成ゾーン削除を確認。
- 実 `arca-lb` Controller v2（PostgreSQL バックエンド、mTLS REST）連携: Fabric が VIP `10.50.1.2` を割り当て、TCP/80・バックエンド 2 台・TCP ヘルスチェック付きの `VirtualIP` を作成。`arca-lb` 停止中にバックエンドを削除すると `pending` となり、再起動後に 1 台へ収束。LB 削除で arca-lb 側 `VirtualIP` が削除されることを確認。
- Router-agent の LCP 再同期テストで、古いアドレス削除、希望アドレス設定、ゲートウェイ削除、LCP インターフェース不在時の継続を確認。

## 既知の制限

- arca-lb のデータプレーン Agent／VPP による実トラフィック分散は今回のスライスではラボ検証していません。検証対象は Fabric↔arca-lb のコントロールプレーン REST 連携、状態集約、障害時収束です。
- `LoadBalancer.security_group_ids` は同一 VPC の Security Group として検証・保存しますが、バックエンド Port の Security Group 自動変更やデータプレーン側 SG 適用は未実装です。
- Terraform Provider のライフサイクルはフェイク API に対する単体テストで確認していますが、新リソースについて Terraform CLI での plan/apply は未実施です。
- v1.1 の DNS／LB／認可機能を含む規模・ソーク計測は未再実施です。公開済みの v1.0 計測値を [docs/scale.ja.md](docs/scale.ja.md) の基準として維持します。
- EVPN VXLAN データプレーンは引き続きハブ＆スポークで、フルメッシュ／BUM 調整は未対応です。
- arca-lb の配置には事前に作成された target／LBCluster が必要で、Fabric は LBCluster／target を作成しません。
