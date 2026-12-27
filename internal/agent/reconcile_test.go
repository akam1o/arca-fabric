package agent

import (
	"testing"

	"github.com/akam1o/arca-fabric/internal/model"
)

func TestDesiredEqualIgnoresRevision(t *testing.T) {
	a := &model.NodeDesired{Revision: 1, Node: "n1", Ports: []model.PortDesired{{ID: "p1"}}}
	b := &model.NodeDesired{Revision: 2, Node: "n1", Ports: []model.PortDesired{{ID: "p1"}}}
	if !desiredEqual(a, b) {
		t.Fatal("revision-only change must compare equal")
	}
	b.Ports[0].IP = "10.0.1.9"
	if desiredEqual(a, b) {
		t.Fatal("port change must compare unequal")
	}
}

func TestSGACLRuleFormatting(t *testing.T) {
	got := sgACLRule("permit+reflect", "10.0.1.10/32", "0.0.0.0/0", model.SGRule{Protocol: "tcp", CIDR: "0.0.0.0/0", FromPort: 443, ToPort: 443})
	want := "permit+reflect src 10.0.1.10/32 dst 0.0.0.0/0 proto 6 dport 443"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	got = sgACLRule("permit+reflect", "10.0.0.0/8", "10.0.1.10/32", model.SGRule{Protocol: "udp", CIDR: "10.0.0.0/8", FromPort: 1000, ToPort: 2000})
	want = "permit+reflect src 10.0.0.0/8 dst 10.0.1.10/32 proto 17 dport 1000-2000"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	got = sgACLRule("permit+reflect", "0.0.0.0/0", "10.0.1.10/32", model.SGRule{Protocol: "icmp", CIDR: "0.0.0.0/0"})
	want = "permit+reflect src 0.0.0.0/0 dst 10.0.1.10/32 proto 1"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	got = sgACLRule("permit+reflect", "10.0.1.10/32", "0.0.0.0/0", model.SGRule{Protocol: "sctp", CIDR: "0.0.0.0/0", FromPort: 9000, ToPort: 9000})
	want = "permit+reflect src 10.0.1.10/32 dst 0.0.0.0/0 proto 132 dport 9000"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestDesiredRouteSetIncludesStaticRoutes(t *testing.T) {
	d := &model.NodeDesired{VPCs: []model.VPCDesired{{
		ID: "v1", VRFID: 1000,
		StaticRoutes: []model.StaticRouteDesired{{Destination: "10.43.0.0/16", NextHop: "10.40.1.200"}},
	}}}
	set := desiredRouteSet(d)
	if !set[routeKey{"1000", "10.43.0.0/16"}] {
		t.Fatalf("static route missing from desired route set: %+v", set)
	}
}

func TestParseVXLANAndBridgeDomainLines(t *testing.T) {
	line := "[0] instance 0 src 10.255.0.1 dst 10.255.0.2 src_port 4789 dst_port 4789 vni 10000 fib-idx 0 sw-if-idx 2 encap-dpo-idx 2"
	m := vxlanLineRE.FindStringSubmatch(line)
	if m == nil || m[1] != "10.255.0.1" || m[2] != "10.255.0.2" || m[3] != "10000" {
		t.Fatalf("unexpected vxlan match: %v", m)
	}
	bd := "  10000     1      1     off        on        on       flood        on       off       off        2    16777216     N/A"
	m = bdLineRE.FindStringSubmatch(bd)
	if m == nil || m[1] != "10000" {
		t.Fatalf("unexpected bd match: %v", m)
	}
}
