package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/akam1o/arca-fabric/internal/model"
)

type Server struct {
	Store     *Store
	Token     string
	Mux       *http.ServeMux
	Audit     *AuditLog
	metricsMu sync.Mutex
	reqCounts map[string]int64
}

func NewServer(store *Store, token string) *Server {
	s := &Server{
		Store:     store,
		Token:     token,
		Mux:       http.NewServeMux(),
		Audit:     &AuditLog{},
		reqCounts: map[string]int64{},
	}
	s.routes()
	return s
}

func (s *Server) routes() {
	s.Mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	s.Mux.HandleFunc("GET /metrics", s.handleMetrics)
	s.Mux.HandleFunc("GET /v1/audit", s.handleAudit)
	s.Mux.HandleFunc("POST /v1/nodes", s.handleCreateNode)
	s.Mux.HandleFunc("GET /v1/nodes", s.handleListNodes)
	s.Mux.HandleFunc("GET /v1/nodes/{node}", s.handleGetNode)
	s.Mux.HandleFunc("PUT /v1/nodes/{node}", s.handleUpdateNode)
	s.Mux.HandleFunc("POST /v1/nodes/{node}/status", s.handleNodeStatus)
	s.Mux.HandleFunc("GET /v1/nodes/{node}/desired", s.handleNodeDesired)

	s.Mux.HandleFunc("POST /v1/tenants", s.handleCreateTenant)
	s.Mux.HandleFunc("GET /v1/tenants", s.handleListTenants)
	s.Mux.HandleFunc("DELETE /v1/tenants/{id}", s.handleDeleteTenant)

	s.Mux.HandleFunc("POST /v1/vpcs", s.handleCreateVPC)
	s.Mux.HandleFunc("GET /v1/vpcs", s.handleListVPCs)
	s.Mux.HandleFunc("DELETE /v1/vpcs/{id}", s.handleDeleteVPC)

	s.Mux.HandleFunc("POST /v1/subnets", s.handleCreateSubnet)
	s.Mux.HandleFunc("GET /v1/subnets", s.handleListSubnets)
	s.Mux.HandleFunc("GET /v1/subnets/{id}", s.handleGetSubnet)
	s.Mux.HandleFunc("DELETE /v1/subnets/{id}", s.handleDeleteSubnet)

	s.Mux.HandleFunc("POST /v1/ports", s.handleCreatePort)
	s.Mux.HandleFunc("GET /v1/ports", s.handleListPorts)
	s.Mux.HandleFunc("GET /v1/ports/{id}", s.handleGetPort)
	s.Mux.HandleFunc("PUT /v1/ports/{id}", s.handleUpdatePort)
	s.Mux.HandleFunc("DELETE /v1/ports/{id}", s.handleDeletePort)

	s.Mux.HandleFunc("POST /v1/security-groups", s.handleCreateSecurityGroup)
	s.Mux.HandleFunc("GET /v1/security-groups", s.handleListSecurityGroups)
	s.Mux.HandleFunc("PUT /v1/security-groups/{id}", s.handleUpdateSecurityGroup)
	s.Mux.HandleFunc("DELETE /v1/security-groups/{id}", s.handleDeleteSecurityGroup)

	s.Mux.HandleFunc("POST /v1/route-tables", s.handleCreateRouteTable)
	s.Mux.HandleFunc("GET /v1/route-tables", s.handleListRouteTables)
	s.Mux.HandleFunc("PUT /v1/route-tables/{id}", s.handleUpdateRouteTable)
	s.Mux.HandleFunc("DELETE /v1/route-tables/{id}", s.handleDeleteRouteTable)

	s.Mux.HandleFunc("POST /v1/gateways", s.handleCreateGateway)
	s.Mux.HandleFunc("GET /v1/gateways", s.handleListGateways)
	s.Mux.HandleFunc("DELETE /v1/gateways/{id}", s.handleDeleteGateway)

	s.Mux.HandleFunc("POST /v1/floating-ips", s.handleCreateFloatingIP)
	s.Mux.HandleFunc("GET /v1/floating-ips", s.handleListFloatingIPs)
	s.Mux.HandleFunc("DELETE /v1/floating-ips/{id}", s.handleDeleteFloatingIP)

	s.Mux.HandleFunc("POST /v1/peerings", s.handleCreatePeering)
	s.Mux.HandleFunc("GET /v1/peerings", s.handleListPeerings)
	s.Mux.HandleFunc("POST /v1/peerings/{id}/accept", s.handleAcceptPeering)
	s.Mux.HandleFunc("DELETE /v1/peerings/{id}", s.handleDeletePeering)

	s.Mux.HandleFunc("GET /v1/router/desired", s.handleRouterDesired)
	s.Mux.HandleFunc("GET /v1/evpn", s.handleGetEVPN)
	s.Mux.HandleFunc("PUT /v1/evpn", s.handleSetEVPN)

	s.Mux.HandleFunc("GET /v2.0/networks", s.handleNeutronNetworks)
	s.Mux.HandleFunc("POST /v2.0/networks", s.handleNeutronNetworks)
	s.Mux.HandleFunc("GET /v2.0/networks/{id}", s.handleNeutronNetwork)
	s.Mux.HandleFunc("DELETE /v2.0/networks/{id}", s.handleNeutronNetwork)
	s.Mux.HandleFunc("GET /v2.0/subnets", s.handleNeutronSubnets)
	s.Mux.HandleFunc("POST /v2.0/subnets", s.handleNeutronSubnets)
	s.Mux.HandleFunc("GET /v2.0/subnets/{id}", s.handleNeutronSubnet)
	s.Mux.HandleFunc("DELETE /v2.0/subnets/{id}", s.handleNeutronSubnet)
	s.Mux.HandleFunc("GET /v2.0/ports", s.handleNeutronPorts)
	s.Mux.HandleFunc("POST /v2.0/ports", s.handleNeutronPorts)
	s.Mux.HandleFunc("GET /v2.0/ports/{id}", s.handleNeutronPort)
	s.Mux.HandleFunc("DELETE /v2.0/ports/{id}", s.handleNeutronPort)

	s.Mux.HandleFunc("GET /v1/state", s.handleState)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rec := &statusRecorder{ResponseWriter: w}
	if s.Token != "" && r.URL.Path != "/healthz" && r.URL.Path != "/metrics" {
		auth := r.Header.Get("Authorization")
		token := r.Header.Get("X-Fabric-Token")
		if strings.HasPrefix(auth, "Bearer ") {
			token = strings.TrimPrefix(auth, "Bearer ")
		}
		if token != s.Token {
			writeError(rec, http.StatusUnauthorized, "unauthorized")
			s.recordRequest(r, rec.status, start)
			return
		}
	}
	s.Mux.ServeHTTP(rec, r)
	status := rec.status
	if status == 0 {
		status = http.StatusOK
	}
	s.recordRequest(r, status, start)
}

type createNodeReq struct {
	Name         string `json:"name"`
	Hostname     string `json:"hostname,omitempty"`
	UnderlayIP   string `json:"underlay_ip"`
	ManagementIP string `json:"management_ip,omitempty"`
	PrefixLen    int    `json:"prefix_len"`
}

func (s *Server) handleCreateNode(w http.ResponseWriter, r *http.Request) {
	var req createNodeReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.PrefixLen == 0 {
		req.PrefixLen = 30
	}
	var out *model.Node
	err := s.Store.Update(func(st *model.State) error {
		var err error
		out, err = CreateNodeWithManagement(st, req.Name, req.UnderlayIP, req.ManagementIP, req.Hostname, req.PrefixLen)
		return err
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request) {
	var out []*model.Node
	_ = s.Store.View(func(st *model.State) error {
		out = make([]*model.Node, 0, len(st.Nodes))
		for _, n := range st.Nodes {
			out = append(out, n)
		}
		return nil
	})
	sortNodes(out)
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetNode(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("node")
	var out *model.Node
	err := s.Store.View(func(st *model.State) error {
		n, ok := st.Nodes[name]
		if !ok {
			return fmt.Errorf("%w: node %q", ErrNotFound, name)
		}
		out = n
		return nil
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

type updateNodeReq struct {
	Hostname     string `json:"hostname,omitempty"`
	ManagementIP string `json:"management_ip,omitempty"`
	UnderlayIP   string `json:"underlay_ip,omitempty"`
	PrefixLen    int    `json:"prefix_len,omitempty"`
}

func (s *Server) handleUpdateNode(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("node")
	var req updateNodeReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var out *model.Node
	err := s.Store.Update(func(st *model.State) error {
		var err error
		out, err = UpdateNode(st, name, req.ManagementIP, req.UnderlayIP, req.Hostname, req.PrefixLen)
		return err
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleNodeStatus(w http.ResponseWriter, r *http.Request) {
	node := r.PathValue("node")
	var req model.NodeStatus
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.Store.UpdateStatus(node, req); err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleNodeDesired(w http.ResponseWriter, r *http.Request) {
	node := r.PathValue("node")
	var out *model.NodeDesired
	err := s.Store.View(func(st *model.State) error {
		var err error
		out, err = BuildNodeDesired(st, node)
		return err
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

type createTenantReq struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (s *Server) handleCreateTenant(w http.ResponseWriter, r *http.Request) {
	var req createTenantReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var out *model.Tenant
	err := s.Store.Update(func(st *model.State) error {
		var err error
		out, err = CreateTenant(st, req.ID, req.Name)
		return err
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListTenants(w http.ResponseWriter, r *http.Request) {
	var out []*model.Tenant
	_ = s.Store.View(func(st *model.State) error {
		out = make([]*model.Tenant, 0, len(st.Tenants))
		for _, t := range st.Tenants {
			out = append(out, t)
		}
		return nil
	})
	sortTenants(out)
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteTenant(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := s.Store.Update(func(st *model.State) error { return DeleteTenant(st, id) })
	if err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type createVPCReq struct {
	ID       string `json:"id"`
	TenantID string `json:"tenant_id"`
	Name     string `json:"name"`
	CIDR     string `json:"cidr"`
}

func (s *Server) handleCreateVPC(w http.ResponseWriter, r *http.Request) {
	var req createVPCReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var out *model.VPC
	err := s.Store.Update(func(st *model.State) error {
		var err error
		out, err = CreateVPC(st, req.ID, req.TenantID, req.Name, req.CIDR)
		return err
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListVPCs(w http.ResponseWriter, r *http.Request) {
	var out []*model.VPC
	_ = s.Store.View(func(st *model.State) error {
		out = make([]*model.VPC, 0, len(st.VPCs))
		for _, v := range st.VPCs {
			out = append(out, v)
		}
		return nil
	})
	sortVPCs(out)
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteVPC(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := s.Store.Update(func(st *model.State) error { return DeleteVPC(st, id) })
	if err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type createSubnetReq struct {
	ID           string `json:"id"`
	VPCID        string `json:"vpc_id"`
	Name         string `json:"name"`
	CIDR         string `json:"cidr"`
	RouteTableID string `json:"route_table_id,omitempty"`
}

func (s *Server) handleCreateSubnet(w http.ResponseWriter, r *http.Request) {
	var req createSubnetReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var out *model.Subnet
	err := s.Store.Update(func(st *model.State) error {
		var err error
		out, err = CreateSubnetWithRouteTable(st, req.ID, req.VPCID, req.Name, req.CIDR, req.RouteTableID)
		return err
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListSubnets(w http.ResponseWriter, r *http.Request) {
	var out []*model.Subnet
	_ = s.Store.View(func(st *model.State) error {
		out = make([]*model.Subnet, 0, len(st.Subnets))
		for _, sn := range st.Subnets {
			out = append(out, sn)
		}
		return nil
	})
	sortSubnets(out)
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetSubnet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var out *model.Subnet
	err := s.Store.View(func(st *model.State) error {
		sn, ok := st.Subnets[id]
		if !ok {
			return fmt.Errorf("%w: subnet %q", ErrNotFound, id)
		}
		out = sn
		return nil
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteSubnet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := s.Store.Update(func(st *model.State) error { return DeleteSubnet(st, id) })
	if err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleCreatePort(w http.ResponseWriter, r *http.Request) {
	var req PortRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var out *model.Port
	err := s.Store.Update(func(st *model.State) error {
		var err error
		out, err = CreatePort(st, req)
		return err
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListPorts(w http.ResponseWriter, r *http.Request) {
	var out []*model.Port
	_ = s.Store.View(func(st *model.State) error {
		out = make([]*model.Port, 0, len(st.Ports))
		for _, p := range st.Ports {
			out = append(out, p)
		}
		return nil
	})
	sortPorts(out)
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetPort(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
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
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleUpdatePort(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		SecurityGroupIDs []string `json:"security_groups"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var out *model.Port
	err := s.Store.Update(func(st *model.State) error {
		var err error
		out, err = UpdatePortSecurityGroups(st, id, req.SecurityGroupIDs)
		return err
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeletePort(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := s.Store.Update(func(st *model.State) error { return DeletePort(st, id) })
	if err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type securityGroupReq struct {
	ID       string         `json:"id"`
	TenantID string         `json:"tenant_id"`
	VPCID    string         `json:"vpc_id"`
	Name     string         `json:"name"`
	Ingress  []model.SGRule `json:"ingress"`
	Egress   []model.SGRule `json:"egress"`
}

func (s *Server) handleCreateSecurityGroup(w http.ResponseWriter, r *http.Request) {
	var req securityGroupReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var out *model.SecurityGroup
	err := s.Store.Update(func(st *model.State) error {
		var err error
		out, err = CreateSecurityGroup(st, req.ID, req.TenantID, req.VPCID, req.Name, req.Ingress, req.Egress)
		return err
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListSecurityGroups(w http.ResponseWriter, r *http.Request) {
	var out []*model.SecurityGroup
	_ = s.Store.View(func(st *model.State) error {
		out = make([]*model.SecurityGroup, 0, len(st.SecurityGroups))
		for _, sg := range st.SecurityGroups {
			out = append(out, sg)
		}
		return nil
	})
	sortBy(out, func(a, b *model.SecurityGroup) bool { return a.ID < b.ID })
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleUpdateSecurityGroup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req securityGroupReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var out *model.SecurityGroup
	err := s.Store.Update(func(st *model.State) error {
		var err error
		out, err = UpdateSecurityGroup(st, id, req.Ingress, req.Egress)
		return err
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteSecurityGroup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := s.Store.Update(func(st *model.State) error { return DeleteSecurityGroup(st, id) })
	if err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type routeTableReq struct {
	ID     string        `json:"id"`
	VPCID  string        `json:"vpc_id"`
	Routes []model.Route `json:"routes"`
}

func (s *Server) handleCreateRouteTable(w http.ResponseWriter, r *http.Request) {
	var req routeTableReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var out *model.RouteTable
	err := s.Store.Update(func(st *model.State) error {
		var err error
		out, err = CreateRouteTable(st, req.ID, req.VPCID, req.Routes)
		return err
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListRouteTables(w http.ResponseWriter, r *http.Request) {
	var out []*model.RouteTable
	_ = s.Store.View(func(st *model.State) error {
		out = make([]*model.RouteTable, 0, len(st.RouteTables))
		for _, rt := range st.RouteTables {
			out = append(out, rt)
		}
		return nil
	})
	sortBy(out, func(a, b *model.RouteTable) bool { return a.ID < b.ID })
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleUpdateRouteTable(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req routeTableReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var out *model.RouteTable
	err := s.Store.Update(func(st *model.State) error {
		var err error
		out, err = UpdateRouteTable(st, id, req.Routes)
		return err
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteRouteTable(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := s.Store.Update(func(st *model.State) error { return DeleteRouteTable(st, id) })
	if err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type gatewayReq struct {
	ID              string `json:"id"`
	VPCID           string `json:"vpc_id"`
	TransitSubnetID string `json:"transit_subnet_id"`
	RouterIP        string `json:"router_ip"`
}

func (s *Server) handleCreateGateway(w http.ResponseWriter, r *http.Request) {
	var req gatewayReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var out *model.Gateway
	err := s.Store.Update(func(st *model.State) error {
		var err error
		out, err = CreateGateway(st, req.ID, req.VPCID, req.TransitSubnetID, req.RouterIP)
		return err
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListGateways(w http.ResponseWriter, r *http.Request) {
	var out []*model.Gateway
	_ = s.Store.View(func(st *model.State) error {
		out = make([]*model.Gateway, 0, len(st.Gateways))
		for _, gw := range st.Gateways {
			out = append(out, gw)
		}
		return nil
	})
	sortBy(out, func(a, b *model.Gateway) bool { return a.ID < b.ID })
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteGateway(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := s.Store.Update(func(st *model.State) error { return DeleteGateway(st, id) })
	if err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type floatingIPReq struct {
	ID         string `json:"id"`
	ExternalIP string `json:"external_ip"`
	PortID     string `json:"port_id"`
}

func (s *Server) handleCreateFloatingIP(w http.ResponseWriter, r *http.Request) {
	var req floatingIPReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var out *model.FloatingIP
	err := s.Store.Update(func(st *model.State) error {
		var err error
		out, err = CreateFloatingIP(st, req.ID, req.ExternalIP, req.PortID)
		return err
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListFloatingIPs(w http.ResponseWriter, r *http.Request) {
	var out []*model.FloatingIP
	_ = s.Store.View(func(st *model.State) error {
		out = make([]*model.FloatingIP, 0, len(st.FloatingIPs))
		for _, f := range st.FloatingIPs {
			out = append(out, f)
		}
		return nil
	})
	sortBy(out, func(a, b *model.FloatingIP) bool { return a.ID < b.ID })
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteFloatingIP(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := s.Store.Update(func(st *model.State) error { return DeleteFloatingIP(st, id) })
	if err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type peeringReq struct {
	ID             string `json:"id"`
	RequesterVPCID string `json:"requester_vpc_id"`
	AccepterVPCID  string `json:"accepter_vpc_id"`
}

func (s *Server) handleCreatePeering(w http.ResponseWriter, r *http.Request) {
	var req peeringReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var out *model.Peering
	err := s.Store.Update(func(st *model.State) error {
		var err error
		out, err = CreatePeering(st, req.ID, req.RequesterVPCID, req.AccepterVPCID)
		return err
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListPeerings(w http.ResponseWriter, r *http.Request) {
	var out []*model.Peering
	_ = s.Store.View(func(st *model.State) error {
		out = make([]*model.Peering, 0, len(st.Peerings))
		for _, p := range st.Peerings {
			out = append(out, p)
		}
		return nil
	})
	sortBy(out, func(a, b *model.Peering) bool { return a.ID < b.ID })
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleAcceptPeering(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var out *model.Peering
	err := s.Store.Update(func(st *model.State) error {
		var err error
		out, err = AcceptPeering(st, id)
		return err
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeletePeering(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := s.Store.Update(func(st *model.State) error { return DeletePeering(st, id) })
	if err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRouterDesired(w http.ResponseWriter, r *http.Request) {
	var out *model.RouterDesired
	err := s.Store.View(func(st *model.State) error {
		var err error
		out, err = BuildRouterDesired(st)
		return err
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetEVPN(w http.ResponseWriter, r *http.Request) {
	err := s.Store.View(func(st *model.State) error {
		if st.EVPN == nil {
			writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
			return nil
		}
		writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "asn": st.EVPN.ASN})
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func (s *Server) handleSetEVPN(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled bool `json:"enabled"`
		ASN     int  `json:"asn"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	asn := 0
	if req.Enabled {
		asn = req.ASN
	}
	if err := s.Store.Update(func(st *model.State) error { return SetEVPN(st, asn) }); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": req.Enabled, "asn": asn})
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	err := s.Store.View(func(st *model.State) error {
		writeJSON(w, http.StatusOK, st)
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func decodeJSON(r *http.Request, v any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("request body must contain one JSON object")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func writeServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrConflict):
		writeError(w, http.StatusConflict, err.Error())
	default:
		log.Printf("internal error: %v", err)
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func sortNodes(v []*model.Node) {
	sortBy(v, func(a, b *model.Node) bool { return a.Name < b.Name })
}
func sortTenants(v []*model.Tenant) {
	sortBy(v, func(a, b *model.Tenant) bool { return a.ID < b.ID })
}
func sortVPCs(v []*model.VPC) {
	sortBy(v, func(a, b *model.VPC) bool { return a.ID < b.ID })
}
func sortSubnets(v []*model.Subnet) {
	sortBy(v, func(a, b *model.Subnet) bool { return a.ID < b.ID })
}
func sortPorts(v []*model.Port) {
	sortBy(v, func(a, b *model.Port) bool { return a.ID < b.ID })
}

func sortBy[T any](v []T, less func(a, b T) bool) {
	// Small slices; insertion sort keeps this helper dependency-free.
	for i := 1; i < len(v); i++ {
		for j := i; j > 0 && less(v[j], v[j-1]); j-- {
			v[j], v[j-1] = v[j-1], v[j]
		}
	}
}
