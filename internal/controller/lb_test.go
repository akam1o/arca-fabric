package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/akam1o/arca-fabric/internal/lbclient"
	"github.com/akam1o/arca-fabric/internal/model"
)

type fakeLBStoreEntry struct {
	vip         lbclient.VirtualIP
	resourceVer int
}

type fakeLBServer struct {
	mu        sync.Mutex
	vips      map[string]*fakeLBStoreEntry
	fail      bool
	healthBad bool
	revision  int
	srv       *httptest.Server
}

func newFakeLBServer(t *testing.T) *fakeLBServer {
	t.Helper()
	f := &fakeLBServer{vips: map[string]*fakeLBStoreEntry{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeLBServer) setFail(v bool) {
	f.mu.Lock()
	f.fail = v
	f.mu.Unlock()
}

func (f *fakeLBServer) setHealthBad(v bool) {
	f.mu.Lock()
	f.healthBad = v
	f.mu.Unlock()
}

func (f *fakeLBServer) get(namespace, name string) *lbclient.VirtualIP {
	f.mu.Lock()
	defer f.mu.Unlock()
	entry := f.vips[namespace+"/"+name]
	if entry == nil {
		return nil
	}
	vip := entry.vip
	vip.Metadata.ResourceVersion = fmt.Sprintf("%d", entry.resourceVer)
	st := f.statusLocked(vip)
	vip.Status = &st
	return &vip
}

func (f *fakeLBServer) statusLocked(vip lbclient.VirtualIP) lbclient.VIPStatus {
	total := len(vip.Spec.Backends)
	healthy := total
	if f.healthBad {
		healthy = 0
	}
	return lbclient.VIPStatus{Ready: !f.healthBad, HealthyBackends: healthy, TotalBackends: total}
}

func (f *fakeLBServer) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	const prefix = "/api/v1/vips"
	if r.URL.Path == prefix {
		if r.Method != http.MethodPost {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		var vip lbclient.VirtualIP
		if err := json.NewDecoder(r.Body).Decode(&vip); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		key := vip.Metadata.Namespace + "/" + vip.Metadata.Name
		if existing := f.vips[key]; existing != nil {
			if !reflect.DeepEqual(existing.vip.Spec, vip.Spec) || !reflect.DeepEqual(existing.vip.Metadata.Annotations, vip.Metadata.Annotations) {
				http.Error(w, "conflict", http.StatusConflict)
				return
			}
			resp := existing.vip
			resp.Metadata.ResourceVersion = fmt.Sprintf("%d", existing.resourceVer)
			st := f.statusLocked(resp)
			resp.Status = &st
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		f.revision++
		entry := &fakeLBStoreEntry{vip: vip, resourceVer: f.revision}
		f.vips[key] = entry
		resp := vip
		resp.Metadata.ResourceVersion = fmt.Sprintf("%d", entry.resourceVer)
		st := f.statusLocked(resp)
		resp.Status = &st
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(resp)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, prefix+"/")
	parts := strings.Split(rest, "/")
	if len(parts) < 2 {
		http.NotFound(w, r)
		return
	}
	namespace, name := parts[0], parts[1]
	key := namespace + "/" + name
	entry := f.vips[key]
	if entry == nil {
		http.Error(w, `{"code":"NOT_FOUND"}`, http.StatusNotFound)
		return
	}
	if len(parts) == 3 && parts[2] == "status" && r.Method == http.MethodGet {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"namespace": namespace, "name": name, "status": f.statusLocked(entry.vip),
		})
		return
	}
	switch r.Method {
	case http.MethodGet:
		resp := entry.vip
		resp.Metadata.ResourceVersion = fmt.Sprintf("%d", entry.resourceVer)
		st := f.statusLocked(resp)
		resp.Status = &st
		_ = json.NewEncoder(w).Encode(resp)
	case http.MethodPut:
		var vip lbclient.VirtualIP
		if err := json.NewDecoder(r.Body).Decode(&vip); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if vip.Metadata.ResourceVersion != fmt.Sprintf("%d", entry.resourceVer) {
			http.Error(w, "conflict", http.StatusConflict)
			return
		}
		f.revision++
		entry.vip = vip
		entry.resourceVer = f.revision
		resp := vip
		resp.Metadata.ResourceVersion = fmt.Sprintf("%d", entry.resourceVer)
		st := f.statusLocked(resp)
		resp.Status = &st
		_ = json.NewEncoder(w).Encode(resp)
	case http.MethodDelete:
		delete(f.vips, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

func lbTestSetup(t *testing.T) (*Store, *fakeLBServer, *LBReconciler) {
	t.Helper()
	store, err := OpenStore("")
	if err != nil {
		t.Fatal(err)
	}
	err = store.Update(func(st *model.State) error {
		if _, err := CreateNode(st, "n1", "10.255.0.1", 24); err != nil {
			return err
		}
		if _, err := CreateTenant(st, "t1", ""); err != nil {
			return err
		}
		if _, err := CreateVPC(st, "v1", "t1", "", "10.50.0.0/16"); err != nil {
			return err
		}
		if _, err := CreateSubnet(st, "s1", "v1", "", "10.50.1.0/24"); err != nil {
			return err
		}
		for _, p := range []struct{ id, ip string }{{"b1", "10.50.1.10"}, {"b2", "10.50.1.11"}, {"client", "10.50.1.12"}} {
			if _, err := CreatePort(st, PortRequest{
				ID: p.id, Subnet: "s1", IP: p.ip,
				Binding: model.Binding{Type: "netns", Node: "n1"},
			}); err != nil {
				return err
			}
		}
		_, err := CreateLoadBalancer(st, LoadBalancerRequest{
			ID: "web", VPCID: "v1", SubnetID: "s1",
			Listeners:   []model.LBListener{{Port: 80, Protocol: "tcp"}},
			Backends:    []model.LBBackend{{PortID: "b1", Weight: 1}, {PortID: "b2", Weight: 2}},
			HealthCheck: &model.LBHealthCheck{Type: "tcp", TCPPort: 8080, IntervalSeconds: 5, TimeoutSeconds: 2},
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	fake := newFakeLBServer(t)
	client := lbclient.New(fake.srv.URL, fake.srv.Client())
	return store, fake, NewLBReconciler(store, client)
}

func TestLBReconcileLifecycleOutageAndBackends(t *testing.T) {
	store, fake, r := lbTestSetup(t)
	ctx := t.Context()
	var lb *model.LoadBalancer
	_ = store.View(func(st *model.State) error { lb = st.LoadBalancers["web"]; return nil })
	if lb.VIP != "10.50.1.2" {
		t.Fatalf("auto VIP = %q, want 10.50.1.2", lb.VIP)
	}
	vipName := LBVIPName("web", 80, "TCP")
	key := "default/" + vipName

	var revBefore int64
	_ = store.View(func(st *model.State) error { revBefore = st.Revision; return nil })

	// arca-lb unavailable: desired VIP is pending, LB and backends remain.
	fake.setFail(true)
	if err := r.Reconcile(ctx); err == nil {
		t.Fatal("expected reconcile failure while arca-lb is unavailable")
	}
	_ = store.View(func(st *model.State) error {
		if st.Revision != revBefore {
			t.Fatalf("LB reconcile advanced revision %d -> %d", revBefore, st.Revision)
		}
		entry := st.LB.VirtualIPs[key]
		if entry == nil || entry.Status != "pending" || entry.Message == "" {
			t.Fatalf("pending VIP entry missing: %+v", st.LB)
		}
		if len(st.LoadBalancers["web"].Backends) != 2 {
			t.Fatal("LB backends were rolled back by arca-lb failure")
		}
		return nil
	})

	fake.setFail(false)
	if err := r.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	got := fake.get("default", vipName)
	if got == nil || got.Spec.Address != "10.50.1.2" || got.Spec.Port != 80 || got.Spec.Protocol != "TCP" {
		t.Fatalf("unexpected arca-lb VIP: %+v", got)
	}
	if len(got.Spec.Backends) != 2 || got.Spec.Backends[0].Address != "10.50.1.10" || got.Spec.Backends[1].Address != "10.50.1.11" {
		t.Fatalf("unexpected backends: %+v", got.Spec.Backends)
	}
	if got.Spec.HealthCheck == nil || got.Spec.HealthCheck.Type != "tcp" || got.Spec.HealthCheck.TCP == nil || got.Spec.HealthCheck.TCP.Port != 8080 {
		t.Fatalf("unexpected health check: %+v", got.Spec.HealthCheck)
	}
	if got.Metadata.Annotations[lbAnnotationOwner] != "web" {
		t.Fatalf("owner annotation missing: %+v", got.Metadata)
	}
	_ = store.View(func(st *model.State) error {
		entry := st.LB.VirtualIPs[key]
		if entry == nil || entry.Status != "applied" || !entry.Ready || entry.HealthyBackends != 2 || entry.TotalBackends != 2 {
			t.Fatalf("unexpected applied status: %+v", entry)
		}
		return nil
	})

	// Idempotent second reconcile keeps one VIP and same resource version.
	rv := got.Metadata.ResourceVersion
	if err := r.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if got2 := fake.get("default", vipName); got2.Metadata.ResourceVersion != rv {
		t.Fatalf("idempotent reconcile changed resourceVersion %s -> %s", rv, got2.Metadata.ResourceVersion)
	}

	// Health failure is surfaced in status without changing the spec.
	fake.setHealthBad(true)
	if err := r.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	_ = store.View(func(st *model.State) error {
		entry := st.LB.VirtualIPs[key]
		if entry.Ready || entry.HealthyBackends != 0 || entry.TotalBackends != 2 {
			t.Fatalf("health status not surfaced: %+v", entry)
		}
		return nil
	})
	fake.setHealthBad(false)

	// Deleting a backend port removes it from the LB and arca-lb.
	if err := store.Update(func(st *model.State) error { return DeletePort(st, "b2") }); err != nil {
		t.Fatal(err)
	}
	if err := r.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	got = fake.get("default", vipName)
	if len(got.Spec.Backends) != 1 || got.Spec.Backends[0].Address != "10.50.1.10" {
		t.Fatalf("deleted backend still present: %+v", got.Spec.Backends)
	}

	// Recreating a port with the same IP does not inherit the old backend identity.
	if err := store.Update(func(st *model.State) error {
		_, err := CreatePort(st, PortRequest{ID: "b2-new", Subnet: "s1", IP: "10.50.1.11", Binding: model.Binding{Type: "netns", Node: "n1"}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	got = fake.get("default", vipName)
	if len(got.Spec.Backends) != 1 {
		t.Fatalf("recreated port silently inherited backend: %+v", got.Spec.Backends)
	}

	// Removing the last backend updates arca-lb to an empty backend list.
	if err := store.Update(func(st *model.State) error { return DeletePort(st, "b1") }); err != nil {
		t.Fatal(err)
	}
	if err := r.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if got = fake.get("default", vipName); len(got.Spec.Backends) != 0 {
		t.Fatalf("expected no backends, got %+v", got.Spec.Backends)
	}

	// Deleting the LB removes the VIP from arca-lb and state.
	if err := store.Update(func(st *model.State) error { return DeleteLoadBalancer(st, "web") }); err != nil {
		t.Fatal(err)
	}
	if err := r.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if fake.get("default", vipName) != nil {
		t.Fatal("stale VIP remains in arca-lb after LB delete")
	}
	_ = store.View(func(st *model.State) error {
		if len(st.LB.VirtualIPs) != 0 {
			t.Fatalf("stale LB state remains: %+v", st.LB.VirtualIPs)
		}
		return nil
	})
}

func TestLBValidationAndTenantAuth(t *testing.T) {
	store, err := OpenStore("")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(store, "secret")
	srv.Audit = &AuditLog{}
	for _, n := range []string{"n1"} {
		mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/nodes", "secret", map[string]any{
			"name": n, "underlay_ip": "10.255.0.1", "prefix_len": 24,
		}), http.StatusCreated, "create node")
	}
	for _, id := range []string{"ta", "tb"} {
		mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/tenants", "secret", map[string]string{"id": id}),
			http.StatusCreated, "create tenant "+id)
	}
	tokenA := createCredentialToken(t, srv, "secret", "cred-a", RoleTenant, "ta", "")
	tokenB := createCredentialToken(t, srv, "secret", "cred-b", RoleTenant, "tb", "")
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/vpcs", tokenA, map[string]string{
		"id": "va", "tenant_id": "ta", "cidr": "10.60.0.0/16",
	}), http.StatusCreated, "vpc va")
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/subnets", tokenA, map[string]string{
		"id": "sa", "vpc_id": "va", "cidr": "10.60.1.0/24",
	}), http.StatusCreated, "subnet sa")
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/ports", tokenA, map[string]any{
		"id": "pa", "subnet_id": "sa", "ip": "10.60.1.10", "binding": map[string]string{"type": "netns", "node": "n1"},
	}), http.StatusCreated, "port pa")
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/vpcs", tokenB, map[string]string{
		"id": "vb", "tenant_id": "tb", "cidr": "10.60.0.0/16",
	}), http.StatusCreated, "vpc vb")
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/subnets", tokenB, map[string]string{
		"id": "sb", "vpc_id": "vb", "cidr": "10.60.1.0/24",
	}), http.StatusCreated, "subnet sb")
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/ports", tokenB, map[string]any{
		"id": "pb", "subnet_id": "sb", "ip": "10.60.1.10", "binding": map[string]string{"type": "netns", "node": "n1"},
	}), http.StatusCreated, "port pb")

	// Tenant A creates an LB with its own backend.
	rec := testDo(t, srv, http.MethodPost, "/v1/load-balancers", tokenA, map[string]any{
		"id": "lb-a", "vpc_id": "va", "subnet_id": "sa",
		"listeners": []map[string]any{{"port": 443, "protocol": "tcp"}},
		"backends":  []map[string]any{{"port_id": "pa", "weight": 1}},
	})
	mustStatus(t, rec, http.StatusCreated, "tenant A create lb")
	// Cross-tenant VPC and backend references are rejected.
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/load-balancers", tokenA, map[string]any{
		"id": "lb-evil", "vpc_id": "vb", "subnet_id": "sb",
		"listeners": []map[string]any{{"port": 80, "protocol": "tcp"}},
	}), http.StatusNotFound, "tenant A lb in tenant B vpc")
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/load-balancers", "secret", map[string]any{
		"id": "lb-mixed", "vpc_id": "va", "subnet_id": "sa",
		"listeners": []map[string]any{{"port": 80, "protocol": "tcp"}},
		"backends":  []map[string]any{{"port_id": "pb"}},
	}), http.StatusBadRequest, "admin lb with cross-tenant backend")
	// Tenant B cannot read/update/delete tenant A's LB.
	mustStatus(t, testDo(t, srv, http.MethodGet, "/v1/load-balancers/lb-a", tokenB, nil), http.StatusNotFound, "tenant B get lb-a")
	mustStatus(t, testDo(t, srv, http.MethodDelete, "/v1/load-balancers/lb-a", tokenB, nil), http.StatusNotFound, "tenant B delete lb-a")
	mustStatus(t, testDo(t, srv, http.MethodGet, "/v1/lb/status", tokenA, nil), http.StatusForbidden, "tenant lb status")

	// Invalid listeners/backends/VIP conflicts.
	rec = testDo(t, srv, http.MethodPost, "/v1/load-balancers", tokenA, map[string]any{
		"id": "lb-bad-proto", "vpc_id": "va", "subnet_id": "sa",
		"listeners": []map[string]any{{"port": 80, "protocol": "icmp"}},
	})
	mustStatus(t, rec, http.StatusBadRequest, "bad listener protocol")
	rec = testDo(t, srv, http.MethodPost, "/v1/load-balancers", tokenA, map[string]any{
		"id": "lb-dup", "vpc_id": "va", "subnet_id": "sa",
		"listeners": []map[string]any{{"port": 80, "protocol": "tcp"}, {"port": 80, "protocol": "TCP"}},
	})
	mustStatus(t, rec, http.StatusConflict, "duplicate listener")
	rec = testDo(t, srv, http.MethodPost, "/v1/load-balancers", tokenA, map[string]any{
		"id": "lb-vip-conflict", "vpc_id": "va", "subnet_id": "sa", "vip": "10.60.1.10",
		"listeners": []map[string]any{{"port": 80, "protocol": "tcp"}},
	})
	mustStatus(t, rec, http.StatusConflict, "VIP conflicts with port IP")
	rec = testDo(t, srv, http.MethodPost, "/v1/load-balancers", tokenA, map[string]any{
		"id": "lb-same-vip", "vpc_id": "va", "subnet_id": "sa", "vip": "10.60.1.2",
		"listeners": []map[string]any{{"port": 80, "protocol": "tcp"}},
	})
	mustStatus(t, rec, http.StatusConflict, "VIP conflicts with another LB")
	// Update rejects immutable VIP change.
	rec = testDo(t, srv, http.MethodPut, "/v1/load-balancers/lb-a", tokenA, map[string]any{
		"vip":       "10.60.1.99",
		"listeners": []map[string]any{{"port": 443, "protocol": "tcp"}},
		"backends":  []map[string]any{{"port_id": "pa"}},
	})
	mustStatus(t, rec, http.StatusBadRequest, "immutable VIP update")
	// Update backend weight works.
	rec = testDo(t, srv, http.MethodPut, "/v1/load-balancers/lb-a", tokenA, map[string]any{
		"listeners": []map[string]any{{"port": 443, "protocol": "tcp"}},
		"backends":  []map[string]any{{"port_id": "pa", "weight": 5}},
	})
	mustStatus(t, rec, http.StatusOK, "update lb-a")
	var updated model.LoadBalancer
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if len(updated.Backends) != 1 || updated.Backends[0].Weight != 5 || updated.VIP == "" {
		t.Fatalf("unexpected updated LB: %+v", updated)
	}
}

func TestLBValidationErrors(t *testing.T) {
	st := model.NewState()
	_, _ = CreateNode(st, "n1", "10.255.0.1", 24)
	_, _ = CreateTenant(st, "t1", "")
	_, _ = CreateVPC(st, "v1", "t1", "", "10.70.0.0/16")
	_, _ = CreateSubnet(st, "s1", "v1", "", "10.70.1.0/24")
	_, _ = CreatePort(st, PortRequest{ID: "p1", Subnet: "s1", Binding: model.Binding{Type: "netns", Node: "n1"}})
	if _, err := CreateLoadBalancer(st, LoadBalancerRequest{
		ID: "bad", VPCID: "v1", SubnetID: "s1",
		Listeners:   []model.LBListener{{Port: 80, Protocol: "TCP"}},
		Backends:    []model.LBBackend{{PortID: "p1", Weight: 0}},
		HealthCheck: &model.LBHealthCheck{Type: "http", HTTPPort: 80, IntervalSeconds: 3, TimeoutSeconds: 5},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected health check timeout validation error, got %v", err)
	}
	if _, err := CreateLoadBalancer(st, LoadBalancerRequest{
		ID: "bad2", VPCID: "v1", SubnetID: "s1", EncapType: "GRE6",
		Listeners: []model.LBListener{{Port: 80, Protocol: "TCP"}},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected IPv6 encap rejection, got %v", err)
	}
}
