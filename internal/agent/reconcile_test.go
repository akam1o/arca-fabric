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
