package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/akam1o/arca-fabric/internal/dnsprovider"
	"github.com/akam1o/arca-fabric/internal/model"
)

type Server struct {
	Store              *Store
	Token              string
	DisableSharedToken bool
	Mux                *http.ServeMux
	Audit              *AuditLog
	OnMutation         func()
	DNSProviders       map[string]dnsprovider.Capabilities
	DNSDefaultProvider string
	metricsMu          sync.Mutex
	reqCounts          map[string]int64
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

	s.Mux.HandleFunc("POST /v1/credentials", s.handleCreateCredential)
	s.Mux.HandleFunc("GET /v1/credentials", s.handleListCredentials)
	s.Mux.HandleFunc("POST /v1/credentials/{id}/rotate", s.handleRotateCredential)
	s.Mux.HandleFunc("DELETE /v1/credentials/{id}", s.handleDeleteCredential)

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

	s.Mux.HandleFunc("POST /v1/load-balancers", s.handleCreateLoadBalancer)
	s.Mux.HandleFunc("GET /v1/load-balancers", s.handleListLoadBalancers)
	s.Mux.HandleFunc("GET /v1/load-balancers/{id}", s.handleGetLoadBalancer)
	s.Mux.HandleFunc("PUT /v1/load-balancers/{id}", s.handleUpdateLoadBalancer)
	s.Mux.HandleFunc("DELETE /v1/load-balancers/{id}", s.handleDeleteLoadBalancer)
	s.Mux.HandleFunc("GET /v1/lb/status", s.handleLBStatus)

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

	s.Mux.HandleFunc("GET /v1/dns/status", s.handleDNSStatus)
	s.Mux.HandleFunc("GET /v1/state", s.handleState)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rec := &statusRecorder{ResponseWriter: w}
	reqID := r.Header.Get("X-Request-ID")
	if reqID == "" {
		reqID = newRequestID()
	}
	w.Header().Set("X-Request-ID", reqID)
	if r.URL.Path == "/healthz" || r.URL.Path == "/metrics" {
		s.Mux.ServeHTTP(rec, withPrincipal(r, Principal{RequestID: reqID}))
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		s.recordRequest(r, status, start)
		return
	}
	p, ok := s.authenticate(r)
	if !ok {
		writeError(rec, http.StatusUnauthorized, "unauthorized")
		s.recordRequest(withPrincipal(r, Principal{RequestID: reqID}), rec.status, start)
		return
	}
	r = withPrincipal(r, p)
	s.Mux.ServeHTTP(rec, r)
	status := rec.status
	if status == 0 {
		status = http.StatusOK
	}
	s.recordRequest(r, status, start)
	if s.OnMutation != nil && r.Method != http.MethodGet && r.Method != http.MethodHead && status >= 200 && status < 300 {
		s.OnMutation()
	}
}

func (s *Server) service(r *http.Request) *Service {
	return &Service{
		Store: s.Store, Principal: principalFrom(r),
		DNSProviders: s.DNSProviders, DNSDefaultProvider: s.DNSDefaultProvider,
	}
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
	out, err := s.service(r).CreateNode(req.Name, req.UnderlayIP, req.ManagementIP, req.Hostname, req.PrefixLen)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request) {
	out, err := s.service(r).ListNodes()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetNode(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("node")
	out, err := s.service(r).GetNode(name)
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
	out, err := s.service(r).UpdateNode(name, req.ManagementIP, req.UnderlayIP, req.Hostname, req.PrefixLen)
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
	if err := s.service(r).NodeStatus(node, req); err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleNodeDesired(w http.ResponseWriter, r *http.Request) {
	node := r.PathValue("node")
	out, err := s.service(r).NodeDesired(node)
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
	out, err := s.service(r).CreateTenant(req.ID, req.Name)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListTenants(w http.ResponseWriter, r *http.Request) {
	out, err := s.service(r).ListTenants()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteTenant(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.service(r).DeleteTenant(id); err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type credentialReq struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	Role     string `json:"role"`
	TenantID string `json:"tenant_id,omitempty"`
	Node     string `json:"node,omitempty"`
}

func (s *Server) handleCreateCredential(w http.ResponseWriter, r *http.Request) {
	var req credentialReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	out, err := s.service(r).CreateCredential(req.ID, req.Name, req.Role, req.TenantID, req.Node)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListCredentials(w http.ResponseWriter, r *http.Request) {
	out, err := s.service(r).ListCredentials()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleRotateCredential(w http.ResponseWriter, r *http.Request) {
	out, err := s.service(r).RotateCredential(r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteCredential(w http.ResponseWriter, r *http.Request) {
	if err := s.service(r).DeleteCredential(r.PathValue("id")); err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type createVPCReq struct {
	ID             string `json:"id"`
	TenantID       string `json:"tenant_id"`
	Name           string `json:"name"`
	CIDR           string `json:"cidr"`
	DNSZone        string `json:"dns_zone,omitempty"`
	DNSReverseZone string `json:"dns_reverse_zone,omitempty"`
	DNSProvider    string `json:"dns_provider,omitempty"`
}

func (s *Server) handleCreateVPC(w http.ResponseWriter, r *http.Request) {
	var req createVPCReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	out, err := s.service(r).CreateVPCWithDNSProvider(req.ID, req.TenantID, req.Name, req.CIDR, req.DNSZone, req.DNSReverseZone, req.DNSProvider)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListVPCs(w http.ResponseWriter, r *http.Request) {
	out, err := s.service(r).ListVPCs()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteVPC(w http.ResponseWriter, r *http.Request) {
	if err := s.service(r).DeleteVPC(r.PathValue("id")); err != nil {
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
	out, err := s.service(r).CreateSubnet(req.ID, req.VPCID, req.Name, req.CIDR, req.RouteTableID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListSubnets(w http.ResponseWriter, r *http.Request) {
	out, err := s.service(r).ListSubnets()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetSubnet(w http.ResponseWriter, r *http.Request) {
	out, err := s.service(r).GetSubnet(r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteSubnet(w http.ResponseWriter, r *http.Request) {
	if err := s.service(r).DeleteSubnet(r.PathValue("id")); err != nil {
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
	out, err := s.service(r).CreatePort(req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListPorts(w http.ResponseWriter, r *http.Request) {
	out, err := s.service(r).ListPorts()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetPort(w http.ResponseWriter, r *http.Request) {
	out, err := s.service(r).GetPort(r.PathValue("id"))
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
	out, err := s.service(r).UpdatePortSecurityGroups(id, req.SecurityGroupIDs)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeletePort(w http.ResponseWriter, r *http.Request) {
	if err := s.service(r).DeletePort(r.PathValue("id")); err != nil {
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
	out, err := s.service(r).CreateSecurityGroup(req.ID, req.TenantID, req.VPCID, req.Name, req.Ingress, req.Egress)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListSecurityGroups(w http.ResponseWriter, r *http.Request) {
	out, err := s.service(r).ListSecurityGroups()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleUpdateSecurityGroup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req securityGroupReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	out, err := s.service(r).UpdateSecurityGroup(id, req.Ingress, req.Egress)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteSecurityGroup(w http.ResponseWriter, r *http.Request) {
	if err := s.service(r).DeleteSecurityGroup(r.PathValue("id")); err != nil {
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
	out, err := s.service(r).CreateRouteTable(req.ID, req.VPCID, req.Routes)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListRouteTables(w http.ResponseWriter, r *http.Request) {
	out, err := s.service(r).ListRouteTables()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleUpdateRouteTable(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req routeTableReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	out, err := s.service(r).UpdateRouteTable(id, req.Routes)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteRouteTable(w http.ResponseWriter, r *http.Request) {
	if err := s.service(r).DeleteRouteTable(r.PathValue("id")); err != nil {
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
	out, err := s.service(r).CreateGateway(req.ID, req.VPCID, req.TransitSubnetID, req.RouterIP)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListGateways(w http.ResponseWriter, r *http.Request) {
	out, err := s.service(r).ListGateways()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteGateway(w http.ResponseWriter, r *http.Request) {
	if err := s.service(r).DeleteGateway(r.PathValue("id")); err != nil {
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
	out, err := s.service(r).CreateFloatingIP(req.ID, req.ExternalIP, req.PortID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListFloatingIPs(w http.ResponseWriter, r *http.Request) {
	out, err := s.service(r).ListFloatingIPs()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteFloatingIP(w http.ResponseWriter, r *http.Request) {
	if err := s.service(r).DeleteFloatingIP(r.PathValue("id")); err != nil {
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
	out, err := s.service(r).CreatePeering(req.ID, req.RequesterVPCID, req.AccepterVPCID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListPeerings(w http.ResponseWriter, r *http.Request) {
	out, err := s.service(r).ListPeerings()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleAcceptPeering(w http.ResponseWriter, r *http.Request) {
	out, err := s.service(r).AcceptPeering(r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeletePeering(w http.ResponseWriter, r *http.Request) {
	if err := s.service(r).DeletePeering(r.PathValue("id")); err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleCreateLoadBalancer(w http.ResponseWriter, r *http.Request) {
	var req LoadBalancerRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	out, err := s.service(r).CreateLoadBalancer(req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListLoadBalancers(w http.ResponseWriter, r *http.Request) {
	out, err := s.service(r).ListLoadBalancers()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetLoadBalancer(w http.ResponseWriter, r *http.Request) {
	out, err := s.service(r).GetLoadBalancer(r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleUpdateLoadBalancer(w http.ResponseWriter, r *http.Request) {
	var req LoadBalancerRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	out, err := s.service(r).UpdateLoadBalancer(r.PathValue("id"), req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteLoadBalancer(w http.ResponseWriter, r *http.Request) {
	if err := s.service(r).DeleteLoadBalancer(r.PathValue("id")); err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleLBStatus(w http.ResponseWriter, r *http.Request) {
	out, err := s.service(r).LBStatus()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleRouterDesired(w http.ResponseWriter, r *http.Request) {
	out, err := s.service(r).RouterDesired()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetEVPN(w http.ResponseWriter, r *http.Request) {
	enabled, asn, err := s.service(r).GetEVPN()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if !enabled {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "asn": asn})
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
	if err := s.service(r).SetEVPN(asn); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": req.Enabled, "asn": asn})
}

func (s *Server) handleDNSStatus(w http.ResponseWriter, r *http.Request) {
	out, err := s.service(r).DNSStatus()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	st, err := s.service(r).State()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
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
	case errors.Is(err, ErrForbidden):
		writeError(w, http.StatusForbidden, err.Error())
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
