package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHTTPAPIAndToken(t *testing.T) {
	store, err := OpenStore("")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(store, "secret")

	do := func(method, path, token string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	if rec := do(http.MethodGet, "/healthz", "", nil); rec.Code != http.StatusOK {
		t.Fatalf("healthz = %d", rec.Code)
	}
	if rec := do(http.MethodPost, "/v1/tenants", "", map[string]string{"id": "t1"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized = %d", rec.Code)
	}
	steps := []struct {
		path string
		body any
		code int
	}{
		{"/v1/nodes", map[string]any{"name": "n1", "underlay_ip": "10.255.0.1", "prefix_len": 30}, 201},
		{"/v1/tenants", map[string]string{"id": "t1"}, 201},
		{"/v1/vpcs", map[string]string{"id": "v1", "tenant_id": "t1", "cidr": "10.0.0.0/16"}, 201},
		{"/v1/subnets", map[string]string{"id": "s1", "vpc_id": "v1", "cidr": "10.0.1.0/24"}, 201},
		{"/v1/ports", map[string]any{"id": "p1", "subnet_id": "s1", "binding": map[string]string{"type": "netns", "node": "n1"}}, 201},
		{"/v1/ports", map[string]any{"id": "p1", "subnet_id": "s1", "binding": map[string]string{"type": "netns", "node": "n1"}}, 409},
	}
	for _, step := range steps {
		if rec := do(http.MethodPost, step.path, "secret", step.body); rec.Code != step.code {
			t.Fatalf("POST %s = %d (%s), want %d", step.path, rec.Code, rec.Body.String(), step.code)
		}
	}
	rec := do(http.MethodGet, "/v1/nodes/n1/desired", "secret", nil)
	if rec.Code != 200 {
		t.Fatalf("desired = %d", rec.Code)
	}
	var desired struct {
		Revision int `json:"revision"`
		Ports    []struct {
			ID string `json:"id"`
		} `json:"ports"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &desired); err != nil {
		t.Fatal(err)
	}
	if len(desired.Ports) != 1 || desired.Ports[0].ID != "p1" {
		t.Fatalf("unexpected desired: %s", rec.Body.String())
	}
	if rec := do(http.MethodDelete, "/v1/ports/p1", "secret", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", rec.Code)
	}
}
