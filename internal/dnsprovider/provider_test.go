package dnsprovider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestCloudflareProviderLifecycle(t *testing.T) {
	var mu sync.Mutex
	created, deleted := []string{}, []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer cf-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/zones":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": []map[string]any{{"id": "z1", "name": "cf.test"}}})
		case r.Method == http.MethodGet && r.URL.Path == "/zones/z1/dns_records":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true, "result_info": map[string]any{"page": 1, "total_pages": 1},
				"result": []map[string]any{{"id": "r1", "name": "web.cf.test", "type": "A", "ttl": 60, "content": "10.0.0.5"}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/zones/z1/dns_records":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			created = append(created, body["name"].(string)+"="+body["content"].(string))
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"id": "r2"}})
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/zones/z1/dns_records/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"id": "r1"}})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/zones/z1/dns_records/"):
			deleted = append(deleted, strings.TrimPrefix(r.URL.Path, "/zones/z1/dns_records/"))
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"id": "r1"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	p := NewCloudflareProvider("cf", "cf-token", srv.URL, srv.Client())
	if p.Capabilities().PTR {
		t.Fatal("cloudflare must not claim PTR support")
	}
	ctx := context.Background()
	zone, err := p.GetZone(ctx, "cf.test.")
	if err != nil {
		t.Fatal(err)
	}
	if zone.Token != "z1" || len(zone.Records) != 1 || zone.Records[0].Name != "web.cf.test." {
		t.Fatalf("unexpected zone: %+v", zone)
	}
	err = p.ApplyRecords(ctx, "cf.test.", zone,
		[]Record{{Name: "api.cf.test.", Type: "A", TTL: 60, Value: "10.0.0.6"}},
		[]Record{{Name: "web.cf.test.", Type: "A", TTL: 60, Value: "10.0.0.5"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(created) != 1 || created[0] != "api.cf.test=10.0.0.6" {
		t.Fatalf("unexpected create calls: %v", created)
	}
	if len(deleted) != 1 || deleted[0] != "r1" {
		t.Fatalf("unexpected delete calls: %v", deleted)
	}
	if err := p.CreateZone(ctx, "cf.test.", nil); err == nil {
		t.Fatal("cloudflare CreateZone must be unsupported")
	}
}

func TestRoute53ProviderLifecycle(t *testing.T) {
	var mu sync.Mutex
	var actions []string
	var sawSig bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
			sawSig = true
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/2013-04-01/hostedzone":
			_, _ = io.WriteString(w, `<ListHostedZonesByNameResponse><HostedZones><HostedZone><Id>/hostedzone/Z1</Id><Name>r53.test.</Name></HostedZone></HostedZones></ListHostedZonesByNameResponse>`)
		case r.Method == http.MethodGet && r.URL.Path == "/2013-04-01/hostedzone/Z1/rrset":
			_, _ = io.WriteString(w, `<ListResourceRecordSetsResponse><ResourceRecordSets><ResourceRecordSet><Name>web.r53.test.</Name><Type>A</Type><TTL>60</TTL><ResourceRecords><ResourceRecord><Value>10.0.0.5</Value></ResourceRecord></ResourceRecords></ResourceRecordSet></ResourceRecordSets><IsTruncated>false</IsTruncated></ListResourceRecordSetsResponse>`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/rrset"):
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), "<Action>UPSERT</Action>") {
				actions = append(actions, "UPSERT")
			}
			if strings.Contains(string(body), "<Action>DELETE</Action>") {
				actions = append(actions, "DELETE")
			}
			_, _ = io.WriteString(w, `<ChangeResourceRecordSetsResponse><ChangeInfo><Id>/change/C1</Id><Status>INSYNC</Status></ChangeInfo></ChangeResourceRecordSetsResponse>`)
		case r.Method == http.MethodPost && r.URL.Path == "/2013-04-01/hostedzone":
			_, _ = io.WriteString(w, `<CreateHostedZoneResponse><HostedZone><Id>/hostedzone/Z2</Id></HostedZone></CreateHostedZoneResponse>`)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/2013-04-01/hostedzone/"):
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	p, err := NewRoute53Provider("aws", ProviderConfig{
		URL: srv.URL, Region: "us-east-1", AccessKeyID: "AKID", SecretAccessKey: "SECRET", ZoneCreation: true,
	}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	zone, err := p.GetZone(ctx, "r53.test.")
	if err != nil {
		t.Fatal(err)
	}
	if zone.Token != "Z1" || len(zone.Records) != 1 || zone.Records[0].Value != "10.0.0.5" {
		t.Fatalf("unexpected route53 zone: %+v", zone)
	}
	err = p.ApplyRecords(ctx, "r53.test.", zone,
		[]Record{{Name: "api.r53.test.", Type: "A", TTL: 60, Value: "10.0.0.6"}},
		[]Record{{Name: "web.r53.test.", Type: "A", TTL: 60, Value: "10.0.0.5"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(actions) != 2 || actions[0] != "UPSERT" || actions[1] != "DELETE" {
		t.Fatalf("unexpected route53 actions: %v", actions)
	}
	if !sawSig {
		t.Fatal("route53 request was not SigV4 signed")
	}
	if err := p.CreateZone(ctx, "new.r53.test.", []Record{{Name: "a.new.r53.test.", Type: "A", TTL: 60, Value: "10.0.0.7"}}); err != nil {
		t.Fatal(err)
	}
	if err := p.DeleteZone(ctx, "r53.test.", zone); err != nil {
		t.Fatal(err)
	}
}

func TestGCPProviderLifecycle(t *testing.T) {
	var mu sync.Mutex
	var changeBody map[string]any
	var sawAuth bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") == "Bearer gcp-token" {
			sawAuth = true
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/dns/v1/projects/proj/managedZones":
			_ = json.NewEncoder(w).Encode(map[string]any{"managedZones": []map[string]any{{"name": "mz1", "dnsName": "gcp.test."}}})
		case r.Method == http.MethodGet && r.URL.Path == "/dns/v1/projects/proj/managedZones/mz1/rrsets":
			_ = json.NewEncoder(w).Encode(map[string]any{"rrsets": []map[string]any{{"name": "web.gcp.test.", "type": "A", "ttl": 60, "rrdatas": []string{"10.0.0.5"}}}})
		case r.Method == http.MethodPost && r.URL.Path == "/dns/v1/projects/proj/managedZones/mz1/changes":
			_ = json.NewDecoder(r.Body).Decode(&changeBody)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "done"})
		case r.Method == http.MethodPost && r.URL.Path == "/dns/v1/projects/proj/managedZones":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "new-gcp-test"})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/dns/v1/projects/proj/managedZones/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	p, err := NewGCPProvider("gcp", ProviderConfig{URL: srv.URL, Project: "proj", AccessToken: "gcp-token", ZoneCreation: true}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	zone, err := p.GetZone(ctx, "gcp.test.")
	if err != nil {
		t.Fatal(err)
	}
	if zone.Token != "mz1" || len(zone.Records) != 1 || zone.Records[0].Value != "10.0.0.5" {
		t.Fatalf("unexpected gcp zone: %+v", zone)
	}
	err = p.ApplyRecords(ctx, "gcp.test.", zone,
		[]Record{{Name: "api.gcp.test.", Type: "A", TTL: 60, Value: "10.0.0.6"}},
		[]Record{{Name: "web.gcp.test.", Type: "A", TTL: 60, Value: "10.0.0.5"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if !sawAuth {
		t.Fatal("gcp request missing bearer token")
	}
	adds, _ := changeBody["additions"].([]any)
	dels, _ := changeBody["deletions"].([]any)
	if len(adds) != 1 || len(dels) != 1 {
		t.Fatalf("unexpected gcp change: %+v", changeBody)
	}
	if err := p.CreateZone(ctx, "new.gcp.test.", nil); err != nil {
		t.Fatal(err)
	}
	if err := p.DeleteZone(ctx, "gcp.test.", zone); err != nil {
		t.Fatal(err)
	}
}

func TestBuildProvidersConfigAndSecrets(t *testing.T) {
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "cf.token")
	if err := os.WriteFile(tokenFile, []byte("secret-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &ConfigFile{
		DefaultProvider: "local",
		Providers: []ProviderConfig{
			{Name: "local", Type: "arca-dns", URL: "http://127.0.0.1:1"},
			{Name: "cf", Type: "cloudflare", TokenFile: tokenFile},
		},
	}
	providers, def, err := BuildProviders(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if def != "local" || len(providers) != 2 {
		t.Fatalf("unexpected providers: def=%q len=%d", def, len(providers))
	}
	caps := CapabilitiesFor(providers)
	if !caps["local"].PTR || caps["cf"].PTR || caps["cf"].CreateZone {
		t.Fatalf("unexpected capabilities: %+v", caps)
	}
	if providers["cf"].Name() != "cf" || providers["cf"].Type() != "cloudflare" {
		t.Fatalf("unexpected provider: %+v", providers["cf"])
	}
}
