# DNS providers (v1.2)

English | [日本語](dns-providers.ja.md)

v1.2 adds pluggable DNS providers to the v1.1 private-DNS outbox. `arca-dns` remains the default self-hosted provider, and optional adapters publish Fabric-managed A/PTR records to AWS Route 53, Cloudflare DNS, and Google Cloud DNS.

## Configuration

Pass `--dns-config <file.json>` to the controller to configure one or more providers. The legacy `--dns-url`/`--dns-api-key`/DNS TLS flags remain a shorthand for a single default `arca-dns` provider.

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

Credential values can also be supplied inline (`api_key`, `token`, `access_key_id`, `secret_access_key`, `session_token`, `access_token`) for local testing, but secret files or environment variables are recommended. AWS credentials fall back to `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN`, and `AWS_REGION` when omitted. `url` overrides the provider endpoint (useful for local fakes and proxies). Route 53 also accepts `zone_ids` (a map of zone name to hosted zone ID) or a single `zone_id`.

Select a provider per VPC:

```bash
fabricctl vpc create vpc-a --tenant t1 --cidr 10.40.0.0/16 \
  --dns-zone vpc-a.internal. --dns-reverse-zone 1.40.10.in-addr.arpa. \
  --dns-provider route53
fabricctl dns status
```

VPCs created without `dns_provider` use the configured default provider; existing v1.1 state records/zones are migrated lazily to provider-qualified state keys.

## Capabilities

| Provider | A | PTR | Creates/deletes zones | Ownership metadata |
|---|---|---|---|---|
| `arca-dns` | yes | yes | yes | controller state |
| `route53` | yes | yes | opt-in `zone_creation` | controller state |
| `cloudflare` | yes | no | no (existing zone required) | record comment + state |
| `gcp` | yes | yes | opt-in `zone_creation` | controller state |

Capability validation happens at VPC creation when the controller has provider configuration: an unknown provider or a reverse zone/PTR request on a provider without PTR support returns `400 invalid`.

## Provider notes

- **arca-dns**: uses the existing controller API; `PTR`, zone creation, and zone deletion behave as in v1.1.
- **Route 53**: SigV4 requests, hosted-zone lookup by name, batched `ChangeResourceRecordSets` upserts/deletes, and `INSYNC` polling. Existing hosted zones are used by default; `zone_creation: true` creates a public hosted zone and allows deleting Fabric-created zones. Private hosted zone creation/association is not automated.
- **Cloudflare**: API v4 with a scoped API token. Zone lookup by name, A record upsert/delete, and record comments (`managed-by-arca-fabric`). Normal Cloudflare zones do not support PTR, so reverse zones are rejected.
- **Google Cloud DNS**: Cloud DNS API v1 with `access_token` or a service-account JSON key exchanged for an OAuth token. Managed-zone lookup by `dnsName`, batched change additions/deletions, and optional `zone_creation` (public, or private when `network` is supplied as a network URL).

## Status and metrics

`GET /v1/dns/status` and `fabricctl dns status` include `provider` on every record and zone. Prometheus metrics include:

- `arca_fabric_dns_pending_records`
- `arca_fabric_dns_zone_errors`
- `arca_fabric_dns_provider_records{provider="...",status="..."}`
- `arca_fabric_dns_provider_zone_errors{provider="..."}`

Each provider reconciles independently: a provider outage leaves only that provider's records `pending`/`error` and does not block Ports, forwarding, or other providers.

## Verification and limitations

- Unit/contract tests use local fake HTTP servers for Cloudflare, Route 53, and GCP, plus multi-provider isolation, capability validation, and v1.1 state migration tests.
- Live cloud-provider verification (real Route 53 hosted zone, Cloudflare zone, and GCP project) requires operator credentials and was not run in the local lab slice; only the `arca-dns` path is live-verified.
- Provider configuration is JSON. Credential rotation currently requires a controller restart.
- Cloudflare PTR is unsupported; Route 53 hosted-zone creation is public-only; GCP private zone creation requires a network URL.
- The DNS TTL is controlled globally by `--dns-ttl`.
