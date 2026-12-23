package controller

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/akam1o/arca-fabric/internal/model"
)

func TestIPAMAndOverlappingVPCs(t *testing.T) {
	st := model.NewState()
	if _, err := CreateNode(st, "n1", "10.255.0.1", 30); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateNode(st, "n2", "10.255.0.2", 30); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateTenant(st, "t1", "Tenant 1"); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateVPC(st, "a", "t1", "", "10.0.0.0/16"); err != nil {
		t.Fatal(err)
	}
	// A second VPC may reuse the same CIDR.
	if _, err := CreateVPC(st, "b", "t1", "", "10.0.0.0/16"); err != nil {
		t.Fatal(err)
	}
	sa, err := CreateSubnet(st, "sa", "a", "", "10.0.1.0/24")
	if err != nil {
		t.Fatal(err)
	}
	sb, err := CreateSubnet(st, "sb", "b", "", "10.0.1.0/24")
	if err != nil {
		t.Fatal(err)
	}
	if sa.VNI == sb.VNI {
		t.Fatalf("subnets in different VPCs got the same VNI %d", sa.VNI)
	}
	// Overlapping subnets inside one VPC are rejected.
	if _, err := CreateSubnet(st, "sa2", "a", "", "10.0.1.0/25"); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected overlap conflict, got %v", err)
	}

	p1, err := CreatePort(st, PortRequest{ID: "p1", Subnet: "sa", Binding: model.Binding{Type: "netns", Node: "n1"}})
	if err != nil {
		t.Fatal(err)
	}
	if p1.IP != "10.0.1.2" {
		t.Fatalf("first auto IP = %s, want 10.0.1.2", p1.IP)
	}
	if _, err := CreatePort(st, PortRequest{ID: "p2", Subnet: "sa", IP: "10.0.1.2", Binding: model.Binding{Type: "netns", Node: "n2"}}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected duplicate IP conflict, got %v", err)
	}
	if _, err := CreatePort(st, PortRequest{ID: "p3", Subnet: "sa", IP: "10.0.1.1", Binding: model.Binding{Type: "netns", Node: "n2"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected reserved gateway rejection, got %v", err)
	}
	// The same IP is valid in the other VPC.
	pb, err := CreatePort(st, PortRequest{ID: "pb", Subnet: "sb", IP: "10.0.1.2", Binding: model.Binding{Type: "netns", Node: "n1"}})
	if err != nil {
		t.Fatal(err)
	}
	if pb.IP != p1.IP {
		t.Fatalf("expected overlapping address in separate VPC")
	}
	if p1.MAC == pb.MAC {
		t.Fatalf("ports in different subnets must not share a MAC")
	}
}

func TestNodeDesiredPeersAndBindings(t *testing.T) {
	st := model.NewState()
	_, _ = CreateNode(st, "n1", "10.255.0.1", 30)
	_, _ = CreateNode(st, "n2", "10.255.0.2", 30)
	_, _ = CreateTenant(st, "t1", "")
	_, _ = CreateVPC(st, "v", "t1", "", "10.0.0.0/16")
	_, _ = CreateSubnet(st, "s1", "v", "", "10.0.1.0/24")
	_, _ = CreateSubnet(st, "s2", "v", "", "10.0.2.0/24")
	_, _ = CreatePort(st, PortRequest{ID: "p1", Subnet: "s1", Binding: model.Binding{Type: "netns", Node: "n1"}})
	_, _ = CreatePort(st, PortRequest{ID: "p2", Subnet: "s1", Binding: model.Binding{Type: "kvm", Node: "n2"}})
	_, _ = CreatePort(st, PortRequest{ID: "p3", Subnet: "s2", Binding: model.Binding{Type: "netns", Node: "n1"}})

	d1, err := BuildNodeDesired(st, "n1")
	if err != nil {
		t.Fatal(err)
	}
	if len(d1.Ports) != 2 {
		t.Fatalf("n1 ports = %d, want 2", len(d1.Ports))
	}
	if len(d1.Subnets) != 2 {
		t.Fatalf("n1 subnets = %d, want 2", len(d1.Subnets))
	}
	for _, s := range d1.Subnets {
		switch s.ID {
		case "s1":
			if len(s.Peers) != 1 || s.Peers[0] != "10.255.0.2" {
				t.Fatalf("s1 peers = %v", s.Peers)
			}
		case "s2":
			if len(s.Peers) != 0 {
				t.Fatalf("s2 should have no remote peers, got %v", s.Peers)
			}
		}
	}
	d2, err := BuildNodeDesired(st, "n2")
	if err != nil {
		t.Fatal(err)
	}
	if len(d2.Ports) != 1 || d2.Ports[0].BindingType != "kvm" || d2.Ports[0].NetNS != "" {
		t.Fatalf("unexpected n2 port: %+v", d2.Ports)
	}
	if d2.Ports[0].TapName != "fabric1001" {
		t.Fatalf("kvm tap name = %q", d2.Ports[0].TapName)
	}
}

func TestStorePersistenceAndFailedUpdate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(st *model.State) error {
		_, err := CreateTenant(st, "t1", "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	rev := int64(0)
	_ = s.View(func(st *model.State) error { rev = st.Revision; return nil })
	if err := s.Update(func(st *model.State) error {
		_, err := CreateTenant(st, "t1", "")
		return err
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
	_ = s.View(func(st *model.State) error {
		if st.Revision != rev {
			t.Fatalf("failed update changed revision: %d -> %d", rev, st.Revision)
		}
		return nil
	})
	s2, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = s2.View(func(st *model.State) error {
		if _, ok := st.Tenants["t1"]; !ok {
			t.Fatal("tenant was not persisted")
		}
		if st.Revision != rev {
			t.Fatalf("reloaded revision = %d, want %d", st.Revision, rev)
		}
		return nil
	})
}
