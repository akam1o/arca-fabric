package model

import "time"

const (
	// DefaultMTU is the tenant-facing MTU for an IPv4 VXLAN underlay with a
	// 1500-byte MTU: 1500 - 20 (outer IPv4) - 8 (outer UDP) - 8 (VXLAN) - 14 (inner Ethernet).
	DefaultMTU = 1450

	// FirstVNI and FirstTapID reserve ranges owned by arca-fabric.
	FirstVNI   = 10000
	FirstTapID = 1000
)

type State struct {
	SchemaVersion int                `json:"schema_version"`
	Revision      int64              `json:"revision"`
	NextVNI       int                `json:"next_vni"`
	NextTapID     int                `json:"next_tap_id"`
	Nodes         map[string]*Node   `json:"nodes"`
	Tenants       map[string]*Tenant `json:"tenants"`
	VPCs          map[string]*VPC    `json:"vpcs"`
	Subnets       map[string]*Subnet `json:"subnets"`
	Ports         map[string]*Port   `json:"ports"`
}

func NewState() *State {
	return &State{
		SchemaVersion: 1,
		Revision:      1,
		NextVNI:       FirstVNI,
		NextTapID:     FirstTapID,
		Nodes:         map[string]*Node{},
		Tenants:       map[string]*Tenant{},
		VPCs:          map[string]*VPC{},
		Subnets:       map[string]*Subnet{},
		Ports:         map[string]*Port{},
	}
}

type Node struct {
	Name            string    `json:"name"`
	UnderlayIP      string    `json:"underlay_ip"`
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

type VPC struct {
	ID        string    `json:"id"`
	TenantID  string    `json:"tenant_id"`
	Name      string    `json:"name"`
	CIDR      string    `json:"cidr"`
	CreatedAt time.Time `json:"created_at"`
}

type Subnet struct {
	ID        string    `json:"id"`
	VPCID     string    `json:"vpc_id"`
	Name      string    `json:"name"`
	CIDR      string    `json:"cidr"`
	VNI       int       `json:"vni"`
	CreatedAt time.Time `json:"created_at"`
}

type Binding struct {
	// Type is "netns" for a tenant network namespace (lab endpoint) or "kvm"
	// for a TAP left in the host namespace for QEMU.
	Type  string `json:"type"`
	Node  string `json:"node"`
	NetNS string `json:"netns,omitempty"`
}

type Port struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	TenantID  string    `json:"tenant_id"`
	VPCID     string    `json:"vpc_id"`
	SubnetID  string    `json:"subnet_id"`
	IP        string    `json:"ip"`
	MAC       string    `json:"mac"`
	TapID     int       `json:"tap_id"`
	Binding   Binding   `json:"binding"`
	CreatedAt time.Time `json:"created_at"`
}

type NodeDesired struct {
	Revision int64           `json:"revision"`
	Node     string          `json:"node"`
	Underlay UnderlayDesired `json:"underlay"`
	Subnets  []SubnetDesired `json:"subnets"`
	Ports    []PortDesired   `json:"ports"`
}

type UnderlayDesired struct {
	Interface string   `json:"interface"`
	Address   string   `json:"address"`
	PrefixLen int      `json:"prefix_len"`
	Peers     []string `json:"peers"`
}

type SubnetDesired struct {
	ID    string   `json:"id"`
	VPCID string   `json:"vpc_id"`
	VNI   int      `json:"vni"`
	MTU   int      `json:"mtu"`
	Peers []string `json:"peers"`
}

type PortDesired struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	VPCID       string `json:"vpc_id"`
	SubnetID    string `json:"subnet_id"`
	VNI         int    `json:"vni"`
	IP          string `json:"ip"`
	PrefixLen   int    `json:"prefix_len"`
	MAC         string `json:"mac"`
	TapID       int    `json:"tap_id"`
	TapName     string `json:"tap_name"`
	NetNS       string `json:"netns,omitempty"`
	BindingType string `json:"binding_type"`
	MTU         int    `json:"mtu"`
}

type NodeStatus struct {
	AppliedRevision int64  `json:"applied_revision"`
	Message         string `json:"message,omitempty"`
}
