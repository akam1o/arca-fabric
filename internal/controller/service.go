package controller

import (
	"errors"
	"fmt"
	"hash/fnv"
	"net/netip"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/akam1o/arca-fabric/internal/model"
)

var (
	ErrInvalid  = errors.New("invalid")
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
)

var nameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)
var macRE = regexp.MustCompile(`^([0-9a-fA-F]{2}:){5}[0-9a-fA-F]{2}$`)

func validateName(kind, value string) error {
	if !nameRE.MatchString(value) {
		return fmt.Errorf("%w: %s id %q must match %s", ErrInvalid, kind, value, nameRE)
	}
	return nil
}

func parsePrefix(value string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(value)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("%w: invalid CIDR %q", ErrInvalid, value)
	}
	if !p.Addr().Is4() {
		return netip.Prefix{}, fmt.Errorf("%w: only IPv4 is supported", ErrInvalid)
	}
	return p.Masked(), nil
}

func gatewayFor(p netip.Prefix) netip.Addr {
	return p.Addr().Next()
}

// gatewayMAC returns a node-specific gateway MAC for a subnet. Each compute
// node owns the same gateway IP, but a distinct MAC avoids L2 VXLAN MAC-move
// drops when routed packets carry the gateway MAC between nodes.
func gatewayMAC(nodeName string, vni int) string {
	h := fnv.New32()
	_, _ = h.Write([]byte(nodeName))
	hi := uint16(h.Sum32() & 0xffff)
	if hi == 0 {
		hi = 1
	}
	return fmt.Sprintf("02:%02x:%02x:%02x:%02x:%02x", hi>>8, hi&0xff, (vni>>16)&0xff, (vni>>8)&0xff, vni&0xff)
}

func CreateNode(st *model.State, name, underlayIP string, prefixLen int) (*model.Node, error) {
	return CreateNodeWithManagement(st, name, underlayIP, "", "", prefixLen)
}

func CreateNodeWithManagement(st *model.State, name, underlayIP, managementIP, hostname string, prefixLen int) (*model.Node, error) {
	if err := validateName("node", name); err != nil {
		return nil, err
	}
	if managementIP != "" {
		ip, err := netip.ParseAddr(managementIP)
		if err != nil || !ip.Is4() {
			return nil, fmt.Errorf("%w: invalid management IP %q", ErrInvalid, managementIP)
		}
		managementIP = ip.String()
	}
	if _, ok := st.Nodes[name]; ok {
		return nil, fmt.Errorf("%w: node %q already exists", ErrConflict, name)
	}
	ip, err := netip.ParseAddr(underlayIP)
	if err != nil || !ip.Is4() {
		return nil, fmt.Errorf("%w: invalid underlay IP %q", ErrInvalid, underlayIP)
	}
	if prefixLen < 8 || prefixLen > 30 {
		return nil, fmt.Errorf("%w: prefix_len must be 8..30", ErrInvalid)
	}
	for _, n := range st.Nodes {
		if n.UnderlayIP == ip.String() {
			return nil, fmt.Errorf("%w: underlay IP %s is already used by node %q", ErrConflict, ip, n.Name)
		}
	}
	n := &model.Node{
		Name:         name,
		Hostname:     hostname,
		UnderlayIP:   ip.String(),
		ManagementIP: managementIP,
		PrefixLen:    prefixLen,
		CreatedAt:    time.Now().UTC(),
	}
	st.Nodes[name] = n
	return n, nil
}

func UpdateNode(st *model.State, name, managementIP, underlayIP, hostname string, prefixLen int) (*model.Node, error) {
	n, ok := st.Nodes[name]
	if !ok {
		return nil, fmt.Errorf("%w: node %q", ErrNotFound, name)
	}
	if hostname != "" {
		n.Hostname = hostname
	}
	if managementIP != "" {
		ip, err := netip.ParseAddr(managementIP)
		if err != nil || !ip.Is4() {
			return nil, fmt.Errorf("%w: invalid management IP %q", ErrInvalid, managementIP)
		}
		n.ManagementIP = ip.String()
	}
	if underlayIP != "" {
		ip, err := netip.ParseAddr(underlayIP)
		if err != nil || !ip.Is4() {
			return nil, fmt.Errorf("%w: invalid underlay IP %q", ErrInvalid, underlayIP)
		}
		for _, other := range st.Nodes {
			if other.Name != name && other.UnderlayIP == ip.String() {
				return nil, fmt.Errorf("%w: underlay IP %s is already used by node %q", ErrConflict, ip, other.Name)
			}
		}
		n.UnderlayIP = ip.String()
	}
	if prefixLen != 0 {
		if prefixLen < 8 || prefixLen > 30 {
			return nil, fmt.Errorf("%w: prefix_len must be 8..30", ErrInvalid)
		}
		n.PrefixLen = prefixLen
	}
	return n, nil
}

func SetEVPN(st *model.State, asn int) error {
	if asn == 0 {
		st.EVPN = nil
		return nil
	}
	if asn < 1 || asn > 4294967295 {
		return fmt.Errorf("%w: ASN must be 1..4294967295", ErrInvalid)
	}
	st.EVPN = &model.EVPNConfig{ASN: asn}
	return nil
}

func CreateTenant(st *model.State, id, name string) (*model.Tenant, error) {
	if err := validateName("tenant", id); err != nil {
		return nil, err
	}
	if _, ok := st.Tenants[id]; ok {
		return nil, fmt.Errorf("%w: tenant %q already exists", ErrConflict, id)
	}
	if name == "" {
		name = id
	}
	t := &model.Tenant{ID: id, Name: name, CreatedAt: time.Now().UTC()}
	st.Tenants[id] = t
	return t, nil
}

func DeleteTenant(st *model.State, id string) error {
	if _, ok := st.Tenants[id]; !ok {
		return fmt.Errorf("%w: tenant %q", ErrNotFound, id)
	}
	for _, v := range st.VPCs {
		if v.TenantID == id {
			return fmt.Errorf("%w: tenant %q still has vpc %q", ErrConflict, id, v.ID)
		}
	}
	delete(st.Tenants, id)
	return nil
}

func CreateVPC(st *model.State, id, tenantID, name, cidr string) (*model.VPC, error) {
	return CreateVPCWithDNS(st, id, tenantID, name, cidr, "", "")
}

func CreateVPCWithDNS(st *model.State, id, tenantID, name, cidr, dnsZone, dnsReverseZone string) (*model.VPC, error) {
	return CreateVPCWithDNSProvider(st, id, tenantID, name, cidr, dnsZone, dnsReverseZone, "")
}

func CreateVPCWithDNSProvider(st *model.State, id, tenantID, name, cidr, dnsZone, dnsReverseZone, dnsProvider string) (*model.VPC, error) {
	if err := validateName("vpc", id); err != nil {
		return nil, err
	}
	mainRT := "rt-" + id
	if err := validateName("route table", mainRT); err != nil {
		return nil, fmt.Errorf("%w: vpc id %q is too long for its main route table id", ErrInvalid, id)
	}
	if _, ok := st.Tenants[tenantID]; !ok {
		return nil, fmt.Errorf("%w: tenant %q", ErrNotFound, tenantID)
	}
	if _, ok := st.VPCs[id]; ok {
		return nil, fmt.Errorf("%w: vpc %q already exists", ErrConflict, id)
	}
	p, err := parsePrefix(cidr)
	if err != nil {
		return nil, err
	}
	if p.Bits() < 8 || p.Bits() > 28 {
		return nil, fmt.Errorf("%w: VPC prefix must be /8../28", ErrInvalid)
	}
	dnsZone, err = NormalizeDNSZone(dnsZone)
	if err != nil {
		return nil, err
	}
	dnsReverseZone, err = NormalizeDNSZone(dnsReverseZone)
	if err != nil {
		return nil, err
	}
	dnsProvider = strings.ToLower(strings.TrimSpace(dnsProvider))
	if dnsProvider != "" {
		if !dnsLabelRE.MatchString(dnsProvider) && !strings.Contains(dnsProvider, "_") {
			return nil, fmt.Errorf("%w: invalid dns_provider %q", ErrInvalid, dnsProvider)
		}
		if len(dnsProvider) > 63 {
			return nil, fmt.Errorf("%w: dns_provider %q is too long", ErrInvalid, dnsProvider)
		}
	}
	for _, existing := range st.VPCs {
		if dnsZone != "" && existing.DNSZone == dnsZone {
			return nil, fmt.Errorf("%w: DNS zone %s is already used by vpc %q", ErrConflict, dnsZone, existing.ID)
		}
		if dnsReverseZone != "" && existing.DNSReverseZone == dnsReverseZone {
			return nil, fmt.Errorf("%w: DNS reverse zone %s is already used by vpc %q", ErrConflict, dnsReverseZone, existing.ID)
		}
	}
	if name == "" {
		name = id
	}
	vrfID := st.NextVRF
	st.NextVRF++
	now := time.Now().UTC()
	v := &model.VPC{
		ID:             id,
		TenantID:       tenantID,
		Name:           name,
		CIDR:           p.String(),
		VRFID:          vrfID,
		RouteTableID:   mainRT,
		DNSZone:        dnsZone,
		DNSReverseZone: dnsReverseZone,
		DNSProvider:    dnsProvider,
		CreatedAt:      now,
	}
	st.VPCs[id] = v
	st.RouteTables[mainRT] = &model.RouteTable{
		ID:        mainRT,
		VPCID:     id,
		Routes:    []model.Route{{Destination: p.String(), Target: "local"}},
		CreatedAt: now,
	}
	return v, nil
}

func CreateSubnet(st *model.State, id, vpcID, name, cidr string) (*model.Subnet, error) {
	return CreateSubnetWithRouteTable(st, id, vpcID, name, cidr, "")
}

func CreateSubnetWithRouteTable(st *model.State, id, vpcID, name, cidr, routeTableID string) (*model.Subnet, error) {
	if err := validateName("subnet", id); err != nil {
		return nil, err
	}
	vpc, ok := st.VPCs[vpcID]
	if !ok {
		return nil, fmt.Errorf("%w: vpc %q", ErrNotFound, vpcID)
	}
	if _, ok := st.Subnets[id]; ok {
		return nil, fmt.Errorf("%w: subnet %q already exists", ErrConflict, id)
	}
	p, err := parsePrefix(cidr)
	if err != nil {
		return nil, err
	}
	vpcPrefix, _ := netip.ParsePrefix(vpc.CIDR)
	if p.Bits() < 16 || p.Bits() > 30 {
		return nil, fmt.Errorf("%w: subnet prefix must be /16../30", ErrInvalid)
	}
	if !vpcPrefix.Contains(p.Addr()) || p.Bits() < vpcPrefix.Bits() {
		return nil, fmt.Errorf("%w: subnet %s is outside VPC %s (%s)", ErrInvalid, p, vpcID, vpc.CIDR)
	}
	for _, existing := range st.Subnets {
		if existing.VPCID != vpcID {
			continue
		}
		ep, _ := netip.ParsePrefix(existing.CIDR)
		if prefixesOverlap(p, ep) {
			return nil, fmt.Errorf("%w: subnet %s overlaps subnet %q (%s) in VPC %s", ErrConflict, p, existing.ID, existing.CIDR, vpcID)
		}
	}
	if routeTableID == "" {
		routeTableID = vpc.RouteTableID
	}
	rt, ok := st.RouteTables[routeTableID]
	if !ok || rt.VPCID != vpcID {
		return nil, fmt.Errorf("%w: route table %q in vpc %q", ErrInvalid, routeTableID, vpcID)
	}
	if name == "" {
		name = id
	}
	vni := st.NextVNI
	st.NextVNI++
	s := &model.Subnet{
		ID:           id,
		VPCID:        vpcID,
		Name:         name,
		CIDR:         p.String(),
		VNI:          vni,
		RouteTableID: routeTableID,
		CreatedAt:    time.Now().UTC(),
	}
	st.Subnets[id] = s
	return s, nil
}

func DeleteVPC(st *model.State, id string) error {
	if _, ok := st.VPCs[id]; !ok {
		return fmt.Errorf("%w: vpc %q", ErrNotFound, id)
	}
	for _, s := range st.Subnets {
		if s.VPCID == id {
			return fmt.Errorf("%w: vpc %q still has subnet %q", ErrConflict, id, s.ID)
		}
	}
	for _, sg := range st.SecurityGroups {
		if sg.VPCID == id {
			return fmt.Errorf("%w: vpc %q still has security group %q", ErrConflict, id, sg.ID)
		}
	}
	for _, gw := range st.Gateways {
		if gw.VPCID == id {
			return fmt.Errorf("%w: vpc %q still has gateway %q", ErrConflict, id, gw.ID)
		}
	}
	for _, p := range st.Peerings {
		if p.RequesterVPCID == id || p.AccepterVPCID == id {
			return fmt.Errorf("%w: vpc %q still has peering %q", ErrConflict, id, p.ID)
		}
	}
	for _, lb := range st.LoadBalancers {
		if lb.VPCID == id {
			return fmt.Errorf("%w: vpc %q still has load balancer %q", ErrConflict, id, lb.ID)
		}
	}
	for rtID, rt := range st.RouteTables {
		if rt.VPCID == id {
			delete(st.RouteTables, rtID)
		}
	}
	delete(st.VPCs, id)
	return nil
}

func DeleteSubnet(st *model.State, id string) error {
	if _, ok := st.Subnets[id]; !ok {
		return fmt.Errorf("%w: subnet %q", ErrNotFound, id)
	}
	for _, p := range st.Ports {
		if p.SubnetID == id {
			return fmt.Errorf("%w: subnet %q still has port %q", ErrConflict, id, p.ID)
		}
	}
	for _, gw := range st.Gateways {
		if gw.TransitSubnetID == id {
			return fmt.Errorf("%w: subnet %q is the transit subnet of gateway %q", ErrConflict, id, gw.ID)
		}
	}
	for _, lb := range st.LoadBalancers {
		if lb.SubnetID == id {
			return fmt.Errorf("%w: subnet %q is used by load balancer %q", ErrConflict, id, lb.ID)
		}
	}
	delete(st.Subnets, id)
	return nil
}

func CreateGateway(st *model.State, id, vpcID, transitSubnetID, routerIP string) (*model.Gateway, error) {
	if err := validateName("gateway", id); err != nil {
		return nil, err
	}
	if _, ok := st.Gateways[id]; ok {
		return nil, fmt.Errorf("%w: gateway %q already exists", ErrConflict, id)
	}
	vpc, ok := st.VPCs[vpcID]
	if !ok {
		return nil, fmt.Errorf("%w: vpc %q", ErrNotFound, vpcID)
	}
	subnet, ok := st.Subnets[transitSubnetID]
	if !ok {
		return nil, fmt.Errorf("%w: subnet %q", ErrNotFound, transitSubnetID)
	}
	if subnet.VPCID != vpcID {
		return nil, fmt.Errorf("%w: subnet %q is not in vpc %q", ErrInvalid, transitSubnetID, vpcID)
	}
	for _, existing := range st.Gateways {
		if existing.VPCID == vpcID {
			return nil, fmt.Errorf("%w: vpc %q already has gateway %q", ErrConflict, vpcID, existing.ID)
		}
	}
	prefix, _ := netip.ParsePrefix(subnet.CIDR)
	ip, err := netip.ParseAddr(routerIP)
	if err != nil || !ip.Is4() {
		return nil, fmt.Errorf("%w: invalid router IP %q", ErrInvalid, routerIP)
	}
	if !prefix.Contains(ip) {
		return nil, fmt.Errorf("%w: router IP %s is outside transit subnet %s", ErrInvalid, ip, subnet.CIDR)
	}
	if ip == prefix.Addr() || ip == lastAddr(prefix) || ip == gatewayFor(prefix) {
		return nil, fmt.Errorf("%w: router IP %s is reserved", ErrInvalid, ip)
	}
	for _, p := range st.Ports {
		if p.SubnetID == transitSubnetID && p.IP == ip.String() {
			return nil, fmt.Errorf("%w: router IP %s is used by port %q", ErrConflict, ip, p.ID)
		}
	}
	gw := &model.Gateway{
		ID:              id,
		VPCID:           vpc.ID,
		TransitSubnetID: transitSubnetID,
		RouterIP:        ip.String(),
		CreatedAt:       time.Now().UTC(),
	}
	st.Gateways[id] = gw
	return gw, nil
}

func DeleteGateway(st *model.State, id string) error {
	if _, ok := st.Gateways[id]; !ok {
		return fmt.Errorf("%w: gateway %q", ErrNotFound, id)
	}
	delete(st.Gateways, id)
	return nil
}

func peeringOtherVPC(p *model.Peering, vpcID string) string {
	if p.RequesterVPCID == vpcID {
		return p.AccepterVPCID
	}
	if p.AccepterVPCID == vpcID {
		return p.RequesterVPCID
	}
	return ""
}

func CreatePeering(st *model.State, id, requesterVPCID, accepterVPCID string) (*model.Peering, error) {
	if err := validateName("peering", id); err != nil {
		return nil, err
	}
	if _, ok := st.Peerings[id]; ok {
		return nil, fmt.Errorf("%w: peering %q already exists", ErrConflict, id)
	}
	req := st.VPCs[requesterVPCID]
	acc := st.VPCs[accepterVPCID]
	if req == nil {
		return nil, fmt.Errorf("%w: vpc %q", ErrNotFound, requesterVPCID)
	}
	if acc == nil {
		return nil, fmt.Errorf("%w: vpc %q", ErrNotFound, accepterVPCID)
	}
	if requesterVPCID == accepterVPCID {
		return nil, fmt.Errorf("%w: cannot peer a vpc with itself", ErrInvalid)
	}
	rp, _ := netip.ParsePrefix(req.CIDR)
	ap, _ := netip.ParsePrefix(acc.CIDR)
	if prefixesOverlap(rp, ap) {
		return nil, fmt.Errorf("%w: peering requires non-overlapping VPC CIDRs", ErrConflict)
	}
	for _, existing := range st.Peerings {
		if (existing.RequesterVPCID == requesterVPCID && existing.AccepterVPCID == accepterVPCID) ||
			(existing.RequesterVPCID == accepterVPCID && existing.AccepterVPCID == requesterVPCID) {
			return nil, fmt.Errorf("%w: peering %q already connects these VPCs", ErrConflict, existing.ID)
		}
	}
	p := &model.Peering{
		ID:             id,
		RequesterVPCID: requesterVPCID,
		AccepterVPCID:  accepterVPCID,
		Status:         "pending",
		CreatedAt:      time.Now().UTC(),
	}
	st.Peerings[id] = p
	return p, nil
}

func AcceptPeering(st *model.State, id string) (*model.Peering, error) {
	p, ok := st.Peerings[id]
	if !ok {
		return nil, fmt.Errorf("%w: peering %q", ErrNotFound, id)
	}
	if p.Status != "pending" {
		return nil, fmt.Errorf("%w: peering %q is already %s", ErrConflict, id, p.Status)
	}
	p.Status = "active"
	return p, nil
}

func DeletePeering(st *model.State, id string) error {
	if _, ok := st.Peerings[id]; !ok {
		return fmt.Errorf("%w: peering %q", ErrNotFound, id)
	}
	target := "peering:" + id
	for _, rt := range st.RouteTables {
		for _, r := range rt.Routes {
			if r.Target == target {
				return fmt.Errorf("%w: peering %q is referenced by route table %q", ErrConflict, id, rt.ID)
			}
		}
	}
	delete(st.Peerings, id)
	return nil
}

func subnetGateway(st *model.State, subnetID string) *model.Gateway {
	for _, gw := range st.Gateways {
		if gw.TransitSubnetID == subnetID {
			return gw
		}
	}
	return nil
}

func normalizeRules(rules []model.SGRule) ([]model.SGRule, error) {
	out := make([]model.SGRule, 0, len(rules))
	for _, r := range rules {
		r.Protocol = strings.ToLower(strings.TrimSpace(r.Protocol))
		if r.Protocol == "" {
			r.Protocol = "all"
		}
		switch r.Protocol {
		case "tcp", "udp", "sctp":
			if r.FromPort < 0 || r.ToPort < 0 || r.FromPort > 65535 || r.ToPort > 65535 {
				return nil, fmt.Errorf("%w: port must be 0..65535", ErrInvalid)
			}
			if r.FromPort == 0 && r.ToPort == 0 {
				// all ports
			} else if r.FromPort == 0 || r.ToPort == 0 || r.FromPort > r.ToPort {
				return nil, fmt.Errorf("%w: invalid port range %d-%d", ErrInvalid, r.FromPort, r.ToPort)
			}
		case "icmp", "all":
			r.FromPort, r.ToPort = 0, 0
		default:
			return nil, fmt.Errorf("%w: protocol must be tcp, udp, sctp, icmp, or all", ErrInvalid)
		}
		p, err := parsePrefix(r.CIDR)
		if err != nil {
			return nil, err
		}
		r.CIDR = p.String()
		out = append(out, r)
	}
	return out, nil
}

func CreateSecurityGroup(st *model.State, id, tenantID, vpcID, name string, ingress, egress []model.SGRule) (*model.SecurityGroup, error) {
	if err := validateName("security group", id); err != nil {
		return nil, err
	}
	if _, ok := st.SecurityGroups[id]; ok {
		return nil, fmt.Errorf("%w: security group %q already exists", ErrConflict, id)
	}
	if _, ok := st.Tenants[tenantID]; !ok {
		return nil, fmt.Errorf("%w: tenant %q", ErrNotFound, tenantID)
	}
	vpc, ok := st.VPCs[vpcID]
	if !ok {
		return nil, fmt.Errorf("%w: vpc %q", ErrNotFound, vpcID)
	}
	if vpc.TenantID != tenantID {
		return nil, fmt.Errorf("%w: vpc %q does not belong to tenant %q", ErrInvalid, vpcID, tenantID)
	}
	in, err := normalizeRules(ingress)
	if err != nil {
		return nil, err
	}
	out, err := normalizeRules(egress)
	if err != nil {
		return nil, err
	}
	if name == "" {
		name = id
	}
	sg := &model.SecurityGroup{
		ID:        id,
		TenantID:  tenantID,
		VPCID:     vpcID,
		Name:      name,
		Ingress:   in,
		Egress:    out,
		CreatedAt: time.Now().UTC(),
	}
	st.SecurityGroups[id] = sg
	return sg, nil
}

func UpdateSecurityGroup(st *model.State, id string, ingress, egress []model.SGRule) (*model.SecurityGroup, error) {
	sg, ok := st.SecurityGroups[id]
	if !ok {
		return nil, fmt.Errorf("%w: security group %q", ErrNotFound, id)
	}
	in, err := normalizeRules(ingress)
	if err != nil {
		return nil, err
	}
	out, err := normalizeRules(egress)
	if err != nil {
		return nil, err
	}
	sg.Ingress = in
	sg.Egress = out
	return sg, nil
}

func DeleteSecurityGroup(st *model.State, id string) error {
	if _, ok := st.SecurityGroups[id]; !ok {
		return fmt.Errorf("%w: security group %q", ErrNotFound, id)
	}
	for _, p := range st.Ports {
		for _, sgID := range p.SecurityGroupIDs {
			if sgID == id {
				return fmt.Errorf("%w: security group %q is used by port %q", ErrConflict, id, p.ID)
			}
		}
	}
	delete(st.SecurityGroups, id)
	return nil
}

func normalizeRoutes(st *model.State, vpc *model.VPC, routes []model.Route) ([]model.Route, error) {
	vpcPrefix, _ := netip.ParsePrefix(vpc.CIDR)
	seen := map[string]bool{}
	var local *model.Route
	blackholes := make([]model.Route, 0)
	for _, r := range routes {
		p, err := parsePrefix(r.Destination)
		if err != nil {
			return nil, err
		}
		dest := p.String()
		if seen[dest] {
			return nil, fmt.Errorf("%w: duplicate route destination %s", ErrConflict, dest)
		}
		seen[dest] = true
		switch {
		case r.Target == "local":
			if dest != vpcPrefix.String() {
				return nil, fmt.Errorf("%w: local route destination must equal VPC CIDR %s", ErrInvalid, vpc.CIDR)
			}
			rr := model.Route{Destination: dest, Target: "local"}
			local = &rr
		case r.Target == "blackhole":
			blackholes = append(blackholes, model.Route{Destination: dest, Target: "blackhole"})
		case strings.HasPrefix(r.Target, "peering:"):
			pid := strings.TrimPrefix(r.Target, "peering:")
			p := st.Peerings[pid]
			if p == nil {
				return nil, fmt.Errorf("%w: peering %q", ErrNotFound, pid)
			}
			if p.Status != "active" {
				return nil, fmt.Errorf("%w: peering %q is not active", ErrConflict, pid)
			}
			other := peeringOtherVPC(p, vpc.ID)
			if other == "" {
				return nil, fmt.Errorf("%w: peering %q does not involve vpc %q", ErrInvalid, pid, vpc.ID)
			}
			peerVPC := st.VPCs[other]
			if peerVPC == nil || dest != peerVPC.CIDR {
				return nil, fmt.Errorf("%w: peering route destination must equal peer VPC CIDR", ErrInvalid)
			}
			blackholes = append(blackholes, model.Route{Destination: dest, Target: r.Target})
		default:
			return nil, fmt.Errorf("%w: route target must be local, blackhole, or peering:<id>", ErrInvalid)
		}
	}
	if local == nil {
		local = &model.Route{Destination: vpcPrefix.String(), Target: "local"}
	}
	sort.Slice(blackholes, func(i, j int) bool { return blackholes[i].Destination < blackholes[j].Destination })
	return append([]model.Route{*local}, blackholes...), nil
}

func CreateRouteTable(st *model.State, id, vpcID string, routes []model.Route) (*model.RouteTable, error) {
	if err := validateName("route table", id); err != nil {
		return nil, err
	}
	if _, ok := st.RouteTables[id]; ok {
		return nil, fmt.Errorf("%w: route table %q already exists", ErrConflict, id)
	}
	vpc, ok := st.VPCs[vpcID]
	if !ok {
		return nil, fmt.Errorf("%w: vpc %q", ErrNotFound, vpcID)
	}
	normalized, err := normalizeRoutes(st, vpc, routes)
	if err != nil {
		return nil, err
	}
	rt := &model.RouteTable{ID: id, VPCID: vpcID, Routes: normalized, CreatedAt: time.Now().UTC()}
	st.RouteTables[id] = rt
	return rt, nil
}

func UpdateRouteTable(st *model.State, id string, routes []model.Route) (*model.RouteTable, error) {
	rt, ok := st.RouteTables[id]
	if !ok {
		return nil, fmt.Errorf("%w: route table %q", ErrNotFound, id)
	}
	vpc, ok := st.VPCs[rt.VPCID]
	if !ok {
		return nil, fmt.Errorf("%w: vpc %q", ErrNotFound, rt.VPCID)
	}
	normalized, err := normalizeRoutes(st, vpc, routes)
	if err != nil {
		return nil, err
	}
	rt.Routes = normalized
	return rt, nil
}

func DeleteRouteTable(st *model.State, id string) error {
	rt, ok := st.RouteTables[id]
	if !ok {
		return fmt.Errorf("%w: route table %q", ErrNotFound, id)
	}
	if vpc := st.VPCs[rt.VPCID]; vpc != nil && vpc.RouteTableID == id {
		return fmt.Errorf("%w: route table %q is the main table of vpc %q", ErrConflict, id, vpc.ID)
	}
	for _, sn := range st.Subnets {
		if sn.RouteTableID == id {
			return fmt.Errorf("%w: route table %q is used by subnet %q", ErrConflict, id, sn.ID)
		}
	}
	delete(st.RouteTables, id)
	return nil
}

type PortRequest struct {
	ID               string        `json:"id"`
	Name             string        `json:"name,omitempty"`
	Subnet           string        `json:"subnet_id"`
	IP               string        `json:"ip,omitempty"`
	MAC              string        `json:"mac,omitempty"`
	DNSName          string        `json:"dns_name,omitempty"`
	Binding          model.Binding `json:"binding"`
	SecurityGroupIDs []string      `json:"security_groups,omitempty"`
}

func CreatePort(st *model.State, req PortRequest) (*model.Port, error) {
	if err := validateName("port", req.ID); err != nil {
		return nil, err
	}
	if _, ok := st.Ports[req.ID]; ok {
		return nil, fmt.Errorf("%w: port %q already exists", ErrConflict, req.ID)
	}
	subnet, ok := st.Subnets[req.Subnet]
	if !ok {
		return nil, fmt.Errorf("%w: subnet %q", ErrNotFound, req.Subnet)
	}
	vpc, ok := st.VPCs[subnet.VPCID]
	if !ok {
		return nil, fmt.Errorf("%w: vpc %q", ErrNotFound, subnet.VPCID)
	}
	if _, ok := st.Nodes[req.Binding.Node]; !ok {
		return nil, fmt.Errorf("%w: node %q", ErrNotFound, req.Binding.Node)
	}
	switch req.Binding.Type {
	case "netns":
		if req.Binding.NetNS != "" && (!strings.HasPrefix(req.Binding.NetNS, "fabric-") || len(req.Binding.NetNS) > 63) {
			return nil, fmt.Errorf("%w: netns must start with fabric- and be at most 63 characters", ErrInvalid)
		}
		if req.Binding.IfName == "" {
			req.Binding.IfName = "eth0"
		}
		if len(req.Binding.IfName) > 15 || strings.ContainsAny(req.Binding.IfName, "/ \t\n") || req.Binding.IfName == "." || req.Binding.IfName == ".." {
			return nil, fmt.Errorf("%w: invalid interface name %q", ErrInvalid, req.Binding.IfName)
		}
		if len(req.Binding.VPPRoutes) > 0 {
			return nil, fmt.Errorf("%w: vpp_routes is only valid for binding type kvm", ErrInvalid)
		}
	case "kvm":
		if req.Binding.NetNS != "" || req.Binding.IfName != "" {
			return nil, fmt.Errorf("%w: netns and ifname are only valid for binding type netns", ErrInvalid)
		}
		if req.Binding.Bridge != "" && (len(req.Binding.Bridge) > 15 || strings.ContainsAny(req.Binding.Bridge, "/ \t\n")) {
			return nil, fmt.Errorf("%w: invalid bridge name %q", ErrInvalid, req.Binding.Bridge)
		}
		if req.Binding.HostIP != "" {
			if _, err := parsePrefix(req.Binding.HostIP); err != nil {
				return nil, fmt.Errorf("%w: invalid host_ip %q", ErrInvalid, req.Binding.HostIP)
			}
		}
		if len(req.Binding.VPPRoutes) > 0 && req.Binding.HostIP == "" {
			return nil, fmt.Errorf("%w: vpp_routes requires host_ip on the kvm binding", ErrInvalid)
		}
		seenVPPRoutes := map[string]bool{}
		normalizedVPPRoutes := make([]string, 0, len(req.Binding.VPPRoutes))
		for _, cidr := range req.Binding.VPPRoutes {
			p, err := parsePrefix(cidr)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid vpp_route %q", ErrInvalid, cidr)
			}
			if !seenVPPRoutes[p.String()] {
				seenVPPRoutes[p.String()] = true
				normalizedVPPRoutes = append(normalizedVPPRoutes, p.String())
			}
		}
		sort.Strings(normalizedVPPRoutes)
		req.Binding.VPPRoutes = normalizedVPPRoutes
		for _, hr := range req.Binding.HostRoutes {
			parts := strings.SplitN(hr, "=", 2)
			if len(parts) != 2 {
				return nil, fmt.Errorf("%w: invalid host_route %q (want cidr=gateway)", ErrInvalid, hr)
			}
			if _, err := parsePrefix(parts[0]); err != nil {
				return nil, fmt.Errorf("%w: invalid host_route destination %q", ErrInvalid, parts[0])
			}
			if gw, err := netip.ParseAddr(parts[1]); err != nil || !gw.Is4() {
				return nil, fmt.Errorf("%w: invalid host_route gateway %q", ErrInvalid, parts[1])
			}
		}
	case "vhost":
		if req.Binding.NetNS != "" || req.Binding.IfName != "" || req.Binding.Bridge != "" || req.Binding.HostIP != "" || len(req.Binding.HostRoutes) > 0 || len(req.Binding.VPPRoutes) > 0 {
			return nil, fmt.Errorf("%w: netns, ifname, bridge, host routes, and vpp routes are not valid for binding type vhost", ErrInvalid)
		}
	default:
		return nil, fmt.Errorf("%w: binding type must be netns, kvm, or vhost", ErrInvalid)
	}

	sgIDs := make([]string, 0, len(req.SecurityGroupIDs))
	seen := map[string]bool{}
	for _, id := range req.SecurityGroupIDs {
		sg, ok := st.SecurityGroups[id]
		if !ok {
			return nil, fmt.Errorf("%w: security group %q", ErrNotFound, id)
		}
		if sg.VPCID != subnet.VPCID {
			return nil, fmt.Errorf("%w: security group %q belongs to vpc %q, not %q", ErrInvalid, id, sg.VPCID, subnet.VPCID)
		}
		if !seen[id] {
			seen[id] = true
			sgIDs = append(sgIDs, id)
		}
	}
	sort.Strings(sgIDs)

	subnetPrefix, _ := netip.ParsePrefix(subnet.CIDR)
	ip, err := chooseIP(st, subnet, subnetPrefix, req.IP)
	if err != nil {
		return nil, err
	}
	mac, err := chooseMAC(st, subnet.ID, req.MAC)
	if err != nil {
		return nil, err
	}
	dnsName := strings.ToLower(strings.TrimSpace(req.DNSName))
	if dnsName != "" {
		if vpc.DNSZone == "" {
			return nil, fmt.Errorf("%w: dns_name requires the VPC to have a dns_zone", ErrInvalid)
		}
		if _, err := validateDNSRelativeName(dnsName); err != nil {
			return nil, err
		}
		fqdn, err := PortFQDN(vpc.DNSZone, dnsName)
		if err != nil {
			return nil, err
		}
		for _, existing := range st.Ports {
			if existing.VPCID != vpc.ID || existing.DNSName == "" {
				continue
			}
			efqdn, _ := PortFQDN(vpc.DNSZone, existing.DNSName)
			if efqdn == fqdn {
				return nil, fmt.Errorf("%w: DNS name %s is already used by port %q", ErrConflict, fqdn, existing.ID)
			}
		}
		if vpc.DNSReverseZone != "" {
			if _, err := PTRFQDN(ip.String(), vpc.DNSReverseZone); err != nil {
				return nil, err
			}
		}
	}
	tapID := st.NextTapID
	st.NextTapID++
	if req.Binding.Type == "netns" && req.Binding.NetNS == "" {
		req.Binding.NetNS = fmt.Sprintf("fabric-%d", tapID)
	}
	if req.Name == "" {
		req.Name = req.ID
	}
	p := &model.Port{
		ID:               req.ID,
		Name:             req.Name,
		TenantID:         vpc.TenantID,
		VPCID:            vpc.ID,
		SubnetID:         subnet.ID,
		IP:               ip.String(),
		MAC:              mac,
		DNSName:          dnsName,
		TapID:            tapID,
		SecurityGroupIDs: sgIDs,
		Binding:          req.Binding,
		CreatedAt:        time.Now().UTC(),
	}
	st.Ports[p.ID] = p
	return p, nil
}

func UpdatePortSecurityGroups(st *model.State, id string, sgIDs []string) (*model.Port, error) {
	p, ok := st.Ports[id]
	if !ok {
		return nil, fmt.Errorf("%w: port %q", ErrNotFound, id)
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(sgIDs))
	for _, sgID := range sgIDs {
		sg, ok := st.SecurityGroups[sgID]
		if !ok {
			return nil, fmt.Errorf("%w: security group %q", ErrNotFound, sgID)
		}
		if sg.VPCID != p.VPCID {
			return nil, fmt.Errorf("%w: security group %q belongs to vpc %q, not %q", ErrInvalid, sgID, sg.VPCID, p.VPCID)
		}
		if !seen[sgID] {
			seen[sgID] = true
			out = append(out, sgID)
		}
	}
	sort.Strings(out)
	p.SecurityGroupIDs = out
	return p, nil
}

func DeletePort(st *model.State, id string) error {
	if _, ok := st.Ports[id]; !ok {
		return fmt.Errorf("%w: port %q", ErrNotFound, id)
	}
	for _, fip := range st.FloatingIPs {
		if fip.PortID == id {
			return fmt.Errorf("%w: port %q is used by floating IP %q", ErrConflict, id, fip.ID)
		}
	}
	// Remove deleted ports from load-balancer backend lists so a port
	// recreated later with the same IP does not silently inherit the old
	// backend identity.
	for _, lb := range st.LoadBalancers {
		if len(lb.Backends) == 0 {
			continue
		}
		kept := lb.Backends[:0]
		for _, b := range lb.Backends {
			if b.PortID != id {
				kept = append(kept, b)
			}
		}
		lb.Backends = kept
	}
	delete(st.Ports, id)
	return nil
}

func CreateFloatingIP(st *model.State, id, externalIP, portID string) (*model.FloatingIP, error) {
	if err := validateName("floating IP", id); err != nil {
		return nil, err
	}
	if _, ok := st.FloatingIPs[id]; ok {
		return nil, fmt.Errorf("%w: floating IP %q already exists", ErrConflict, id)
	}
	if _, ok := st.Ports[portID]; !ok {
		return nil, fmt.Errorf("%w: port %q", ErrNotFound, portID)
	}
	ip, err := netip.ParseAddr(externalIP)
	if err != nil || !ip.Is4() {
		return nil, fmt.Errorf("%w: invalid external IP %q", ErrInvalid, externalIP)
	}
	for _, fip := range st.FloatingIPs {
		if fip.ExternalIP == ip.String() {
			return nil, fmt.Errorf("%w: external IP %s is already used by floating IP %q", ErrConflict, ip, fip.ID)
		}
	}
	fip := &model.FloatingIP{ID: id, ExternalIP: ip.String(), PortID: portID, CreatedAt: time.Now().UTC()}
	st.FloatingIPs[id] = fip
	return fip, nil
}

func DeleteFloatingIP(st *model.State, id string) error {
	if _, ok := st.FloatingIPs[id]; !ok {
		return fmt.Errorf("%w: floating IP %q", ErrNotFound, id)
	}
	delete(st.FloatingIPs, id)
	return nil
}

func chooseIP(st *model.State, subnet *model.Subnet, prefix netip.Prefix, requested string) (netip.Addr, error) {
	used := map[netip.Addr]string{}
	for _, p := range st.Ports {
		if p.SubnetID != subnet.ID {
			continue
		}
		a, _ := netip.ParseAddr(p.IP)
		used[a] = "port " + p.ID
	}
	for _, lb := range st.LoadBalancers {
		if lb.SubnetID != subnet.ID {
			continue
		}
		a, _ := netip.ParseAddr(lb.VIP)
		used[a] = "load balancer " + lb.ID
	}
	reserved := func(a netip.Addr) bool {
		if a == prefix.Addr() || a == lastAddr(prefix) || a == gatewayFor(prefix) {
			return true
		}
		for _, gw := range st.Gateways {
			if gw.TransitSubnetID == subnet.ID && gw.RouterIP == a.String() {
				return true
			}
		}
		return false
	}
	if requested != "" {
		a, err := netip.ParseAddr(requested)
		if err != nil || !a.Is4() {
			return netip.Addr{}, fmt.Errorf("%w: invalid IP %q", ErrInvalid, requested)
		}
		if !prefix.Contains(a) {
			return netip.Addr{}, fmt.Errorf("%w: IP %s is outside subnet %s", ErrInvalid, a, subnet.CIDR)
		}
		if reserved(a) {
			return netip.Addr{}, fmt.Errorf("%w: IP %s is reserved", ErrInvalid, a)
		}
		if owner, ok := used[a]; ok {
			return netip.Addr{}, fmt.Errorf("%w: IP %s is already assigned to %s", ErrConflict, a, owner)
		}
		return a, nil
	}
	for a := prefix.Addr().Next(); prefix.Contains(a); a = a.Next() {
		if reserved(a) {
			continue
		}
		if _, ok := used[a]; !ok {
			return a, nil
		}
	}
	return netip.Addr{}, fmt.Errorf("%w: no free IP in subnet %q", ErrConflict, subnet.ID)
}

func lastAddr(p netip.Prefix) netip.Addr {
	// IPv4 only; convert to a 32-bit integer to find the last address.
	b := p.Addr().As4()
	v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	hostBits := 32 - p.Bits()
	var mask uint32
	if hostBits == 32 {
		mask = ^uint32(0)
	} else {
		mask = (uint32(1) << hostBits) - 1
	}
	v |= mask
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}

func chooseMAC(st *model.State, subnetID, requested string) (string, error) {
	used := map[string]string{}
	for _, p := range st.Ports {
		if p.SubnetID != subnetID {
			continue
		}
		used[strings.ToLower(p.MAC)] = p.ID
	}
	if requested != "" {
		if !macRE.MatchString(requested) {
			return "", fmt.Errorf("%w: invalid MAC %q", ErrInvalid, requested)
		}
		m := strings.ToLower(requested)
		if p, ok := used[m]; ok {
			return "", fmt.Errorf("%w: MAC %s is already assigned to port %q", ErrConflict, m, p)
		}
		return m, nil
	}
	for {
		id := st.NextTapID
		m := fmt.Sprintf("02:00:00:%02x:%02x:%02x", (id>>16)&0xff, (id>>8)&0xff, id&0xff)
		if _, ok := used[m]; !ok {
			return m, nil
		}
		st.NextTapID++
	}
}

func prefixesOverlap(a, b netip.Prefix) bool {
	return a.Contains(b.Addr()) || b.Contains(a.Addr())
}

func subnetBlackholes(st *model.State, subnet *model.Subnet) []string {
	rtID := subnet.RouteTableID
	if rtID == "" {
		if vpc := st.VPCs[subnet.VPCID]; vpc != nil {
			rtID = vpc.RouteTableID
		}
	}
	rt := st.RouteTables[rtID]
	if rt == nil {
		return nil
	}
	var out []string
	for _, r := range rt.Routes {
		if r.Target == "blackhole" {
			out = append(out, r.Destination)
		}
	}
	sort.Strings(out)
	return out
}

func BuildRouterDesired(st *model.State) (*model.RouterDesired, error) {
	ids := make([]string, 0, len(st.Gateways))
	for id := range st.Gateways {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := &model.RouterDesired{
		Revision:    st.Revision,
		Gateways:    make([]model.RouterGatewayDesired, 0, len(ids)),
		FloatingIPs: make([]model.RouterFloatingIPDesired, 0, len(st.FloatingIPs)),
	}
	for _, id := range ids {
		gw := st.Gateways[id]
		vpc := st.VPCs[gw.VPCID]
		sn := st.Subnets[gw.TransitSubnetID]
		if vpc == nil || sn == nil {
			continue
		}
		prefix, _ := netip.ParsePrefix(sn.CIDR)
		out.Gateways = append(out.Gateways, model.RouterGatewayDesired{
			ID:              gw.ID,
			VPCID:           gw.VPCID,
			VPCCIDR:         vpc.CIDR,
			TransitCIDR:     sn.CIDR,
			RouterIP:        gw.RouterIP,
			FabricGatewayIP: gatewayFor(prefix).String(),
		})
	}
	fids := make([]string, 0, len(st.FloatingIPs))
	for id := range st.FloatingIPs {
		fids = append(fids, id)
	}
	sort.Strings(fids)
	for _, id := range fids {
		fip := st.FloatingIPs[id]
		p := st.Ports[fip.PortID]
		if p == nil {
			continue
		}
		out.FloatingIPs = append(out.FloatingIPs, model.RouterFloatingIPDesired{
			ID: fip.ID, ExternalIP: fip.ExternalIP, InternalIP: p.IP, PortID: p.ID,
		})
	}
	return out, nil
}

func BuildNodeDesired(st *model.State, nodeName string) (*model.NodeDesired, error) {
	node, ok := st.Nodes[nodeName]
	if !ok {
		return nil, fmt.Errorf("%w: node %q", ErrNotFound, nodeName)
	}
	peers := make([]string, 0, len(st.Nodes)-1)
	for _, n := range st.Nodes {
		if n.Name != nodeName {
			peers = append(peers, n.UnderlayIP)
		}
	}
	sort.Strings(peers)

	// Which nodes have ports in each subnet/VPC, and which VPCs have local ports?
	// Every node that has any port in a VPC gets a BVI for every active subnet in
	// that VPC, so all nodes in the VPC participate in each subnet's L2 VXLAN.
	nodesBySubnet := map[string]map[string]bool{}
	nodesByVPC := map[string]map[string]bool{}
	localVPCs := map[string]bool{}
	for _, p := range st.Ports {
		if nodesBySubnet[p.SubnetID] == nil {
			nodesBySubnet[p.SubnetID] = map[string]bool{}
		}
		nodesBySubnet[p.SubnetID][p.Binding.Node] = true
		if nodesByVPC[p.VPCID] == nil {
			nodesByVPC[p.VPCID] = map[string]bool{}
		}
		nodesByVPC[p.VPCID][p.Binding.Node] = true
		if p.Binding.Node == nodeName {
			localVPCs[p.VPCID] = true
		}
	}

	neededVPCs := map[string]bool{}
	for v := range localVPCs {
		neededVPCs[v] = true
	}
	for _, p := range st.Peerings {
		if p.Status != "active" {
			continue
		}
		if localVPCs[p.RequesterVPCID] {
			neededVPCs[p.AccepterVPCID] = true
		}
		if localVPCs[p.AccepterVPCID] {
			neededVPCs[p.RequesterVPCID] = true
		}
	}
	neededNodes := map[string]bool{}
	for v := range neededVPCs {
		for n := range nodesByVPC[v] {
			neededNodes[n] = true
		}
	}

	staticByVPC := map[string]map[string]model.StaticRouteDesired{}
	for _, p := range st.Ports {
		if p.Binding.Node != nodeName || p.Binding.Type != "kvm" || p.Binding.HostIP == "" || len(p.Binding.VPPRoutes) == 0 {
			continue
		}
		hostPrefix, err := parsePrefix(p.Binding.HostIP)
		if err != nil {
			continue
		}
		nextHop := hostPrefix.Addr().String()
		if staticByVPC[p.VPCID] == nil {
			staticByVPC[p.VPCID] = map[string]model.StaticRouteDesired{}
		}
		for _, dst := range p.Binding.VPPRoutes {
			prefix, err := parsePrefix(dst)
			if err != nil {
				continue
			}
			key := prefix.String() + "|" + nextHop
			staticByVPC[p.VPCID][key] = model.StaticRouteDesired{Destination: prefix.String(), NextHop: nextHop}
		}
	}

	vpcs := make([]model.VPCDesired, 0, len(neededVPCs))
	for _, v := range st.VPCs {
		if !neededVPCs[v.ID] {
			continue
		}
		vd := model.VPCDesired{ID: v.ID, VRFID: v.VRFID}
		for _, gw := range st.Gateways {
			if gw.VPCID == v.ID {
				vd.DefaultGateway = gw.RouterIP
				if sn := st.Subnets[gw.TransitSubnetID]; sn != nil {
					vd.DefaultGatewayInterface = fmt.Sprintf("loop%d", sn.VNI)
				}
				break
			}
		}
		// Explicit peering routes come from the VPC main route table.
		if rt := st.RouteTables[v.RouteTableID]; rt != nil {
			for _, r := range rt.Routes {
				if !strings.HasPrefix(r.Target, "peering:") {
					continue
				}
				pid := strings.TrimPrefix(r.Target, "peering:")
				p := st.Peerings[pid]
				if p == nil || p.Status != "active" {
					continue
				}
				otherID := peeringOtherVPC(p, v.ID)
				other := st.VPCs[otherID]
				if other == nil || r.Destination != other.CIDR {
					continue
				}
				// Pick the lowest-VNI subnet of the peer VPC as the next-hop BVI.
				var peerSubnet *model.Subnet
				for _, sn := range st.Subnets {
					if sn.VPCID == other.ID && (peerSubnet == nil || sn.VNI < peerSubnet.VNI) {
						peerSubnet = sn
					}
				}
				if peerSubnet == nil {
					continue
				}
				pp, _ := netip.ParsePrefix(peerSubnet.CIDR)
				vd.PeerRoutes = append(vd.PeerRoutes, model.PeerRouteDesired{
					Destination:  other.CIDR,
					NextHop:      gatewayFor(pp).String(),
					NextHopVRFID: other.VRFID,
				})
			}
		}
		sort.Slice(vd.PeerRoutes, func(i, j int) bool { return vd.PeerRoutes[i].Destination < vd.PeerRoutes[j].Destination })
		if routes := staticByVPC[v.ID]; len(routes) > 0 {
			for _, r := range routes {
				vd.StaticRoutes = append(vd.StaticRoutes, r)
			}
			sort.Slice(vd.StaticRoutes, func(i, j int) bool {
				if vd.StaticRoutes[i].Destination != vd.StaticRoutes[j].Destination {
					return vd.StaticRoutes[i].Destination < vd.StaticRoutes[j].Destination
				}
				return vd.StaticRoutes[i].NextHop < vd.StaticRoutes[j].NextHop
			})
		}
		vpcs = append(vpcs, vd)
	}
	sort.Slice(vpcs, func(i, j int) bool { return vpcs[i].ID < vpcs[j].ID })

	ports := make([]model.PortDesired, 0)
	for _, p := range st.Ports {
		if p.Binding.Node != nodeName {
			continue
		}
		subnet, ok := st.Subnets[p.SubnetID]
		if !ok {
			continue
		}
		vpc, ok := st.VPCs[p.VPCID]
		if !ok {
			continue
		}
		prefix, _ := netip.ParsePrefix(subnet.CIDR)
		tapName := fmt.Sprintf("fabric%d", p.TapID)
		vhostSocket := ""
		if p.Binding.Type == "netns" {
			tapName = p.Binding.IfName
			if tapName == "" {
				tapName = "eth0"
			}
		} else if p.Binding.Type == "vhost" {
			vhostSocket = fmt.Sprintf("/run/vpp/fabric-vhost-%d.sock", p.TapID)
		}
		enforceSG := len(p.SecurityGroupIDs) > 0
		var ingress, egress []model.SGRule
		if enforceSG {
			sgIDs := append([]string(nil), p.SecurityGroupIDs...)
			sort.Strings(sgIDs)
			for _, sgID := range sgIDs {
				sg := st.SecurityGroups[sgID]
				if sg == nil {
					continue
				}
				ingress = append(ingress, sg.Ingress...)
				egress = append(egress, sg.Egress...)
			}
		}
		ports = append(ports, model.PortDesired{
			ID:          p.ID,
			Name:        p.Name,
			VPCID:       p.VPCID,
			SubnetID:    p.SubnetID,
			VNI:         subnet.VNI,
			IP:          p.IP,
			PrefixLen:   prefix.Bits(),
			MAC:         p.MAC,
			Gateway:     gatewayFor(prefix).String(),
			GatewayMAC:  gatewayMAC(nodeName, subnet.VNI),
			TapID:       p.TapID,
			TapName:     tapName,
			NetNS:       p.Binding.NetNS,
			BindingType: p.Binding.Type,
			Bridge:      p.Binding.Bridge,
			HostIP:      p.Binding.HostIP,
			HostRoutes:  p.Binding.HostRoutes,
			VPPRoutes:   p.Binding.VPPRoutes,
			VhostSocket: vhostSocket,
			MTU:         model.DefaultMTU,
			EnforceSG:   enforceSG,
			Ingress:     ingress,
			Egress:      egress,
			Blackholes:  subnetBlackholes(st, subnet),
		})
		_ = vpc
	}
	sort.Slice(ports, func(i, j int) bool { return ports[i].TapID < ports[j].TapID })

	subnets := make([]model.SubnetDesired, 0)
	for _, s := range st.Subnets {
		if !neededVPCs[s.VPCID] || (len(nodesBySubnet[s.ID]) == 0 && subnetGateway(st, s.ID) == nil) {
			continue
		}
		vpc := st.VPCs[s.VPCID]
		if vpc == nil {
			continue
		}
		prefix, _ := netip.ParsePrefix(s.CIDR)
		var subnetPeers []string
		for _, n := range st.Nodes {
			if n.Name == nodeName {
				continue
			}
			if neededNodes[n.Name] {
				subnetPeers = append(subnetPeers, n.UnderlayIP)
			}
		}
		sort.Strings(subnetPeers)
		subnets = append(subnets, model.SubnetDesired{
			ID:         s.ID,
			VPCID:      s.VPCID,
			VRFID:      vpc.VRFID,
			VNI:        s.VNI,
			MTU:        model.DefaultMTU,
			PrefixLen:  prefix.Bits(),
			Gateway:    gatewayFor(prefix).String(),
			GatewayMAC: gatewayMAC(nodeName, s.VNI),
			Blackholes: subnetBlackholes(st, s),
			Peers:      subnetPeers,
		})
	}
	sort.Slice(subnets, func(i, j int) bool { return subnets[i].VNI < subnets[j].VNI })

	var evpn *model.EVPNDesired
	if st.EVPN != nil {
		evpn = &model.EVPNDesired{
			Enabled:   true,
			ASN:       st.EVPN.ASN,
			LocalVTEP: node.UnderlayIP,
			RouterID:  node.ManagementIP,
			UpdateSrc: node.ManagementIP,
		}
		if evpn.RouterID == "" {
			evpn.RouterID = node.UnderlayIP
		}
		nodeNames := make([]string, 0, len(st.Nodes))
		for name := range st.Nodes {
			nodeNames = append(nodeNames, name)
		}
		sort.Strings(nodeNames)
		if len(nodeNames) > 0 {
			evpn.HubVTEP = st.Nodes[nodeNames[0]].UnderlayIP
		}
		for _, n := range st.Nodes {
			if n.Name == nodeName || n.ManagementIP == "" {
				continue
			}
			evpn.Peers = append(evpn.Peers, model.EVPNPeer{Address: n.ManagementIP, ASN: st.EVPN.ASN})
		}
		sort.Slice(evpn.Peers, func(i, j int) bool { return evpn.Peers[i].Address < evpn.Peers[j].Address })
		for _, s := range subnets {
			evpn.VNIs = append(evpn.VNIs, s.VNI)
		}
	}

	return &model.NodeDesired{
		Revision: st.Revision,
		Node:     nodeName,
		Underlay: model.UnderlayDesired{
			Address:   fmt.Sprintf("%s/%d", node.UnderlayIP, node.PrefixLen),
			PrefixLen: node.PrefixLen,
			Peers:     peers,
		},
		EVPN:    evpn,
		VPCs:    vpcs,
		Subnets: subnets,
		Ports:   ports,
	}, nil
}
