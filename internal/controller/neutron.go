package controller

import (
	"fmt"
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
		var out []neutronNetwork
		_ = s.Store.View(func(st *model.State) error {
			for _, v := range st.VPCs {
				out = append(out, toNeutronNetwork(v))
			}
			return nil
		})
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
		var out *model.VPC
		err := s.Store.Update(func(st *model.State) error {
			var err error
			out, err = CreateVPC(st, id, tenant, req.Network.Name, req.Network.CIDR)
			return err
		})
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
		var out *model.VPC
		err := s.Store.View(func(st *model.State) error {
			v, ok := st.VPCs[id]
			if !ok {
				return fmt.Errorf("%w: network %q", ErrNotFound, id)
			}
			out = v
			return nil
		})
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"network": toNeutronNetwork(out)})
	case http.MethodDelete:
		err := s.Store.Update(func(st *model.State) error { return DeleteVPC(st, id) })
		if err != nil {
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
		var out []neutronSubnet
		_ = s.Store.View(func(st *model.State) error {
			for _, sn := range st.Subnets {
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
		var out *model.Subnet
		err := s.Store.Update(func(st *model.State) error {
			var err error
			out, err = CreateSubnetWithRouteTable(st, id, req.Subnet.NetworkID, req.Subnet.Name, req.Subnet.CIDR, "")
			return err
		})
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
		var out neutronSubnet
		err := s.Store.View(func(st *model.State) error {
			sn, ok := st.Subnets[id]
			if !ok {
				return fmt.Errorf("%w: subnet %q", ErrNotFound, id)
			}
			out = toNeutronSubnet(st, sn)
			return nil
		})
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"subnet": out})
	case http.MethodDelete:
		err := s.Store.Update(func(st *model.State) error { return DeleteSubnet(st, id) })
		if err != nil {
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
		var out []neutronPort
		_ = s.Store.View(func(st *model.State) error {
			for _, p := range st.Ports {
				out = append(out, toNeutronPort(p))
			}
			return nil
		})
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
		var out *model.Port
		err := s.Store.Update(func(st *model.State) error {
			var err error
			out, err = CreatePort(st, PortRequest{
				ID: req.Port.ID, Name: req.Port.Name, Subnet: subnetID, IP: ip, MAC: req.Port.MAC, Binding: binding,
			})
			return err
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
		var out *model.Port
		err := s.Store.View(func(st *model.State) error {
			p, ok := st.Ports[id]
			if !ok {
				return fmt.Errorf("%w: port %q", ErrNotFound, id)
			}
			out = p
			return nil
		})
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"port": toNeutronPort(out)})
	case http.MethodDelete:
		err := s.Store.Update(func(st *model.State) error { return DeletePort(st, id) })
		if err != nil {
			writeServiceError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}
