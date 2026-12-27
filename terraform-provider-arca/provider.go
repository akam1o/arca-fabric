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
