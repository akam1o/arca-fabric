package controller

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/akam1o/arca-fabric/internal/dnsprovider"
	"github.com/akam1o/arca-fabric/internal/model"
)

type testDNSProvider struct {
	mu     sync.Mutex
	name   string
	caps   dnsprovider.Capabilities
	fail   bool
	zones  map[string]*dnsprovider.Zone
	nextID int
}

func newTestDNSProvider(name string, caps dnsprovider.Capabilities) *testDNSProvider {
	return &testDNSProvider{name: name, caps: caps, zones: map[string]*dnsprovider.Zone{}}
}

func (p *testDNSProvider) Name() string                           { return p.name }
func (p *testDNSProvider) Type() string                           { return "test" }
func (p *testDNSProvider) Capabilities() dnsprovider.Capabilities { return p.caps }
func (p *testDNSProvider) setFail(v bool) {
	p.mu.Lock()
	p.fail = v
	p.mu.Unlock()
}

func (p *testDNSProvider) GetZone(ctx context.Context, zone string) (*dnsprovider.Zone, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fail {
		return nil, errors.New("provider unavailable")
	}
	z, ok := p.zones[zone]
	if !ok {
		return nil, dnsprovider.ErrNotFound
	}
	cp := &dnsprovider.Zone{Name: z.Name, Token: z.Token}
	cp.Records = append(cp.Records, z.Records...)
	return cp, nil
}

func (p *testDNSProvider) CreateZone(ctx context.Context, zone string, records []dnsprovider.Record) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fail {
		return errors.New("provider unavailable")
	}
	if !p.caps.CreateZone {
		return errors.New("create unsupported")
	}
	z := &dnsprovider.Zone{Name: zone, Token: "z-" + zone}
	for _, rec := range records {
		p.nextID++
		rec.ID = "r" + strings.Repeat("x", 1) + string(rune('0'+p.nextID%10))
		z.Records = append(z.Records, rec)
	}
	p.zones[zone] = z
	return nil
}

func (p *testDNSProvider) ApplyRecords(ctx context.Context, zone string, current *dnsprovider.Zone, upsert []dnsprovider.Record, remove []dnsprovider.Record) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fail {
		return errors.New("provider unavailable")
	}
	z := p.zones[zone]
	if z == nil {
		return dnsprovider.ErrNotFound
	}
	for _, old := range remove {
		out := z.Records[:0]
		for _, rec := range z.Records {
			if normalizeDNSRecordName(zone, rec.Name) == normalizeDNSRecordName(zone, old.Name) &&
				strings.EqualFold(rec.Type, old.Type) && rec.Value == old.Value {
				continue
			}
			out = append(out, rec)
		}
		z.Records = out
	}
	for _, d := range upsert {
		updated := false
		for i := range z.Records {
			if normalizeDNSRecordName(zone, z.Records[i].Name) == normalizeDNSRecordName(zone, d.Name) &&
				strings.EqualFold(z.Records[i].Type, d.Type) {
				z.Records[i].TTL, z.Records[i].Value = d.TTL, d.Value
				updated = true
				break
			}
		}
		if !updated {
			p.nextID++
			d.ID = "r" + string(rune('0'+p.nextID%10))
			z.Records = append(z.Records, d)
		}
	}
	return nil
}

func (p *testDNSProvider) DeleteZone(ctx context.Context, zone string, current *dnsprovider.Zone) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fail {
		return errors.New("provider unavailable")
	}
	delete(p.zones, zone)
	return nil
}

func (p *testDNSProvider) records(zone string) []dnsprovider.Record {
	p.mu.Lock()
	defer p.mu.Unlock()
	if z := p.zones[zone]; z != nil {
		return append([]dnsprovider.Record(nil), z.Records...)
	}
	return nil
}

func TestMultiProviderReconcileIsolation(t *testing.T) {
	store, err := OpenStore("")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(st *model.State) error {
		if _, err := CreateNode(st, "n1", "10.255.0.1", 24); err != nil {
			return err
		}
		if _, err := CreateTenant(st, "t1", ""); err != nil {
			return err
		}
		if _, err := CreateVPCWithDNSProvider(st, "v1", "t1", "", "10.40.0.0/16", "a.internal.", "1.40.10.in-addr.arpa.", "p1"); err != nil {
			return err
		}
		if _, err := CreateSubnet(st, "s1", "v1", "", "10.40.1.0/24"); err != nil {
			return err
		}
		if _, err := CreatePort(st, PortRequest{ID: "p1", Subnet: "s1", IP: "10.40.1.10", DNSName: "web", Binding: model.Binding{Type: "netns", Node: "n1"}}); err != nil {
			return err
		}
		if _, err := CreateVPCWithDNSProvider(st, "v2", "t1", "", "10.41.0.0/16", "b.internal.", "", "p2"); err != nil {
			return err
		}
		if _, err := CreateSubnet(st, "s2", "v2", "", "10.41.1.0/24"); err != nil {
			return err
		}
		if _, err := CreatePort(st, PortRequest{ID: "p2", Subnet: "s2", IP: "10.41.1.10", DNSName: "api", Binding: model.Binding{Type: "netns", Node: "n1"}}); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	p1 := newTestDNSProvider("p1", dnsprovider.Capabilities{PTR: true, CreateZone: true, DeleteZone: true})
	p2 := newTestDNSProvider("p2", dnsprovider.Capabilities{CreateZone: true, DeleteZone: true})
	r := NewDNSReconcilerWithProviders(store, map[string]dnsprovider.Provider{"p1": p1, "p2": p2}, "p1", 60)
	ctx := context.Background()

	p1.setFail(true)
	if err := r.Reconcile(ctx); err == nil {
		t.Fatal("expected reconcile error for failing provider p1")
	}
	if len(p1.records("a.internal.")) != 0 {
		t.Fatalf("p1 should have no records while failing: %+v", p1.records("a.internal."))
	}
	if recs := p2.records("b.internal."); len(recs) != 1 || recs[0].Value != "10.41.1.10" {
		t.Fatalf("p2 should converge independently: %+v", recs)
	}
	_ = store.View(func(st *model.State) error {
		if st.DNS == nil {
			t.Fatal("DNS state missing")
		}
		rec1 := st.DNS.Records["p1|a.internal.|web.a.internal.|A"]
		if rec1 == nil || rec1.Provider != "p1" || rec1.Status != "pending" {
			t.Fatalf("p1 record status wrong: %+v", st.DNS.Records)
		}
		rec2 := st.DNS.Records["p2|b.internal.|api.b.internal.|A"]
		if rec2 == nil || rec2.Provider != "p2" || rec2.Status != "applied" {
			t.Fatalf("p2 record status wrong: %+v", st.DNS.Records)
		}
		if st.DNS.Zones["p1|a.internal."] == nil || st.DNS.Zones["p2|b.internal."] == nil {
			t.Fatalf("zone state keys missing: %+v", st.DNS.Zones)
		}
		return nil
	})

	p1.setFail(false)
	if err := r.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if recs := p1.records("a.internal."); len(recs) != 1 || recs[0].Value != "10.40.1.10" {
		t.Fatalf("p1 did not converge: %+v", recs)
	}
	if recs := p1.records("1.40.10.in-addr.arpa."); len(recs) != 1 || recs[0].Value != "web.a.internal." {
		t.Fatalf("p1 PTR did not converge: %+v", recs)
	}
	_ = store.View(func(st *model.State) error {
		if st.DNS.Records["p1|a.internal.|web.a.internal.|A"].Status != "applied" {
			t.Fatalf("p1 record not applied: %+v", st.DNS.Records)
		}
		return nil
	})
}

func TestLegacyV11DNSStateMigration(t *testing.T) {
	store, err := OpenStore("")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(st *model.State) error {
		_, _ = CreateNode(st, "n1", "10.255.0.1", 24)
		_, _ = CreateTenant(st, "t1", "")
		if _, err := CreateVPCWithDNS(st, "v1", "t1", "", "10.40.0.0/16", "legacy.internal.", ""); err != nil {
			return err
		}
		if _, err := CreateSubnet(st, "s1", "v1", "", "10.40.1.0/24"); err != nil {
			return err
		}
		_, err := CreatePort(st, PortRequest{ID: "p1", Subnet: "s1", IP: "10.40.1.10", DNSName: "web", Binding: model.Binding{Type: "netns", Node: "n1"}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// Simulate a v1.1 state file keyed without provider.
	if err := store.UpdateDNS(func(st *model.State) error {
		st.DNS = &model.DNSState{
			Records: map[string]*model.DNSRecordState{
				"legacy.internal.|web.legacy.internal.|A": {
					Key: "legacy.internal.|web.legacy.internal.|A", Zone: "legacy.internal.",
					Name: "web.legacy.internal.", Type: "A", TTL: 60, Value: "10.40.1.10", Status: "applied",
				},
			},
			Zones: map[string]*model.DNSZoneState{
				"legacy.internal.": {Zone: "legacy.internal.", Created: true, Status: "applied"},
			},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	p := newTestDNSProvider("arca-dns", dnsprovider.Capabilities{PTR: true, CreateZone: true, DeleteZone: true})
	r := NewDNSReconciler(store, p, 60)
	p.setFail(true)
	if err := r.Reconcile(context.Background()); err == nil {
		t.Fatal("expected provider error")
	}
	_ = store.View(func(st *model.State) error {
		if _, ok := st.DNS.Records["legacy.internal.|web.legacy.internal.|A"]; ok {
			t.Fatalf("legacy record key was not migrated: %+v", st.DNS.Records)
		}
		rec := st.DNS.Records["arca-dns|legacy.internal.|web.legacy.internal.|A"]
		if rec == nil || rec.Provider != "arca-dns" || rec.Status != "pending" {
			t.Fatalf("migrated pending record missing: %+v", st.DNS.Records)
		}
		return nil
	})
	p.setFail(false)
	if err := r.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = store.View(func(st *model.State) error {
		rec := st.DNS.Records["arca-dns|legacy.internal.|web.legacy.internal.|A"]
		if rec == nil || rec.Status != "applied" || rec.Provider != "arca-dns" {
			t.Fatalf("migrated record did not converge: %+v", st.DNS.Records)
		}
		if st.DNS.Zones["arca-dns|legacy.internal."] == nil {
			t.Fatalf("migrated zone key missing: %+v", st.DNS.Zones)
		}
		return nil
	})
}

func TestDNSProviderCapabilityValidation(t *testing.T) {
	store, err := OpenStore("")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(store, "secret")
	srv.Audit = &AuditLog{}
	srv.DNSProviders = map[string]dnsprovider.Capabilities{
		"cf":  {PTR: false, CreateZone: false, DeleteZone: false, OwnershipMetadata: true},
		"aws": {PTR: true, CreateZone: false, DeleteZone: false},
	}
	srv.DNSDefaultProvider = "cf"
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/tenants", "secret", map[string]string{"id": "t1"}), http.StatusCreated, "tenant")
	// Default provider cf rejects reverse zone/PTR.
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/vpcs", "secret", map[string]string{
		"id": "v-bad", "tenant_id": "t1", "cidr": "10.50.0.0/16",
		"dns_zone": "bad.internal.", "dns_reverse_zone": "1.50.10.in-addr.arpa.",
	}), http.StatusBadRequest, "PTR on cloudflare")
	// Unknown provider rejected.
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/vpcs", "secret", map[string]string{
		"id": "v-unknown", "tenant_id": "t1", "cidr": "10.51.0.0/16",
		"dns_zone": "u.internal.", "dns_provider": "nope",
	}), http.StatusBadRequest, "unknown provider")
	// Forward-only on cf succeeds and stores the default provider.
	rec := testDo(t, srv, http.MethodPost, "/v1/vpcs", "secret", map[string]string{
		"id": "v-cf", "tenant_id": "t1", "cidr": "10.52.0.0/16",
		"dns_zone": "cf.internal.",
	})
	mustStatus(t, rec, http.StatusCreated, "forward-only cloudflare")
	if !strings.Contains(rec.Body.String(), `"dns_provider":"cf"`) {
		t.Fatalf("default provider not stored: %s", rec.Body.String())
	}
	// AWS supports PTR.
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/vpcs", "secret", map[string]string{
		"id": "v-aws", "tenant_id": "t1", "cidr": "10.53.0.0/16",
		"dns_zone": "aws.internal.", "dns_reverse_zone": "1.53.10.in-addr.arpa.", "dns_provider": "aws",
	}), http.StatusCreated, "PTR on aws")
}
