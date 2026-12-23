package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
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
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: fabricctl [--server URL] [--token TOKEN] <resource> <action> [flags]")
		fmt.Fprintln(os.Stderr, "resources: node, tenant, vpc, subnet, port, state")
	}
	_ = fs.Parse(os.Args[1:])
	args := fs.Args()
	if len(args) == 0 {
		fs.Usage()
		os.Exit(2)
	}
	c := &client{base: strings.TrimRight(*server, "/"), token: *token, http: &http.Client{Timeout: 15 * time.Second}}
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
	case "vpc":
		return runVPC(c, action, args)
	case "subnet":
		return runSubnet(c, action, args)
	case "port":
		return runPort(c, action, args)
	default:
		return fmt.Errorf("unknown resource %q", resource)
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
		prefix := fs.Int("prefix", 30, "underlay prefix length")
		pos, err := parseFlexible(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 || *ip == "" {
			return fmt.Errorf("usage: fabricctl node add <name> --ip <ip> [--prefix 30]")
		}
		return c.print(http.MethodPost, "/v1/nodes", map[string]any{"name": pos[0], "underlay_ip": *ip, "prefix_len": *prefix})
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

func runVPC(c *client, action string, args []string) error {
	switch action {
	case "list":
		return c.print(http.MethodGet, "/v1/vpcs", nil)
	case "create":
		fs := flag.NewFlagSet("vpc create", flag.ContinueOnError)
		tenant := fs.String("tenant", "", "tenant id")
		cidr := fs.String("cidr", "", "IPv4 CIDR")
		name := fs.String("name", "", "display name")
		pos, err := parseFlexible(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 || *tenant == "" || *cidr == "" {
			return fmt.Errorf("usage: fabricctl vpc create <id> --tenant <tenant> --cidr <cidr> [--name NAME]")
		}
		return c.print(http.MethodPost, "/v1/vpcs", map[string]any{"id": pos[0], "tenant_id": *tenant, "cidr": *cidr, "name": *name})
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
		pos, err := parseFlexible(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 || *vpc == "" || *cidr == "" {
			return fmt.Errorf("usage: fabricctl subnet create <id> --vpc <vpc> --cidr <cidr> [--name NAME]")
		}
		return c.print(http.MethodPost, "/v1/subnets", map[string]any{"id": pos[0], "vpc_id": *vpc, "cidr": *cidr, "name": *name})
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
		typ := fs.String("type", "netns", "binding type: netns or kvm")
		netns := fs.String("netns", "", "network namespace name for type=netns")
		name := fs.String("name", "", "display name")
		pos, err := parseFlexible(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 || *subnet == "" || *node == "" {
			return fmt.Errorf("usage: fabricctl port create <id> --subnet <subnet> --node <node> [--ip IP] [--mac MAC] [--type netns|kvm] [--netns NAME]")
		}
		binding := map[string]any{"type": *typ, "node": *node}
		if *netns != "" {
			binding["netns"] = *netns
		}
		return c.print(http.MethodPost, "/v1/ports", map[string]any{
			"id": pos[0], "name": *name, "subnet_id": *subnet, "ip": *ip, "mac": *mac, "binding": binding,
		})
	default:
		return fmt.Errorf("unknown port action %q", action)
	}
}
