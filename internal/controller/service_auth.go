package controller

import (
	"fmt"

	"github.com/akam1o/arca-fabric/internal/dnsprovider"
	"github.com/akam1o/arca-fabric/internal/model"
)

// Service is the authorization-aware controller service layer. Every HTTP API
// surface (including the Neutron shim) calls through this type so tenant and
// agent scoping is enforced consistently, not just in individual handlers.
type Service struct {
	Store              *Store
	Principal          Principal
	DNSProviders       map[string]dnsprovider.Capabilities
	DNSDefaultProvider string
}

func (s *Service) Update(fn func(*model.State) error) error {
	return s.Store.Update(fn)
}

func (s *Service) View(fn func(*model.State) error) error {
	return s.Store.View(fn)
}

func vpcTenantID(st *model.State, vpcID string) string {
	if v := st.VPCs[vpcID]; v != nil {
		return v.TenantID
	}
	return ""
}

func subnetTenantID(st *model.State, subnetID string) string {
	if sn := st.Subnets[subnetID]; sn != nil {
		return vpcTenantID(st, sn.VPCID)
	}
	return ""
}

func portTenantID(st *model.State, portID string) string {
	if p := st.Ports[portID]; p != nil {
		return p.TenantID
	}
	return ""
}

func routeTableTenantID(st *model.State, rtID string) string {
	if rt := st.RouteTables[rtID]; rt != nil {
		return vpcTenantID(st, rt.VPCID)
	}
	return ""
}

func gatewayTenantID(st *model.State, gwID string) string {
	if gw := st.Gateways[gwID]; gw != nil {
		return vpcTenantID(st, gw.VPCID)
	}
	return ""
}

func floatingIPTenantID(st *model.State, fipID string) string {
	if fip := st.FloatingIPs[fipID]; fip != nil {
		return portTenantID(st, fip.PortID)
	}
	return ""
}

func (s *Service) canSeeTenant(st *model.State, tenantID string) bool {
	return s.Principal.canTenantAccess(tenantID)
}

// --- nodes and operational endpoints ---

func (s *Service) CreateNode(name, underlayIP, managementIP, hostname string, prefixLen int) (*model.Node, error) {
	if err := s.Principal.requireAdmin(); err != nil {
		return nil, err
	}
	var out *model.Node
	err := s.Store.Update(func(st *model.State) error {
		var err error
		out, err = CreateNodeWithManagement(st, name, underlayIP, managementIP, hostname, prefixLen)
		return err
	})
	return out, err
}

func (s *Service) ListNodes() ([]*model.Node, error) {
	if err := s.Principal.requireAgentOrAdmin(); err != nil {
		return nil, err
	}
	var out []*model.Node
	_ = s.Store.View(func(st *model.State) error {
		out = make([]*model.Node, 0, len(st.Nodes))
		for _, n := range st.Nodes {
			out = append(out, n)
		}
		return nil
	})
	sortNodes(out)
	return out, nil
}

func (s *Service) GetNode(name string) (*model.Node, error) {
	if err := s.Principal.requireAgentOrAdmin(); err != nil {
		return nil, err
	}
	if s.Principal.IsAgent() && s.Principal.Node != "" && s.Principal.Node != name {
		return nil, fmt.Errorf("%w: node %q", ErrNotFound, name)
	}
	var out *model.Node
	err := s.Store.View(func(st *model.State) error {
		n, ok := st.Nodes[name]
		if !ok {
			return fmt.Errorf("%w: node %q", ErrNotFound, name)
		}
		out = n
		return nil
	})
	return out, err
}

func (s *Service) UpdateNode(name, managementIP, underlayIP, hostname string, prefixLen int) (*model.Node, error) {
	if err := s.Principal.requireAdmin(); err != nil {
		return nil, err
	}
	var out *model.Node
	err := s.Store.Update(func(st *model.State) error {
		var err error
		out, err = UpdateNode(st, name, managementIP, underlayIP, hostname, prefixLen)
		return err
	})
	return out, err
}

func (s *Service) NodeStatus(node string, status model.NodeStatus) error {
	if err := s.Principal.requireAgentAccess(node); err != nil {
		return err
	}
	return s.Store.UpdateStatus(node, status)
}

func (s *Service) NodeDesired(node string) (*model.NodeDesired, error) {
	if err := s.Principal.requireAgentAccess(node); err != nil {
		return nil, err
	}
	var out *model.NodeDesired
	err := s.Store.View(func(st *model.State) error {
		var err error
		out, err = BuildNodeDesired(st, node)
		return err
	})
	return out, err
}

func (s *Service) RouterDesired() (*model.RouterDesired, error) {
	if err := s.Principal.requireAgentOrAdmin(); err != nil {
		return nil, err
	}
	var out *model.RouterDesired
	err := s.Store.View(func(st *model.State) error {
		var err error
		out, err = BuildRouterDesired(st)
		return err
	})
	return out, err
}

func (s *Service) GetEVPN() (bool, int, error) {
	if err := s.Principal.requireAdmin(); err != nil {
		return false, 0, err
	}
	var enabled bool
	var asn int
	err := s.Store.View(func(st *model.State) error {
		if st.EVPN != nil {
			enabled = true
			asn = st.EVPN.ASN
		}
		return nil
	})
	return enabled, asn, err
}

func (s *Service) SetEVPN(asn int) error {
	if err := s.Principal.requireAdmin(); err != nil {
		return err
	}
	return s.Store.Update(func(st *model.State) error { return SetEVPN(st, asn) })
}

func (s *Service) State() (*model.State, error) {
	if err := s.Principal.requireAgentOrAdmin(); err != nil {
		return nil, err
	}
	var out *model.State
	err := s.Store.View(func(st *model.State) error {
		out = st
		return nil
	})
	return out, err
}

// --- tenants ---

func (s *Service) CreateTenant(id, name string) (*model.Tenant, error) {
	if err := s.Principal.requireAdmin(); err != nil {
		return nil, err
	}
	var out *model.Tenant
	err := s.Store.Update(func(st *model.State) error {
		var err error
		out, err = CreateTenant(st, id, name)
		return err
	})
	return out, err
}

func (s *Service) ListTenants() ([]*model.Tenant, error) {
	if err := s.Principal.requireAdmin(); err != nil {
		return nil, err
	}
	var out []*model.Tenant
	_ = s.Store.View(func(st *model.State) error {
		out = make([]*model.Tenant, 0, len(st.Tenants))
		for _, t := range st.Tenants {
			out = append(out, t)
		}
		return nil
	})
	sortTenants(out)
	return out, nil
}

func (s *Service) DeleteTenant(id string) error {
	if err := s.Principal.requireAdmin(); err != nil {
		return err
	}
	return s.Store.Update(func(st *model.State) error { return DeleteTenant(st, id) })
}

// --- VPCs ---

func (s *Service) CreateVPC(id, tenantID, name, cidr string) (*model.VPC, error) {
	return s.CreateVPCWithDNS(id, tenantID, name, cidr, "", "")
}

func (s *Service) CreateVPCWithDNS(id, tenantID, name, cidr, dnsZone, dnsReverseZone string) (*model.VPC, error) {
	return s.CreateVPCWithDNSProvider(id, tenantID, name, cidr, dnsZone, dnsReverseZone, "")
}

func (s *Service) CreateVPCWithDNSProvider(id, tenantID, name, cidr, dnsZone, dnsReverseZone, provider string) (*model.VPC, error) {
	if s.Principal.IsTenant() {
		if tenantID == "" {
			tenantID = s.Principal.TenantID
		}
		if err := s.Principal.requireTenantAccess(tenantID); err != nil {
			return nil, err
		}
	}
	if s.DNSProviders != nil {
		if provider == "" {
			provider = s.DNSDefaultProvider
		}
		caps, ok := s.DNSProviders[provider]
		if !ok {
			return nil, fmt.Errorf("%w: unknown DNS provider %q", ErrInvalid, provider)
		}
		if dnsReverseZone != "" && !caps.PTR {
			return nil, fmt.Errorf("%w: DNS provider %q does not support PTR/reverse zones", ErrInvalid, provider)
		}
	}
	var out *model.VPC
	_ = out
	var vpc *model.VPC
	err := s.Store.Update(func(st *model.State) error {
		var err error
		vpc, err = CreateVPCWithDNSProvider(st, id, tenantID, name, cidr, dnsZone, dnsReverseZone, provider)
		return err
	})
	return vpc, err
}

func (s *Service) ListVPCs() ([]*model.VPC, error) {
	if s.Principal.IsAgent() {
		return nil, fmt.Errorf("%w: admin or tenant role required", ErrForbidden)
	}
	var out []*model.VPC
	_ = s.Store.View(func(st *model.State) error {
		out = make([]*model.VPC, 0, len(st.VPCs))
		for _, v := range st.VPCs {
			if s.canSeeTenant(st, v.TenantID) {
				out = append(out, v)
			}
		}
		return nil
	})
	sortVPCs(out)
	return out, nil
}

func (s *Service) GetVPC(id string) (*model.VPC, error) {
	var out *model.VPC
	err := s.Store.View(func(st *model.State) error {
		v, ok := st.VPCs[id]
		if !ok || !s.canSeeTenant(st, v.TenantID) {
			return fmt.Errorf("%w: vpc %q", ErrNotFound, id)
		}
		out = v
		return nil
	})
	return out, err
}

func (s *Service) DeleteVPC(id string) error {
	return s.Store.Update(func(st *model.State) error {
		v, ok := st.VPCs[id]
		if !ok || !s.canSeeTenant(st, v.TenantID) {
			return fmt.Errorf("%w: vpc %q", ErrNotFound, id)
		}
		return DeleteVPC(st, id)
	})
}

// --- subnets ---

func (s *Service) CreateSubnet(id, vpcID, name, cidr, routeTableID string) (*model.Subnet, error) {
	var out *model.Subnet
	err := s.Store.Update(func(st *model.State) error {
		v, ok := st.VPCs[vpcID]
		if !ok {
			return fmt.Errorf("%w: vpc %q", ErrNotFound, vpcID)
		}
		if !s.canSeeTenant(st, v.TenantID) {
			return fmt.Errorf("%w: vpc %q", ErrNotFound, vpcID)
		}
		var err error
		out, err = CreateSubnetWithRouteTable(st, id, vpcID, name, cidr, routeTableID)
		return err
	})
	return out, err
}

func (s *Service) ListSubnets() ([]*model.Subnet, error) {
	if s.Principal.IsAgent() {
		return nil, fmt.Errorf("%w: admin or tenant role required", ErrForbidden)
	}
	var out []*model.Subnet
	_ = s.Store.View(func(st *model.State) error {
		out = make([]*model.Subnet, 0, len(st.Subnets))
		for _, sn := range st.Subnets {
			if s.canSeeTenant(st, vpcTenantID(st, sn.VPCID)) {
				out = append(out, sn)
			}
		}
		return nil
	})
	sortSubnets(out)
	return out, nil
}

func (s *Service) GetSubnet(id string) (*model.Subnet, error) {
	var out *model.Subnet
	err := s.Store.View(func(st *model.State) error {
		sn, ok := st.Subnets[id]
		if !ok {
			return fmt.Errorf("%w: subnet %q", ErrNotFound, id)
		}
		if s.Principal.IsTenant() && !s.canSeeTenant(st, vpcTenantID(st, sn.VPCID)) {
			return fmt.Errorf("%w: subnet %q", ErrNotFound, id)
		}
		// Agent/CNI credentials may read subnet CIDR to configure pod interfaces.
		if !s.Principal.IsAdmin() && !s.Principal.IsTenant() && !s.Principal.IsAgent() {
			return fmt.Errorf("%w: access denied", ErrForbidden)
		}
		out = sn
		return nil
	})
	return out, err
}

func (s *Service) DeleteSubnet(id string) error {
	return s.Store.Update(func(st *model.State) error {
		sn, ok := st.Subnets[id]
		if !ok || !s.canSeeTenant(st, vpcTenantID(st, sn.VPCID)) {
			return fmt.Errorf("%w: subnet %q", ErrNotFound, id)
		}
		return DeleteSubnet(st, id)
	})
}

// --- ports ---

func (s *Service) CreatePort(req PortRequest) (*model.Port, error) {
	if s.Principal.IsAgent() && (s.Principal.Node == "" || req.Binding.Node != s.Principal.Node) {
		return nil, fmt.Errorf("%w: agent may only create ports bound to its own node", ErrForbidden)
	}
	var out *model.Port
	err := s.Store.Update(func(st *model.State) error {
		if s.Principal.IsTenant() {
			if !s.canSeeTenant(st, subnetTenantID(st, req.Subnet)) {
				return fmt.Errorf("%w: subnet %q", ErrNotFound, req.Subnet)
			}
		}
		var err error
		out, err = CreatePort(st, req)
		return err
	})
	return out, err
}

func (s *Service) ListPorts() ([]*model.Port, error) {
	if s.Principal.IsAgent() && s.Principal.Node == "" {
		return nil, fmt.Errorf("%w: admin or tenant role required", ErrForbidden)
	}
	var out []*model.Port
	_ = s.Store.View(func(st *model.State) error {
		out = make([]*model.Port, 0, len(st.Ports))
		for _, p := range st.Ports {
			if s.Principal.IsTenant() && !s.canSeeTenant(st, p.TenantID) {
				continue
			}
			if s.Principal.IsAgent() && p.Binding.Node != s.Principal.Node {
				continue
			}
			out = append(out, p)
		}
		return nil
	})
	sortPorts(out)
	return out, nil
}

func (s *Service) GetPort(id string) (*model.Port, error) {
	var out *model.Port
	err := s.Store.View(func(st *model.State) error {
		p, ok := st.Ports[id]
		if !ok {
			return fmt.Errorf("%w: port %q", ErrNotFound, id)
		}
		if s.Principal.IsTenant() && !s.canSeeTenant(st, p.TenantID) {
			return fmt.Errorf("%w: port %q", ErrNotFound, id)
		}
		if s.Principal.IsAgent() && (s.Principal.Node == "" || p.Binding.Node != s.Principal.Node) {
			return fmt.Errorf("%w: port %q", ErrNotFound, id)
		}
		out = p
		return nil
	})
	return out, err
}

func (s *Service) UpdatePortSecurityGroups(id string, sgIDs []string) (*model.Port, error) {
	var out *model.Port
	err := s.Store.Update(func(st *model.State) error {
		p, ok := st.Ports[id]
		if !ok {
			return fmt.Errorf("%w: port %q", ErrNotFound, id)
		}
		if s.Principal.IsTenant() && !s.canSeeTenant(st, p.TenantID) {
			return fmt.Errorf("%w: port %q", ErrNotFound, id)
		}
		if s.Principal.IsAgent() && (s.Principal.Node == "" || p.Binding.Node != s.Principal.Node) {
			return fmt.Errorf("%w: port %q", ErrNotFound, id)
		}
		var err error
		out, err = UpdatePortSecurityGroups(st, id, sgIDs)
		return err
	})
	return out, err
}

func (s *Service) DeletePort(id string) error {
	return s.Store.Update(func(st *model.State) error {
		p, ok := st.Ports[id]
		if !ok {
			return fmt.Errorf("%w: port %q", ErrNotFound, id)
		}
		if s.Principal.IsTenant() && !s.canSeeTenant(st, p.TenantID) {
			return fmt.Errorf("%w: port %q", ErrNotFound, id)
		}
		if s.Principal.IsAgent() && (s.Principal.Node == "" || p.Binding.Node != s.Principal.Node) {
			return fmt.Errorf("%w: port %q", ErrNotFound, id)
		}
		return DeletePort(st, id)
	})
}

// --- security groups ---

func (s *Service) CreateSecurityGroup(id, tenantID, vpcID, name string, ingress, egress []model.SGRule) (*model.SecurityGroup, error) {
	if s.Principal.IsTenant() {
		if tenantID == "" {
			tenantID = s.Principal.TenantID
		}
		if err := s.Principal.requireTenantAccess(tenantID); err != nil {
			return nil, err
		}
	}
	var out *model.SecurityGroup
	err := s.Store.Update(func(st *model.State) error {
		if s.Principal.IsTenant() && !s.canSeeTenant(st, vpcTenantID(st, vpcID)) {
			return fmt.Errorf("%w: vpc %q", ErrNotFound, vpcID)
		}
		var err error
		out, err = CreateSecurityGroup(st, id, tenantID, vpcID, name, ingress, egress)
		return err
	})
	return out, err
}

func (s *Service) ListSecurityGroups() ([]*model.SecurityGroup, error) {
	if s.Principal.IsAgent() {
		return nil, fmt.Errorf("%w: admin or tenant role required", ErrForbidden)
	}
	var out []*model.SecurityGroup
	_ = s.Store.View(func(st *model.State) error {
		out = make([]*model.SecurityGroup, 0, len(st.SecurityGroups))
		for _, sg := range st.SecurityGroups {
			if s.canSeeTenant(st, sg.TenantID) {
				out = append(out, sg)
			}
		}
		return nil
	})
	sortBy(out, func(a, b *model.SecurityGroup) bool { return a.ID < b.ID })
	return out, nil
}

func (s *Service) UpdateSecurityGroup(id string, ingress, egress []model.SGRule) (*model.SecurityGroup, error) {
	var out *model.SecurityGroup
	err := s.Store.Update(func(st *model.State) error {
		sg, ok := st.SecurityGroups[id]
		if !ok || !s.canSeeTenant(st, sg.TenantID) {
			return fmt.Errorf("%w: security group %q", ErrNotFound, id)
		}
		var err error
		out, err = UpdateSecurityGroup(st, id, ingress, egress)
		return err
	})
	return out, err
}

func (s *Service) DeleteSecurityGroup(id string) error {
	return s.Store.Update(func(st *model.State) error {
		sg, ok := st.SecurityGroups[id]
		if !ok || !s.canSeeTenant(st, sg.TenantID) {
			return fmt.Errorf("%w: security group %q", ErrNotFound, id)
		}
		return DeleteSecurityGroup(st, id)
	})
}

// --- route tables ---

func (s *Service) CreateRouteTable(id, vpcID string, routes []model.Route) (*model.RouteTable, error) {
	var out *model.RouteTable
	err := s.Store.Update(func(st *model.State) error {
		if _, ok := st.VPCs[vpcID]; !ok || !s.canSeeTenant(st, vpcTenantID(st, vpcID)) {
			return fmt.Errorf("%w: vpc %q", ErrNotFound, vpcID)
		}
		var err error
		out, err = CreateRouteTable(st, id, vpcID, routes)
		return err
	})
	return out, err
}

func (s *Service) ListRouteTables() ([]*model.RouteTable, error) {
	if s.Principal.IsAgent() {
		return nil, fmt.Errorf("%w: admin or tenant role required", ErrForbidden)
	}
	var out []*model.RouteTable
	_ = s.Store.View(func(st *model.State) error {
		out = make([]*model.RouteTable, 0, len(st.RouteTables))
		for _, rt := range st.RouteTables {
			if s.canSeeTenant(st, vpcTenantID(st, rt.VPCID)) {
				out = append(out, rt)
			}
		}
		return nil
	})
	sortBy(out, func(a, b *model.RouteTable) bool { return a.ID < b.ID })
	return out, nil
}

func (s *Service) UpdateRouteTable(id string, routes []model.Route) (*model.RouteTable, error) {
	var out *model.RouteTable
	err := s.Store.Update(func(st *model.State) error {
		rt, ok := st.RouteTables[id]
		if !ok || !s.canSeeTenant(st, vpcTenantID(st, rt.VPCID)) {
			return fmt.Errorf("%w: route table %q", ErrNotFound, id)
		}
		var err error
		out, err = UpdateRouteTable(st, id, routes)
		return err
	})
	return out, err
}

func (s *Service) DeleteRouteTable(id string) error {
	return s.Store.Update(func(st *model.State) error {
		rt, ok := st.RouteTables[id]
		if !ok || !s.canSeeTenant(st, vpcTenantID(st, rt.VPCID)) {
			return fmt.Errorf("%w: route table %q", ErrNotFound, id)
		}
		return DeleteRouteTable(st, id)
	})
}

// --- gateways ---

func (s *Service) CreateGateway(id, vpcID, transitSubnetID, routerIP string) (*model.Gateway, error) {
	var out *model.Gateway
	err := s.Store.Update(func(st *model.State) error {
		if _, ok := st.VPCs[vpcID]; !ok || !s.canSeeTenant(st, vpcTenantID(st, vpcID)) {
			return fmt.Errorf("%w: vpc %q", ErrNotFound, vpcID)
		}
		var err error
		out, err = CreateGateway(st, id, vpcID, transitSubnetID, routerIP)
		return err
	})
	return out, err
}

func (s *Service) ListGateways() ([]*model.Gateway, error) {
	if s.Principal.IsAgent() {
		return nil, fmt.Errorf("%w: admin or tenant role required", ErrForbidden)
	}
	var out []*model.Gateway
	_ = s.Store.View(func(st *model.State) error {
		out = make([]*model.Gateway, 0, len(st.Gateways))
		for _, gw := range st.Gateways {
			if s.canSeeTenant(st, vpcTenantID(st, gw.VPCID)) {
				out = append(out, gw)
			}
		}
		return nil
	})
	sortBy(out, func(a, b *model.Gateway) bool { return a.ID < b.ID })
	return out, nil
}

func (s *Service) DeleteGateway(id string) error {
	return s.Store.Update(func(st *model.State) error {
		gw, ok := st.Gateways[id]
		if !ok || !s.canSeeTenant(st, vpcTenantID(st, gw.VPCID)) {
			return fmt.Errorf("%w: gateway %q", ErrNotFound, id)
		}
		return DeleteGateway(st, id)
	})
}

// --- floating IPs ---

func (s *Service) CreateFloatingIP(id, externalIP, portID string) (*model.FloatingIP, error) {
	var out *model.FloatingIP
	err := s.Store.Update(func(st *model.State) error {
		if _, ok := st.Ports[portID]; !ok || !s.canSeeTenant(st, portTenantID(st, portID)) {
			return fmt.Errorf("%w: port %q", ErrNotFound, portID)
		}
		var err error
		out, err = CreateFloatingIP(st, id, externalIP, portID)
		return err
	})
	return out, err
}

func (s *Service) ListFloatingIPs() ([]*model.FloatingIP, error) {
	if s.Principal.IsAgent() {
		return nil, fmt.Errorf("%w: admin or tenant role required", ErrForbidden)
	}
	var out []*model.FloatingIP
	_ = s.Store.View(func(st *model.State) error {
		out = make([]*model.FloatingIP, 0, len(st.FloatingIPs))
		for _, f := range st.FloatingIPs {
			if s.canSeeTenant(st, portTenantID(st, f.PortID)) {
				out = append(out, f)
			}
		}
		return nil
	})
	sortBy(out, func(a, b *model.FloatingIP) bool { return a.ID < b.ID })
	return out, nil
}

func (s *Service) DeleteFloatingIP(id string) error {
	return s.Store.Update(func(st *model.State) error {
		f, ok := st.FloatingIPs[id]
		if !ok || !s.canSeeTenant(st, portTenantID(st, f.PortID)) {
			return fmt.Errorf("%w: floating IP %q", ErrNotFound, id)
		}
		return DeleteFloatingIP(st, id)
	})
}

// --- peerings ---

func (s *Service) peeringTenants(st *model.State, p *model.Peering) (string, string) {
	return vpcTenantID(st, p.RequesterVPCID), vpcTenantID(st, p.AccepterVPCID)
}

func (s *Service) canSeePeering(st *model.State, p *model.Peering) bool {
	if s.Principal.IsAdmin() {
		return true
	}
	reqT, accT := s.peeringTenants(st, p)
	return s.canSeeTenant(st, reqT) || s.canSeeTenant(st, accT)
}

func (s *Service) CreatePeering(id, requesterVPCID, accepterVPCID string) (*model.Peering, error) {
	var out *model.Peering
	err := s.Store.Update(func(st *model.State) error {
		if _, ok := st.VPCs[requesterVPCID]; !ok {
			return fmt.Errorf("%w: vpc %q", ErrNotFound, requesterVPCID)
		}
		if s.Principal.IsTenant() && !s.canSeeTenant(st, vpcTenantID(st, requesterVPCID)) {
			return fmt.Errorf("%w: vpc %q", ErrNotFound, requesterVPCID)
		}
		var err error
		out, err = CreatePeering(st, id, requesterVPCID, accepterVPCID)
		return err
	})
	return out, err
}

func (s *Service) ListPeerings() ([]*model.Peering, error) {
	if s.Principal.IsAgent() {
		return nil, fmt.Errorf("%w: admin or tenant role required", ErrForbidden)
	}
	var out []*model.Peering
	_ = s.Store.View(func(st *model.State) error {
		out = make([]*model.Peering, 0, len(st.Peerings))
		for _, p := range st.Peerings {
			if s.canSeePeering(st, p) {
				out = append(out, p)
			}
		}
		return nil
	})
	sortBy(out, func(a, b *model.Peering) bool { return a.ID < b.ID })
	return out, nil
}

func (s *Service) AcceptPeering(id string) (*model.Peering, error) {
	var out *model.Peering
	err := s.Store.Update(func(st *model.State) error {
		p, ok := st.Peerings[id]
		if !ok || !s.canSeePeering(st, p) {
			return fmt.Errorf("%w: peering %q", ErrNotFound, id)
		}
		if s.Principal.IsTenant() {
			if !s.canSeeTenant(st, vpcTenantID(st, p.AccepterVPCID)) {
				return fmt.Errorf("%w: peering %q", ErrNotFound, id)
			}
		}
		var err error
		out, err = AcceptPeering(st, id)
		return err
	})
	return out, err
}

func (s *Service) DeletePeering(id string) error {
	return s.Store.Update(func(st *model.State) error {
		p, ok := st.Peerings[id]
		if !ok || !s.canSeePeering(st, p) {
			return fmt.Errorf("%w: peering %q", ErrNotFound, id)
		}
		return DeletePeering(st, id)
	})
}

// --- load balancers ---

func (s *Service) CreateLoadBalancer(req LoadBalancerRequest) (*model.LoadBalancer, error) {
	if s.Principal.IsAgent() {
		return nil, fmt.Errorf("%w: admin or tenant role required", ErrForbidden)
	}
	var out *model.LoadBalancer
	err := s.Store.Update(func(st *model.State) error {
		if s.Principal.IsTenant() {
			if _, ok := st.VPCs[req.VPCID]; !ok || !s.canSeeTenant(st, vpcTenantID(st, req.VPCID)) {
				return fmt.Errorf("%w: vpc %q", ErrNotFound, req.VPCID)
			}
		}
		var err error
		out, err = CreateLoadBalancer(st, req)
		return err
	})
	return out, err
}

func (s *Service) ListLoadBalancers() ([]*model.LoadBalancer, error) {
	if s.Principal.IsAgent() {
		return nil, fmt.Errorf("%w: admin or tenant role required", ErrForbidden)
	}
	var out []*model.LoadBalancer
	_ = s.Store.View(func(st *model.State) error {
		out = make([]*model.LoadBalancer, 0, len(st.LoadBalancers))
		for _, lb := range st.LoadBalancers {
			if s.canSeeTenant(st, lb.TenantID) {
				out = append(out, lb)
			}
		}
		return nil
	})
	sortBy(out, func(a, b *model.LoadBalancer) bool { return a.ID < b.ID })
	return out, nil
}

func (s *Service) GetLoadBalancer(id string) (*model.LoadBalancer, error) {
	var out *model.LoadBalancer
	err := s.Store.View(func(st *model.State) error {
		lb, ok := st.LoadBalancers[id]
		if !ok || !s.canSeeTenant(st, lb.TenantID) {
			return fmt.Errorf("%w: load balancer %q", ErrNotFound, id)
		}
		out = lb
		return nil
	})
	return out, err
}

func (s *Service) UpdateLoadBalancer(id string, req LoadBalancerRequest) (*model.LoadBalancer, error) {
	if s.Principal.IsAgent() {
		return nil, fmt.Errorf("%w: admin or tenant role required", ErrForbidden)
	}
	var out *model.LoadBalancer
	err := s.Store.Update(func(st *model.State) error {
		lb, ok := st.LoadBalancers[id]
		if !ok || !s.canSeeTenant(st, lb.TenantID) {
			return fmt.Errorf("%w: load balancer %q", ErrNotFound, id)
		}
		var err error
		out, err = UpdateLoadBalancer(st, id, req)
		return err
	})
	return out, err
}

func (s *Service) DeleteLoadBalancer(id string) error {
	if s.Principal.IsAgent() {
		return fmt.Errorf("%w: admin or tenant role required", ErrForbidden)
	}
	return s.Store.Update(func(st *model.State) error {
		lb, ok := st.LoadBalancers[id]
		if !ok || !s.canSeeTenant(st, lb.TenantID) {
			return fmt.Errorf("%w: load balancer %q", ErrNotFound, id)
		}
		return DeleteLoadBalancer(st, id)
	})
}

func (s *Service) LBStatus() (*model.LBState, error) {
	if err := s.Principal.requireAdmin(); err != nil {
		return nil, err
	}
	var out *model.LBState
	err := s.Store.View(func(st *model.State) error {
		if st.LB == nil {
			out = &model.LBState{}
			return nil
		}
		copied := *st.LB
		out = &copied
		return nil
	})
	return out, err
}

func (s *Service) DNSStatus() (*model.DNSState, error) {
	if err := s.Principal.requireAdmin(); err != nil {
		return nil, err
	}
	var out *model.DNSState
	err := s.Store.View(func(st *model.State) error {
		if st.DNS == nil {
			out = &model.DNSState{}
			return nil
		}
		copied := *st.DNS
		out = &copied
		return nil
	})
	return out, err
}

// --- credentials ---

func (s *Service) CreateCredential(id, name, role, tenantID, node string) (*CredentialSecret, error) {
	if err := s.Principal.requireAdmin(); err != nil {
		return nil, err
	}
	var out *CredentialSecret
	err := s.Store.Update(func(st *model.State) error {
		var err error
		out, err = CreateCredential(st, id, name, role, tenantID, node)
		return err
	})
	return out, err
}

func (s *Service) ListCredentials() ([]CredentialView, error) {
	if err := s.Principal.requireAdmin(); err != nil {
		return nil, err
	}
	var out []CredentialView
	_ = s.Store.View(func(st *model.State) error {
		out = make([]CredentialView, 0, len(st.Credentials))
		for _, c := range st.Credentials {
			out = append(out, credentialView(c))
		}
		return nil
	})
	sortBy(out, func(a, b CredentialView) bool { return a.ID < b.ID })
	return out, nil
}

func (s *Service) RotateCredential(id string) (*CredentialSecret, error) {
	if err := s.Principal.requireAdmin(); err != nil {
		return nil, err
	}
	var out *CredentialSecret
	err := s.Store.Update(func(st *model.State) error {
		var err error
		out, err = RotateCredential(st, id)
		return err
	})
	return out, err
}

func (s *Service) DeleteCredential(id string) error {
	if err := s.Principal.requireAdmin(); err != nil {
		return err
	}
	return s.Store.Update(func(st *model.State) error { return DeleteCredential(st, id) })
}
