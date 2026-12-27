package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/akam1o/arca-fabric/internal/tlsutil"
)

type client struct {
	base  string
	token string
	http  *http.Client
}

func (c *client) do(method, path string, body any, out any) error {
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

func (c *client) print(method, path string, body any) error {
	var raw json.RawMessage
	if err := c.do(method, path, body, &raw); err != nil {
		return err
	}
	if len(raw) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	pretty, _ := json.MarshalIndent(v, "", "  ")
	fmt.Println(string(pretty))
	return nil
}

func main() {
	fs := flag.NewFlagSet("fabricctl", flag.ContinueOnError)
	server := fs.String("server", "http://127.0.0.1:8080", "controller URL")
	token := fs.String("token", os.Getenv("FABRIC_TOKEN"), "bearer token")
	tlsCA := fs.String("tls-ca", os.Getenv("FABRIC_TLS_CA"), "CA bundle for verifying the controller (enables TLS)")
	tlsCert := fs.String("tls-cert", os.Getenv("FABRIC_TLS_CERT"), "client certificate for mTLS")
	tlsKey := fs.String("tls-key", os.Getenv("FABRIC_TLS_KEY"), "client private key for mTLS")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: fabricctl [--server URL] [--token TOKEN] <resource> <action> [flags]")
		fmt.Fprintln(os.Stderr, "resources: node, tenant, credential, vpc, subnet, port, security-group, route-table, gateway, state")
	}
	_ = fs.Parse(os.Args[1:])
	args := fs.Args()
	if len(args) == 0 {
		fs.Usage()
		os.Exit(2)
	}
	tlsCfg, err := tlsutil.ClientConfig(*tlsCA, *tlsCert, *tlsKey)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	httpClient := &http.Client{Timeout: 15 * time.Second}
	if tlsCfg != nil {
		httpClient.Transport = &http.Transport{TLSClientConfig: tlsCfg}
	}
	c := &client{base: strings.TrimRight(*server, "/"), token: *token, http: httpClient}
	if args[0] == "state" && len(args) == 1 {
		if err := run(c, "state", "", nil); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	}
	if len(args) < 2 {
		fs.Usage()
		os.Exit(2)
	}
	resource, action := args[0], args[1]
	rest := args[2:]
	if err := run(c, resource, action, rest); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(c *client, resource, action string, args []string) error {
	switch resource {
	case "state":
		return c.print(http.MethodGet, "/v1/state", nil)
	case "node":
		return runNode(c, action, args)
	case "tenant":
		return runTenant(c, action, args)
	case "credential":
		return runCredential(c, action, args)
	case "vpc":
		return runVPC(c, action, args)
	case "subnet":
		return runSubnet(c, action, args)
	case "port":
		return runPort(c, action, args)
	case "security-group", "sg":
		return runSecurityGroup(c, action, args)
	case "route-table", "rt":
		return runRouteTable(c, action, args)
	case "gateway":
		return runGateway(c, action, args)
	case "evpn":
		return runEVPN(c, action, args)
	case "peering":
		return runPeering(c, action, args)
	case "floating-ip", "fip":
		return runFloatingIP(c, action, args)
	case "dns":
		return runDNS(c, action, args)
	case "lb", "load-balancer":
		return runLB(c, action, args)
	default:
		return fmt.Errorf("unknown resource %q", resource)
	}
}

func runFloatingIP(c *client, action string, args []string) error {
	switch action {
	case "list":
		return c.print(http.MethodGet, "/v1/floating-ips", nil)
	case "delete":
		if len(args) != 1 {
			return fmt.Errorf("usage: fabricctl floating-ip delete <id>")
		}
		return c.print(http.MethodDelete, "/v1/floating-ips/"+args[0], nil)
	case "create":
		fs := flag.NewFlagSet("floating-ip create", flag.ContinueOnError)
		external := fs.String("external-ip", "", "external IPv4 address")
		port := fs.String("port", "", "internal port id")
		pos, err := parseFlexible(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 || *external == "" || *port == "" {
			return fmt.Errorf("usage: fabricctl floating-ip create <id> --external-ip <ip> --port <port>")
		}
		return c.print(http.MethodPost, "/v1/floating-ips", map[string]any{
			"id": pos[0], "external_ip": *external, "port_id": *port,
		})
	default:
		return fmt.Errorf("unknown floating-ip action %q", action)
	}
}

func runPeering(c *client, action string, args []string) error {
	switch action {
	case "list":
		return c.print(http.MethodGet, "/v1/peerings", nil)
	case "accept":
		if len(args) != 1 {
			return fmt.Errorf("usage: fabricctl peering accept <id>")
		}
		return c.print(http.MethodPost, "/v1/peerings/"+args[0]+"/accept", nil)
	case "delete":
		if len(args) != 1 {
			return fmt.Errorf("usage: fabricctl peering delete <id>")
		}
		return c.print(http.MethodDelete, "/v1/peerings/"+args[0], nil)
	case "create":
		fs := flag.NewFlagSet("peering create", flag.ContinueOnError)
		requester := fs.String("requester", "", "requester VPC id")
		accepter := fs.String("accepter", "", "accepter VPC id")
		pos, err := parseFlexible(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 || *requester == "" || *accepter == "" {
			return fmt.Errorf("usage: fabricctl peering create <id> --requester <vpc> --accepter <vpc>")
		}
		return c.print(http.MethodPost, "/v1/peerings", map[string]any{
			"id": pos[0], "requester_vpc_id": *requester, "accepter_vpc_id": *accepter,
		})
	default:
		return fmt.Errorf("unknown peering action %q", action)
	}
}

func runEVPN(c *client, action string, args []string) error {
	switch action {
	case "show":
		return c.print(http.MethodGet, "/v1/evpn", nil)
	case "enable":
		fs := flag.NewFlagSet("evpn enable", flag.ContinueOnError)
		asn := fs.Int("asn", 65000, "BGP autonomous system number")
		if _, err := parseFlexible(fs, args); err != nil {
			return err
		}
		return c.print(http.MethodPut, "/v1/evpn", map[string]any{"enabled": true, "asn": *asn})
	case "disable":
		return c.print(http.MethodPut, "/v1/evpn", map[string]any{"enabled": false})
	default:
		return fmt.Errorf("unknown evpn action %q", action)
	}
}

func runGateway(c *client, action string, args []string) error {
	switch action {
	case "list":
		return c.print(http.MethodGet, "/v1/gateways", nil)
	case "delete":
		if len(args) != 1 {
			return fmt.Errorf("usage: fabricctl gateway delete <id>")
		}
		return c.print(http.MethodDelete, "/v1/gateways/"+args[0], nil)
	case "create":
		fs := flag.NewFlagSet("gateway create", flag.ContinueOnError)
		vpc := fs.String("vpc", "", "VPC id")
		subnet := fs.String("transit-subnet", "", "transit subnet id")
		routerIP := fs.String("router-ip", "", "arca-router inside interface IP")
		pos, err := parseFlexible(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 || *vpc == "" || *subnet == "" || *routerIP == "" {
			return fmt.Errorf("usage: fabricctl gateway create <id> --vpc <vpc> --transit-subnet <subnet> --router-ip <ip>")
		}
		return c.print(http.MethodPost, "/v1/gateways", map[string]any{
			"id": pos[0], "vpc_id": *vpc, "transit_subnet_id": *subnet, "router_ip": *routerIP,
		})
	default:
		return fmt.Errorf("unknown gateway action %q", action)
	}
}

type sgRule struct {
	Protocol string `json:"protocol"`
	CIDR     string `json:"cidr"`
	FromPort int    `json:"from_port,omitempty"`
	ToPort   int    `json:"to_port,omitempty"`
}

func parseRules(spec string) ([]sgRule, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return []sgRule{}, nil
	}
	var out []sgRule
	for _, part := range strings.Split(spec, ",") {
		fields := strings.Split(strings.TrimSpace(part), ":")
		if len(fields) != 3 {
			return nil, fmt.Errorf("invalid rule %q (want protocol:port[-port]:cidr)", part)
		}
		proto := strings.ToLower(strings.TrimSpace(fields[0]))
		portSpec := strings.TrimSpace(fields[1])
		cidr := strings.TrimSpace(fields[2])
		from, to := 0, 0
		if proto == "tcp" || proto == "udp" || proto == "sctp" {
			if portSpec != "" && portSpec != "0" {
				if idx := strings.Index(portSpec, "-"); idx >= 0 {
					a, err := strconv.Atoi(portSpec[:idx])
					if err != nil {
						return nil, fmt.Errorf("invalid port range %q", portSpec)
					}
					b, err := strconv.Atoi(portSpec[idx+1:])
					if err != nil {
						return nil, fmt.Errorf("invalid port range %q", portSpec)
					}
					from, to = a, b
				} else {
					p, err := strconv.Atoi(portSpec)
					if err != nil {
						return nil, fmt.Errorf("invalid port %q", portSpec)
					}
					from, to = p, p
				}
			}
		}
		out = append(out, sgRule{Protocol: proto, CIDR: cidr, FromPort: from, ToPort: to})
	}
	return out, nil
}

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

func buildRoutes(blackholes, specs []string) ([]map[string]string, error) {
	routes := make([]map[string]string, 0, len(blackholes)+len(specs))
	for _, cidr := range blackholes {
		routes = append(routes, map[string]string{"destination": cidr, "target": "blackhole"})
	}
	for _, spec := range specs {
		parts := strings.SplitN(spec, "=", 2)
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			return nil, fmt.Errorf("invalid route %q (want cidr=target)", spec)
		}
		routes = append(routes, map[string]string{"destination": strings.TrimSpace(parts[0]), "target": strings.TrimSpace(parts[1])})
	}
	return routes, nil
}

func runSecurityGroup(c *client, action string, args []string) error {
	switch action {
	case "list":
		return c.print(http.MethodGet, "/v1/security-groups", nil)
	case "delete":
		if len(args) != 1 {
			return fmt.Errorf("usage: fabricctl security-group delete <id>")
		}
		return c.print(http.MethodDelete, "/v1/security-groups/"+args[0], nil)
	case "create":
		fs := flag.NewFlagSet("security-group create", flag.ContinueOnError)
		tenant := fs.String("tenant", "", "tenant id")
		vpc := fs.String("vpc", "", "VPC id")
		name := fs.String("name", "", "display name")
		ingress := fs.String("ingress", "", "rules: proto:port[-port]:cidr,...")
		egress := fs.String("egress", "", "rules: proto:port[-port]:cidr,...")
		pos, err := parseFlexible(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 || *tenant == "" || *vpc == "" {
			return fmt.Errorf("usage: fabricctl security-group create <id> --tenant <tenant> --vpc <vpc> [--ingress RULES] [--egress RULES]")
		}
		in, err := parseRules(*ingress)
		if err != nil {
			return err
		}
		out, err := parseRules(*egress)
		if err != nil {
			return err
		}
		return c.print(http.MethodPost, "/v1/security-groups", map[string]any{
			"id": pos[0], "tenant_id": *tenant, "vpc_id": *vpc, "name": *name, "ingress": in, "egress": out,
		})
	case "update":
		fs := flag.NewFlagSet("security-group update", flag.ContinueOnError)
		ingress := fs.String("ingress", "", "rules: proto:port[-port]:cidr,...")
		egress := fs.String("egress", "", "rules: proto:port[-port]:cidr,...")
		pos, err := parseFlexible(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 {
			return fmt.Errorf("usage: fabricctl security-group update <id> [--ingress RULES] [--egress RULES]")
		}
		in, err := parseRules(*ingress)
		if err != nil {
			return err
		}
		out, err := parseRules(*egress)
		if err != nil {
			return err
		}
		return c.print(http.MethodPut, "/v1/security-groups/"+pos[0], map[string]any{"ingress": in, "egress": out})
	default:
		return fmt.Errorf("unknown security-group action %q", action)
	}
}

func runRouteTable(c *client, action string, args []string) error {
	switch action {
	case "list":
		return c.print(http.MethodGet, "/v1/route-tables", nil)
	case "delete":
		if len(args) != 1 {
			return fmt.Errorf("usage: fabricctl route-table delete <id>")
		}
		return c.print(http.MethodDelete, "/v1/route-tables/"+args[0], nil)
	case "create":
		fs := flag.NewFlagSet("route-table create", flag.ContinueOnError)
		vpc := fs.String("vpc", "", "VPC id")
		var blackholes, routeSpecs stringList
		fs.Var(&blackholes, "blackhole", "blackhole destination CIDR (repeatable)")
		fs.Var(&routeSpecs, "route", "route cidr=target (repeatable), target local|blackhole|peering:<id>")
		pos, err := parseFlexible(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 || *vpc == "" {
			return fmt.Errorf("usage: fabricctl route-table create <id> --vpc <vpc> [--blackhole CIDR]... [--route CIDR=TARGET]...")
		}
		routes, err := buildRoutes(blackholes, routeSpecs)
		if err != nil {
			return err
		}
		return c.print(http.MethodPost, "/v1/route-tables", map[string]any{"id": pos[0], "vpc_id": *vpc, "routes": routes})
	case "update":
		fs := flag.NewFlagSet("route-table update", flag.ContinueOnError)
		var blackholes, routeSpecs stringList
		fs.Var(&blackholes, "blackhole", "blackhole destination CIDR (repeatable)")
		fs.Var(&routeSpecs, "route", "route cidr=target (repeatable), target local|blackhole|peering:<id>")
		pos, err := parseFlexible(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 {
			return fmt.Errorf("usage: fabricctl route-table update <id> [--blackhole CIDR]... [--route CIDR=TARGET]...")
		}
		routes, err := buildRoutes(blackholes, routeSpecs)
		if err != nil {
			return err
		}
		return c.print(http.MethodPut, "/v1/route-tables/"+pos[0], map[string]any{"routes": routes})
	default:
		return fmt.Errorf("unknown route-table action %q", action)
	}
}

func parseFlexible(fs *flag.FlagSet, args []string) ([]string, error) {
	var flagArgs, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && a != "-" {
			flagArgs = append(flagArgs, a)
			name := strings.TrimLeft(a, "-")
			if idx := strings.Index(name, "="); idx >= 0 {
				continue
			}
			f := fs.Lookup(name)
			if f == nil {
				continue
			}
			if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
				continue
			}
			if i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
		} else {
			pos = append(pos, a)
		}
	}
	if err := fs.Parse(flagArgs); err != nil {
		return nil, err
	}
	return append(pos, fs.Args()...), nil
}

func runNode(c *client, action string, args []string) error {
	switch action {
	case "list":
		return c.print(http.MethodGet, "/v1/nodes", nil)
	case "add":
		fs := flag.NewFlagSet("node add", flag.ContinueOnError)
		ip := fs.String("ip", "", "underlay IP")
		mgmt := fs.String("management-ip", "", "management IP for BGP EVPN peering")
		hostname := fs.String("hostname", "", "node hostname for node-independent CNI")
		prefix := fs.Int("prefix", 30, "underlay prefix length")
		pos, err := parseFlexible(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 || *ip == "" {
			return fmt.Errorf("usage: fabricctl node add <name> --ip <ip> [--management-ip IP] [--prefix 30]")
		}
		body := map[string]any{"name": pos[0], "underlay_ip": *ip, "prefix_len": *prefix}
		if *mgmt != "" {
			body["management_ip"] = *mgmt
		}
		if *hostname != "" {
			body["hostname"] = *hostname
		}
		return c.print(http.MethodPost, "/v1/nodes", body)
	case "update":
		fs := flag.NewFlagSet("node update", flag.ContinueOnError)
		mgmt := fs.String("management-ip", "", "management IP for BGP EVPN peering")
		hostname := fs.String("hostname", "", "node hostname for node-independent CNI")
		underlay := fs.String("underlay-ip", "", "underlay VTEP IP")
		prefix := fs.Int("prefix", 0, "underlay prefix length")
		pos, err := parseFlexible(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 || (*mgmt == "" && *underlay == "" && *hostname == "" && *prefix == 0) {
			return fmt.Errorf("usage: fabricctl node update <name> [--management-ip <ip>] [--hostname <name>] [--underlay-ip <ip>] [--prefix <len>]")
		}
		body := map[string]any{}
		if *mgmt != "" {
			body["management_ip"] = *mgmt
		}
		if *hostname != "" {
			body["hostname"] = *hostname
		}
		if *underlay != "" {
			body["underlay_ip"] = *underlay
		}
		if *prefix != 0 {
			body["prefix_len"] = *prefix
		}
		return c.print(http.MethodPut, "/v1/nodes/"+pos[0], body)
	case "desired":
		if len(args) != 1 {
			return fmt.Errorf("usage: fabricctl node desired <name>")
		}
		return c.print(http.MethodGet, "/v1/nodes/"+args[0]+"/desired", nil)
	default:
		return fmt.Errorf("unknown node action %q", action)
	}
}

func runTenant(c *client, action string, args []string) error {
	switch action {
	case "list":
		return c.print(http.MethodGet, "/v1/tenants", nil)
	case "create":
		fs := flag.NewFlagSet("tenant create", flag.ContinueOnError)
		name := fs.String("name", "", "display name")
		pos, err := parseFlexible(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 {
			return fmt.Errorf("usage: fabricctl tenant create <id> [--name NAME]")
		}
		return c.print(http.MethodPost, "/v1/tenants", map[string]any{"id": pos[0], "name": *name})
	case "delete":
		if len(args) != 1 {
			return fmt.Errorf("usage: fabricctl tenant delete <id>")
		}
		return c.print(http.MethodDelete, "/v1/tenants/"+args[0], nil)
	default:
		return fmt.Errorf("unknown tenant action %q", action)
	}
}

func parseLBFlags(action string, args []string, needID bool) (string, map[string]any, error) {
	fs := flag.NewFlagSet("lb "+action, flag.ContinueOnError)
	vpc := fs.String("vpc", "", "VPC id")
	subnet := fs.String("subnet", "", "subnet id for VIP allocation")
	vip := fs.String("vip", "", "specific VIP IPv4 address (optional)")
	name := fs.String("name", "", "display name")
	encap := fs.String("encap-type", "L3DSR", "encapsulation: L3DSR, GRE4, or NAT4")
	dscp := fs.Int("dscp", 0, "DSCP override for L3DSR (0 uses default)")
	clusterRef := fs.String("cluster-ref", "default", "arca-lb LBCluster name")
	namespace := fs.String("namespace", "default", "arca-lb namespace")
	var listeners, backends, sgs stringList
	fs.Var(&listeners, "listener", "listener PORT/PROTO (repeatable, e.g. 80/TCP)")
	fs.Var(&backends, "backend", "backend port id[:weight] (repeatable)")
	fs.Var(&sgs, "sg", "security group id for VIP traffic (repeatable)")
	hcType := fs.String("hc-type", "", "health check type: http, https, tcp, tls-hello, ping")
	hcPort := fs.Int("hc-port", 0, "health check HTTP/TCP port")
	hcPath := fs.String("hc-path", "/", "health check HTTP path")
	hcMethod := fs.String("hc-method", "GET", "health check HTTP method")
	hcInterval := fs.Int("hc-interval", 5, "health check interval seconds")
	hcTimeout := fs.Int("hc-timeout", 3, "health check timeout seconds")
	hcRise := fs.Int("hc-rise", 3, "health check rise count")
	hcFall := fs.Int("hc-fall", 2, "health check fall count")
	pos, err := parseFlexible(fs, args)
	if err != nil {
		return "", nil, err
	}
	id := ""
	if needID {
		if len(pos) != 1 {
			return "", nil, fmt.Errorf("usage: fabricctl lb %s <id> ...", action)
		}
		id = pos[0]
	} else if len(pos) > 1 {
		return "", nil, fmt.Errorf("too many positional arguments")
	} else if len(pos) == 1 {
		id = pos[0]
	}
	body := map[string]any{}
	if id != "" {
		body["id"] = id
	}
	if *name != "" {
		body["name"] = *name
	}
	if *vpc != "" {
		body["vpc_id"] = *vpc
	}
	if *subnet != "" {
		body["subnet_id"] = *subnet
	}
	if *vip != "" {
		body["vip"] = *vip
	}
	if *encap != "" {
		body["encap_type"] = *encap
	}
	if *dscp != 0 {
		body["dscp"] = *dscp
	}
	if *clusterRef != "" {
		body["cluster_ref"] = *clusterRef
	}
	if *namespace != "" {
		body["namespace"] = *namespace
	}
	if len(listeners) > 0 {
		ls := make([]map[string]any, 0, len(listeners))
		for _, spec := range listeners {
			parts := strings.SplitN(spec, "/", 2)
			if len(parts) != 2 {
				return "", nil, fmt.Errorf("invalid listener %q (want PORT/PROTO)", spec)
			}
			port, err := strconv.Atoi(parts[0])
			if err != nil {
				return "", nil, fmt.Errorf("invalid listener port %q", parts[0])
			}
			ls = append(ls, map[string]any{"port": port, "protocol": strings.ToUpper(parts[1])})
		}
		body["listeners"] = ls
	}
	if len(backends) > 0 {
		bs := make([]map[string]any, 0, len(backends))
		for _, spec := range backends {
			parts := strings.SplitN(spec, ":", 2)
			weight := 1
			if len(parts) == 2 {
				w, err := strconv.Atoi(parts[1])
				if err != nil {
					return "", nil, fmt.Errorf("invalid backend weight %q", parts[1])
				}
				weight = w
			}
			bs = append(bs, map[string]any{"port_id": parts[0], "weight": weight})
		}
		body["backends"] = bs
	}
	if len(sgs) > 0 {
		body["security_group_ids"] = []string(sgs)
	}
	if *hcType != "" {
		hc := map[string]any{
			"type": *hcType, "interval_seconds": *hcInterval, "timeout_seconds": *hcTimeout,
			"rise_count": *hcRise, "fall_count": *hcFall,
		}
		lower := strings.ToLower(*hcType)
		if lower == "http" || lower == "https" {
			hc["http_port"] = *hcPort
			hc["http_path"] = *hcPath
			hc["http_method"] = strings.ToUpper(*hcMethod)
		} else if lower == "tcp" || lower == "tls-hello" {
			hc["tcp_port"] = *hcPort
		}
		body["health_check"] = hc
	}
	return id, body, nil
}

func runLB(c *client, action string, args []string) error {
	switch action {
	case "status":
		return c.print(http.MethodGet, "/v1/lb/status", nil)
	case "list":
		return c.print(http.MethodGet, "/v1/load-balancers", nil)
	case "get":
		if len(args) != 1 {
			return fmt.Errorf("usage: fabricctl lb get <id>")
		}
		return c.print(http.MethodGet, "/v1/load-balancers/"+args[0], nil)
	case "delete":
		if len(args) != 1 {
			return fmt.Errorf("usage: fabricctl lb delete <id>")
		}
		return c.print(http.MethodDelete, "/v1/load-balancers/"+args[0], nil)
	case "create":
		_, body, err := parseLBFlags(action, args, true)
		if err != nil {
			return err
		}
		if body["vpc_id"] == nil || body["subnet_id"] == nil || body["listeners"] == nil {
			return fmt.Errorf("usage: fabricctl lb create <id> --vpc <vpc> --subnet <subnet> --listener PORT/PROTO [--backend PORTID[:WEIGHT]]...")
		}
		return c.print(http.MethodPost, "/v1/load-balancers", body)
	case "update":
		id, body, err := parseLBFlags(action, args, true)
		if err != nil {
			return err
		}
		if body["listeners"] == nil {
			return fmt.Errorf("usage: fabricctl lb update <id> --listener PORT/PROTO [--backend PORTID[:WEIGHT]]...")
		}
		return c.print(http.MethodPut, "/v1/load-balancers/"+id, body)
	default:
		return fmt.Errorf("unknown lb action %q", action)
	}
}

func runDNS(c *client, action string, args []string) error {
	switch action {
	case "status":
		return c.print(http.MethodGet, "/v1/dns/status", nil)
	default:
		return fmt.Errorf("unknown dns action %q", action)
	}
}

func runCredential(c *client, action string, args []string) error {
	switch action {
	case "list":
		return c.print(http.MethodGet, "/v1/credentials", nil)
	case "create":
		fs := flag.NewFlagSet("credential create", flag.ContinueOnError)
		role := fs.String("role", "tenant", "role: admin, tenant, or agent")
		tenant := fs.String("tenant", "", "tenant id (required for tenant role)")
		node := fs.String("node", "", "node name (optional for agent role)")
		name := fs.String("name", "", "display name")
		pos, err := parseFlexible(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 {
			return fmt.Errorf("usage: fabricctl credential create <id> --role tenant --tenant <tenant> [--name NAME]")
		}
		body := map[string]any{"id": pos[0], "role": *role, "name": *name}
		if *tenant != "" {
			body["tenant_id"] = *tenant
		}
		if *node != "" {
			body["node"] = *node
		}
		return c.print(http.MethodPost, "/v1/credentials", body)
	case "rotate":
		if len(args) != 1 {
			return fmt.Errorf("usage: fabricctl credential rotate <id>")
		}
		return c.print(http.MethodPost, "/v1/credentials/"+args[0]+"/rotate", nil)
	case "delete":
		if len(args) != 1 {
			return fmt.Errorf("usage: fabricctl credential delete <id>")
		}
		return c.print(http.MethodDelete, "/v1/credentials/"+args[0], nil)
	default:
		return fmt.Errorf("unknown credential action %q", action)
	}
}

func runVPC(c *client, action string, args []string) error {
	switch action {
	case "list":
		return c.print(http.MethodGet, "/v1/vpcs", nil)
	case "create":
		fs := flag.NewFlagSet("vpc create", flag.ContinueOnError)
		tenant := fs.String("tenant", "", "tenant id")
		cidr := fs.String("cidr", "", "IPv4 CIDR")
		name := fs.String("name", "", "display name")
		dnsZone := fs.String("dns-zone", "", "private DNS zone for the VPC (e.g. vpc-a.internal.)")
		dnsReverse := fs.String("dns-reverse-zone", "", "reverse DNS zone for PTR records (e.g. 1.40.10.in-addr.arpa.)")
		dnsProvider := fs.String("dns-provider", "", "configured DNS provider name (default: controller default)")
		pos, err := parseFlexible(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 || *tenant == "" || *cidr == "" {
			return fmt.Errorf("usage: fabricctl vpc create <id> --tenant <tenant> --cidr <cidr> [--name NAME] [--dns-zone ZONE] [--dns-reverse-zone ZONE] [--dns-provider NAME]")
		}
		body := map[string]any{"id": pos[0], "tenant_id": *tenant, "cidr": *cidr, "name": *name}
		if *dnsZone != "" {
			body["dns_zone"] = *dnsZone
		}
		if *dnsReverse != "" {
			body["dns_reverse_zone"] = *dnsReverse
		}
		if *dnsProvider != "" {
			body["dns_provider"] = *dnsProvider
		}
		return c.print(http.MethodPost, "/v1/vpcs", body)
	case "delete":
		if len(args) != 1 {
			return fmt.Errorf("usage: fabricctl vpc delete <id>")
		}
		return c.print(http.MethodDelete, "/v1/vpcs/"+args[0], nil)
	default:
		return fmt.Errorf("unknown vpc action %q", action)
	}
}

func runSubnet(c *client, action string, args []string) error {
	switch action {
	case "list":
		return c.print(http.MethodGet, "/v1/subnets", nil)
	case "create":
		fs := flag.NewFlagSet("subnet create", flag.ContinueOnError)
		vpc := fs.String("vpc", "", "VPC id")
		cidr := fs.String("cidr", "", "IPv4 CIDR")
		name := fs.String("name", "", "display name")
		rt := fs.String("route-table", "", "route table id (defaults to the VPC main table)")
		pos, err := parseFlexible(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 || *vpc == "" || *cidr == "" {
			return fmt.Errorf("usage: fabricctl subnet create <id> --vpc <vpc> --cidr <cidr> [--name NAME] [--route-table ID]")
		}
		body := map[string]any{"id": pos[0], "vpc_id": *vpc, "cidr": *cidr, "name": *name}
		if *rt != "" {
			body["route_table_id"] = *rt
		}
		return c.print(http.MethodPost, "/v1/subnets", body)
	case "delete":
		if len(args) != 1 {
			return fmt.Errorf("usage: fabricctl subnet delete <id>")
		}
		return c.print(http.MethodDelete, "/v1/subnets/"+args[0], nil)
	default:
		return fmt.Errorf("unknown subnet action %q", action)
	}
}

func runPort(c *client, action string, args []string) error {
	switch action {
	case "list":
		return c.print(http.MethodGet, "/v1/ports", nil)
	case "update":
		fs := flag.NewFlagSet("port update", flag.ContinueOnError)
		sgs := fs.String("sg", "", "comma-separated security group ids (empty to clear)")
		pos, err := parseFlexible(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 {
			return fmt.Errorf("usage: fabricctl port update <id> --sg SG1,SG2")
		}
		ids := []string{}
		for _, s := range strings.Split(*sgs, ",") {
			if s = strings.TrimSpace(s); s != "" {
				ids = append(ids, s)
			}
		}
		return c.print(http.MethodPut, "/v1/ports/"+pos[0], map[string]any{"security_groups": ids})
	case "delete":
		if len(args) != 1 {
			return fmt.Errorf("usage: fabricctl port delete <id>")
		}
		return c.print(http.MethodDelete, "/v1/ports/"+args[0], nil)
	case "create":
		fs := flag.NewFlagSet("port create", flag.ContinueOnError)
		subnet := fs.String("subnet", "", "subnet id")
		ip := fs.String("ip", "", "fixed IPv4 address (optional)")
		mac := fs.String("mac", "", "fixed MAC address (optional)")
		node := fs.String("node", "", "compute node")
		typ := fs.String("type", "netns", "binding type: netns, kvm, or vhost")
		netns := fs.String("netns", "", "network namespace name for type=netns")
		bridge := fs.String("bridge", "", "Linux bridge to attach a kvm host TAP to")
		hostIP := fs.String("host-ip", "", "CIDR address to assign to a kvm host TAP")
		dnsName := fs.String("dns-name", "", "DNS hostname for the port within the VPC DNS zone")
		var hostRoutes stringList
		fs.Var(&hostRoutes, "host-route", "host route cidr=gateway for a kvm host TAP (repeatable)")
		var vppRoutes stringList
		fs.Var(&vppRoutes, "vpp-route", "CIDR routed in the VPC VRF via this kvm host TAP's host_ip (repeatable)")
		name := fs.String("name", "", "display name")
		sgs := fs.String("sg", "", "comma-separated security group ids")
		pos, err := parseFlexible(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 || *subnet == "" || *node == "" {
			return fmt.Errorf("usage: fabricctl port create <id> --subnet <subnet> --node <node> [--ip IP] [--mac MAC] [--type netns|kvm|vhost] [--netns NAME] [--sg SG1,SG2]")
		}
		binding := map[string]any{"type": *typ, "node": *node}
		if *netns != "" {
			binding["netns"] = *netns
		}
		if *bridge != "" {
			binding["bridge"] = *bridge
		}
		if *hostIP != "" {
			binding["host_ip"] = *hostIP
		}
		if len(hostRoutes) > 0 {
			binding["host_routes"] = []string(hostRoutes)
		}
		if len(vppRoutes) > 0 {
			binding["vpp_routes"] = []string(vppRoutes)
		}
		var sgIDs []string
		if strings.TrimSpace(*sgs) != "" {
			for _, s := range strings.Split(*sgs, ",") {
				if s = strings.TrimSpace(s); s != "" {
					sgIDs = append(sgIDs, s)
				}
			}
		}
		body := map[string]any{
			"id": pos[0], "name": *name, "subnet_id": *subnet, "ip": *ip, "mac": *mac, "binding": binding, "security_groups": sgIDs,
		}
		if *dnsName != "" {
			body["dns_name"] = *dnsName
		}
		return c.print(http.MethodPost, "/v1/ports", body)
	default:
		return fmt.Errorf("unknown port action %q", action)
	}
}
