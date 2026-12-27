package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

func TestLoadBalancerResourceLifecycle(t *testing.T) {
	var stored map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/load-balancers":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			body["id"] = body["name"]
			body["vip"] = "10.50.1.2"
			stored = body
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(stored)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/load-balancers/"):
			if stored == nil {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(stored)
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/v1/load-balancers/"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			for k, v := range stored {
				if k == "vpc_id" || k == "subnet_id" || k == "vip" || k == "id" || k == "name" {
					body[k] = v
				}
			}
			stored = body
			_ = json.NewEncoder(w).Encode(stored)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/load-balancers/"):
			stored = nil
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	client := &apiClient{base: srv.URL, http: srv.Client()}
	res := resourceLoadBalancer()
	ctx := context.Background()
	d := schema.TestResourceDataRaw(t, res.Schema, map[string]any{
		"name":      "web",
		"vpc_id":    "v1",
		"subnet_id": "s1",
		"listeners": []any{map[string]any{"port": 80, "protocol": "TCP"}},
		"backends":  []any{map[string]any{"port_id": "b1", "weight": 1}},
		"health_check": []any{map[string]any{
			"type": "tcp", "tcp_port": 8080, "interval_seconds": 5, "timeout_seconds": 2, "rise_count": 3, "fall_count": 2,
		}},
	})
	if diags := res.CreateContext(ctx, d, client); diags.HasError() {
		t.Fatalf("create: %v", diags)
	}
	if d.Id() != "web" || d.Get("vip") != "10.50.1.2" {
		t.Fatalf("unexpected created state id=%q vip=%q", d.Id(), d.Get("vip"))
	}
	if diags := res.ReadContext(ctx, d, client); diags.HasError() {
		t.Fatalf("read: %v", diags)
	}
	if got := d.Get("listeners").(*schema.Set).Len(); got != 1 {
		t.Fatalf("read listeners = %d", got)
	}
	if got := d.Get("backends").(*schema.Set).Len(); got != 1 {
		t.Fatalf("read backends = %d", got)
	}
	if hc := d.Get("health_check").([]any); len(hc) != 1 || hc[0].(map[string]any)["tcp_port"] != 8080 {
		t.Fatalf("read health_check = %+v", hc)
	}

	// Update backend weight in place.
	if err := d.Set("backends", []any{map[string]any{"port_id": "b1", "weight": 5}}); err != nil {
		t.Fatal(err)
	}
	if diags := res.UpdateContext(ctx, d, client); diags.HasError() {
		t.Fatalf("update: %v", diags)
	}
	backends := stored["backends"].([]any)
	if len(backends) != 1 || backends[0].(map[string]any)["weight"].(float64) != 5 {
		t.Fatalf("update did not send new weight: %+v", stored["backends"])
	}

	// Import and read.
	imp := schema.TestResourceDataRaw(t, res.Schema, map[string]any{})
	imp.SetId("web")
	imported, err := res.Importer.StateContext(ctx, imp, nil)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	imp = imported[0]
	if diags := res.ReadContext(ctx, imp, client); diags.HasError() {
		t.Fatalf("read imported: %v", diags)
	}
	if imp.Get("vpc_id") != "v1" || imp.Get("vip") != "10.50.1.2" {
		t.Fatalf("imported state = vpc=%v vip=%v", imp.Get("vpc_id"), imp.Get("vip"))
	}

	if diags := res.DeleteContext(ctx, d, client); diags.HasError() {
		t.Fatalf("delete: %v", diags)
	}
	if stored != nil {
		t.Fatal("delete did not remove LB")
	}
}
