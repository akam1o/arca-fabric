# arca-fabric v1.2.0 release notes

English | [日本語](release-v1.2.0.ja.md)

v1.2.0 makes the v1.1 private-DNS outbox pluggable: `arca-dns` remains the default self-hosted provider, and optional adapters publish Fabric-managed A/PTR records to AWS Route 53, Cloudflare DNS, and Google Cloud DNS.

## Included since v1.1.0

- **DNS provider abstraction**: `internal/dnsprovider` defines a provider interface with capability metadata (PTR, zone create/delete, ownership metadata), multi-provider reconciliation, and independent per-provider failure isolation.
- **Provider configuration**: `--dns-config <file.json>` configures multiple named providers with secret-file references and optional endpoint overrides. The v1.1 `--dns-url`/`--dns-api-key`/DNS TLS flags remain a shorthand for a single default `arca-dns` provider.
- **Per-VPC provider selection**: VPCs accept `dns_provider` (defaulting to the configured default provider); `fabricctl vpc create --dns-provider` exposes it. Capability validation rejects unknown providers and PTR/reverse-zone requests on providers without PTR support.
- **AWS Route 53 adapter**: SigV4 signing, hosted-zone lookup by name (or explicit `zone_ids`/`zone_id`), batched `ChangeResourceRecordSets` upserts/deletes, `INSYNC` polling, and opt-in `zone_creation` (public hosted zones).
- **Cloudflare DNS adapter**: API v4 with a scoped token, zone lookup by name, A-record upsert/delete, record comments for ownership metadata, and explicit PTR-unsupported capability.
- **Google Cloud DNS adapter**: `access_token` or service-account JSON key (RS256 JWT token exchange), managed-zone lookup by `dnsName`, batched change additions/deletions, and opt-in `zone_creation` (public, or private with a network URL).
- **State, metrics, and CLI**: provider-qualified DNS state keys with lazy migration of v1.1 state, `provider` on DNS status records/zones, and Prometheus metrics `arca_fabric_dns_provider_records` and `arca_fabric_dns_provider_zone_errors`.
- **Documentation**: provider configuration, capability matrix, credential guidance, and limitations in [docs/dns-providers.md](docs/dns-providers.md).

## Verified in the lab

- Full Go unit tests on the local workspace and three-node lab VMs, Terraform provider tests, and Python NetworkPolicy translation tests.
- Provider contract tests against local fake HTTP servers for Cloudflare, Route 53 (including SigV4 header check), and GCP (including bearer token and change additions/deletions).
- Multi-provider reconciliation isolation test: one provider failing leaves only its records pending while the other converges.
- Capability validation test and live controller check: Cloudflare provider with a reverse zone is rejected with `400`, while forward-only Cloudflare VPC creation succeeds.
- v1.1 state-key migration test for existing `arca-dns` outbox records/zones.
- Live `arca-dns` verification with `--dns-config`: A/PTR records converge to `applied`, and deleting the VPC removes Fabric-created zones.

## Known limitations

- Live verification against real AWS Route 53, Cloudflare, and Google Cloud DNS accounts/zones was not run because cloud credentials were unavailable; those adapters are covered by local HTTP contract tests only.
- Provider configuration is JSON (not YAML). Credential rotation requires a controller restart.
- Cloudflare does not support PTR in normal zones, so reverse zones are rejected for that provider.
- Route 53 hosted-zone creation is public-only and does not associate private VPCs; private hosted zones must pre-exist.
- GCP private managed-zone creation requires a network URL; `zone_creation` defaults to off for both Route 53 and GCP.
- DNS TTL is controlled globally by `--dns-ttl`; per-provider TTL overrides are not implemented.
- Cloud load balancers (AWS NLB/ALB, GCP LB) remain out of scope for v1.2.
