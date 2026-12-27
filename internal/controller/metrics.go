package controller

import (
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/akam1o/arca-fabric/internal/model"
)

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	var st *stateSnapshot
	_ = s.Store.View(func(state *model.State) error {
		st = &stateSnapshot{
			revision: state.Revision,
			counts: map[string]int{
				"nodes":           len(state.Nodes),
				"tenants":         len(state.Tenants),
				"vpcs":            len(state.VPCs),
				"subnets":         len(state.Subnets),
				"ports":           len(state.Ports),
				"security_groups": len(state.SecurityGroups),
				"route_tables":    len(state.RouteTables),
				"gateways":        len(state.Gateways),
				"peerings":        len(state.Peerings),
				"floating_ips":    len(state.FloatingIPs),
				"dns_records":     0,
				"dns_zones":       0,
				"load_balancers":  len(state.LoadBalancers),
			},
			nodes: make([]nodeMetric, 0, len(state.Nodes)),
		}
		if state.LB != nil {
			st.counts["lb_virtual_ips"] = len(state.LB.VirtualIPs)
			for _, vip := range state.LB.VirtualIPs {
				if vip.Status != "applied" {
					st.lbPending++
				} else if vip.TotalBackends > 0 && vip.HealthyBackends < vip.TotalBackends {
					st.lbUnhealthy++
				}
			}
			if !state.LB.LastSyncAt.IsZero() {
				st.lbLastSync = float64(state.LB.LastSyncAt.Unix())
			}
		}
		if state.DNS != nil {
			st.counts["dns_records"] = len(state.DNS.Records)
			st.counts["dns_zones"] = len(state.DNS.Zones)
			if !state.DNS.LastSyncAt.IsZero() {
				st.dnsLastSync = float64(state.DNS.LastSyncAt.Unix())
			}
			st.dnsProviderRecords = map[string]map[string]int{}
			st.dnsProviderErrors = map[string]int{}
			for _, rec := range state.DNS.Records {
				if rec.Status == "pending" {
					st.dnsPending++
				}
				prov := rec.Provider
				if prov == "" {
					prov = "default"
				}
				if st.dnsProviderRecords[prov] == nil {
					st.dnsProviderRecords[prov] = map[string]int{}
				}
				st.dnsProviderRecords[prov][rec.Status]++
			}
			for _, z := range state.DNS.Zones {
				if z.Status == "error" {
					st.dnsErrors++
					prov := z.Provider
					if prov == "" {
						prov = "default"
					}
					st.dnsProviderErrors[prov]++
				}
			}
		}
		for _, n := range state.Nodes {
			inSync := 0.0
			if n.AppliedRevision == state.Revision {
				inSync = 1
			}
			lastSeen := 0.0
			if !n.LastSeen.IsZero() {
				lastSeen = float64(n.LastSeen.Unix())
			}
			st.nodes = append(st.nodes, nodeMetric{
				name: n.Name, applied: n.AppliedRevision, lastSeen: lastSeen, inSync: inSync,
			})
		}
		sort.Slice(st.nodes, func(i, j int) bool { return st.nodes[i].name < st.nodes[j].name })
		return nil
	})
	if st == nil {
		http.Error(w, "state unavailable", http.StatusInternalServerError)
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# HELP arca_fabric_state_revision Current desired-state revision.\n")
	fmt.Fprintf(&b, "# TYPE arca_fabric_state_revision gauge\n")
	fmt.Fprintf(&b, "arca_fabric_state_revision %d\n", st.revision)
	fmt.Fprintf(&b, "# HELP arca_fabric_resources Number of resources by type.\n")
	fmt.Fprintf(&b, "# TYPE arca_fabric_resources gauge\n")
	keys := make([]string, 0, len(st.counts))
	for k := range st.counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "arca_fabric_resources{type=%q} %d\n", k, st.counts[k])
	}
	fmt.Fprintf(&b, "# HELP arca_fabric_node_applied_revision Desired-state revision applied by each node.\n")
	fmt.Fprintf(&b, "# TYPE arca_fabric_node_applied_revision gauge\n")
	for _, n := range st.nodes {
		fmt.Fprintf(&b, "arca_fabric_node_applied_revision{node=%q} %d\n", n.name, n.applied)
	}
	fmt.Fprintf(&b, "# HELP arca_fabric_node_last_seen_seconds Unix time of the last node status report.\n")
	fmt.Fprintf(&b, "# TYPE arca_fabric_node_last_seen_seconds gauge\n")
	for _, n := range st.nodes {
		fmt.Fprintf(&b, "arca_fabric_node_last_seen_seconds{node=%q} %.0f\n", n.name, n.lastSeen)
	}
	fmt.Fprintf(&b, "# HELP arca_fabric_node_in_sync Whether a node applied the current revision.\n")
	fmt.Fprintf(&b, "# TYPE arca_fabric_node_in_sync gauge\n")
	for _, n := range st.nodes {
		fmt.Fprintf(&b, "arca_fabric_node_in_sync{node=%q} %.0f\n", n.name, n.inSync)
	}
	fmt.Fprintf(&b, "# HELP arca_fabric_dns_last_sync_seconds Unix time of the last DNS outbox update.\n")
	fmt.Fprintf(&b, "# TYPE arca_fabric_dns_last_sync_seconds gauge\n")
	fmt.Fprintf(&b, "arca_fabric_dns_last_sync_seconds %.0f\n", st.dnsLastSync)
	fmt.Fprintf(&b, "# HELP arca_fabric_dns_pending_records DNS records waiting for arca-dns convergence.\n")
	fmt.Fprintf(&b, "# TYPE arca_fabric_dns_pending_records gauge\n")
	fmt.Fprintf(&b, "arca_fabric_dns_pending_records %d\n", st.dnsPending)
	fmt.Fprintf(&b, "# HELP arca_fabric_dns_zone_errors DNS zones whose last reconciliation failed.\n")
	fmt.Fprintf(&b, "# TYPE arca_fabric_dns_zone_errors gauge\n")
	fmt.Fprintf(&b, "arca_fabric_dns_zone_errors %d\n", st.dnsErrors)
	if len(st.dnsProviderRecords) > 0 || len(st.dnsProviderErrors) > 0 {
		fmt.Fprintf(&b, "# HELP arca_fabric_dns_provider_records DNS records by provider and status.\n")
		fmt.Fprintf(&b, "# TYPE arca_fabric_dns_provider_records gauge\n")
		providers := make([]string, 0, len(st.dnsProviderRecords))
		for p := range st.dnsProviderRecords {
			providers = append(providers, p)
		}
		sort.Strings(providers)
		for _, p := range providers {
			statuses := make([]string, 0, len(st.dnsProviderRecords[p]))
			for s := range st.dnsProviderRecords[p] {
				statuses = append(statuses, s)
			}
			sort.Strings(statuses)
			for _, s := range statuses {
				fmt.Fprintf(&b, "arca_fabric_dns_provider_records{provider=%q,status=%q} %d\n", p, s, st.dnsProviderRecords[p][s])
			}
		}
		fmt.Fprintf(&b, "# HELP arca_fabric_dns_provider_zone_errors DNS zone errors by provider.\n")
		fmt.Fprintf(&b, "# TYPE arca_fabric_dns_provider_zone_errors gauge\n")
		errProviders := make([]string, 0, len(st.dnsProviderErrors))
		for p := range st.dnsProviderErrors {
			errProviders = append(errProviders, p)
		}
		sort.Strings(errProviders)
		for _, p := range errProviders {
			fmt.Fprintf(&b, "arca_fabric_dns_provider_zone_errors{provider=%q} %d\n", p, st.dnsProviderErrors[p])
		}
	}
	fmt.Fprintf(&b, "# HELP arca_fabric_lb_last_sync_seconds Unix time of the last load-balancer outbox update.\n")
	fmt.Fprintf(&b, "# TYPE arca_fabric_lb_last_sync_seconds gauge\n")
	fmt.Fprintf(&b, "arca_fabric_lb_last_sync_seconds %.0f\n", st.lbLastSync)
	fmt.Fprintf(&b, "# HELP arca_fabric_lb_pending_vips VirtualIPs waiting for arca-lb convergence.\n")
	fmt.Fprintf(&b, "# TYPE arca_fabric_lb_pending_vips gauge\n")
	fmt.Fprintf(&b, "arca_fabric_lb_pending_vips %d\n", st.lbPending)
	fmt.Fprintf(&b, "# HELP arca_fabric_lb_unhealthy_vips Applied VirtualIPs with unhealthy backends.\n")
	fmt.Fprintf(&b, "# TYPE arca_fabric_lb_unhealthy_vips gauge\n")
	fmt.Fprintf(&b, "arca_fabric_lb_unhealthy_vips %d\n", st.lbUnhealthy)
	s.metricsMu.Lock()
	reqKeys := make([]string, 0, len(s.reqCounts))
	for k := range s.reqCounts {
		reqKeys = append(reqKeys, k)
	}
	sort.Strings(reqKeys)
	fmt.Fprintf(&b, "# HELP arca_fabric_http_requests_total HTTP requests handled by method and status.\n")
	fmt.Fprintf(&b, "# TYPE arca_fabric_http_requests_total counter\n")
	for _, k := range reqKeys {
		parts := strings.SplitN(k, "|", 2)
		method, status := parts[0], ""
		if len(parts) == 2 {
			status = parts[1]
		}
		fmt.Fprintf(&b, "arca_fabric_http_requests_total{method=%q,status=%q} %d\n", method, status, s.reqCounts[k])
	}
	s.metricsMu.Unlock()
	_, _ = io.WriteString(w, b.String())
}

type stateSnapshot struct {
	revision           int64
	counts             map[string]int
	nodes              []nodeMetric
	dnsLastSync        float64
	dnsPending         int
	dnsErrors          int
	dnsProviderRecords map[string]map[string]int
	dnsProviderErrors  map[string]int
	lbLastSync         float64
	lbPending          int
	lbUnhealthy        int
}

type nodeMetric struct {
	name     string
	applied  int64
	lastSeen float64
	inSync   float64
}

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) {
	if err := principalFrom(r).requireAdmin(); err != nil {
		writeServiceError(w, err)
		return
	}
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := parsePositiveInt(raw); err == nil {
			limit = n
		}
	}
	if limit > auditMemoryLimit {
		limit = auditMemoryLimit
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": s.Audit.Tail(limit)})
}

func parsePositiveInt(raw string) (int, error) {
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("invalid positive integer %q", raw)
	}
	return n, nil
}

func (s *Server) recordRequest(r *http.Request, status int, start time.Time) {
	s.metricsMu.Lock()
	if s.reqCounts == nil {
		s.reqCounts = map[string]int64{}
	}
	s.reqCounts[r.Method+"|"+fmt.Sprintf("%d", status)]++
	s.metricsMu.Unlock()
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		if status < 400 {
			return
		}
	}
	// Agent status reports are high-frequency heartbeats, not desired-state
	// mutations; keep them out of the append-only audit log.
	if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/nodes/") && strings.HasSuffix(r.URL.Path, "/status") {
		return
	}
	p := principalFrom(r)
	s.Audit.Record(AuditEntry{
		Time:         start.UTC(),
		Method:       r.Method,
		Path:         r.URL.Path,
		Status:       status,
		RemoteAddr:   r.RemoteAddr,
		DurationMS:   time.Since(start).Milliseconds(),
		Actor:        p.ID,
		Role:         p.Role,
		TenantID:     p.TenantID,
		CredentialID: p.CredentialID,
		RequestID:    p.RequestID,
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (w *statusRecorder) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusRecorder) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}
