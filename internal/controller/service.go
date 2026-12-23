package controller

import (
	"errors"
	"fmt"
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

func CreateNode(st *model.State, name, underlayIP string, prefixLen int) (*model.Node, error) {
	if err := validateName("node", name); err != nil {
		return nil, err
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
		Name:       name,
		UnderlayIP: ip.String(),
		PrefixLen:  prefixLen,
		CreatedAt:  time.Now().UTC(),
	}
	st.Nodes[name] = n
	return n, nil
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
	if err := validateName("vpc", id); err != nil {
		return nil, err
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
	if name == "" {
		name = id
	}
	v := &model.VPC{ID: id, TenantID: tenantID, Name: name, CIDR: p.String(), CreatedAt: time.Now().UTC()}
	st.VPCs[id] = v
	return v, nil
}

func CreateSubnet(st *model.State, id, vpcID, name, cidr string) (*model.Subnet, error) {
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
	if name == "" {
		name = id
	}
	vni := st.NextVNI
	st.NextVNI++
	s := &model.Subnet{
		ID:        id,
		VPCID:     vpcID,
		Name:      name,
		CIDR:      p.String(),
		VNI:       vni,
		CreatedAt: time.Now().UTC(),
	}
	st.Subnets[id] = s
	return s, nil
}

type PortRequest struct {
	ID      string        `json:"id"`
	Name    string        `json:"name,omitempty"`
	Subnet  string        `json:"subnet_id"`
	IP      string        `json:"ip,omitempty"`
	MAC     string        `json:"mac,omitempty"`
	Binding model.Binding `json:"binding"`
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
		if req.Binding.NetNS == "" {
			req.Binding.NetNS = ""
		} else if !strings.HasPrefix(req.Binding.NetNS, "fabric-") || len(req.Binding.NetNS) > 63 {
			return nil, fmt.Errorf("%w: netns must start with fabric- and be at most 63 characters", ErrInvalid)
		}
	case "kvm":
		if req.Binding.NetNS != "" {
			return nil, fmt.Errorf("%w: netns is only valid for binding type netns", ErrInvalid)
		}
	default:
		return nil, fmt.Errorf("%w: binding type must be netns or kvm", ErrInvalid)
	}

	subnetPrefix, _ := netip.ParsePrefix(subnet.CIDR)
	ip, err := chooseIP(st, subnet, subnetPrefix, req.IP)
	if err != nil {
		return nil, err
	}
	mac, err := chooseMAC(st, subnet.ID, req.MAC)
	if err != nil {
		return nil, err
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
		ID:        req.ID,
		Name:      req.Name,
		TenantID:  vpc.TenantID,
		VPCID:     vpc.ID,
		SubnetID:  subnet.ID,
		IP:        ip.String(),
		MAC:       mac,
		TapID:     tapID,
		Binding:   req.Binding,
		CreatedAt: time.Now().UTC(),
	}
	st.Ports[p.ID] = p
	return p, nil
}

func DeletePort(st *model.State, id string) error {
	if _, ok := st.Ports[id]; !ok {
		return fmt.Errorf("%w: port %q", ErrNotFound, id)
	}
	delete(st.Ports, id)
	return nil
}

func DeleteSubnet(st *model.State, id string) error {
	s, ok := st.Subnets[id]
	if !ok {
		return fmt.Errorf("%w: subnet %q", ErrNotFound, id)
	}
	for _, p := range st.Ports {
		if p.SubnetID == id {
			return fmt.Errorf("%w: subnet %q still has port %q", ErrConflict, id, p.ID)
		}
	}
	_ = s
	delete(st.Subnets, id)
	return nil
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
	delete(st.VPCs, id)
	return nil
}

func chooseIP(st *model.State, subnet *model.Subnet, prefix netip.Prefix, requested string) (netip.Addr, error) {
	used := map[netip.Addr]string{}
	for _, p := range st.Ports {
		if p.SubnetID != subnet.ID {
			continue
		}
		a, _ := netip.ParseAddr(p.IP)
		used[a] = p.ID
	}
	reserved := func(a netip.Addr) bool {
		return a == prefix.Addr() || a == lastAddr(prefix) || a == prefix.Addr().Next()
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
		if p, ok := used[a]; ok {
			return netip.Addr{}, fmt.Errorf("%w: IP %s is already assigned to port %q", ErrConflict, a, p)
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
		// This helper is called before NextTapID is incremented. Generate from a
		// temporary candidate; collisions are practically impossible but checked.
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

	// Which nodes have ports in each subnet?
	nodesBySubnet := map[string]map[string]bool{}
	for _, p := range st.Ports {
		if nodesBySubnet[p.SubnetID] == nil {
			nodesBySubnet[p.SubnetID] = map[string]bool{}
		}
		nodesBySubnet[p.SubnetID][p.Binding.Node] = true
	}

	ports := make([]model.PortDesired, 0)
	localSubnets := map[string]bool{}
	for _, p := range st.Ports {
		if p.Binding.Node != nodeName {
			continue
		}
		subnet, ok := st.Subnets[p.SubnetID]
		if !ok {
			continue
		}
		prefix, _ := netip.ParsePrefix(subnet.CIDR)
		tapName := fmt.Sprintf("fabric%d", p.TapID)
		if p.Binding.Type == "netns" {
			tapName = "eth0"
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
			TapID:       p.TapID,
			TapName:     tapName,
			NetNS:       p.Binding.NetNS,
			BindingType: p.Binding.Type,
			MTU:         model.DefaultMTU,
		})
		localSubnets[p.SubnetID] = true
	}
	sort.Slice(ports, func(i, j int) bool { return ports[i].TapID < ports[j].TapID })

	subnets := make([]model.SubnetDesired, 0, len(localSubnets))
	for _, s := range st.Subnets {
		if !localSubnets[s.ID] {
			continue
		}
		var subnetPeers []string
		for _, n := range st.Nodes {
			if n.Name == nodeName {
				continue
			}
			if nodesBySubnet[s.ID][n.Name] {
				subnetPeers = append(subnetPeers, n.UnderlayIP)
			}
		}
		sort.Strings(subnetPeers)
		subnets = append(subnets, model.SubnetDesired{
			ID:    s.ID,
			VPCID: s.VPCID,
			VNI:   s.VNI,
			MTU:   model.DefaultMTU,
			Peers: subnetPeers,
		})
	}
	sort.Slice(subnets, func(i, j int) bool { return subnets[i].VNI < subnets[j].VNI })

	return &model.NodeDesired{
		Revision: st.Revision,
		Node:     nodeName,
		Underlay: model.UnderlayDesired{
			Address:   fmt.Sprintf("%s/%d", node.UnderlayIP, node.PrefixLen),
			PrefixLen: node.PrefixLen,
			Peers:     peers,
		},
		Subnets: subnets,
		Ports:   ports,
	}, nil
}
