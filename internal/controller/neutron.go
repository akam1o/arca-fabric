package controller

import (
	"net/http"
	"net/netip"

	"github.com/akam1o/arca-fabric/internal/model"
)

// The v2.0 endpoints provide a small Neutron-compatible API surface for an
// ML2 driver or integration tests. They translate network/subnet/port calls
// directly to Fabric VPC/subnet/port resources.

type neutronNetwork struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	TenantID     string `json:"tenant_id"`
	ProjectID    string `json:"project_id"`
	CIDR         string `json:"cidr"`
	VRFID        int    `json:"vrf_id"`
	RouteTableID string `json:"route_table_id"`
	Status       string `json:"status"`
}

func toNeutronNetwork(v *model.VPC) neutronNetwork {
	return neutronNetwork{
		ID: v.ID, Name: v.Name, TenantID: v.TenantID, ProjectID: v.TenantID,
		CIDR: v.CIDR, VRFID: v.VRFID, RouteTableID: v.RouteTableID, Status: "ACTIVE",
	}
}

func (s *Server) handleNeutronNetworks(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		vpcs, err := s.service(r).ListVPCs()
		if err != nil {
			writeServiceError(w, err)
			return
		}
		out := make([]neutronNetwork, 0, len(vpcs))
		for _, v := range vpcs {
			out = append(out, toNeutronNetwork(v))
		}
		writeJSON(w, http.StatusOK, map[string]any{"networks": out})
	case http.MethodPost:
		var req struct {
			Network struct {
				ID        string `json:"id"`
				Name      string `json:"name"`
				TenantID  string `json:"tenant_id"`
				ProjectID string `json:"project_id"`
				CIDR      string `json:"cidr"`
			} `json:"network"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		id := req.Network.ID
		if id == "" {
			id = req.Network.Name
		}
		tenant := req.Network.ProjectID
		if tenant == "" {
			tenant = req.Network.TenantID
		}
		if tenant == "" {
			writeError(w, http.StatusBadRequest, "tenant_id/project_id is required")
			return
		}
		if req.Network.CIDR == "" {
			writeError(w, http.StatusBadRequest, "cidr is required by the Fabric Neutron shim")
			return
		}
		out, err := s.service(r).CreateVPC(id, tenant, req.Network.Name, req.Network.CIDR)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"network": toNeutronNetwork(out)})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleNeutronNetwork(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	switch r.Method {
	case http.MethodGet:
		out, err := s.service(r).GetVPC(id)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"network": toNeutronNetwork(out)})
	case http.MethodDelete:
		if err := s.service(r).DeleteVPC(id); err != nil {
			writeServiceError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

type neutronSubnet struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	NetworkID string `json:"network_id"`
	TenantID  string `json:"tenant_id"`
	CIDR      string `json:"cidr"`
	IPVersion int    `json:"ip_version"`
	GatewayIP string `json:"gateway_ip"`
	VNI       int    `json:"vni"`
}

func toNeutronSubnet(st *model.State, sn *model.Subnet) neutronSubnet {
	prefix, _ := netip.ParsePrefix(sn.CIDR)
	tenant := ""
	if v := st.VPCs[sn.VPCID]; v != nil {
		tenant = v.TenantID
	}
	return neutronSubnet{
		ID: sn.ID, Name: sn.Name, NetworkID: sn.VPCID, TenantID: tenant,
		CIDR: sn.CIDR, IPVersion: 4, GatewayIP: gatewayFor(prefix).String(), VNI: sn.VNI,
	}
}

func (s *Server) handleNeutronSubnets(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		subnets, err := s.service(r).ListSubnets()
		if err != nil {
			writeServiceError(w, err)
			return
		}
		out := make([]neutronSubnet, 0, len(subnets))
		_ = s.Store.View(func(st *model.State) error {
			for _, sn := range subnets {
				out = append(out, toNeutronSubnet(st, sn))
			}
			return nil
		})
		writeJSON(w, http.StatusOK, map[string]any{"subnets": out})
	case http.MethodPost:
		var req struct {
			Subnet struct {
				ID        string `json:"id"`
				Name      string `json:"name"`
				NetworkID string `json:"network_id"`
				CIDR      string `json:"cidr"`
				IPVersion int    `json:"ip_version"`
			} `json:"subnet"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if req.Subnet.NetworkID == "" || req.Subnet.CIDR == "" {
			writeError(w, http.StatusBadRequest, "network_id and cidr are required")
			return
		}
		id := req.Subnet.ID
		if id == "" {
			id = req.Subnet.Name
		}
		out, err := s.service(r).CreateSubnet(id, req.Subnet.NetworkID, req.Subnet.Name, req.Subnet.CIDR, "")
		if err != nil {
			writeServiceError(w, err)
			return
		}
		var view neutronSubnet
		_ = s.Store.View(func(st *model.State) error { view = toNeutronSubnet(st, out); return nil })
		writeJSON(w, http.StatusCreated, map[string]any{"subnet": view})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleNeutronSubnet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	switch r.Method {
	case http.MethodGet:
		sn, err := s.service(r).GetSubnet(id)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		var out neutronSubnet
		_ = s.Store.View(func(st *model.State) error { out = toNeutronSubnet(st, sn); return nil })
		writeJSON(w, http.StatusOK, map[string]any{"subnet": out})
	case http.MethodDelete:
		if err := s.service(r).DeleteSubnet(id); err != nil {
			writeServiceError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

type neutronPort struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	NetworkID string    `json:"network_id"`
	TenantID  string    `json:"tenant_id"`
	MAC       string    `json:"mac_address"`
	FixedIPs  []fixedIP `json:"fixed_ips"`
	HostID    string    `json:"binding:host_id"`
	Status    string    `json:"status"`
}

type fixedIP struct {
	SubnetID  string `json:"subnet_id"`
	IPAddress string `json:"ip_address"`
}

func toNeutronPort(p *model.Port) neutronPort {
	return neutronPort{
		ID: p.ID, Name: p.Name, NetworkID: p.VPCID, TenantID: p.TenantID,
		MAC: p.MAC, FixedIPs: []fixedIP{{SubnetID: p.SubnetID, IPAddress: p.IP}},
		HostID: p.Binding.Node, Status: "ACTIVE",
	}
}

func (s *Server) handleNeutronPorts(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		ports, err := s.service(r).ListPorts()
		if err != nil {
			writeServiceError(w, err)
			return
		}
		out := make([]neutronPort, 0, len(ports))
		for _, p := range ports {
			out = append(out, toNeutronPort(p))
		}
		writeJSON(w, http.StatusOK, map[string]any{"ports": out})
	case http.MethodPost:
		var req struct {
			Port struct {
				ID        string         `json:"id"`
				Name      string         `json:"name"`
				NetworkID string         `json:"network_id"`
				MAC       string         `json:"mac_address"`
				FixedIPs  []fixedIP      `json:"fixed_ips"`
				HostID    string         `json:"binding:host_id"`
				Profile   map[string]any `json:"binding:profile"`
			} `json:"port"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		subnetID := ""
		ip := ""
		if len(req.Port.FixedIPs) > 0 {
			subnetID = req.Port.FixedIPs[0].SubnetID
			ip = req.Port.FixedIPs[0].IPAddress
		}
		if subnetID == "" || req.Port.HostID == "" {
			writeError(w, http.StatusBadRequest, "fixed_ips[0].subnet_id and binding:host_id are required")
			return
		}
		binding := model.Binding{Type: "netns", Node: req.Port.HostID}
		if t, ok := req.Port.Profile["type"].(string); ok && t != "" {
			binding.Type = t
		}
		if v, ok := req.Port.Profile["netns"].(string); ok {
			binding.NetNS = v
		}
		if v, ok := req.Port.Profile["ifname"].(string); ok {
			binding.IfName = v
		}
		if v, ok := req.Port.Profile["bridge"].(string); ok {
			binding.Bridge = v
		}
		out, err := s.service(r).CreatePort(PortRequest{
			ID: req.Port.ID, Name: req.Port.Name, Subnet: subnetID, IP: ip, MAC: req.Port.MAC, Binding: binding,
		})
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"port": toNeutronPort(out)})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleNeutronPort(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	switch r.Method {
	case http.MethodGet:
		out, err := s.service(r).GetPort(id)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"port": toNeutronPort(out)})
	case http.MethodDelete:
		if err := s.service(r).DeletePort(id); err != nil {
			writeServiceError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}
