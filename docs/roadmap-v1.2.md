# arca-fabric v1.2 roadmap (proposal)

English | [日本語](roadmap-v1.2.ja.md)

**Theme: pluggable DNS providers for the v1.1 private-DNS outbox.**

v1.1.0 added private DNS integration through `arca-dns`: VPCs can declare a DNS zone and reverse zone, Ports can declare a DNS name, and the controller reconciles an A/PTR outbox to `arca-dns`. v1.2 keeps `arca-dns` as the default self-hosted provider and adds optional adapters for Route 53, Cloudflare, and Google Cloud DNS so Fabric-managed records can be published to external or hybrid environments.

This document is a proposal. Each item is released only after its acceptance criteria pass on real infrastructure, matching the rule used for earlier milestones.

## Goals

1. Introduce a provider interface and controller configuration that can hold multiple DNS providers without hard-coding cloud-specific behavior into the VPC/Port resource model.
2. Add first-class adapters for AWS Route 53, Cloudflare DNS, and Google Cloud DNS, with explicit capability declarations and credential handling.
3. Preserve the v1.1 guarantees: idempotent reconciliation, no stale records after Port deletion or IP reuse, provider outages never roll back Ports or forwarding, and unmanaged records are never deleted.
4. Publish provider capability, credential, recovery, and limitation documentation.

## Non-goals for v1.2

- Cloud load balancers (AWS NLB/ALB, Google Cloud Load Balancing) remain a separate future workstream; v1.2 is DNS-provider focused.
- Fabric does not become a general-purpose DNS hosting or DNSSEC management plane for external providers. DNSSEC signing and key rollover remain `arca-dns` responsibilities.
- AWS/GCP API compatibility for the Fabric controller API is still out of scope.
- Automatic ACME/TLS certificate issuance, DNS-based service discovery, and multi-region failover routing are out of scope.
- IPv6/AAAA record generation from Fabric Ports is out of scope unless added later as a separate record-type feature.

## Current baseline (v1.1.0)

- `VPC` has optional `dns_zone` and `dns_reverse_zone`; `Port` has optional `dns_name`.
- `internal/dnsclient` implements the `arca-dns` API; `internal/controller/dns.go` contains the outbox reconciler and `DNSClient` interface.
- Controller flags are `--dns-url`, `--dns-api-key`, `--dns-interval`, `--dns-ttl`, and DNS TLS flags.
- State stores `DNSState` records/zones with `pending` / `error` / `applied` status; `GET /v1/dns/status`, `fabricctl dns status`, and Prometheus metrics expose convergence.

## Workstreams

### A. Provider abstraction, configuration, and state migration (required)

Scope:

- Define a `DNSProvider` interface with capability metadata:
  - record types (`A`, `PTR`, optionally `CNAME`, `TXT`)
  - whether the provider can create/delete zones or requires pre-existing zones
  - whether records support ownership metadata (tags/comments/labels)
  - TTL constraints (for example proxied Cloudflare records)
  - batching/rate-limit behavior
- Add controller-level provider configuration. Prefer a small provider config file (JSON/YAML) plus secret-file references over putting credentials in flags or state. Example shape:
  - provider name, type (`arca-dns`, `route53`, `cloudflare`, `gcp`), endpoint/region/project, credential file/role/token reference, optional default zone/TTL settings.
- Add an optional `dns_provider` field to VPCs (defaulting to the configured default provider, preserving v1.1 behavior when omitted). Decide whether provider selection is per VPC or per zone; the initial proposal is per VPC with provider chosen once at VPC creation.
- Extend DNS state records/zones with provider identity and capability status; keep the state schema backward-compatible with existing v1.1 state.
- Keep existing `--dns-url` behavior working as the shorthand for a single default `arca-dns` provider.
- Reconcile each provider independently so one provider outage does not block records for another provider.

Acceptance criteria:

- Existing v1.1 VPCs and state files continue to load and reconcile without changing the `arca-dns` API contract.
- A single controller can reconcile records to two configured providers at the same time; stopping one provider leaves only that provider's records `pending` and does not affect the other.
- Provider capability validation rejects unsupported configurations before reconciliation (for example a PTR reverse zone on a provider without PTR support) with a clear `400`/`invalid` error.
- Credentials never appear in state files, audit entries, logs, `GET /v1/dns/status`, or metrics.
- `fabricctl dns status` and `GET /v1/dns/status` show the provider for every record and zone.

### B. AWS Route 53 adapter (required)

Scope:

- Implement Route 53 API access using the AWS SDK or a minimal SigV4 client; support credential resolution from an operator-provided file/role (no credentials in controller state).
- Resolve hosted zone IDs by zone name, including private hosted zones and reverse zones; support optional explicit zone ID configuration.
- Reconcile A/PTR (and later CNAME/TXT if needed) with batched `ChangeResourceRecordSets` upserts/deletes and wait/poll for `INSYNC` where appropriate.
- Decide zone ownership policy: default to requiring existing hosted zones; optional opt-in hosted-zone creation/deletion if the operator enables it. Never delete a hosted zone unless Fabric created it and the VPC/zone is removed.
- Preserve records not managed by Fabric; track ownership in controller state and avoid deleting unrelated records with the same name/type unless they were applied by Fabric.

Acceptance criteria:

- Creating a Fabric Port creates the expected A record in the configured Route 53 zone; deleting the Port removes it; deleting the VPC removes Fabric-managed records and (only if opt-in created) the Fabric-created zone.
- Port delete/recreate and IP reuse do not leave stale records or delete unrelated records in the same hosted zone.
- Route 53 API outage leaves records `pending`; recovery converges without duplicate changes, and Ports remain usable.
- Private hosted zone and reverse-zone PTR behavior is verified in a real Route 53 lab account/zone.
- Credential and permission documentation includes the minimum IAM policy for the configured zone(s).

### C. Cloudflare DNS adapter (required)

Scope:

- Implement Cloudflare API v4 access with a scoped API token (zone DNS edit permission) provided through a secret file/environment reference.
- Resolve zone IDs by zone name; reconcile A records (and optional CNAME/TXT when enabled) with record ownership tracked by controller state and, where available, Cloudflare record comments.
- Declare PTR as unsupported for normal Cloudflare zones in provider capabilities; reject a VPC that requests `dns_reverse_zone` with the Cloudflare provider unless a supported configuration is explicitly added later.
- Handle Cloudflare TTL rules (including `1`/auto and proxied-record constraints) without silently changing user-visible Fabric settings; report provider-specific errors in DNS status.

Acceptance criteria:

- A Fabric Port with `dns_name` creates the expected A record in the Cloudflare zone and removes it on Port/VPC deletion.
- IP reuse and Port recreation converge without duplicate records or deletion of unrelated records.
- Cloudflare API outage leaves records `pending` and converges after recovery without controller restart.
- Requesting PTR/reverse-zone support on Cloudflare fails validation clearly instead of creating partial records.
- Live verification uses a real Cloudflare zone and least-privilege API token.

### D. Google Cloud DNS adapter (required)

Scope:

- Implement Cloud DNS API access with service-account credentials (Workload Identity or operator-provided JSON/key reference kept outside state).
- Support project + managed zone resolution by zone name, including private/reverse managed zones where configured; optional explicit managed zone name.
- Reconcile A/PTR records using change additions/deletions, with batching and conflict/rate-limit retries; preserve unrelated record sets.
- Follow the same zone ownership policy as Route 53: existing managed zones by default, optional opt-in creation/deletion only for Fabric-owned zones.

Acceptance criteria:

- A Fabric Port creates the expected A record in the configured Cloud DNS managed zone; Port/VPC deletion removes Fabric-managed records; PTR works with a configured reverse managed zone.
- IP reuse, Port recreation, and concurrent reconciliation do not leave stale or duplicate records.
- Cloud DNS outage leaves records `pending`; recovery converges without controller restart or lost changes.
- Live verification uses a real GCP project and managed zone with least-privilege service-account permissions.

### E. Operations, observability, and provider security (required)

Scope:

- Extend metrics with provider labels (for example DNS pending/error counts and last sync by provider) without unbounded label cardinality.
- Add provider-specific error messages and retry/backoff handling for rate limits and transient cloud API errors.
- Document credential rotation, least-privilege roles, provider endpoint/region settings, and safe handling of provider configuration files.
- Ensure provider adapters redact credentials and do not log request bodies containing secrets.
- Add provider contract tests using local fake HTTP servers; add optional live cloud smoke tests gated by explicit credentials/environment variables.

Acceptance criteria:

- Metrics and `/v1/dns/status` distinguish provider failures from Fabric state failures.
- A revoked/expired credential leaves existing records in their last applied state, reports `error`/`pending`, and does not crash or block Port operations; rotating credentials converges after reload/restart.
- Audit and logs contain no API tokens, access keys, or service-account private keys.
- Unit/contract tests cover capability validation, ownership preservation, IP reuse, and outage recovery for each provider.

## Milestone plan

| Milestone | Scope | Exit criteria |
|---|---|---|
| v1.2.0-alpha.1 | Provider interface, provider config file/secret references, VPC `dns_provider`, state migration, multi-provider status/metrics | v1.1 state compatibility, two-provider isolation, capability validation, and no-secret checks pass |
| v1.2.0-alpha.2 | Route 53 adapter | Real Route 53 A/PTR lifecycle, outage recovery, ownership, and least-privilege checks pass |
| v1.2.0-alpha.3 | Cloudflare adapter | Real Cloudflare A lifecycle, outage recovery, ownership, and PTR-rejection checks pass |
| v1.2.0-alpha.4 | Google Cloud DNS adapter | Real GCP A/PTR lifecycle, outage recovery, ownership, and credential checks pass |
| v1.2.0 | Hardening, documentation, and measurements | All required acceptance criteria pass; provider capability matrix and known limitations are published |

## Design decisions to settle early

1. **Provider selection scope:** per VPC `dns_provider` is the initial proposal; confirm whether a VPC may need different providers for forward and reverse zones.
2. **Zone creation policy:** default to pre-existing zones for cloud providers to avoid accidental hosted-zone creation; define an explicit opt-in for Fabric-owned zones.
3. **Record ownership:** controller state is the source of truth for Fabric-applied records; use provider comments/tags/labels where available, and never delete records that Fabric cannot prove it applied.
4. **Secret handling:** provider credentials stay in operator-managed files/env/secret mounts, referenced from provider config; no plaintext credentials in state or API responses.
5. **Capability errors:** unsupported record types or zones fail at VPC/Port validation when deterministic, and otherwise remain visible as provider errors without widening rules or silently skipping records.
6. **Compatibility:** v1.1 `--dns-url` remains a valid single-provider configuration; new providers are additive and do not change the default `arca-dns` behavior.
