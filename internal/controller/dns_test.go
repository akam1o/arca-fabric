package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/akam1o/arca-fabric/internal/dnsclient"
	"github.com/akam1o/arca-fabric/internal/dnsprovider"
	"github.com/akam1o/arca-fabric/internal/model"
)

type fakeDNSZone struct {
	version int
	records []dnsclient.Record
	nextID  int
}

type fakeDNSServer struct {
	mu     sync.Mutex
	zones  map[string]*fakeDNSZone
	fail   bool
	apiKey string
	srv    *httptest.Server
}

func newFakeDNSServer(t *testing.T) *fakeDNSServer {
	t.Helper()
	f := &fakeDNSServer{zones: map[string]*fakeDNSZone{}, apiKey: "test-key"}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeDNSServer) setFail(fail bool) {
	f.mu.Lock()
	f.fail = fail
	f.mu.Unlock()
}

func (f *fakeDNSServer) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.apiKey != "" && r.Header.Get("X-API-Key") != f.apiKey {
		http.Error(w, `{"code":"UNAUTHORIZED"}`, http.StatusUnauthorized)
		return
	}
	if f.fail {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	const prefix = "/api/v1/zones"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		http.NotFound(w, r)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, prefix)
	if rest == "" || rest == "/" {
		if r.Method != http.MethodPost {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Name    string             `json:"name"`
			Records []dnsclient.Record `json:"records"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if _, ok := f.zones[req.Name]; ok {
			http.Error(w, `{"code":"ALREADY_EXISTS"}`, http.StatusConflict)
			return
		}
		z := &fakeDNSZone{version: 1}
		for _, rec := range req.Records {
			z.nextID++
			rec.ID = fmt.Sprintf("r%d", z.nextID)
			z.records = append(z.records, rec)
		}
		f.zones[req.Name] = z
		f.writeZone(w, req.Name, z, http.StatusCreated)
		return
	}
	rest = strings.TrimPrefix(rest, "/")
	parts := strings.SplitN(rest, "/", 2)
	zone := parts[0]
	sub := ""
	if len(parts) == 2 {
		sub = parts[1]
	}
	z, ok := f.zones[zone]
	if !ok {
		http.Error(w, `{"code":"NOT_FOUND"}`, http.StatusNotFound)
		return
	}
	switch {
	case r.Method == http.MethodGet && sub == "records":
		w.Header().Set("ETag", fmt.Sprintf(`"v%d"`, z.version))
		_ = json.NewEncoder(w).Encode(map[string]any{"records": z.records})
	case r.Method == http.MethodPost && sub == "records/batch":
		if strings.Trim(r.Header.Get("If-Match"), `"`) != fmt.Sprintf("v%d", z.version) {
			http.Error(w, `{"code":"CONFLICT"}`, http.StatusConflict)
			return
		}
		var req struct {
			Create []dnsclient.Record       `json:"create"`
			Update []dnsclient.RecordUpdate `json:"update"`
			Delete []struct {
				ID string `json:"id"`
			} `json:"delete"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for _, d := range req.Delete {
			out := z.records[:0]
			found := false
			for _, rec := range z.records {
				if rec.ID == d.ID {
					found = true
					continue
				}
				out = append(out, rec)
			}
			if !found {
				http.Error(w, "record not found", http.StatusNotFound)
				return
			}
			z.records = out
		}
		for _, u := range req.Update {
			found := false
			for i := range z.records {
				if z.records[i].ID == u.ID {
					z.records[i] = dnsclient.Record{ID: u.ID, Name: u.Name, Type: u.Type, TTL: u.TTL, Value: u.Value}
					found = true
					break
				}
			}
			if !found {
				http.Error(w, "record not found", http.StatusNotFound)
				return
			}
		}
		for _, c := range req.Create {
			z.nextID++
			c.ID = fmt.Sprintf("r%d", z.nextID)
			z.records = append(z.records, c)
		}
		z.version++
		f.writeZone(w, zone, z, http.StatusOK)
	case r.Method == http.MethodDelete && sub == "":
		if strings.Trim(r.Header.Get("If-Match"), `"`) != fmt.Sprintf("v%d", z.version) {
			http.Error(w, `{"code":"CONFLICT"}`, http.StatusConflict)
			return
		}
		delete(f.zones, zone)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeDNSServer) writeZone(w http.ResponseWriter, name string, z *fakeDNSZone, status int) {
	w.Header().Set("ETag", fmt.Sprintf(`"v%d"`, z.version))
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"name": name, "version": fmt.Sprintf("v%d", z.version), "records": z.records,
	})
}

func (f *fakeDNSServer) zoneRecords(zone string) []dnsclient.Record {
	f.mu.Lock()
	defer f.mu.Unlock()
	z, ok := f.zones[zone]
	if !ok {
		return nil
	}
	out := make([]dnsclient.Record, len(z.records))
	copy(out, z.records)
	return out
}

func (f *fakeDNSServer) hasZone(zone string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.zones[zone]
	return ok
}

func (f *fakeDNSServer) seedZone(zone string, records ...dnsclient.Record) {
	f.mu.Lock()
	defer f.mu.Unlock()
	z := &fakeDNSZone{version: 1}
	for _, rec := range records {
		z.nextID++
		rec.ID = fmt.Sprintf("r%d", z.nextID)
		z.records = append(z.records, rec)
	}
	f.zones[zone] = z
}

func dnsTestSetup(t *testing.T) (*Store, *fakeDNSServer, *DNSReconciler) {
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
		if _, err := CreateVPCWithDNS(st, "v1", "t1", "", "10.40.0.0/16", "v1.internal.", "1.40.10.in-addr.arpa."); err != nil {
			return err
		}
		if _, err := CreateSubnet(st, "s1", "v1", "", "10.40.1.0/24"); err != nil {
			return err
		}
		if _, err := CreatePort(st, PortRequest{
			ID: "p1", Subnet: "s1", IP: "10.40.1.10", DNSName: "web",
			Binding: model.Binding{Type: "netns", Node: "n1"},
		}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	fake := newFakeDNSServer(t)
	client := dnsclient.New(fake.srv.URL, "test-key", fake.srv.Client())
	r := NewDNSReconciler(store, dnsprovider.NewArcaDNSProvider("arca-dns", client), 60)
	return store, fake, r
}

func TestDNSReconcileLifecycleAndOutage(t *testing.T) {
	store, fake, r := dnsTestSetup(t)
	ctx := t.Context()

	var revBefore int64
	_ = store.View(func(st *model.State) error { revBefore = st.Revision; return nil })

	// arca-dns unavailable: records stay pending, state revision does not move,
	// and the port still exists.
	fake.setFail(true)
	if err := r.Reconcile(ctx); err == nil {
		t.Fatal("expected reconcile failure while arca-dns is unavailable")
	}
	_ = store.View(func(st *model.State) error {
		if st.Revision != revBefore {
			t.Fatalf("DNS reconcile advanced desired revision %d -> %d", revBefore, st.Revision)
		}
		if st.DNS == nil || st.DNS.Zones["arca-dns|v1.internal."] == nil || st.DNS.Zones["arca-dns|v1.internal."].Status != "error" {
			t.Fatalf("zone error status missing: %+v", st.DNS)
		}
		rec := st.DNS.Records["arca-dns|v1.internal.|web.v1.internal.|A"]
		if rec == nil || rec.Status != "pending" || rec.Message == "" {
			t.Fatalf("pending A record missing: %+v", st.DNS.Records)
		}
		if _, ok := st.Ports["p1"]; !ok {
			t.Fatal("port was rolled back by DNS failure")
		}
		return nil
	})

	// arca-dns recovers: converge A and PTR records and mark applied.
	fake.setFail(false)
	if err := r.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	var a []dnsclient.Record
	for _, rec := range fake.zoneRecords("v1.internal.") {
		if rec.Type == "A" {
			a = append(a, rec)
		}
	}
	if len(a) != 1 || a[0].Name != "web.v1.internal." || a[0].Value != "10.40.1.10" || a[0].TTL != 60 {
		t.Fatalf("unexpected A records: %+v", a)
	}
	var ptr []dnsclient.Record
	for _, rec := range fake.zoneRecords("1.40.10.in-addr.arpa.") {
		if rec.Type == "PTR" {
			ptr = append(ptr, rec)
		}
	}
	if len(ptr) != 1 || ptr[0].Name != "10.1.40.10.in-addr.arpa." || ptr[0].Value != "web.v1.internal." {
		t.Fatalf("unexpected PTR records: %+v", ptr)
	}
	_ = store.View(func(st *model.State) error {
		if st.DNS.Zones["arca-dns|v1.internal."].Status != "applied" || st.DNS.LastError != "" {
			t.Fatalf("zone not applied: %+v", st.DNS)
		}
		if st.DNS.Records["arca-dns|v1.internal.|web.v1.internal.|A"].Status != "applied" {
			t.Fatalf("A record not applied: %+v", st.DNS.Records)
		}
		return nil
	})

	// Idempotent second pass must not create duplicate records.
	if err := r.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	aCount := 0
	for _, rec := range fake.zoneRecords("v1.internal.") {
		if rec.Type == "A" {
			aCount++
		}
	}
	if aCount != 1 {
		t.Fatalf("duplicate A records after second reconcile: %d", aCount)
	}

	// Delete port: both records are removed from arca-dns.
	if err := store.Update(func(st *model.State) error { return DeletePort(st, "p1") }); err != nil {
		t.Fatal(err)
	}
	if err := r.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	for _, rec := range fake.zoneRecords("v1.internal.") {
		if rec.Type == "A" {
			t.Fatalf("stale A record after port delete: %+v", rec)
		}
	}
	for _, rec := range fake.zoneRecords("1.40.10.in-addr.arpa.") {
		if rec.Type == "PTR" {
			t.Fatalf("stale PTR record after port delete: %+v", rec)
		}
	}

	// Reuse the same IP with a new name: no stale record from the old port.
	if err := store.Update(func(st *model.State) error {
		_, err := CreatePort(st, PortRequest{
			ID: "p2", Subnet: "s1", IP: "10.40.1.10", DNSName: "api",
			Binding: model.Binding{Type: "netns", Node: "n1"},
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	a = nil
	for _, rec := range fake.zoneRecords("v1.internal.") {
		if rec.Type == "A" {
			a = append(a, rec)
		}
	}
	ptr = nil
	for _, rec := range fake.zoneRecords("1.40.10.in-addr.arpa.") {
		if rec.Type == "PTR" {
			ptr = append(ptr, rec)
		}
	}
	if len(a) != 1 || a[0].Name != "api.v1.internal." || len(ptr) != 1 || ptr[0].Value != "api.v1.internal." {
		t.Fatalf("IP reuse left stale records: A=%+v PTR=%+v", a, ptr)
	}

	// Delete port, subnet, and VPC: Fabric-created zones are removed.
	if err := store.Update(func(st *model.State) error {
		if err := DeletePort(st, "p2"); err != nil {
			return err
		}
		if err := DeleteSubnet(st, "s1"); err != nil {
			return err
		}
		return DeleteVPC(st, "v1")
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if fake.hasZone("v1.internal.") || fake.hasZone("1.40.10.in-addr.arpa.") {
		t.Fatalf("Fabric-created DNS zones were not removed on VPC delete")
	}
}

func TestDNSReconcilePreservesPreexistingZone(t *testing.T) {
	store, fake, r := dnsTestSetup(t)
	fake.seedZone("v1.internal.", dnsclient.Record{ID: "manual", Name: "txt.v1.internal.", Type: "TXT", TTL: 300, Value: "keep-me"})
	if err := r.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	recs := fake.zoneRecords("v1.internal.")
	foundManual, foundA := false, false
	for _, rec := range recs {
		if rec.Type == "TXT" && rec.Value == "keep-me" {
			foundManual = true
		}
		if rec.Type == "A" && rec.Name == "web.v1.internal." {
			foundA = true
		}
	}
	if !foundManual || !foundA {
		t.Fatalf("expected manual TXT and Fabric A record, got %+v", recs)
	}
	if err := store.Update(func(st *model.State) error {
		if err := DeletePort(st, "p1"); err != nil {
			return err
		}
		if err := DeleteSubnet(st, "s1"); err != nil {
			return err
		}
		return DeleteVPC(st, "v1")
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !fake.hasZone("v1.internal.") {
		t.Fatal("pre-existing zone must not be deleted")
	}
	recs = fake.zoneRecords("v1.internal.")
	if len(recs) != 1 || recs[0].Type != "TXT" {
		t.Fatalf("expected only the manual record to remain, got %+v", recs)
	}
}

func TestDNSValidation(t *testing.T) {
	st := model.NewState()
	_, _ = CreateNode(st, "n1", "10.255.0.1", 24)
	_, _ = CreateTenant(st, "t1", "")
	if _, err := CreateVPCWithDNS(st, "v1", "t1", "", "10.40.0.0/16", "Bad Zone", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid DNS zone accepted: %v", err)
	}
	if _, err := CreateVPCWithDNS(st, "v1", "t1", "", "10.40.0.0/16", "v1.internal", "1.40.10.in-addr.arpa"); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateVPCWithDNS(st, "v2", "t1", "", "10.41.0.0/16", "v1.internal.", ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate DNS zone accepted: %v", err)
	}
	if _, err := CreateSubnet(st, "s1", "v1", "", "10.40.1.0/24"); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateVPC(st, "v-plain", "t1", "", "10.42.0.0/16"); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateSubnet(st, "s-plain", "v-plain", "", "10.42.1.0/24"); err != nil {
		t.Fatal(err)
	}
	if _, err := CreatePort(st, PortRequest{ID: "bad", Subnet: "s-plain", DNSName: "web", Binding: model.Binding{Type: "netns", Node: "n1"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("dns_name without VPC dns_zone accepted: %v", err)
	}
	if _, err := CreatePort(st, PortRequest{ID: "p1", Subnet: "s1", IP: "10.40.1.10", DNSName: "Web", Binding: model.Binding{Type: "netns", Node: "n1"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := CreatePort(st, PortRequest{ID: "p2", Subnet: "s1", IP: "10.40.1.11", DNSName: "web", Binding: model.Binding{Type: "netns", Node: "n1"}}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate DNS name accepted: %v", err)
	}
	// IP outside the reverse zone is rejected when the VPC has a reverse zone.
	_, _ = CreateVPCWithDNS(st, "v3", "t1", "", "10.40.0.0/16", "v3.internal.", "2.40.10.in-addr.arpa.")
	_, _ = CreateSubnet(st, "s3", "v3", "", "10.40.3.0/24")
	if _, err := CreatePort(st, PortRequest{ID: "p3", Subnet: "s3", IP: "10.40.3.10", DNSName: "web", Binding: model.Binding{Type: "netns", Node: "n1"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("IP outside reverse zone accepted: %v", err)
	}
}
