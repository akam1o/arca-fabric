package controller

import (
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/akam1o/arca-fabric/internal/model"
)

type LoadBalancerRequest struct {
	ID               string               `json:"id"`
	Name             string               `json:"name,omitempty"`
	VPCID            string               `json:"vpc_id"`
	SubnetID         string               `json:"subnet_id"`
	VIP              string               `json:"vip,omitempty"`
	EncapType        string               `json:"encap_type,omitempty"`
	DSCP             int                  `json:"dscp,omitempty"`
	ClusterRef       string               `json:"cluster_ref,omitempty"`
	Namespace        string               `json:"namespace,omitempty"`
	Listeners        []model.LBListener   `json:"listeners"`
	Backends         []model.LBBackend    `json:"backends,omitempty"`
	SecurityGroupIDs []string             `json:"security_group_ids,omitempty"`
	HealthCheck      *model.LBHealthCheck `json:"health_check,omitempty"`
}

func normalizeLBHealthCheck(hc *model.LBHealthCheck) (*model.LBHealthCheck, error) {
	if hc == nil {
		return nil, nil
	}
	out := *hc
	out.Type = strings.ToLower(strings.TrimSpace(out.Type))
	if out.IntervalSeconds == 0 {
		out.IntervalSeconds = 5
	}
	if out.TimeoutSeconds == 0 {
		out.TimeoutSeconds = 3
	}
	if out.RiseCount == 0 {
		out.RiseCount = 3
	}
	if out.FallCount == 0 {
		out.FallCount = 2
	}
	if out.IntervalSeconds < 1 || out.TimeoutSeconds < 1 || out.TimeoutSeconds >= out.IntervalSeconds {
		return nil, fmt.Errorf("%w: health check timeout_seconds must be >=1 and less than interval_seconds", ErrInvalid)
	}
	if out.RiseCount < 1 || out.FallCount < 1 {
		return nil, fmt.Errorf("%w: health check rise_count and fall_count must be >=1", ErrInvalid)
	}
	switch out.Type {
	case "http", "https":
		if out.HTTPPort < 1 || out.HTTPPort > 65535 {
			return nil, fmt.Errorf("%w: health check http_port must be 1..65535", ErrInvalid)
		}
		if out.HTTPPath == "" {
			out.HTTPPath = "/"
		}
		if !strings.HasPrefix(out.HTTPPath, "/") || strings.HasPrefix(out.HTTPPath, "//") {
			return nil, fmt.Errorf("%w: health check http_path must start with a single slash", ErrInvalid)
		}
		out.HTTPMethod = strings.ToUpper(strings.TrimSpace(out.HTTPMethod))
		if out.HTTPMethod == "" {
			out.HTTPMethod = "GET"
		}
		switch out.HTTPMethod {
		case "GET", "HEAD", "POST":
		default:
			return nil, fmt.Errorf("%w: health check http_method must be GET, HEAD, or POST", ErrInvalid)
		}
		out.TCPPort = 0
	case "tcp", "tls-hello":
		if out.TCPPort < 1 || out.TCPPort > 65535 {
			return nil, fmt.Errorf("%w: health check tcp_port must be 1..65535", ErrInvalid)
		}
		out.HTTPPort, out.HTTPPath, out.HTTPMethod = 0, "", ""
	case "ping":
		out.HTTPPort, out.HTTPPath, out.HTTPMethod, out.TCPPort = 0, "", "", 0
	default:
		return nil, fmt.Errorf("%w: health check type must be http, https, tcp, tls-hello, or ping", ErrInvalid)
	}
	return &out, nil
}

func normalizeLoadBalancer(st *model.State, req LoadBalancerRequest, existing *model.LoadBalancer) (*model.LoadBalancer, error) {
	id := req.ID
	if existing != nil {
		id = existing.ID
	}
	if err := validateName("load balancer", id); err != nil {
		return nil, err
	}
	if existing == nil {
		if _, ok := st.LoadBalancers[id]; ok {
			return nil, fmt.Errorf("%w: load balancer %q already exists", ErrConflict, id)
		}
	}
	vpcID := req.VPCID
	subnetID := req.SubnetID
	if existing != nil {
		if vpcID != "" && vpcID != existing.VPCID {
			return nil, fmt.Errorf("%w: load balancer vpc_id is immutable", ErrInvalid)
		}
		if subnetID != "" && subnetID != existing.SubnetID {
			return nil, fmt.Errorf("%w: load balancer subnet_id is immutable", ErrInvalid)
		}
		vpcID, subnetID = existing.VPCID, existing.SubnetID
	}
	vpc, ok := st.VPCs[vpcID]
	if !ok {
		return nil, fmt.Errorf("%w: vpc %q", ErrNotFound, vpcID)
	}
	subnet, ok := st.Subnets[subnetID]
	if !ok {
		return nil, fmt.Errorf("%w: subnet %q", ErrNotFound, subnetID)
	}
	if subnet.VPCID != vpcID {
		return nil, fmt.Errorf("%w: subnet %q is not in vpc %q", ErrInvalid, subnetID, vpcID)
	}
	encap := strings.ToUpper(strings.TrimSpace(req.EncapType))
	if encap == "" {
		encap = "L3DSR"
	}
	switch encap {
	case "GRE4", "L3DSR", "NAT4":
	case "GRE6", "NAT6":
		return nil, fmt.Errorf("%w: %s encapsulation requires IPv6 and is not supported", ErrInvalid, encap)
	default:
		return nil, fmt.Errorf("%w: encap_type must be GRE4, L3DSR, or NAT4", ErrInvalid)
	}
	if req.DSCP < 0 || req.DSCP > 63 {
		return nil, fmt.Errorf("%w: dscp must be 0..63", ErrInvalid)
	}
	if encap == "L3DSR" && req.DSCP == 0 {
		// default DSCP is supplied by arca-lb; 0 means unset.
	}
	clusterRef := strings.ToLower(strings.TrimSpace(req.ClusterRef))
	if clusterRef == "" {
		clusterRef = "default"
	}
	if !dnsLabelRE.MatchString(clusterRef) {
		return nil, fmt.Errorf("%w: invalid cluster_ref %q", ErrInvalid, req.ClusterRef)
	}
	namespace := strings.ToLower(strings.TrimSpace(req.Namespace))
	if namespace == "" {
		namespace = "default"
	}
	if !dnsLabelRE.MatchString(namespace) {
		return nil, fmt.Errorf("%w: invalid namespace %q", ErrInvalid, req.Namespace)
	}
	if len(req.Listeners) == 0 {
		return nil, fmt.Errorf("%w: at least one listener is required", ErrInvalid)
	}
	listeners := make([]model.LBListener, 0, len(req.Listeners))
	seenListener := map[string]bool{}
	for _, l := range req.Listeners {
		if l.Port < 1 || l.Port > 65535 {
			return nil, fmt.Errorf("%w: listener port must be 1..65535", ErrInvalid)
		}
		proto := strings.ToUpper(strings.TrimSpace(l.Protocol))
		if proto != "TCP" && proto != "UDP" {
			return nil, fmt.Errorf("%w: listener protocol must be TCP or UDP", ErrInvalid)
		}
		key := fmt.Sprintf("%s/%d", proto, l.Port)
		if seenListener[key] {
			return nil, fmt.Errorf("%w: duplicate listener %s", ErrConflict, key)
		}
		seenListener[key] = true
		listeners = append(listeners, model.LBListener{Port: l.Port, Protocol: proto})
	}
	sort.Slice(listeners, func(i, j int) bool {
		if listeners[i].Port != listeners[j].Port {
			return listeners[i].Port < listeners[j].Port
		}
		return listeners[i].Protocol < listeners[j].Protocol
	})
	backends := make([]model.LBBackend, 0, len(req.Backends))
	seenBackend := map[string]bool{}
	for _, b := range req.Backends {
		if b.PortID == "" {
			return nil, fmt.Errorf("%w: backend port_id is required", ErrInvalid)
		}
		port, ok := st.Ports[b.PortID]
		if !ok {
			return nil, fmt.Errorf("%w: backend port %q", ErrNotFound, b.PortID)
		}
		if port.VPCID != vpcID {
			return nil, fmt.Errorf("%w: backend port %q belongs to vpc %q, not %q", ErrInvalid, b.PortID, port.VPCID, vpcID)
		}
		if seenBackend[b.PortID] {
			return nil, fmt.Errorf("%w: duplicate backend port %q", ErrConflict, b.PortID)
		}
		seenBackend[b.PortID] = true
		weight := b.Weight
		if weight == 0 {
			weight = 1
		}
		if weight < 1 || weight > 100 {
			return nil, fmt.Errorf("%w: backend weight must be 1..100", ErrInvalid)
		}
		backends = append(backends, model.LBBackend{PortID: b.PortID, Weight: weight})
	}
	sort.Slice(backends, func(i, j int) bool { return backends[i].PortID < backends[j].PortID })
	sgIDs := make([]string, 0, len(req.SecurityGroupIDs))
	seenSG := map[string]bool{}
	for _, sgID := range req.SecurityGroupIDs {
		sg, ok := st.SecurityGroups[sgID]
		if !ok {
			return nil, fmt.Errorf("%w: security group %q", ErrNotFound, sgID)
		}
		if sg.VPCID != vpcID {
			return nil, fmt.Errorf("%w: security group %q belongs to vpc %q, not %q", ErrInvalid, sgID, sg.VPCID, vpcID)
		}
		if !seenSG[sgID] {
			seenSG[sgID] = true
			sgIDs = append(sgIDs, sgID)
		}
	}
	sort.Strings(sgIDs)
	hc, err := normalizeLBHealthCheck(req.HealthCheck)
	if err != nil {
		return nil, err
	}
	name := req.Name
	if name == "" {
		name = id
	}
	if existing != nil {
		if name == id && existing.Name != "" {
			name = existing.Name
		}
	}
	lb := &model.LoadBalancer{
		ID: id, Name: name, TenantID: vpc.TenantID, VPCID: vpcID, SubnetID: subnetID,
		EncapType: encap, DSCP: req.DSCP, ClusterRef: clusterRef, Namespace: namespace,
		Listeners: listeners, Backends: backends, SecurityGroupIDs: sgIDs, HealthCheck: hc,
		CreatedAt: time.Now().UTC(),
	}
	if existing != nil {
		lb.VIP = existing.VIP
		lb.CreatedAt = existing.CreatedAt
		if req.VIP != "" && req.VIP != existing.VIP {
			return nil, fmt.Errorf("%w: load balancer vip is immutable", ErrInvalid)
		}
		return lb, nil
	}
	prefix, _ := netip.ParsePrefix(subnet.CIDR)
	vip, err := chooseIP(st, subnet, prefix, req.VIP)
	if err != nil {
		return nil, err
	}
	lb.VIP = vip.String()
	return lb, nil
}

func CreateLoadBalancer(st *model.State, req LoadBalancerRequest) (*model.LoadBalancer, error) {
	lb, err := normalizeLoadBalancer(st, req, nil)
	if err != nil {
		return nil, err
	}
	st.LoadBalancers[lb.ID] = lb
	return lb, nil
}

func UpdateLoadBalancer(st *model.State, id string, req LoadBalancerRequest) (*model.LoadBalancer, error) {
	existing, ok := st.LoadBalancers[id]
	if !ok {
		return nil, fmt.Errorf("%w: load balancer %q", ErrNotFound, id)
	}
	req.ID = id
	lb, err := normalizeLoadBalancer(st, req, existing)
	if err != nil {
		return nil, err
	}
	st.LoadBalancers[id] = lb
	return lb, nil
}

func DeleteLoadBalancer(st *model.State, id string) error {
	if _, ok := st.LoadBalancers[id]; !ok {
		return fmt.Errorf("%w: load balancer %q", ErrNotFound, id)
	}
	delete(st.LoadBalancers, id)
	return nil
}
