package model

import "time"

const (
	// DefaultMTU is the tenant-facing MTU for an IPv4 VXLAN underlay with a
	// 1500-byte MTU: 1500 - 20 (outer IPv4) - 8 (outer UDP) - 8 (VXLAN) - 14 (inner Ethernet).
	DefaultMTU = 1450

	// Reserved ranges owned by arca-fabric in VPP.
	FirstVNI   = 10000
	FirstVRF   = 1000
	FirstTapID = 1000
)

type State struct {
	SchemaVersion  int                       `json:"schema_version"`
	Revision       int64                     `json:"revision"`
	NextVNI        int                       `json:"next_vni"`
	NextVRF        int                       `json:"next_vrf"`
	NextTapID      int                       `json:"next_tap_id"`
	Nodes          map[string]*Node          `json:"nodes"`
	Tenants        map[string]*Tenant        `json:"tenants"`
	Credentials    map[string]*Credential    `json:"credentials,omitempty"`
	VPCs           map[string]*VPC           `json:"vpcs"`
	Subnets        map[string]*Subnet        `json:"subnets"`
	Ports          map[string]*Port          `json:"ports"`
	SecurityGroups map[string]*SecurityGroup `json:"security_groups"`
	RouteTables    map[string]*RouteTable    `json:"route_tables"`
	Gateways       map[string]*Gateway       `json:"gateways"`
	Peerings       map[string]*Peering       `json:"peerings"`
	FloatingIPs    map[string]*FloatingIP    `json:"floating_ips"`
	LoadBalancers  map[string]*LoadBalancer  `json:"load_balancers,omitempty"`
	EVPN           *EVPNConfig               `json:"evpn,omitempty"`
	DNS            *DNSState                 `json:"dns,omitempty"`
	LB             *LBState                  `json:"lb,omitempty"`
}

// LoadBalancer is a VPC-internal L4 VIP with listeners and Fabric-port backends.
type LoadBalancer struct {
	ID               string         `json:"id"`
	Name             string         `json:"name"`
	TenantID         string         `json:"tenant_id"`
	VPCID            string         `json:"vpc_id"`
	SubnetID         string         `json:"subnet_id"`
	VIP              string         `json:"vip"`
	EncapType        string         `json:"encap_type,omitempty"`
	DSCP             int            `json:"dscp,omitempty"`
	ClusterRef       string         `json:"cluster_ref,omitempty"`
	Namespace        string         `json:"namespace,omitempty"`
	Listeners        []LBListener   `json:"listeners"`
	Backends         []LBBackend    `json:"backends,omitempty"`
	SecurityGroupIDs []string       `json:"security_group_ids,omitempty"`
	HealthCheck      *LBHealthCheck `json:"health_check,omitempty"`
	CreatedAt        time.Time      `json:"created_at"`
}

type LBListener struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
}

type LBBackend struct {
	PortID string `json:"port_id"`
	Weight int    `json:"weight,omitempty"`
}

type LBHealthCheck struct {
	Type            string `json:"type"`
	IntervalSeconds int    `json:"interval_seconds,omitempty"`
	TimeoutSeconds  int    `json:"timeout_seconds,omitempty"`
	RiseCount       int    `json:"rise_count,omitempty"`
	FallCount       int    `json:"fall_count,omitempty"`
	HTTPPort        int    `json:"http_port,omitempty"`
	HTTPPath        string `json:"http_path,omitempty"`
	HTTPMethod      string `json:"http_method,omitempty"`
	TCPPort         int    `json:"tcp_port,omitempty"`
}

type LBState struct {
	VirtualIPs map[string]*LBVirtualIPState `json:"virtual_ips,omitempty"`
	LastSyncAt time.Time                    `json:"last_sync_at,omitempty"`
	LastError  string                       `json:"last_error,omitempty"`
}

type LBVirtualIPState struct {
	Key             string    `json:"key"`
	LoadBalancerID  string    `json:"load_balancer_id,omitempty"`
	Namespace       string    `json:"namespace"`
	Name            string    `json:"name"`
	Address         string    `json:"address,omitempty"`
	Port            int       `json:"port,omitempty"`
	Protocol        string    `json:"protocol,omitempty"`
	Backends        []string  `json:"backends,omitempty"`
	Status          string    `json:"status"`
	Message         string    `json:"message,omitempty"`
	ResourceVersion string    `json:"resource_version,omitempty"`
	Ready           bool      `json:"ready"`
	HealthyBackends int       `json:"healthy_backends"`
	TotalBackends   int       `json:"total_backends"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// DNSState is the controller-side outbox and status for arca-dns integration.
type DNSState struct {
	Records    map[string]*DNSRecordState `json:"records,omitempty"`
	Zones      map[string]*DNSZoneState   `json:"zones,omitempty"`
	LastSyncAt time.Time                  `json:"last_sync_at,omitempty"`
	LastError  string                     `json:"last_error,omitempty"`
}

type DNSRecordState struct {
	Key       string    `json:"key"`
	Provider  string    `json:"provider,omitempty"`
	Zone      string    `json:"zone"`
	Name      string    `json:"name"`
	Type      string    `json:"type"`
	TTL       uint32    `json:"ttl"`
	Value     string    `json:"value"`
	PortID    string    `json:"port_id,omitempty"`
	VPCID     string    `json:"vpc_id,omitempty"`
	Status    string    `json:"status"`
	Message   string    `json:"message,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

type DNSZoneState struct {
	Zone       string    `json:"zone"`
	Provider   string    `json:"provider,omitempty"`
	VPCID      string    `json:"vpc_id,omitempty"`
	Created    bool      `json:"created,omitempty"`
	Status     string    `json:"status"`
	Message    string    `json:"message,omitempty"`
	LastSyncAt time.Time `json:"last_sync_at,omitempty"`
}

type FloatingIP struct {
	ID         string    `json:"id"`
	ExternalIP string    `json:"external_ip"`
	PortID     string    `json:"port_id"`
	CreatedAt  time.Time `json:"created_at"`
}

type EVPNConfig struct {
	ASN int `json:"asn"`
}

func NewState() *State {
	return &State{
		SchemaVersion:  1,
		Revision:       1,
		NextVNI:        FirstVNI,
		NextVRF:        FirstVRF,
		NextTapID:      FirstTapID,
		Nodes:          map[string]*Node{},
		Tenants:        map[string]*Tenant{},
		Credentials:    map[string]*Credential{},
		VPCs:           map[string]*VPC{},
		Subnets:        map[string]*Subnet{},
		Ports:          map[string]*Port{},
		SecurityGroups: map[string]*SecurityGroup{},
		RouteTables:    map[string]*RouteTable{},
		Gateways:       map[string]*Gateway{},
		Peerings:       map[string]*Peering{},
		FloatingIPs:    map[string]*FloatingIP{},
		LoadBalancers:  map[string]*LoadBalancer{},
	}
}

type Node struct {
	Name            string    `json:"name"`
	Hostname        string    `json:"hostname,omitempty"`
	UnderlayIP      string    `json:"underlay_ip"`
	ManagementIP    string    `json:"management_ip,omitempty"`
	PrefixLen       int       `json:"prefix_len"`
	AppliedRevision int64     `json:"applied_revision,omitempty"`
	LastSeen        time.Time `json:"last_seen,omitempty"`
	Message         string    `json:"message,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

type Tenant struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// Credential is an API credential stored in controller state. The plaintext
// token is returned only when the credential is created or rotated; only its
// SHA-256 hash is persisted.
type Credential struct {
	ID          string    `json:"id"`
	Name        string    `json:"name,omitempty"`
	Role        string    `json:"role"`
	TenantID    string    `json:"tenant_id,omitempty"`
	Node        string    `json:"node,omitempty"`
	TokenHash   string    `json:"token_hash"`
	TokenPrefix string    `json:"token_prefix,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

type VPC struct {
	ID             string    `json:"id"`
	TenantID       string    `json:"tenant_id"`
	Name           string    `json:"name"`
	CIDR           string    `json:"cidr"`
	VRFID          int       `json:"vrf_id"`
	RouteTableID   string    `json:"route_table_id"`
	DNSZone        string    `json:"dns_zone,omitempty"`
	DNSReverseZone string    `json:"dns_reverse_zone,omitempty"`
	DNSProvider    string    `json:"dns_provider,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

type Subnet struct {
	ID           string    `json:"id"`
	VPCID        string    `json:"vpc_id"`
	Name         string    `json:"name"`
	CIDR         string    `json:"cidr"`
	VNI          int       `json:"vni"`
	RouteTableID string    `json:"route_table_id"`
	CreatedAt    time.Time `json:"created_at"`
}

type Binding struct {
	// Type is "netns" for a tenant network namespace (lab endpoint or a CNI
	// pod namespace), "kvm" for a host TAP, or "vhost" for a QEMU vhost-user
	// interface connected to a VPP socket.
	Type       string   `json:"type"`
	Node       string   `json:"node"`
	NetNS      string   `json:"netns,omitempty"`
	IfName     string   `json:"ifname,omitempty"`
	Bridge     string   `json:"bridge,omitempty"`
	HostIP     string   `json:"host_ip,omitempty"`
	HostRoutes []string `json:"host_routes,omitempty"`
	// VPPRoutes are CIDRs installed in the VPC VRF via this kvm host TAP's
	// host_ip (for example a Kubernetes Service CIDR routed to a host service
	// gateway).
	VPPRoutes []string `json:"vpp_routes,omitempty"`
}

type Port struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	TenantID         string    `json:"tenant_id"`
	VPCID            string    `json:"vpc_id"`
	SubnetID         string    `json:"subnet_id"`
	IP               string    `json:"ip"`
	MAC              string    `json:"mac"`
	DNSName          string    `json:"dns_name,omitempty"`
	TapID            int       `json:"tap_id"`
	SecurityGroupIDs []string  `json:"security_group_ids,omitempty"`
	Binding          Binding   `json:"binding"`
	CreatedAt        time.Time `json:"created_at"`
}

type SGRule struct {
	Protocol string `json:"protocol"`
	CIDR     string `json:"cidr"`
	FromPort int    `json:"from_port,omitempty"`
	ToPort   int    `json:"to_port,omitempty"`
}

type SecurityGroup struct {
	ID        string    `json:"id"`
	TenantID  string    `json:"tenant_id"`
	VPCID     string    `json:"vpc_id"`
	Name      string    `json:"name"`
	Ingress   []SGRule  `json:"ingress"`
	Egress    []SGRule  `json:"egress"`
	CreatedAt time.Time `json:"created_at"`
}

type Route struct {
	Destination string `json:"destination"`
	Target      string `json:"target"`
}

type RouteTable struct {
	ID        string    `json:"id"`
	VPCID     string    `json:"vpc_id"`
	Routes    []Route   `json:"routes"`
	CreatedAt time.Time `json:"created_at"`
}

type Peering struct {
	ID             string    `json:"id"`
	RequesterVPCID string    `json:"requester_vpc_id"`
	AccepterVPCID  string    `json:"accepter_vpc_id"`
	Status         string    `json:"status"`
	CreatedAt      time.Time `json:"created_at"`
}

// Gateway attaches a VPC to an external arca-router through a transit subnet.
// RouterIP is the address of the arca-router inside interface on that subnet.
type Gateway struct {
	ID              string    `json:"id"`
	VPCID           string    `json:"vpc_id"`
	TransitSubnetID string    `json:"transit_subnet_id"`
	RouterIP        string    `json:"router_ip"`
	CreatedAt       time.Time `json:"created_at"`
}

type NodeDesired struct {
	Revision int64           `json:"revision"`
	Node     string          `json:"node"`
	Underlay UnderlayDesired `json:"underlay"`
	EVPN     *EVPNDesired    `json:"evpn,omitempty"`
	VPCs     []VPCDesired    `json:"vpcs"`
	Subnets  []SubnetDesired `json:"subnets"`
	Ports    []PortDesired   `json:"ports"`
}

type EVPNDesired struct {
	Enabled   bool       `json:"enabled"`
	ASN       int        `json:"asn"`
	LocalVTEP string     `json:"local_vtep"`
	HubVTEP   string     `json:"hub_vtep"`
	RouterID  string     `json:"router_id"`
	UpdateSrc string     `json:"update_source"`
	Peers     []EVPNPeer `json:"peers"`
	VNIs      []int      `json:"vnis"`
}

type EVPNPeer struct {
	Address string `json:"address"`
	ASN     int    `json:"asn"`
}

type UnderlayDesired struct {
	Interface string   `json:"interface"`
	Address   string   `json:"address"`
	PrefixLen int      `json:"prefix_len"`
	Peers     []string `json:"peers"`
}

type VPCDesired struct {
	ID                      string               `json:"id"`
	VRFID                   int                  `json:"vrf_id"`
	DefaultGateway          string               `json:"default_gateway,omitempty"`
	DefaultGatewayInterface string               `json:"default_gateway_interface,omitempty"`
	PeerRoutes              []PeerRouteDesired   `json:"peer_routes,omitempty"`
	StaticRoutes            []StaticRouteDesired `json:"static_routes,omitempty"`
}

type PeerRouteDesired struct {
	Destination  string `json:"destination"`
	NextHop      string `json:"next_hop"`
	NextHopVRFID int    `json:"next_hop_vrf_id"`
}

type StaticRouteDesired struct {
	Destination string `json:"destination"`
	NextHop     string `json:"next_hop"`
}

type SubnetDesired struct {
	ID         string   `json:"id"`
	VPCID      string   `json:"vpc_id"`
	VRFID      int      `json:"vrf_id"`
	VNI        int      `json:"vni"`
	MTU        int      `json:"mtu"`
	PrefixLen  int      `json:"prefix_len"`
	Gateway    string   `json:"gateway"`
	GatewayMAC string   `json:"gateway_mac"`
	Blackholes []string `json:"blackholes,omitempty"`
	Peers      []string `json:"peers"`
}

type PortDesired struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	VPCID       string   `json:"vpc_id"`
	SubnetID    string   `json:"subnet_id"`
	VNI         int      `json:"vni"`
	IP          string   `json:"ip"`
	PrefixLen   int      `json:"prefix_len"`
	MAC         string   `json:"mac"`
	Gateway     string   `json:"gateway"`
	GatewayMAC  string   `json:"gateway_mac"`
	TapID       int      `json:"tap_id"`
	TapName     string   `json:"tap_name"`
	NetNS       string   `json:"netns,omitempty"`
	BindingType string   `json:"binding_type"`
	Bridge      string   `json:"bridge,omitempty"`
	HostIP      string   `json:"host_ip,omitempty"`
	HostRoutes  []string `json:"host_routes,omitempty"`
	VPPRoutes   []string `json:"vpp_routes,omitempty"`
	VhostSocket string   `json:"vhost_socket,omitempty"`
	MTU         int      `json:"mtu"`
	EnforceSG   bool     `json:"enforce_sg"`
	Ingress     []SGRule `json:"ingress,omitempty"`
	Egress      []SGRule `json:"egress,omitempty"`
	Blackholes  []string `json:"blackholes,omitempty"`
}

type NodeStatus struct {
	AppliedRevision int64  `json:"applied_revision"`
	Message         string `json:"message,omitempty"`
}

type RouterDesired struct {
	Revision    int64                     `json:"revision"`
	Gateways    []RouterGatewayDesired    `json:"gateways"`
	FloatingIPs []RouterFloatingIPDesired `json:"floating_ips"`
}

type RouterFloatingIPDesired struct {
	ID         string `json:"id"`
	ExternalIP string `json:"external_ip"`
	InternalIP string `json:"internal_ip"`
	PortID     string `json:"port_id"`
}

type RouterGatewayDesired struct {
	ID              string `json:"id"`
	VPCID           string `json:"vpc_id"`
	VPCCIDR         string `json:"vpc_cidr"`
	TransitCIDR     string `json:"transit_cidr"`
	RouterIP        string `json:"router_ip"`
	FabricGatewayIP string `json:"fabric_gateway_ip"`
}
