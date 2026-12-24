package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAPIClientFailsOverControllers(t *testing.T) {
	badHits := 0
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		badHits++
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer bad.Close()
	goodHits := 0
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		goodHits++
		_, _ = w.Write([]byte(`{"name":"n1"}`))
	}))
	defer good.Close()
	api := &apiClient{
		base:  bad.URL,
		bases: []string{bad.URL, good.URL},
		token: "tok",
		http:  &http.Client{Timeout: time.Second},
	}
	var node struct {
		Name string `json:"name"`
	}
	if err := api.do(http.MethodGet, "/v1/nodes/n1", nil, &node); err != nil {
		t.Fatal(err)
	}
	if node.Name != "n1" || api.base != good.URL {
		t.Fatalf("unexpected failover result node=%+v base=%s", node, api.base)
	}
	if err := api.do(http.MethodGet, "/v1/nodes/n1", nil, &node); err != nil {
		t.Fatal(err)
	}
	if badHits != 1 || goodHits != 2 {
		t.Fatalf("sticky hits bad=%d good=%d, want 1/2", badHits, goodHits)
	}
}

func TestShortHashIsDeterministic(t *testing.T) {
	a := shortHash("container-1|net1")
	b := shortHash("container-1|net1")
	c := shortHash("container-2|net1")
	if len(a) != 16 || a != b || a == c {
		t.Fatalf("unexpected hashes: %q %q %q", a, b, c)
	}
}

func TestBuildResultVersions(t *testing.T) {
	modern := buildResult("1.0.0", "net1", "02:00:00:00:00:01", "/var/run/netns/pod", "10.30.1.10", 24, "10.30.1.1")
	data, err := json.Marshal(modern)
	if err != nil {
		t.Fatal(err)
	}
	var m cniResult
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if m.CNIVersion != "1.0.0" || len(m.IPs) != 1 || m.IPs[0].Address != "10.30.1.10/24" || m.IPs[0].Gateway != "10.30.1.1" {
		t.Fatalf("unexpected modern result: %s", data)
	}
	if len(m.Routes) != 1 || m.Routes[0].Dst != "0.0.0.0/0" {
		t.Fatalf("unexpected routes: %s", data)
	}

	legacy := buildResult("0.4.0", "net1", "02:00:00:00:00:01", "", "10.30.1.10", 24, "10.30.1.1")
	data, err = json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"ip4":{"ip":"10.30.1.10/24"`) {
		t.Fatalf("unexpected legacy result: %s", data)
	}
}
