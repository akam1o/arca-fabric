package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

type apiClient struct {
	base  string
	token string
	http  *http.Client
}

func (c *apiClient) do(method, path string, body any, out any) error {
	var r io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, c.base+path, r)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

func (c *apiClient) getByID(listPath, id string, out any) (bool, error) {
	var raw []json.RawMessage
	if err := c.do(http.MethodGet, listPath, nil, &raw); err != nil {
		return false, err
	}
	for _, item := range raw {
		var probe struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(item, &probe) == nil && probe.ID == id {
			return true, json.Unmarshal(item, out)
		}
	}
	return false, nil
}

func provider() *schema.Provider {
	return &schema.Provider{
		Schema: map[string]*schema.Schema{
			"controller": {Type: schema.TypeString, Optional: true, DefaultFunc: schema.EnvDefaultFunc("FABRIC_CONTROLLER", "http://127.0.0.1:8080")},
			"token":      {Type: schema.TypeString, Optional: true, Sensitive: true, DefaultFunc: schema.EnvDefaultFunc("FABRIC_TOKEN", "")},
		},
		ConfigureContextFunc: func(ctx context.Context, d *schema.ResourceData) (any, diag.Diagnostics) {
			return &apiClient{
				base:  strings.TrimRight(d.Get("controller").(string), "/"),
				token: d.Get("token").(string),
				http:  &http.Client{Timeout: 15 * time.Second},
			}, nil
		},
		ResourcesMap: map[string]*schema.Resource{
			"arca_vpc":            resourceVPC(),
			"arca_subnet":         resourceSubnet(),
			"arca_port":           resourcePort(),
			"arca_security_group": resourceSecurityGroup(),
			"arca_route_table":    resourceRouteTable(),
			"arca_peering":        resourcePeering(),
			"arca_floating_ip":    resourceFloatingIP(),
			"arca_load_balancer":  resourceLoadBalancer(),
		},
	}
}

func clientFrom(m any) *apiClient { return m.(*apiClient) }

func resourceVPC() *schema.Resource {
	return &schema.Resource{
		CreateContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			body := map[string]any{"id": d.Get("name"), "tenant_id": d.Get("tenant_id"), "name": d.Get("name"), "cidr": d.Get("cidr")}
			if v := d.Get("dns_zone").(string); v != "" {
				body["dns_zone"] = v
			}
			if v := d.Get("dns_reverse_zone").(string); v != "" {
				body["dns_reverse_zone"] = v
			}
			var out struct {
				ID           string `json:"id"`
				VRFID        int    `json:"vrf_id"`
				RouteTableID string `json:"route_table_id"`
			}
			if err := clientFrom(m).do(http.MethodPost, "/v1/vpcs", body, &out); err != nil {
				return diag.FromErr(err)
			}
			d.SetId(out.ID)
			_ = d.Set("vrf_id", out.VRFID)
			_ = d.Set("route_table_id", out.RouteTableID)
			return nil
		},
		ReadContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			var out struct {
				VRFID        int    `json:"vrf_id"`
				RouteTableID string `json:"route_table_id"`
			}
			found, err := clientFrom(m).getByID("/v1/vpcs", d.Id(), &out)
			if err != nil {
				return diag.FromErr(err)
			}
			if !found {
				d.SetId("")
				return nil
			}
			_ = d.Set("vrf_id", out.VRFID)
			_ = d.Set("route_table_id", out.RouteTableID)
			return nil
		},
		DeleteContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			if err := clientFrom(m).do(http.MethodDelete, "/v1/vpcs/"+d.Id(), nil, nil); err != nil {
				return diag.FromErr(err)
			}
			d.SetId("")
			return nil
		},
		Schema: map[string]*schema.Schema{
			"name":             {Type: schema.TypeString, Required: true, ForceNew: true},
			"tenant_id":        {Type: schema.TypeString, Required: true, ForceNew: true},
			"cidr":             {Type: schema.TypeString, Required: true, ForceNew: true},
			"dns_zone":         {Type: schema.TypeString, Optional: true, ForceNew: true},
			"dns_reverse_zone": {Type: schema.TypeString, Optional: true, ForceNew: true},
			"vrf_id":           {Type: schema.TypeInt, Computed: true},
			"route_table_id":   {Type: schema.TypeString, Computed: true},
		},
	}
}

func resourceSubnet() *schema.Resource {
	return &schema.Resource{
		CreateContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			body := map[string]any{"id": d.Get("name"), "vpc_id": d.Get("vpc_id"), "name": d.Get("name"), "cidr": d.Get("cidr")}
			if v := d.Get("route_table_id").(string); v != "" {
				body["route_table_id"] = v
			}
			var out struct {
				ID  string `json:"id"`
				VNI int    `json:"vni"`
			}
			if err := clientFrom(m).do(http.MethodPost, "/v1/subnets", body, &out); err != nil {
				return diag.FromErr(err)
			}
			d.SetId(out.ID)
			_ = d.Set("vni", out.VNI)
			return nil
		},
		ReadContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			var out struct {
				VNI int `json:"vni"`
			}
			if err := clientFrom(m).do(http.MethodGet, "/v1/subnets/"+d.Id(), nil, &out); err != nil {
				if strings.Contains(err.Error(), "HTTP 404") {
					d.SetId("")
					return nil
				}
				return diag.FromErr(err)
			}
			_ = d.Set("vni", out.VNI)
			return nil
		},
		DeleteContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			if err := clientFrom(m).do(http.MethodDelete, "/v1/subnets/"+d.Id(), nil, nil); err != nil {
				return diag.FromErr(err)
			}
			d.SetId("")
			return nil
		},
		Schema: map[string]*schema.Schema{
			"name":           {Type: schema.TypeString, Required: true, ForceNew: true},
			"vpc_id":         {Type: schema.TypeString, Required: true, ForceNew: true},
			"cidr":           {Type: schema.TypeString, Required: true, ForceNew: true},
			"route_table_id": {Type: schema.TypeString, Optional: true, ForceNew: true},
			"vni":            {Type: schema.TypeInt, Computed: true},
		},
	}
}

func resourcePort() *schema.Resource {
	return &schema.Resource{
		CreateContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			binding := map[string]any{"type": d.Get("type"), "node": d.Get("node")}
			if v := d.Get("netns").(string); v != "" {
				binding["netns"] = v
			}
			if v := d.Get("ifname").(string); v != "" {
				binding["ifname"] = v
			}
			if v := d.Get("bridge").(string); v != "" {
				binding["bridge"] = v
			}
			if v := d.Get("host_ip").(string); v != "" {
				binding["host_ip"] = v
			}
			if v, ok := d.GetOk("host_routes"); ok {
				binding["host_routes"] = v.([]any)
			}
			if v, ok := d.GetOk("vpp_routes"); ok {
				binding["vpp_routes"] = v.([]any)
			}
			body := map[string]any{"id": d.Get("name"), "name": d.Get("name"), "subnet_id": d.Get("subnet_id"), "ip": d.Get("ip"), "mac": d.Get("mac"), "binding": binding}
			if v := d.Get("dns_name").(string); v != "" {
				body["dns_name"] = v
			}
			if v, ok := d.GetOk("security_groups"); ok {
				body["security_groups"] = v.(*schema.Set).List()
			}
			var out struct {
				ID  string `json:"id"`
				IP  string `json:"ip"`
				MAC string `json:"mac"`
			}
			if err := clientFrom(m).do(http.MethodPost, "/v1/ports", body, &out); err != nil {
				return diag.FromErr(err)
			}
			d.SetId(out.ID)
			_ = d.Set("ip", out.IP)
			_ = d.Set("mac", out.MAC)
			return nil
		},
		ReadContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			var out struct {
				IP  string `json:"ip"`
				MAC string `json:"mac"`
			}
			if err := clientFrom(m).do(http.MethodGet, "/v1/ports/"+d.Id(), nil, &out); err != nil {
				if strings.Contains(err.Error(), "HTTP 404") {
					d.SetId("")
					return nil
				}
				return diag.FromErr(err)
			}
			_ = d.Set("ip", out.IP)
			_ = d.Set("mac", out.MAC)
			return nil
		},
		DeleteContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			if err := clientFrom(m).do(http.MethodDelete, "/v1/ports/"+d.Id(), nil, nil); err != nil {
				return diag.FromErr(err)
			}
			d.SetId("")
			return nil
		},
		Schema: map[string]*schema.Schema{
			"name":            {Type: schema.TypeString, Required: true, ForceNew: true},
			"subnet_id":       {Type: schema.TypeString, Required: true, ForceNew: true},
			"node":            {Type: schema.TypeString, Required: true, ForceNew: true},
			"type":            {Type: schema.TypeString, Optional: true, Default: "netns", ForceNew: true},
			"netns":           {Type: schema.TypeString, Optional: true, ForceNew: true},
			"ifname":          {Type: schema.TypeString, Optional: true, ForceNew: true},
			"bridge":          {Type: schema.TypeString, Optional: true, ForceNew: true},
			"host_ip":         {Type: schema.TypeString, Optional: true, ForceNew: true},
			"host_routes":     {Type: schema.TypeList, Optional: true, Elem: &schema.Schema{Type: schema.TypeString}, ForceNew: true},
			"vpp_routes":      {Type: schema.TypeList, Optional: true, Elem: &schema.Schema{Type: schema.TypeString}, ForceNew: true},
			"dns_name":        {Type: schema.TypeString, Optional: true, ForceNew: true},
			"ip":              {Type: schema.TypeString, Optional: true, Computed: true, ForceNew: true},
			"mac":             {Type: schema.TypeString, Optional: true, Computed: true, ForceNew: true},
			"security_groups": {Type: schema.TypeSet, Optional: true, Elem: &schema.Schema{Type: schema.TypeString}, ForceNew: true},
		},
	}
}

type lbListenerOut struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
}

type lbBackendOut struct {
	PortID string `json:"port_id"`
	Weight int    `json:"weight,omitempty"`
}

type lbHealthCheckOut struct {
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

type lbOut struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	VPCID            string            `json:"vpc_id"`
	SubnetID         string            `json:"subnet_id"`
	VIP              string            `json:"vip"`
	EncapType        string            `json:"encap_type,omitempty"`
	DSCP             int               `json:"dscp,omitempty"`
	ClusterRef       string            `json:"cluster_ref,omitempty"`
	Namespace        string            `json:"namespace,omitempty"`
	Listeners        []lbListenerOut   `json:"listeners"`
	Backends         []lbBackendOut    `json:"backends,omitempty"`
	SecurityGroupIDs []string          `json:"security_group_ids,omitempty"`
	HealthCheck      *lbHealthCheckOut `json:"health_check,omitempty"`
}

func lbBodyFromResource(d *schema.ResourceData, includeID bool) map[string]any {
	body := map[string]any{
		"vpc_id": d.Get("vpc_id"), "subnet_id": d.Get("subnet_id"),
		"encap_type": d.Get("encap_type"), "cluster_ref": d.Get("cluster_ref"), "namespace": d.Get("namespace"),
	}
	if includeID {
		body["id"] = d.Get("name")
		body["name"] = d.Get("name")
	}
	if v := d.Get("vip").(string); v != "" {
		body["vip"] = v
	}
	if v := d.Get("dscp").(int); v != 0 {
		body["dscp"] = v
	}
	if v, ok := d.GetOk("listeners"); ok {
		listeners := make([]map[string]any, 0)
		for _, raw := range v.(*schema.Set).List() {
			m := raw.(map[string]any)
			listeners = append(listeners, map[string]any{"port": m["port"], "protocol": m["protocol"]})
		}
		body["listeners"] = listeners
	}
	if v, ok := d.GetOk("backends"); ok {
		backends := make([]map[string]any, 0)
		for _, raw := range v.(*schema.Set).List() {
			m := raw.(map[string]any)
			backends = append(backends, map[string]any{"port_id": m["port_id"], "weight": m["weight"]})
		}
		body["backends"] = backends
	}
	if v, ok := d.GetOk("security_groups"); ok {
		body["security_group_ids"] = v.(*schema.Set).List()
	}
	if v, ok := d.GetOk("health_check"); ok {
		list := v.([]any)
		if len(list) > 0 && list[0] != nil {
			m := list[0].(map[string]any)
			hc := map[string]any{
				"type": m["type"], "interval_seconds": m["interval_seconds"], "timeout_seconds": m["timeout_seconds"],
				"rise_count": m["rise_count"], "fall_count": m["fall_count"],
			}
			if p, _ := m["http_port"].(int); p != 0 {
				hc["http_port"] = p
			}
			if s, _ := m["http_path"].(string); s != "" {
				hc["http_path"] = s
			}
			if s, _ := m["http_method"].(string); s != "" {
				hc["http_method"] = s
			}
			if p, _ := m["tcp_port"].(int); p != 0 {
				hc["tcp_port"] = p
			}
			body["health_check"] = hc
		}
	}
	return body
}

func resourceLoadBalancer() *schema.Resource {
	return &schema.Resource{
		Importer: &schema.ResourceImporter{StateContext: schema.ImportStatePassthroughContext},
		CreateContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			var out lbOut
			if err := clientFrom(m).do(http.MethodPost, "/v1/load-balancers", lbBodyFromResource(d, true), &out); err != nil {
				return diag.FromErr(err)
			}
			d.SetId(out.ID)
			_ = d.Set("vip", out.VIP)
			return nil
		},
		ReadContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			var out lbOut
			if err := clientFrom(m).do(http.MethodGet, "/v1/load-balancers/"+d.Id(), nil, &out); err != nil {
				if strings.Contains(err.Error(), "HTTP 404") {
					d.SetId("")
					return nil
				}
				return diag.FromErr(err)
			}
			_ = d.Set("name", out.Name)
			_ = d.Set("vpc_id", out.VPCID)
			_ = d.Set("subnet_id", out.SubnetID)
			_ = d.Set("vip", out.VIP)
			_ = d.Set("encap_type", out.EncapType)
			_ = d.Set("dscp", out.DSCP)
			_ = d.Set("cluster_ref", out.ClusterRef)
			_ = d.Set("namespace", out.Namespace)
			listeners := make([]map[string]any, 0, len(out.Listeners))
			for _, l := range out.Listeners {
				listeners = append(listeners, map[string]any{"port": l.Port, "protocol": l.Protocol})
			}
			_ = d.Set("listeners", listeners)
			backends := make([]map[string]any, 0, len(out.Backends))
			for _, b := range out.Backends {
				backends = append(backends, map[string]any{"port_id": b.PortID, "weight": b.Weight})
			}
			_ = d.Set("backends", backends)
			_ = d.Set("security_groups", out.SecurityGroupIDs)
			if out.HealthCheck != nil {
				hc := map[string]any{
					"type": out.HealthCheck.Type, "interval_seconds": out.HealthCheck.IntervalSeconds,
					"timeout_seconds": out.HealthCheck.TimeoutSeconds, "rise_count": out.HealthCheck.RiseCount,
					"fall_count": out.HealthCheck.FallCount, "http_port": out.HealthCheck.HTTPPort,
					"http_path": out.HealthCheck.HTTPPath, "http_method": out.HealthCheck.HTTPMethod,
					"tcp_port": out.HealthCheck.TCPPort,
				}
				_ = d.Set("health_check", []any{hc})
			} else {
				_ = d.Set("health_check", []any{})
			}
			return nil
		},
		UpdateContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			var out lbOut
			if err := clientFrom(m).do(http.MethodPut, "/v1/load-balancers/"+d.Id(), lbBodyFromResource(d, false), &out); err != nil {
				return diag.FromErr(err)
			}
			_ = d.Set("vip", out.VIP)
			return nil
		},
		DeleteContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			if err := clientFrom(m).do(http.MethodDelete, "/v1/load-balancers/"+d.Id(), nil, nil); err != nil {
				if strings.Contains(err.Error(), "HTTP 404") {
					d.SetId("")
					return nil
				}
				return diag.FromErr(err)
			}
			d.SetId("")
			return nil
		},
		Schema: map[string]*schema.Schema{
			"name":        {Type: schema.TypeString, Required: true, ForceNew: true},
			"vpc_id":      {Type: schema.TypeString, Required: true, ForceNew: true},
			"subnet_id":   {Type: schema.TypeString, Required: true, ForceNew: true},
			"vip":         {Type: schema.TypeString, Optional: true, Computed: true, ForceNew: true},
			"encap_type":  {Type: schema.TypeString, Optional: true, Default: "L3DSR"},
			"dscp":        {Type: schema.TypeInt, Optional: true, Default: 0},
			"cluster_ref": {Type: schema.TypeString, Optional: true, Default: "default"},
			"namespace":   {Type: schema.TypeString, Optional: true, Default: "default"},
			"listeners": {
				Type: schema.TypeSet, Required: true,
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"port":     {Type: schema.TypeInt, Required: true},
					"protocol": {Type: schema.TypeString, Required: true},
				}},
			},
			"backends": {
				Type: schema.TypeSet, Optional: true,
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"port_id": {Type: schema.TypeString, Required: true},
					"weight":  {Type: schema.TypeInt, Optional: true, Default: 1},
				}},
			},
			"security_groups": {Type: schema.TypeSet, Optional: true, Elem: &schema.Schema{Type: schema.TypeString}},
			"health_check": {
				Type: schema.TypeList, Optional: true, MaxItems: 1,
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"type":             {Type: schema.TypeString, Required: true},
					"interval_seconds": {Type: schema.TypeInt, Optional: true, Default: 5},
					"timeout_seconds":  {Type: schema.TypeInt, Optional: true, Default: 3},
					"rise_count":       {Type: schema.TypeInt, Optional: true, Default: 3},
					"fall_count":       {Type: schema.TypeInt, Optional: true, Default: 2},
					"http_port":        {Type: schema.TypeInt, Optional: true},
					"http_path":        {Type: schema.TypeString, Optional: true, Default: "/"},
					"http_method":      {Type: schema.TypeString, Optional: true, Default: "GET"},
					"tcp_port":         {Type: schema.TypeInt, Optional: true},
				}},
			},
		},
	}
}

func rulesSchema() *schema.Schema {
	return &schema.Schema{Type: schema.TypeList, Optional: true, Elem: &schema.Resource{Schema: map[string]*schema.Schema{
		"protocol":  {Type: schema.TypeString, Required: true},
		"cidr":      {Type: schema.TypeString, Required: true},
		"from_port": {Type: schema.TypeInt, Optional: true},
		"to_port":   {Type: schema.TypeInt, Optional: true},
	}}}
}

func resourceSecurityGroup() *schema.Resource {
	return &schema.Resource{
		CreateContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			body := map[string]any{"id": d.Get("name"), "tenant_id": d.Get("tenant_id"), "vpc_id": d.Get("vpc_id"), "name": d.Get("name"), "ingress": d.Get("ingress"), "egress": d.Get("egress")}
			if err := clientFrom(m).do(http.MethodPost, "/v1/security-groups", body, nil); err != nil {
				return diag.FromErr(err)
			}
			d.SetId(d.Get("name").(string))
			return nil
		},
		ReadContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			var out map[string]any
			found, err := clientFrom(m).getByID("/v1/security-groups", d.Id(), &out)
			if err != nil {
				return diag.FromErr(err)
			}
			if !found {
				d.SetId("")
			}
			return nil
		},
		UpdateContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			body := map[string]any{"ingress": d.Get("ingress"), "egress": d.Get("egress")}
			if err := clientFrom(m).do(http.MethodPut, "/v1/security-groups/"+d.Id(), body, nil); err != nil {
				return diag.FromErr(err)
			}
			return nil
		},
		DeleteContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			if err := clientFrom(m).do(http.MethodDelete, "/v1/security-groups/"+d.Id(), nil, nil); err != nil {
				return diag.FromErr(err)
			}
			d.SetId("")
			return nil
		},
		Schema: map[string]*schema.Schema{
			"name":      {Type: schema.TypeString, Required: true, ForceNew: true},
			"tenant_id": {Type: schema.TypeString, Required: true, ForceNew: true},
			"vpc_id":    {Type: schema.TypeString, Required: true, ForceNew: true},
			"ingress":   rulesSchema(),
			"egress":    rulesSchema(),
		},
	}
}

func resourceRouteTable() *schema.Resource {
	routes := &schema.Schema{Type: schema.TypeList, Optional: true, Elem: &schema.Resource{Schema: map[string]*schema.Schema{
		"destination": {Type: schema.TypeString, Required: true},
		"target":      {Type: schema.TypeString, Required: true},
	}}}
	return &schema.Resource{
		CreateContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			body := map[string]any{"id": d.Get("name"), "vpc_id": d.Get("vpc_id"), "routes": d.Get("routes")}
			if err := clientFrom(m).do(http.MethodPost, "/v1/route-tables", body, nil); err != nil {
				return diag.FromErr(err)
			}
			d.SetId(d.Get("name").(string))
			return nil
		},
		ReadContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			var out map[string]any
			found, err := clientFrom(m).getByID("/v1/route-tables", d.Id(), &out)
			if err != nil {
				return diag.FromErr(err)
			}
			if !found {
				d.SetId("")
			}
			return nil
		},
		UpdateContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			if err := clientFrom(m).do(http.MethodPut, "/v1/route-tables/"+d.Id(), map[string]any{"routes": d.Get("routes")}, nil); err != nil {
				return diag.FromErr(err)
			}
			return nil
		},
		DeleteContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			if err := clientFrom(m).do(http.MethodDelete, "/v1/route-tables/"+d.Id(), nil, nil); err != nil {
				return diag.FromErr(err)
			}
			d.SetId("")
			return nil
		},
		Schema: map[string]*schema.Schema{
			"name":   {Type: schema.TypeString, Required: true, ForceNew: true},
			"vpc_id": {Type: schema.TypeString, Required: true, ForceNew: true},
			"routes": routes,
		},
	}
}

func resourcePeering() *schema.Resource {
	return &schema.Resource{
		CreateContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			c := clientFrom(m)
			body := map[string]any{"id": d.Get("name"), "requester_vpc_id": d.Get("requester_vpc_id"), "accepter_vpc_id": d.Get("accepter_vpc_id")}
			if err := c.do(http.MethodPost, "/v1/peerings", body, nil); err != nil {
				return diag.FromErr(err)
			}
			d.SetId(d.Get("name").(string))
			if d.Get("auto_accept").(bool) {
				if err := c.do(http.MethodPost, "/v1/peerings/"+d.Id()+"/accept", nil, nil); err != nil {
					return diag.FromErr(err)
				}
			}
			return nil
		},
		ReadContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			var out struct {
				Status string `json:"status"`
			}
			found, err := clientFrom(m).getByID("/v1/peerings", d.Id(), &out)
			if err != nil {
				return diag.FromErr(err)
			}
			if !found {
				d.SetId("")
				return nil
			}
			_ = d.Set("status", out.Status)
			return nil
		},
		DeleteContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			if err := clientFrom(m).do(http.MethodDelete, "/v1/peerings/"+d.Id(), nil, nil); err != nil {
				return diag.FromErr(err)
			}
			d.SetId("")
			return nil
		},
		Schema: map[string]*schema.Schema{
			"name":             {Type: schema.TypeString, Required: true, ForceNew: true},
			"requester_vpc_id": {Type: schema.TypeString, Required: true, ForceNew: true},
			"accepter_vpc_id":  {Type: schema.TypeString, Required: true, ForceNew: true},
			"auto_accept":      {Type: schema.TypeBool, Optional: true, Default: true, ForceNew: true},
			"status":           {Type: schema.TypeString, Computed: true},
		},
	}
}

func resourceFloatingIP() *schema.Resource {
	return &schema.Resource{
		CreateContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			body := map[string]any{"id": d.Get("name"), "external_ip": d.Get("external_ip"), "port_id": d.Get("port_id")}
			if err := clientFrom(m).do(http.MethodPost, "/v1/floating-ips", body, nil); err != nil {
				return diag.FromErr(err)
			}
			d.SetId(d.Get("name").(string))
			return nil
		},
		ReadContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			var out map[string]any
			found, err := clientFrom(m).getByID("/v1/floating-ips", d.Id(), &out)
			if err != nil {
				return diag.FromErr(err)
			}
			if !found {
				d.SetId("")
			}
			return nil
		},
		DeleteContext: func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
			if err := clientFrom(m).do(http.MethodDelete, "/v1/floating-ips/"+d.Id(), nil, nil); err != nil {
				return diag.FromErr(err)
			}
			d.SetId("")
			return nil
		},
		Schema: map[string]*schema.Schema{
			"name":        {Type: schema.TypeString, Required: true, ForceNew: true},
			"external_ip": {Type: schema.TypeString, Required: true, ForceNew: true},
			"port_id":     {Type: schema.TypeString, Required: true, ForceNew: true},
		},
	}
}
