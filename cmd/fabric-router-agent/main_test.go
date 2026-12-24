package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/akam1o/arca-fabric/internal/model"
)

func TestRenderGatewayConfig(t *testing.T) {
	a := &routerAgent{
		hostname: "fabric-router", insideIf: "ge-0/0/0", outsideIf: "ge-0/0/1",
		outsideAddress: "10.99.0.2/24", outsideGateway: "10.99.0.1", natPool: "10.99.0.100",
	}
	d := &model.RouterDesired{Gateways: []model.RouterGatewayDesired{{
		ID: "gw1", VPCID: "vc", VPCCIDR: "10.40.0.0/16", TransitCIDR: "10.40.255.0/29",
		RouterIP: "10.40.255.2", FabricGatewayIP: "10.40.255.1",
	}}}
	cfg, err := a.render(d)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"set interfaces ge-0/0/0 unit 0 family inet address 10.40.255.2/29",
		"set routing-options static route 10.40.0.0/16 next-hop 10.40.255.1",
		"set forwarding-options nat44 inside-interface ge-0/0/0",
		"set forwarding-options nat44 pool-address 10.99.0.100",
	} {
		if !strings.Contains(cfg, want) {
			t.Fatalf("config missing %q:\n%s", want, cfg)
		}
	}
	empty, err := a.render(&model.RouterDesired{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(empty, "nat44") || strings.Contains(empty, "ge-0/0/0") {
		t.Fatalf("empty desired should remove inside/NAT config:\n%s", empty)
	}
}

func TestFetchDesiredFailsOverControllers(t *testing.T) {
	badHits := 0
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		badHits++
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer bad.Close()
	goodHits := 0
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		goodHits++
		_ = json.NewEncoder(w).Encode(model.RouterDesired{Revision: 9})
	}))
	defer good.Close()
	a := &routerAgent{controller: bad.URL, controllers: []string{bad.URL, good.URL}, token: "tok"}
	d, err := a.fetchDesired(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if d.Revision != 9 || a.controller != good.URL {
		t.Fatalf("unexpected desired=%+v controller=%s", d, a.controller)
	}
	if _, err := a.fetchDesired(context.Background()); err != nil {
		t.Fatal(err)
	}
	if badHits != 1 || goodHits != 2 {
		t.Fatalf("sticky hits bad=%d good=%d, want 1/2", badHits, goodHits)
	}
}

func TestNormalizeConfig(t *testing.T) {
	a := "set b 2\nset a 1\n"
	b := "## generated\nset a 1\n\nset b 2\n"
	if normalizeConfig(a) != normalizeConfig(b) {
		t.Fatal("configs should normalize equal")
	}
}
