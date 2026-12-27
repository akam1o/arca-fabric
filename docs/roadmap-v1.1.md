# arca-fabric v1.1 roadmap (proposal)

English | [日本語](roadmap-v1.1.ja.md)

**Theme: multi-tenant operations and ecosystem integration on top of the v1.0 foundation.**

v1.0.0 established HA controllers, PostgreSQL persistence, audit logging, metrics, incremental reconciliation, and published lab limits. v1.1 turns the single-operator, shared-token deployment into a multi-tenant service that integrates with the surrounding Arca projects without weakening the isolation guarantees verified in v1.0.

This document is a proposal. Each item is released only after its acceptance criteria pass on real infrastructure, matching the rule used for earlier milestones.

## Goals

1. Replace the single shared bearer token with per-tenant and per-role authorization, and make management traffic between nodes mutually authenticated.
2. Connect port lifecycle to private DNS records (`arca-dns`) and in-VPC VIP/backend management (`arca-lb`) with recovery-safe reconciliation.
3. Close the Kubernetes and Neutron follow-ups recorded in v0.7, and automate the remaining manual Service gateway step.
4. Extend published scale, soak, and upgrade measurements to the v1.1 feature set.

## Non-goals for v1.1

- Multi-region, IPv6, and AWS API compatibility remain out of scope.
- Normalized PostgreSQL tables: the single JSONB state row with backup remains the persistence model unless a measured limit requires otherwise.
- Full distribution packaging (OS packages, offline bundles) is deferred; HA remains templates plus `scripts/install-ha-node.sh`.
- Replacing the hub-and-spoke VXLAN topology is optional and only proceeds if a reproducible VPP 26.10 split-horizon configuration is found.

## Workstreams

### A. Per-tenant authorization and mTLS (required)

Current state: one shared `FABRIC_TOKEN` authorizes every API call; `Tenant` stores only `id`, `name`, and `created_at`; audit entries record method, path, status, and remote address but no actor or tenant.

Scope:

- Add tenant-scoped API credentials with hashed secrets at rest, roles (`admin`, `tenant`), and rotation through the CLI/API. A tenant credential can manage only resources owned by its tenant.
- Enforce authorization in the controller service layer, not only in HTTP handlers, so the Neutron shim, Terraform provider, CNI, and CLI inherit the same checks.
- Define agent/node credentials separately from tenant credentials so an agent can fetch desired state and post status without gaining tenant API access.
- Record actor, role, tenant, and request ID in audit entries and expose them through `GET /v1/audit`.
- Add optional mTLS for controller↔agent, router-agent, and CNI management traffic, with certificate enrollment or an operator-provided CA bundle.
- Keep a documented migration path from the shared token: a bootstrap admin token creates tenant credentials, then the shared token can be disabled.

Acceptance criteria:

- Tenant A receives `403`/`404` for every read, mutation, and cross-tenant reference involving tenant B's VPCs, subnets, ports, security groups, route tables, peerings, floating IPs, gateways, and audit entries.
- Admin-only endpoints (node registration, tenant management, state inspection, credential management) reject tenant credentials.
- Revoking or rotating a credential takes effect without a controller restart and does not affect other tenants.
- Audit entries identify the acting tenant and credential for every mutation, and never contain secret values.
- With mTLS required, agents without a valid client certificate cannot fetch desired state or report status; existing forwarding is unaffected while a certificate is renewed.
- The full `scripts/e2e.sh` regression passes with the shared token disabled.

### B. Private DNS integration (`arca-dns`, required)

Scope:

- Confirm the `arca-dns` API and failure behavior before finalizing the adapter; keep the controller-to-DNS interface behind a small internal client so the integration can be tested with a fake server.
- Add optional DNS naming to VPC/subnet/port resources (for example a per-VPC private zone and per-port hostname) without changing existing resources when the feature is unused.
- Persist desired DNS records and their applied status in controller state as an outbox, reconcile them on mutation, on controller startup/leadership acquisition, and periodically, and delete records when ports or zones are deleted.
- Make record updates idempotent across IP reuse and port delete/recreate, and make `arca-dns` unavailability block only DNS convergence, never port creation or data-plane forwarding.
- Expose pending/failed DNS state through `GET /v1/nodes`-style status, metrics, and `fabricctl`.

Acceptance criteria:

- Creating a port creates the expected private A/PTR record; deleting the port removes it; deleting a subnet/VPC removes its records.
- A port delete/recreate that reuses the same IP replaces the record without a stale target, verified by querying `arca-dns`.
- Stopping `arca-dns` during mutations leaves records pending; restarting it converges all records without duplicate entries or controller restart.
- A DNS failure never rolls back a port or interrupts existing forwarding.
- Recovery of a controller from PostgreSQL backup converges DNS to the committed state.

### C. In-VPC load balancer integration (`arca-lb`, required)

Scope:

- Confirm the `arca-lb` API and reconciliation model, then add Fabric resources for a VPC-internal VIP with listeners and backend references to Fabric ports.
- Allocate the VIP from a Fabric subnet through IPAM, apply security-group expectations for VIP traffic, and keep backend registration tied to port identity so a deleted or recreated port is removed and re-registered correctly.
- Reconcile desired load-balancer state on mutation, leadership acquisition, and periodically; report pending/failed state and expose the same behavior through the Terraform provider.
- Define how health-check failures and backend removal are surfaced without making the controller the health-check data plane.

Acceptance criteria:

- A client in the same VPC reaches a VIP and traffic is distributed across the configured backends; removing a backend stops new connections to it.
- Deleting a backend port removes it from `arca-lb`; recreating a port with the same IP does not silently inherit the old backend identity.
- Stopping `arca-lb` queues desired changes and converges after restart with no stale backends or listeners.
- Cross-tenant VIP/backend references are rejected under workstream A's authorization model.
- Terraform create, no-diff plan, update, import, and destroy pass for the new resources.

### D. Kubernetes and Neutron follow-ups (required)

Scope:

- Automate installation of the Service CIDR route on the host service-gateway port instead of configuring the VPP VRF route manually.
- Extend `scripts/netpol_to_fabric_sg.py` and `scripts/netpol_controller.py` to support SCTP, named ports, and `ipBlock.except`, and report anything still unsupported.
- Add configurable Neutron security-group translation in `neutron/arca_ml2.py` (or explicitly document the single-owner mode when Fabric security groups remain authoritative).
- Re-verify the primary-CNI k3s lab and Neutron VM lifecycle after the authorization and DNS/LB changes.

Acceptance criteria:

- A fresh primary-CNI k3s node reaches ClusterIP Services and CoreDNS without a manual VPP route command.
- Live NetworkPolicy tests cover SCTP, named ports, and `ipBlock.except`, including a denied case for each.
- Neutron network/subnet/port and QEMU VM lifecycle tests still pass, and the configured security-group ownership mode is verified end to end.
- The v0.7 lab results remain reproducible with tenant-scoped credentials.

### E. Dataplane and operations hardening (stretch / follow-up)

Scope:

- Resynchronize the `arca-router` Linux LCP address automatically after gateway delete/recreate and remove the manual step recorded in v1.0 limitations.
- Investigate full-mesh EVPN with VPP 26.10 split-horizon or a documented alternative; adopt only if it passes route withdrawal, MAC move, and BUM-loop tests.
- Extend `scripts/scale-test.sh` and `scripts/upgrade-test.sh` for a longer-duration soak and larger run (for example 100 tenants / 500 VPCs+subnets / 300 ports), and measure rolling upgrade duration with the new features enabled.
- Improve agent restart behavior further (for example avoid unnecessary VPP churn during reconciliation) if the larger runs expose loss or convergence regressions.

Acceptance criteria:

- Router LCP address is correct after repeated gateway delete/recreate with no manual step.
- Any topology change is accompanied by before/after measurements in `docs/scale.md`, including cross-tenant isolation, packet loss, convergence time, and throughput.
- Published v1.1 limits and recovery procedures are updated for DNS, LB, and authorization behavior.

## Milestone plan

| Milestone | Scope | Exit criteria |
|---|---|---|
| v1.1.0-alpha.1 | Workstream A: tenant credentials, authorization enforcement, audit actor fields, shared-token migration | Authorization unit tests and cross-tenant negative tests pass; e2e passes with shared token disabled |
| v1.1.0-alpha.2 | Workstream A mTLS plus Workstream D Service-route automation and NetworkPolicy gaps | mTLS enforcement test, fresh k3s Service/DNS test, and extended NetworkPolicy tests pass |
| v1.1.0-alpha.3 | Workstream B (`arca-dns`) | DNS lifecycle, outage recovery, and IP-reuse tests pass on the lab |
| v1.1.0-alpha.4 | Workstream C (`arca-lb`) and Terraform resources | VIP/backend lifecycle, outage recovery, and Terraform import/update/destroy tests pass |
| v1.1.0 | Hardening, documentation, and measurements | All required acceptance criteria pass; scale/soak results and known limitations are published |

## Design decisions to settle early

1. **Credential model:** whether tenant tokens are static hashed API keys, short-lived tokens, or both, and how the CLI stores and selects them without breaking existing `FABRIC_TOKEN` scripts.
2. **Agent identity:** whether agent mTLS certificates are issued per node by the controller or provisioned by the operator, and how revocation works during node replacement.
3. **Integration failure semantics:** DNS and LB remain outbox-style asynchronous integrations; the controller stays authoritative for desired state and never blocks VPC/port forwarding on an integration outage.
4. **Security-group ownership with Neutron:** one documented owner per deployment (Fabric or Neutron), not bidirectional rule synchronization.
5. **Compatibility:** existing `/v1` resources remain valid when optional DNS/LB fields are absent, and the Terraform provider and Neutron shim keep working through the v1.1 release.
