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
			// n2 has a port in the same VPC, so it also owns a BVI for s2 and
			// needs a bidirectional L2 VXLAN tunnel even without an s2 port.
			if len(s.Peers) != 1 || s.Peers[0] != "10.255.0.2" {
				t.Fatalf("s2 peers = %v", s.Peers)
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

func TestSecurityGroupsRouteTablesAndRoutingDesired(t *testing.T) {
	st := model.NewState()
	_, _ = CreateNode(st, "n1", "10.255.0.1", 30)
	_, _ = CreateNode(st, "n2", "10.255.0.2", 30)
	_, _ = CreateTenant(st, "t1", "")
	vpc, err := CreateVPC(st, "v1", "t1", "", "10.30.0.0/16")
	if err != nil {
		t.Fatal(err)
	}
	if vpc.VRFID == 0 || vpc.RouteTableID != "rt-v1" {
		t.Fatalf("unexpected vpc fields: %+v", vpc)
	}
	mainRT := st.RouteTables["rt-v1"]
	if mainRT == nil || len(mainRT.Routes) != 1 || mainRT.Routes[0].Target != "local" {
		t.Fatalf("main route table missing local route: %+v", mainRT)
	}
	if _, err := CreateSecurityGroup(st, "sg1", "t1", "v1", "", []model.SGRule{{Protocol: "tcp", CIDR: "0.0.0.0/0", FromPort: 80, ToPort: 80}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateSecurityGroup(st, "bad", "t1", "v1", "", []model.SGRule{{Protocol: "gre", CIDR: "0.0.0.0/0"}}, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected invalid protocol, got %v", err)
	}
	if _, err := CreateSecurityGroup(st, "bad2", "t1", "v1", "", []model.SGRule{{Protocol: "tcp", CIDR: "0.0.0.0/0", FromPort: 90, ToPort: 80}}, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected invalid port range, got %v", err)
	}
	if _, err := CreateSecurityGroup(st, "sg-sctp", "t1", "v1", "", []model.SGRule{{Protocol: "sctp", CIDR: "0.0.0.0/0", FromPort: 9000, ToPort: 9000}}, nil); err != nil {
		t.Fatalf("sctp security group rejected: %v", err)
	}
	rt, err := CreateRouteTable(st, "rt-block", "v1", []model.Route{{Destination: "10.30.2.0/24", Target: "blackhole"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rt.Routes) != 2 || rt.Routes[0].Target != "local" {
		t.Fatalf("route table should have local + blackhole: %+v", rt.Routes)
	}
	if _, err := CreateRouteTable(st, "rt-bad", "v1", []model.Route{{Destination: "10.0.0.0/8", Target: "local"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected local route validation error, got %v", err)
	}
	if err := DeleteRouteTable(st, "rt-v1"); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected main table delete conflict, got %v", err)
	}
	if _, err := CreateSubnetWithRouteTable(st, "s1", "v1", "", "10.30.1.0/24", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateSubnetWithRouteTable(st, "s2", "v1", "", "10.30.2.0/24", "rt-block"); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateSubnetWithRouteTable(st, "s3", "v1", "", "10.30.3.0/24", "rt-v1"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteRouteTable(st, "rt-block"); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected in-use table delete conflict, got %v", err)
	}
	if _, err := CreatePort(st, PortRequest{ID: "p1", Subnet: "s1", Binding: model.Binding{Type: "netns", Node: "n1"}, SecurityGroupIDs: []string{"sg1"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := CreatePort(st, PortRequest{ID: "p2", Subnet: "s2", Binding: model.Binding{Type: "netns", Node: "n2"}}); err != nil {
		t.Fatal(err)
	}
	if err := DeleteSecurityGroup(st, "sg1"); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected in-use SG delete conflict, got %v", err)
	}

	d1, err := BuildNodeDesired(st, "n1")
	if err != nil {
		t.Fatal(err)
	}
	if len(d1.VPCs) != 1 || d1.VPCs[0].VRFID != vpc.VRFID {
		t.Fatalf("unexpected VPC desired: %+v", d1.VPCs)
	}
	if len(d1.Subnets) != 2 {
		t.Fatalf("n1 subnets = %d, want 2 (active subnets in the VPC)", len(d1.Subnets))
	}
	for _, sn := range d1.Subnets {
		if sn.Gateway == "" || sn.GatewayMAC == "" || sn.VRFID != vpc.VRFID {
			t.Fatalf("incomplete subnet desired: %+v", sn)
		}
		if sn.ID == "s2" && (len(sn.Blackholes) != 1 || sn.Blackholes[0] != "10.30.2.0/24") {
			t.Fatalf("s2 blackholes = %v", sn.Blackholes)
		}
		if len(sn.Peers) != 1 || sn.Peers[0] != "10.255.0.2" {
			t.Fatalf("subnet %s peers = %v", sn.ID, sn.Peers)
		}
	}
	if len(d1.Ports) != 1 || !d1.Ports[0].EnforceSG || len(d1.Ports[0].Ingress) != 1 || d1.Ports[0].Gateway == "" {
		t.Fatalf("unexpected port desired: %+v", d1.Ports)
	}
	d2, _ := BuildNodeDesired(st, "n2")
	var s1MAC1, s1MAC2 string
	for _, sn := range d1.Subnets {
		if sn.ID == "s1" {
			s1MAC1 = sn.GatewayMAC
		}
	}
	for _, sn := range d2.Subnets {
		if sn.ID == "s1" {
			s1MAC2 = sn.GatewayMAC
		}
	}
	if s1MAC1 == "" || s1MAC1 == s1MAC2 {
		t.Fatalf("same subnet gateway MAC must be node-specific: %q vs %q", s1MAC1, s1MAC2)
	}
}

func TestGatewayTransitAndDefaultRoute(t *testing.T) {
	st := model.NewState()
	_, _ = CreateNode(st, "n1", "10.255.0.1", 30)
	_, _ = CreateNode(st, "n2", "10.255.0.2", 30)
	_, _ = CreateTenant(st, "t1", "")
	_, _ = CreateVPC(st, "v1", "t1", "", "10.40.0.0/16")
	_, _ = CreateSubnet(st, "s1", "v1", "", "10.40.1.0/24")
	_, _ = CreateSubnet(st, "transit", "v1", "", "10.40.255.0/29")
	if _, err := CreateGateway(st, "gw", "v1", "transit", "10.40.255.2"); err != nil {
		t.Fatal(err)
	}
	// The router IP is reserved from IPAM.
	if _, err := CreatePort(st, PortRequest{ID: "bad", Subnet: "transit", IP: "10.40.255.2", Binding: model.Binding{Type: "netns", Node: "n1"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected router IP reservation error, got %v", err)
	}
	if _, err := CreatePort(st, PortRequest{ID: "p1", Subnet: "s1", Binding: model.Binding{Type: "netns", Node: "n1"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := CreatePort(st, PortRequest{ID: "pt", Subnet: "transit", IP: "10.40.255.3", Binding: model.Binding{Type: "kvm", Node: "n1"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateGateway(st, "gw2", "v1", "transit", "10.40.255.4"); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected one gateway per VPC, got %v", err)
	}
	d, err := BuildNodeDesired(st, "n1")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.VPCs) != 1 || d.VPCs[0].DefaultGateway != "10.40.255.2" || d.VPCs[0].DefaultGatewayInterface == "" {
		t.Fatalf("unexpected gateway desired: %+v", d.VPCs)
	}
	if err := DeleteGateway(st, "gw"); err != nil {
		t.Fatal(err)
	}
	d, _ = BuildNodeDesired(st, "n1")
	if d.VPCs[0].DefaultGateway != "" {
		t.Fatalf("gateway still present after delete: %+v", d.VPCs[0])
	}
}

func TestHostGatewayVPPRoutes(t *testing.T) {
	st := model.NewState()
	_, _ = CreateNode(st, "n1", "10.255.0.1", 24)
	_, _ = CreateNode(st, "n2", "10.255.0.2", 24)
	_, _ = CreateTenant(st, "t1", "")
	_, _ = CreateVPC(st, "v1", "t1", "", "10.40.0.0/16")
	_, _ = CreateSubnet(st, "s1", "v1", "", "10.40.1.0/24")
	_, _ = CreateSubnet(st, "s2", "v1", "", "10.40.2.0/24")
	if _, err := CreatePort(st, PortRequest{
		ID: "svc", Subnet: "s1", IP: "10.40.1.200",
		Binding: model.Binding{Type: "kvm", Node: "n1", HostIP: "10.40.1.200/32", VPPRoutes: []string{"10.43.0.0/16"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := CreatePort(st, PortRequest{
		ID: "p2", Subnet: "s2", Binding: model.Binding{Type: "netns", Node: "n2"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := CreatePort(st, PortRequest{
		ID: "bad-no-hostip", Subnet: "s2", Binding: model.Binding{Type: "kvm", Node: "n1", VPPRoutes: []string{"10.44.0.0/16"}},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected vpp_routes without host_ip to fail, got %v", err)
	}
	if _, err := CreatePort(st, PortRequest{
		ID: "bad-netns", Subnet: "s2", Binding: model.Binding{Type: "netns", Node: "n1", VPPRoutes: []string{"10.44.0.0/16"}},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected netns vpp_routes to fail, got %v", err)
	}
	d1, err := BuildNodeDesired(st, "n1")
	if err != nil {
		t.Fatal(err)
	}
	if len(d1.VPCs) != 1 || len(d1.VPCs[0].StaticRoutes) != 1 {
		t.Fatalf("n1 static routes = %+v", d1.VPCs)
	}
	sr := d1.VPCs[0].StaticRoutes[0]
	if sr.Destination != "10.43.0.0/16" || sr.NextHop != "10.40.1.200" {
		t.Fatalf("unexpected static route: %+v", sr)
	}
	if d1.Ports[0].VPPRoutes == nil || d1.Ports[0].VPPRoutes[0] != "10.43.0.0/16" {
		t.Fatalf("port desired missing vpp_routes: %+v", d1.Ports[0])
	}
	d2, err := BuildNodeDesired(st, "n2")
	if err != nil {
		t.Fatal(err)
	}
	if len(d2.VPCs) != 1 || len(d2.VPCs[0].StaticRoutes) != 0 {
		t.Fatalf("n2 must not install n1's host gateway route: %+v", d2.VPCs)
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
