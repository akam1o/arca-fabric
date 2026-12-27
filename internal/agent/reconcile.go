package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/akam1o/arca-fabric/internal/model"
)

var (
	vxlanLineRE = regexp.MustCompile(`src (\S+) dst (\S+).*vni (\d+)`)
	tapNameRE   = regexp.MustCompile(`^tap(\d+)$`)
	loopNameRE  = regexp.MustCompile(`^loop(\d+)$`)
	vhostIfRE   = regexp.MustCompile(`^VirtualEthernet\d+/\d+/\d+$`)
	bdLineRE    = regexp.MustCompile(`^\s*(\d+)\s+\d+\s+`)
	linkNameRE  = regexp.MustCompile(`^\d+:\s+([^:@]+)`)
	aclIndexRE  = regexp.MustCompile(`^acl-index (\d+)`)
	aclCreateRE = regexp.MustCompile(`ACL index:(\d+)`)
	ipTableRE   = regexp.MustCompile(`table_id:(\d+)`)
	macLineRE   = regexp.MustCompile(`^([0-9a-fA-F]{2}:){5}[0-9a-fA-F]{2}$`)
	fibPrefixRE = regexp.MustCompile(`^(\d+\.\d+\.\d+\.\d+/\d+)\s+fib:`)
)

type Agent struct {
	Node              string
	ControllerURL     string
	Token             string
	UnderlayInterface string
	VPPCTL            string
	Runner            Runner
	Client            *Client
	Logf              func(format string, args ...any)
	Last              *model.NodeDesired
}

func NewAgent(node, controllerURL, token, underlayIf, vppctl string) *Agent {
	client := NewClient(controllerURL, token)
	client.Logf = log.Printf
	return &Agent{
		Node:              node,
		ControllerURL:     controllerURL,
		Token:             token,
		UnderlayInterface: underlayIf,
		VPPCTL:            vppctl,
		Runner:            ExecRunner{},
		Client:            client,
		Logf:              log.Printf,
	}
}

func (a *Agent) Sync(ctx context.Context) error {
	d, err := a.Client.Desired(ctx, a.Node)
	if err != nil {
		return err
	}
	if a.Last != nil && desiredEqual(a.Last, d) {
		ok, checkErr := a.IsApplied(ctx, d)
		if checkErr == nil && ok {
			if d.EVPN != nil {
				if err := a.syncEVPNTunnels(ctx, d); err != nil {
					a.logf("EVPN tunnel sync failed: %v", err)
				}
				if err := a.syncEVPNType2(ctx, d); err != nil {
					a.logf("EVPN Type 2 sync failed: %v", err)
				}
			}
			a.postStatus(ctx, d.Revision, "in sync")
			return nil
		}
	}
	if err := a.Apply(ctx, d); err != nil {
		a.postStatus(ctx, d.Revision, "error: "+err.Error())
		return err
	}
	if d.EVPN != nil {
		if err := a.syncEVPNTunnels(ctx, d); err != nil {
			a.logf("EVPN tunnel sync failed: %v", err)
		}
		if err := a.syncEVPNType2(ctx, d); err != nil {
			a.logf("EVPN Type 2 sync failed: %v", err)
		}
	}
	a.Last = d
	a.postStatus(ctx, d.Revision, "in sync")
	return nil
}

func (a *Agent) postStatus(ctx context.Context, revision int64, message string) {
	if a.Client == nil {
		return
	}
	if err := a.Client.Status(ctx, a.Node, model.NodeStatus{AppliedRevision: revision, Message: message}); err != nil {
		a.logf("status update failed: %v", err)
	}
}

func (a *Agent) logf(format string, args ...any) {
	if a.Logf != nil {
		a.Logf(format, args...)
	}
}

func desiredEqual(a, b *model.NodeDesired) bool {
	ac, bc := *a, *b
	ac.Revision, bc.Revision = 0, 0
	return reflect.DeepEqual(ac, bc)
}

func (a *Agent) vpp(ctx context.Context, args ...string) (string, error) {
	out, err := a.Runner.Run(ctx, a.VPPCTL, args...)
	if err != nil {
		return out, fmt.Errorf("vppctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(out))
	}
	return out, nil
}

func benignOutput(out string) bool {
	low := strings.ToLower(out)
	for _, s := range []string{"already exists", "already present", "exists", "no such", "not found", "not in use", "no vxlan", "no bridge", "no interfaces", "not active"} {
		if strings.Contains(low, s) {
			return true
		}
	}
	return false
}

func (a *Agent) vppIgnore(ctx context.Context, args ...string) {
	out, err := a.vpp(ctx, args...)
	if err != nil && !benignOutput(out) {
		a.logf("ignored vppctl failure: %v (%s)", err, strings.TrimSpace(out))
	}
}

func (a *Agent) IsApplied(ctx context.Context, d *model.NodeDesired) (bool, error) {
	ifaces, err := a.vpp(ctx, "show", "interface")
	if err != nil {
		return false, err
	}
	haveIf := map[string]bool{}
	for _, line := range strings.Split(ifaces, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 {
			haveIf[fields[0]] = true
		}
	}
	var vhostOut string
	for _, p := range d.Ports {
		if p.BindingType == "vhost" {
			if vhostOut == "" {
				vhostOut, _ = a.vpp(ctx, "show", "vhost-user")
			}
			if !strings.Contains(vhostOut, p.VhostSocket) {
				return false, nil
			}
			continue
		}
		if !haveIf[fmt.Sprintf("tap%d", p.TapID)] {
			return false, nil
		}
		if p.BindingType == "netns" && !netnsExists(ctx, a.Runner, p.NetNS) {
			return false, nil
		}
	}
	for _, s := range d.Subnets {
		if !haveIf[fmt.Sprintf("loop%d", s.VNI)] {
			return false, nil
		}
	}
	if len(d.Subnets) > 0 {
		bds, err := a.vpp(ctx, "show", "bridge-domain")
		if err != nil {
			return false, err
		}
		haveBD := map[string]bool{}
		for _, line := range strings.Split(bds, "\n") {
			m := bdLineRE.FindStringSubmatch(line)
			if m != nil {
				haveBD[m[1]] = true
			}
		}
		for _, s := range d.Subnets {
			if !haveBD[strconv.Itoa(s.VNI)] {
				return false, nil
			}
		}
		localIP := strings.SplitN(d.Underlay.Address, "/", 2)[0]
		tunnels, err := a.vpp(ctx, "show", "vxlan", "tunnel")
		if err != nil {
			return false, err
		}
		haveTunnel := map[string]bool{}
		for _, line := range strings.Split(tunnels, "\n") {
			m := vxlanLineRE.FindStringSubmatch(line)
			if m != nil && m[1] == localIP {
				haveTunnel[m[2]+"|"+m[3]] = true
			}
		}
		if d.EVPN == nil {
			for _, s := range d.Subnets {
				for _, peer := range s.Peers {
					if !haveTunnel[peer+"|"+strconv.Itoa(s.VNI)] {
						return false, nil
					}
				}
			}
		}
	}
	if len(d.VPCs) > 0 {
		tables, err := a.vpp(ctx, "show", "ip", "table")
		if err != nil {
			return false, err
		}
		haveTable := map[string]bool{}
		for _, m := range ipTableRE.FindAllStringSubmatch(tables, -1) {
			haveTable[m[1]] = true
		}
		for _, v := range d.VPCs {
			if !haveTable[strconv.Itoa(v.VRFID)] {
				return false, nil
			}
			if v.DefaultGateway != "" {
				for _, dst := range []string{"0.0.0.0/1", "128.0.0.0/1"} {
					fib, err := a.vpp(ctx, "show", "ip", "fib", "table", strconv.Itoa(v.VRFID), dst)
					if err != nil || !strings.Contains(fib, v.DefaultGateway) || (v.DefaultGatewayInterface != "" && !strings.Contains(fib, v.DefaultGatewayInterface)) {
						return false, nil
					}
				}
			}
			for _, sr := range v.StaticRoutes {
				fib, err := a.vpp(ctx, "show", "ip", "fib", "table", strconv.Itoa(v.VRFID), sr.Destination)
				if err != nil || !strings.Contains(fib, sr.NextHop) {
					return false, nil
				}
			}
		}
	}
	return true, nil
}

func (a *Agent) Apply(ctx context.Context, d *model.NodeDesired) error {
	if d.Underlay.Address == "" {
		return fmt.Errorf("desired state has no underlay address")
	}
	localIP := strings.SplitN(d.Underlay.Address, "/", 2)[0]
	if err := a.ensureUnderlay(ctx, d.Underlay, localIP); err != nil {
		return err
	}
	desiredNetNS := map[string]bool{}
	for _, p := range d.Ports {
		if p.BindingType == "netns" && p.NetNS != "" {
			desiredNetNS[p.NetNS] = true
		}
	}
	if err := a.cleanup(ctx, localIP, d, desiredNetNS); err != nil {
		return err
	}
	if a.Last != nil {
		a.deleteStaleRoutes(ctx, a.Last, d)
	}

	haveIf, err := a.interfaceSet(ctx)
	if err != nil {
		return err
	}
	haveBD, err := a.bridgeDomainSet(ctx)
	if err != nil {
		return err
	}
	haveTable, err := a.ipTableSet(ctx)
	if err != nil {
		return err
	}
	vhostBySocket, err := a.vhostInterfaces(ctx)
	if err != nil {
		return err
	}
	tunnels, err := a.vxlanTunnelSet(ctx, localIP)
	if err != nil {
		return err
	}

	for _, v := range d.VPCs {
		vrf := strconv.Itoa(v.VRFID)
		if haveTable[vrf] {
			continue
		}
		if _, err := a.vpp(ctx, "ip", "table", "add", vrf); err != nil {
			return err
		}
	}

	vniBySubnet := map[string]int{}
	for _, s := range d.Subnets {
		vniBySubnet[s.ID] = s.VNI
		vni := strconv.Itoa(s.VNI)
		if !haveBD[vni] {
			if _, err := a.vpp(ctx, "create", "bridge-domain", vni); err != nil {
				return err
			}
		}
		if d.EVPN != nil {
			continue
		}
		for _, peer := range s.Peers {
			key := peer + "|" + vni
			if tunnels[key] {
				continue
			}
			out, err := a.vpp(ctx, "create", "vxlan", "tunnel", "src", localIP, "dst", peer, "vni", vni)
			if err != nil {
				return err
			}
			name := firstLine(out)
			if name == "" || strings.Contains(name, " ") {
				return fmt.Errorf("unexpected vxlan tunnel name %q", name)
			}
			if _, err := a.vpp(ctx, "set", "interface", "mtu", strconv.Itoa(s.MTU), name); err != nil {
				return err
			}
			if _, err := a.vpp(ctx, "set", "interface", "state", name, "up"); err != nil {
				return err
			}
			if _, err := a.vpp(ctx, "set", "interface", "l2", "bridge", name, vni, "shg"); err != nil {
				return err
			}
		}
	}

	// Create one distributed gateway (BVI) per subnet in the VPC VRF.
	for _, s := range d.Subnets {
		vni := strconv.Itoa(s.VNI)
		name := "loop" + vni
		if haveIf[name] {
			continue
		}
		out, err := a.vpp(ctx, "create", "loopback", "interface", "mac", s.GatewayMAC, "instance", vni)
		if err != nil {
			return err
		}
		name = firstLine(out)
		if !loopNameRE.MatchString(name) {
			return fmt.Errorf("unexpected loopback interface name %q", name)
		}
		if _, err := a.vpp(ctx, "set", "interface", "mtu", strconv.Itoa(s.MTU), name); err != nil {
			return err
		}
		if _, err := a.vpp(ctx, "set", "interface", "ip", "table", name, strconv.Itoa(s.VRFID)); err != nil {
			return err
		}
		if _, err := a.vpp(ctx, "set", "interface", "l2", "bridge", name, vni, "bvi"); err != nil {
			return err
		}
		if _, err := a.vpp(ctx, "set", "interface", "ip", "address", name, fmt.Sprintf("%s/%d", s.Gateway, s.PrefixLen)); err != nil {
			return err
		}
		if _, err := a.vpp(ctx, "set", "interface", "state", name, "up"); err != nil {
			return err
		}
	}

	for _, v := range d.VPCs {
		vrf := strconv.Itoa(v.VRFID)
		if v.DefaultGateway != "" {
			for _, dst := range []string{"0.0.0.0/1", "128.0.0.0/1"} {
				args := []string{"ip", "route", "add", dst, "table", vrf, "via", v.DefaultGateway, "next-hop-table", vrf}
				if v.DefaultGatewayInterface != "" {
					args = append(args, v.DefaultGatewayInterface)
				}
				if _, err := a.vpp(ctx, args...); err != nil {
					return err
				}
			}
		}
		for _, pr := range v.PeerRoutes {
			if _, err := a.vpp(ctx, "ip", "route", "add", pr.Destination, "table", vrf, "via", pr.NextHop, "next-hop-table", strconv.Itoa(pr.NextHopVRFID)); err != nil {
				return err
			}
		}
		for _, sr := range v.StaticRoutes {
			if _, err := a.vpp(ctx, "ip", "route", "add", sr.Destination, "table", vrf, "via", sr.NextHop, "next-hop-table", vrf); err != nil {
				return err
			}
		}
	}

	for _, p := range d.Ports {
		vni, ok := vniBySubnet[p.SubnetID]
		if !ok {
			return fmt.Errorf("port %s references subnet %s with no desired subnet", p.ID, p.SubnetID)
		}
		vniStr := strconv.Itoa(vni)
		if p.BindingType == "vhost" {
			if p.VhostSocket == "" {
				return fmt.Errorf("port %s has empty vhost socket", p.ID)
			}
			if _, ok := vhostBySocket[p.VhostSocket]; ok {
				continue
			}
			out, err := a.vpp(ctx, "create", "vhost-user", "socket", p.VhostSocket, "server", "hwaddr", p.MAC)
			if err != nil {
				return err
			}
			vppIf := firstLine(out)
			if vppIf == "" || strings.Contains(vppIf, " ") {
				return fmt.Errorf("unexpected vhost-user interface name %q", vppIf)
			}
			if _, err := a.vpp(ctx, "set", "interface", "mtu", strconv.Itoa(p.MTU), vppIf); err != nil {
				return err
			}
			if _, err := a.vpp(ctx, "set", "interface", "state", vppIf, "up"); err != nil {
				return err
			}
			if _, err := a.vpp(ctx, "set", "interface", "l2", "bridge", vppIf, vniStr); err != nil {
				return err
			}
			continue
		}
		vppTap := fmt.Sprintf("tap%d", p.TapID)
		if haveIf[vppTap] {
			// Existing TAPs are already configured (ports are immutable apart
			// from security groups); avoid repeated L2 bridge re-attachment.
		} else {
			args := []string{"create", "tap", "id", strconv.Itoa(p.TapID)}
			if p.BindingType == "netns" {
				if p.NetNS == "" {
					return fmt.Errorf("port %s has empty netns", p.ID)
				}
				if _, err := a.Runner.Run(ctx, "ip", "netns", "add", p.NetNS); err != nil && !benignOutput(err.Error()) {
					if !netnsExists(ctx, a.Runner, p.NetNS) {
						return fmt.Errorf("create netns %s: %w", p.NetNS, err)
					}
				}
				_, _ = a.Runner.Run(ctx, "ip", "netns", "exec", p.NetNS, "ip", "link", "del", p.TapName)
				args = append(args, "host-ns", p.NetNS)
			}
			args = append(args, "host-if-name", p.TapName, "hw-addr", p.MAC)
			out, err := a.vpp(ctx, args...)
			if err != nil {
				a.vppIgnore(ctx, "delete", "tap", fmt.Sprintf("tap%d", p.TapID))
				out, err = a.vpp(ctx, args...)
				if err != nil {
					return err
				}
			}
			vppTap = firstLine(out)
			if !tapNameRE.MatchString(vppTap) {
				return fmt.Errorf("unexpected tap interface name %q", vppTap)
			}
			if _, err := a.vpp(ctx, "set", "interface", "mtu", strconv.Itoa(p.MTU), vppTap); err != nil {
				return err
			}
			if _, err := a.vpp(ctx, "set", "interface", "state", vppTap, "up"); err != nil {
				return err
			}
			if _, err := a.vpp(ctx, "set", "interface", "l2", "bridge", vppTap, vniStr); err != nil {
				return err
			}
		}
		if p.BindingType == "netns" {
			if err := a.configureNetNS(ctx, p); err != nil {
				return err
			}
		} else {
			if _, err := a.Runner.Run(ctx, "ip", "link", "set", "dev", p.TapName, "address", p.MAC, "mtu", strconv.Itoa(p.MTU), "up"); err != nil {
				return fmt.Errorf("configure kvm tap %s: %w", p.TapName, err)
			}
			if p.Bridge != "" {
				if _, err := a.Runner.Run(ctx, "ip", "link", "set", "dev", p.TapName, "master", p.Bridge); err != nil {
					return fmt.Errorf("attach kvm tap %s to bridge %s: %w", p.TapName, p.Bridge, err)
				}
				_, _ = a.Runner.Run(ctx, "ip", "link", "set", p.Bridge, "up")
			}
			if p.HostIP != "" {
				if _, err := a.Runner.Run(ctx, "ip", "addr", "replace", p.HostIP, "dev", p.TapName); err != nil {
					return fmt.Errorf("set host IP %s on %s: %w", p.HostIP, p.TapName, err)
				}
			}
			for _, hr := range p.HostRoutes {
				parts := strings.SplitN(hr, "=", 2)
				if len(parts) != 2 {
					continue
				}
				gw := parts[1]
				_, _ = a.Runner.Run(ctx, "ip", "route", "replace", gw+"/32", "dev", p.TapName)
				if _, err := a.Runner.Run(ctx, "ip", "route", "replace", parts[0], "via", gw, "dev", p.TapName); err != nil {
					return fmt.Errorf("set host route %s on %s: %w", hr, p.TapName, err)
				}
				if _, err := a.Runner.Run(ctx, "iptables", "-t", "nat", "-C", "POSTROUTING", "-s", parts[0], "-d", parts[0], "-o", p.TapName, "-j", "MASQUERADE"); err != nil {
					_, _ = a.Runner.Run(ctx, "iptables", "-t", "nat", "-A", "POSTROUTING", "-s", parts[0], "-d", parts[0], "-o", p.TapName, "-j", "MASQUERADE")
				}
			}
		}
	}

	if err := a.applyPortACLs(ctx, d.Ports); err != nil {
		return err
	}
	if d.EVPN != nil {
		if err := a.reconcileEVPNSetup(ctx, d); err != nil {
			return err
		}
	}
	return nil
}

func (a *Agent) applyPortACLs(ctx context.Context, ports []model.PortDesired) error {
	for _, p := range ports {
		tap := fmt.Sprintf("tap%d", p.TapID)
		if len(p.Blackholes) > 0 || p.EnforceSG {
			rules := make([]string, 0, len(p.Blackholes)+len(p.Egress)+1)
			for _, cidr := range p.Blackholes {
				rules = append(rules, fmt.Sprintf("deny src 0.0.0.0/0 dst %s", cidr))
			}
			if p.EnforceSG {
				for _, r := range p.Egress {
					rules = append(rules, sgACLRule("permit+reflect", p.IP+"/32", r.CIDR, r))
				}
			} else {
				rules = append(rules, "permit src 0.0.0.0/0 dst 0.0.0.0/0")
			}
			if len(rules) == 0 {
				rules = append(rules, "deny src 0.0.0.0/0 dst 0.0.0.0/0")
			}
			idx, err := a.createACL(ctx, rules)
			if err != nil {
				return err
			}
			if _, err := a.vpp(ctx, "set", "acl-plugin", "interface", tap, "input", "acl", idx); err != nil {
				return err
			}
		}
		if p.EnforceSG {
			rules := make([]string, 0, len(p.Ingress)+1)
			for _, r := range p.Ingress {
				rules = append(rules, sgACLRule("permit+reflect", r.CIDR, p.IP+"/32", r))
			}
			if len(rules) == 0 {
				rules = append(rules, "deny src 0.0.0.0/0 dst 0.0.0.0/0")
			}
			idx, err := a.createACL(ctx, rules)
			if err != nil {
				return err
			}
			if _, err := a.vpp(ctx, "set", "acl-plugin", "interface", tap, "output", "acl", idx); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *Agent) createACL(ctx context.Context, rules []string) (string, error) {
	out, err := a.vpp(ctx, "set", "acl-plugin", "acl", strings.Join(rules, ", "))
	if err != nil {
		return "", err
	}
	m := aclCreateRE.FindStringSubmatch(out)
	if m == nil {
		return "", fmt.Errorf("could not parse ACL index from %q", strings.TrimSpace(out))
	}
	return m[1], nil
}

func sgACLRule(action, src, dst string, r model.SGRule) string {
	s := fmt.Sprintf("%s src %s dst %s", action, src, dst)
	switch r.Protocol {
	case "tcp", "udp", "sctp":
		proto := "6"
		switch r.Protocol {
		case "udp":
			proto = "17"
		case "sctp":
			proto = "132"
		}
		s += " proto " + proto
		if r.FromPort > 0 || r.ToPort > 0 {
			if r.FromPort == r.ToPort {
				s += fmt.Sprintf(" dport %d", r.FromPort)
			} else {
				s += fmt.Sprintf(" dport %d-%d", r.FromPort, r.ToPort)
			}
		}
	case "icmp":
		s += " proto 1"
	}
	return s
}

func (a *Agent) ensureUnderlay(ctx context.Context, u model.UnderlayDesired, localIP string) error {
	if _, err := a.Runner.Run(ctx, "ip", "link", "set", a.UnderlayInterface, "up"); err != nil {
		return fmt.Errorf("bring up underlay interface %s: %w", a.UnderlayInterface, err)
	}
	out, err := a.vpp(ctx, "show", "interface")
	if err != nil {
		return err
	}
	hostIf := "host-" + a.UnderlayInterface
	if !strings.Contains(out, hostIf+" ") {
		if _, err := a.vpp(ctx, "create", "host-interface", "name", a.UnderlayInterface); err != nil {
			return err
		}
	}
	if _, err := a.vpp(ctx, "set", "interface", "state", hostIf, "up"); err != nil {
		return err
	}
	addrOut, _ := a.vpp(ctx, "show", "interface", "address")
	if strings.Contains(addrOut, hostIf) && strings.Contains(addrOut, u.Address) {
		return nil
	}
	a.vppIgnore(ctx, "set", "interface", "mtu", "1500", hostIf)
	a.vppIgnore(ctx, "set", "interface", "ip", "address", hostIf, u.Address)
	return nil
}

func (a *Agent) configureNetNS(ctx context.Context, p model.PortDesired) error {
	cmds := [][]string{
		{"ip", "netns", "exec", p.NetNS, "ip", "link", "set", "lo", "up"},
		{"ip", "netns", "exec", p.NetNS, "ip", "link", "set", "dev", p.TapName, "address", p.MAC},
		{"ip", "netns", "exec", p.NetNS, "ip", "link", "set", "dev", p.TapName, "mtu", strconv.Itoa(p.MTU), "up"},
		{"ip", "netns", "exec", p.NetNS, "ip", "addr", "replace", fmt.Sprintf("%s/%d", p.IP, p.PrefixLen), "dev", p.TapName},
	}
	if p.Gateway != "" {
		cmds = append(cmds, []string{"ip", "netns", "exec", p.NetNS, "ip", "route", "replace", "default", "via", p.Gateway, "dev", p.TapName})
	}
	for _, c := range cmds {
		if _, err := a.Runner.Run(ctx, c[0], c[1:]...); err != nil {
			return fmt.Errorf("configure netns %s: %w", p.NetNS, err)
		}
	}
	return nil
}

func (a *Agent) interfaceSet(ctx context.Context) (map[string]bool, error) {
	out, err := a.vpp(ctx, "show", "interface")
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 {
			set[fields[0]] = true
		}
	}
	return set, nil
}

func (a *Agent) bridgeDomainSet(ctx context.Context) (map[string]bool, error) {
	out, err := a.vpp(ctx, "show", "bridge-domain")
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		if m := bdLineRE.FindStringSubmatch(line); m != nil {
			set[m[1]] = true
		}
	}
	return set, nil
}

func (a *Agent) ipTableSet(ctx context.Context) (map[string]bool, error) {
	out, err := a.vpp(ctx, "show", "ip", "table")
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, m := range ipTableRE.FindAllStringSubmatch(out, -1) {
		set[m[1]] = true
	}
	return set, nil
}

func (a *Agent) vhostInterfaces(ctx context.Context) (map[string]string, error) {
	out, err := a.vpp(ctx, "show", "vhost-user")
	if err != nil {
		return nil, err
	}
	bySocket := map[string]string{}
	current := ""
	for _, line := range strings.Split(out, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Interface:") {
			fields := strings.Fields(trimmed)
			if len(fields) >= 2 {
				current = fields[1]
			}
			continue
		}
		if current != "" {
			if idx := strings.Index(trimmed, "socket filename "); idx >= 0 {
				fields := strings.Fields(trimmed[idx:])
				if len(fields) >= 3 {
					bySocket[fields[2]] = current
				}
			}
		}
	}
	return bySocket, nil
}

func (a *Agent) vxlanTunnelSet(ctx context.Context, localIP string) (map[string]bool, error) {
	out, err := a.vpp(ctx, "show", "vxlan", "tunnel")
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		if m := vxlanLineRE.FindStringSubmatch(line); m != nil && m[1] == localIP {
			set[m[2]+"|"+m[3]] = true
		}
	}
	return set, nil
}

type routeKey struct {
	vrf    string
	prefix string
}

func desiredRouteSet(d *model.NodeDesired) map[routeKey]bool {
	out := map[routeKey]bool{}
	for _, v := range d.VPCs {
		vrf := strconv.Itoa(v.VRFID)
		if v.DefaultGateway != "" {
			out[routeKey{vrf, "0.0.0.0/1"}] = true
			out[routeKey{vrf, "128.0.0.0/1"}] = true
		}
		for _, pr := range v.PeerRoutes {
			out[routeKey{vrf, pr.Destination}] = true
		}
		for _, sr := range v.StaticRoutes {
			out[routeKey{vrf, sr.Destination}] = true
		}
	}
	return out
}

func (a *Agent) deleteStaleRoutes(ctx context.Context, old, next *model.NodeDesired) {
	oldSet := desiredRouteSet(old)
	nextSet := desiredRouteSet(next)
	for key := range oldSet {
		if nextSet[key] {
			continue
		}
		a.vppIgnore(ctx, "ip", "route", "del", key.prefix, "table", key.vrf)
	}
}

func (a *Agent) cleanup(ctx context.Context, localIP string, d *model.NodeDesired, keepNetNS map[string]bool) error {
	desiredVNI := map[string]bool{}
	desiredLoop := map[string]bool{}
	desiredTap := map[string]bool{}
	desiredKvmLink := map[string]bool{}
	desiredVRF := map[string]bool{}
	desiredVhostSocket := map[string]bool{}
	desiredTunnels := map[string]bool{}
	desiredEVPNVNI := map[string]bool{}
	for _, v := range d.VPCs {
		desiredVRF[strconv.Itoa(v.VRFID)] = true
	}
	for _, s := range d.Subnets {
		vni := strconv.Itoa(s.VNI)
		desiredVNI[vni] = true
		desiredLoop["loop"+vni] = true
		if d.EVPN == nil {
			for _, peer := range s.Peers {
				desiredTunnels[peer+"|"+vni] = true
			}
		}
	}
	if d.EVPN != nil {
		for _, vni := range d.EVPN.VNIs {
			desiredEVPNVNI[strconv.Itoa(vni)] = true
		}
	}
	for _, p := range d.Ports {
		if p.BindingType == "vhost" {
			if p.VhostSocket != "" {
				desiredVhostSocket[p.VhostSocket] = true
			}
			continue
		}
		desiredTap[fmt.Sprintf("tap%d", p.TapID)] = true
		if p.BindingType == "kvm" {
			desiredKvmLink[p.TapName] = true
		}
	}

	if d.EVPN == nil {
		out, _ := a.vpp(ctx, "show", "vxlan", "tunnel")
		for _, line := range strings.Split(out, "\n") {
			m := vxlanLineRE.FindStringSubmatch(line)
			if m == nil || m[1] != localIP {
				continue
			}
			if desiredTunnels[m[2]+"|"+m[3]] {
				continue
			}
			if _, err := a.vpp(ctx, "create", "vxlan", "tunnel", "src", m[1], "dst", m[2], "vni", m[3], "del"); err != nil {
				return err
			}
		}
	}

	vhostBySocket, _ := a.vhostInterfaces(ctx)
	vhostByIface := map[string]string{}
	for sock, iface := range vhostBySocket {
		vhostByIface[iface] = sock
	}
	out, _ := a.vpp(ctx, "show", "interface")
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if m := tapNameRE.FindStringSubmatch(fields[0]); m != nil {
			id, _ := strconv.Atoi(m[1])
			if id >= model.FirstTapID && !desiredTap[fields[0]] {
				a.vppIgnore(ctx, "set", "interface", "state", fields[0], "down")
				a.vppIgnore(ctx, "delete", "tap", fields[0])
				time.Sleep(5 * time.Millisecond)
			}
			continue
		}
		if m := loopNameRE.FindStringSubmatch(fields[0]); m != nil {
			id, _ := strconv.Atoi(m[1])
			if id >= model.FirstVNI && !desiredLoop[fields[0]] {
				a.vppIgnore(ctx, "set", "interface", "state", fields[0], "down")
				a.vppIgnore(ctx, "delete", "loopback", "interface", "intfc", fields[0])
				time.Sleep(5 * time.Millisecond)
			}
			continue
		}
		if vhostIfRE.MatchString(fields[0]) {
			if sock, ok := vhostByIface[fields[0]]; ok && !desiredVhostSocket[sock] {
				a.vppIgnore(ctx, "set", "interface", "state", fields[0], "down")
				a.vppIgnore(ctx, "delete", "vhost-user", fields[0])
				time.Sleep(5 * time.Millisecond)
			}
		}
	}
	if entries, err := os.ReadDir("/run/vpp"); err == nil {
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, "fabric-vhost-") && strings.HasSuffix(name, ".sock") {
				path := "/run/vpp/" + name
				if !desiredVhostSocket[path] {
					_ = os.Remove(path)
				}
			}
		}
	}

	out, _ = a.vpp(ctx, "show", "bridge-domain")
	for _, line := range strings.Split(out, "\n") {
		m := bdLineRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		id, _ := strconv.Atoi(m[1])
		if id < model.FirstVNI || desiredVNI[m[1]] {
			continue
		}
		a.vppIgnore(ctx, "create", "bridge-domain", m[1], "del")
		time.Sleep(5 * time.Millisecond)
	}

	a.vppIgnore(ctx, "clear", "acl-plugin", "sessions")
	out, _ = a.vpp(ctx, "show", "acl-plugin", "acl")
	var aclIndices []string
	for _, line := range strings.Split(out, "\n") {
		if m := aclIndexRE.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			aclIndices = append(aclIndices, m[1])
		}
	}
	for _, idx := range aclIndices {
		a.vppIgnore(ctx, "delete", "acl-plugin", "acl", "index", idx)
	}

	out, _ = a.vpp(ctx, "show", "ip", "table")
	for _, m := range ipTableRE.FindAllStringSubmatch(out, -1) {
		id, _ := strconv.Atoi(m[1])
		if id < model.FirstVRF || desiredVRF[m[1]] {
			continue
		}
		if fibOut, err := a.vpp(ctx, "show", "ip", "fib", "table", m[1]); err == nil {
			for _, line := range strings.Split(fibOut, "\n") {
				if fm := fibPrefixRE.FindStringSubmatch(strings.TrimSpace(line)); fm != nil {
					a.vppIgnore(ctx, "ip", "route", "del", fm[1], "table", m[1])
				}
			}
		}
		for _, dst := range []string{"0.0.0.0/0", "0.0.0.0/1", "128.0.0.0/1"} {
			a.vppIgnore(ctx, "ip", "route", "del", dst, "table", m[1])
		}
		a.vppIgnore(ctx, "ip", "table", "del", m[1])
	}

	out, _ = a.Runner.Run(ctx, "ip", "netns", "list")
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || !strings.HasPrefix(fields[0], "fabric-") || keepNetNS[fields[0]] {
			continue
		}
		_, _ = a.Runner.Run(ctx, "ip", "netns", "del", fields[0])
	}

	out, _ = a.Runner.Run(ctx, "ip", "-o", "link", "show")
	for _, line := range strings.Split(out, "\n") {
		m := linkNameRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if regexp.MustCompile(`^fabric\d+$`).MatchString(m[1]) && !desiredKvmLink[m[1]] {
			_, _ = a.Runner.Run(ctx, "ip", "link", "del", m[1])
		}
	}

	if entries, err := os.ReadDir("/sys/class/net"); err == nil {
		for _, entry := range entries {
			name := entry.Name()
			switch {
			case name == "fabric-underlay":
				if d.EVPN == nil {
					_, _ = a.Runner.Run(ctx, "ip", "link", "del", name)
				}
			case strings.HasPrefix(name, "fbr") || strings.HasPrefix(name, "fvx") || strings.HasPrefix(name, "fdm"):
				vni := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(name, "fbr"), "fvx"), "fdm")
				if d.EVPN == nil || !desiredEVPNVNI[vni] {
					_, _ = a.Runner.Run(ctx, "ip", "link", "del", name)
				}
			}
		}
	}
	return nil
}

func (a *Agent) reconcileEVPNSetup(ctx context.Context, d *model.NodeDesired) error {
	e := d.EVPN
	if e == nil || !e.Enabled {
		return nil
	}
	_, _ = a.Runner.Run(ctx, "ip", "link", "add", "fabric-underlay", "type", "dummy")
	_, _ = a.Runner.Run(ctx, "ip", "addr", "replace", e.LocalVTEP+"/32", "dev", "fabric-underlay")
	_, _ = a.Runner.Run(ctx, "ip", "link", "set", "fabric-underlay", "up")
	for _, vni := range e.VNIs {
		v := strconv.Itoa(vni)
		fbr, fvx, fdm := "fbr"+v, "fvx"+v, "fdm"+v
		_, _ = a.Runner.Run(ctx, "ip", "link", "add", fbr, "type", "bridge")
		_, _ = a.Runner.Run(ctx, "ip", "link", "add", fvx, "type", "vxlan", "id", v, "local", e.LocalVTEP, "dstport", "4789", "nolearning")
		_, _ = a.Runner.Run(ctx, "ip", "link", "add", fdm, "type", "dummy")
		_, _ = a.Runner.Run(ctx, "ip", "link", "set", fvx, "master", fbr)
		_, _ = a.Runner.Run(ctx, "ip", "link", "set", fdm, "master", fbr)
		for _, n := range []string{fbr, fvx, fdm} {
			_, _ = a.Runner.Run(ctx, "ip", "link", "set", n, "up")
		}
	}

	var b strings.Builder
	b.WriteString("frr defaults traditional\n")
	b.WriteString("hostname " + d.Node + "\n")
	b.WriteString("log syslog informational\n")
	b.WriteString("service integrated-vtysh-config\n")
	b.WriteString("router bgp " + strconv.Itoa(e.ASN) + "\n")
	b.WriteString(" bgp router-id " + e.RouterID + "\n")
	b.WriteString(" no bgp ebgp-requires-policy\n")
	for _, p := range e.Peers {
		b.WriteString(" neighbor " + p.Address + " remote-as " + strconv.Itoa(p.ASN) + "\n")
		if e.UpdateSrc != "" {
			b.WriteString(" neighbor " + p.Address + " update-source " + e.UpdateSrc + "\n")
		}
	}
	b.WriteString(" address-family l2vpn evpn\n")
	for _, p := range e.Peers {
		b.WriteString("  neighbor " + p.Address + " activate\n")
	}
	b.WriteString("  advertise-all-vni\n")
	b.WriteString(" exit-address-family\n")
	b.WriteString("exit\n")
	frrCfg := b.String()

	changed := false
	if cur, err := os.ReadFile("/etc/frr/frr.conf"); err != nil || string(cur) != frrCfg {
		if err := os.WriteFile("/etc/frr/frr.conf", []byte(frrCfg), 0o640); err != nil {
			return fmt.Errorf("write frr.conf: %w", err)
		}
		changed = true
	}
	if data, err := os.ReadFile("/etc/frr/daemons"); err == nil {
		next := strings.ReplaceAll(string(data), "bgpd=no", "bgpd=yes")
		if next != string(data) {
			if err := os.WriteFile("/etc/frr/daemons", []byte(next), 0o644); err != nil {
				return fmt.Errorf("write frr daemons: %w", err)
			}
			changed = true
		}
	}
	if changed {
		if _, err := a.Runner.Run(ctx, "systemctl", "restart", "frr"); err != nil {
			return fmt.Errorf("restart frr: %w", err)
		}
	}
	return nil
}

func (a *Agent) readEVPNPeers(ctx context.Context, vni int, local string) []string {
	out, err := a.Runner.Run(ctx, "vtysh", "-d", "zebra", "-c", fmt.Sprintf("show evpn vni %d json", vni))
	if err != nil {
		return nil
	}
	var info struct {
		VNI            int
		Type           string
		VtepIP         string
		NumRemoteVteps json.RawMessage
		RemoteVteps    json.RawMessage
	}
	if err := json.Unmarshal([]byte(out), &info); err != nil || info.VNI != vni || info.Type != "L2" {
		return nil
	}
	peers := map[string]bool{}
	var list []string
	if len(info.RemoteVteps) > 0 && json.Unmarshal(info.RemoteVteps, &list) == nil {
		for _, p := range list {
			peers[p] = true
		}
	} else {
		var objects []struct {
			IP    string
			Flood string
		}
		if json.Unmarshal(info.RemoteVteps, &objects) == nil {
			for _, p := range objects {
				if p.Flood == "" || p.Flood == "HER" {
					peers[p.IP] = true
				}
			}
		}
	}
	// Older FRR returns the addresses in the count field as an array.
	if len(peers) == 0 {
		var oldList []string
		if len(info.NumRemoteVteps) > 0 && json.Unmarshal(info.NumRemoteVteps, &oldList) == nil {
			for _, p := range oldList {
				peers[p] = true
			}
		}
	}
	var result []string
	for p := range peers {
		if p != "" && p != local {
			result = append(result, p)
		}
	}
	sort.Strings(result)
	return result
}

func (a *Agent) syncEVPNTunnels(ctx context.Context, d *model.NodeDesired) error {
	if d.EVPN == nil || !d.EVPN.Enabled {
		return nil
	}
	local := d.EVPN.LocalVTEP
	desired := map[string]bool{}
	for _, vni := range d.EVPN.VNIs {
		for _, peer := range a.readEVPNPeers(ctx, vni, local) {
			// BUM traffic cannot use a full VXLAN mesh in VPP without split
			// horizon support. Keep the control plane full-mesh through BGP
			// EVPN and use a hub-and-spoke VXLAN dataplane.
			if d.EVPN.HubVTEP != "" && local != d.EVPN.HubVTEP && peer != d.EVPN.HubVTEP {
				continue
			}
			desired[peer+"|"+strconv.Itoa(vni)] = true
		}
	}
	out, err := a.vpp(ctx, "show", "vxlan", "tunnel")
	if err != nil {
		return err
	}
	existing := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		m := vxlanLineRE.FindStringSubmatch(line)
		if m == nil || m[1] != local {
			continue
		}
		key := m[2] + "|" + m[3]
		if !desired[key] {
			if _, err := a.vpp(ctx, "create", "vxlan", "tunnel", "src", m[1], "dst", m[2], "vni", m[3], "del"); err != nil {
				return err
			}
			continue
		}
		existing[key] = true
	}
	for _, vni := range d.EVPN.VNIs {
		for key := range desired {
			parts := strings.SplitN(key, "|", 2)
			if parts[1] != strconv.Itoa(vni) || existing[key] {
				continue
			}
			peer := parts[0]
			tout, err := a.vpp(ctx, "create", "vxlan", "tunnel", "src", local, "dst", peer, "vni", strconv.Itoa(vni))
			if err != nil {
				return err
			}
			name := firstLine(tout)
			if name == "" || strings.Contains(name, " ") {
				return fmt.Errorf("unexpected vxlan tunnel name %q", name)
			}
			if _, err := a.vpp(ctx, "set", "interface", "mtu", strconv.Itoa(model.DefaultMTU), name); err != nil {
				return err
			}
			if _, err := a.vpp(ctx, "set", "interface", "state", name, "up"); err != nil {
				return err
			}
			if _, err := a.vpp(ctx, "set", "interface", "l2", "bridge", name, strconv.Itoa(vni), "shg"); err != nil {
				return err
			}
			existing[key] = true
		}
	}
	return nil
}

func (a *Agent) vxlanInterfaceMap(ctx context.Context, local string) map[string]string {
	out, err := a.vpp(ctx, "show", "interface")
	if err != nil {
		return nil
	}
	idxToName := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 {
			idxToName[f[1]] = f[0]
		}
	}
	out, err = a.vpp(ctx, "show", "vxlan", "tunnel")
	if err != nil {
		return nil
	}
	res := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		var src, dst, vni, swIdx string
		for i := 0; i+1 < len(f); i++ {
			switch f[i] {
			case "src":
				src = f[i+1]
			case "dst":
				dst = f[i+1]
			case "vni":
				vni = f[i+1]
			case "sw-if-idx":
				swIdx = f[i+1]
			}
		}
		if src == local && dst != "" && vni != "" && idxToName[swIdx] != "" {
			res[vni+"|"+dst] = idxToName[swIdx]
		}
	}
	return res
}

func parseL2FIBEntries(out string) map[string]string {
	entries := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 9 || !macLineRE.MatchString(f[0]) {
			continue
		}
		entries[strings.ToLower(f[0])] = f[len(f)-1]
	}
	return entries
}

func (a *Agent) syncEVPNType2(ctx context.Context, d *model.NodeDesired) error {
	if d.EVPN == nil || !d.EVPN.Enabled {
		return nil
	}
	ifaces := a.vxlanInterfaceMap(ctx, d.EVPN.LocalVTEP)
	for _, vni := range d.EVPN.VNIs {
		vniStr := strconv.Itoa(vni)
		fdm := "fdm" + vniStr
		// Advertise only MACs owned by this node's ports. This prevents a
		// remote MAC transiently learned on a local port from being advertised
		// back as local and entering FRR duplicate detection.
		localMACs := map[string]bool{}
		for _, p := range d.Ports {
			if p.VNI == vni && p.MAC != "" {
				localMACs[strings.ToLower(p.MAC)] = true
			}
		}
		for mac := range localMACs {
			_, _ = a.Runner.Run(ctx, "/sbin/bridge", "fdb", "replace", mac, "dev", fdm, "master", "static")
		}
		if fdbOut, err := a.Runner.Run(ctx, "/sbin/bridge", "-j", "fdb", "show", "dev", fdm); err == nil {
			var entries []struct {
				Mac   string `json:"mac"`
				State string `json:"state"`
			}
			if json.Unmarshal([]byte(fdbOut), &entries) == nil {
				for _, e := range entries {
					if e.State == "static" && !localMACs[strings.ToLower(e.Mac)] {
						_, _ = a.Runner.Run(ctx, "/sbin/bridge", "fdb", "del", e.Mac, "dev", fdm, "master", "static")
					}
				}
			}
		}

		// Install remote Type 2 MACs from FRR into the VPP L2 FIB.
		desired := map[string]string{}
		if macOut, err := a.Runner.Run(ctx, "vtysh", "-d", "zebra", "-c", fmt.Sprintf("show evpn mac vni %d json", vni)); err == nil {
			var table struct {
				Macs map[string]struct {
					Type       string `json:"type"`
					RemoteVtep string `json:"remoteVtep"`
				} `json:"macs"`
			}
			if json.Unmarshal([]byte(macOut), &table) == nil {
				for mac, e := range table.Macs {
					if e.Type == "remote" && e.RemoteVtep != "" {
						if ifname := ifaces[vniStr+"|"+e.RemoteVtep]; ifname != "" {
							desired[strings.ToLower(mac)] = ifname
						}
					}
				}
			}
		}
		allExisting := map[string]string{}
		if l2Out, err := a.vpp(ctx, "show", "l2fib", "bd_id", vniStr); err == nil {
			allExisting = parseL2FIBEntries(l2Out)
		}
		// Delete stale remote entries and any entry whose interface disagrees
		// with the EVPN remote VTEP.
		for mac, iface := range allExisting {
			if strings.HasPrefix(iface, "vxlan_tunnel") {
				if want, ok := desired[mac]; !ok || want != iface {
					a.vppIgnore(ctx, "l2fib", "del", mac, vniStr)
				}
				continue
			}
			if want, ok := desired[mac]; ok && want != iface {
				a.vppIgnore(ctx, "l2fib", "del", mac, vniStr)
			}
		}
		for mac, iface := range desired {
			if allExisting[mac] != iface {
				if _, err := a.vpp(ctx, "l2fib", "add", mac, vniStr, iface, "static"); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return ""
}

func netnsExists(ctx context.Context, r Runner, name string) bool {
	out, err := r.Run(ctx, "ip", "netns", "list")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == name {
			return true
		}
	}
	return false
}

// SortedPortIDs is a small helper used in tests and logs.
func SortedPortIDs(ports []model.PortDesired) []string {
	ids := make([]string, 0, len(ports))
	for _, p := range ports {
		ids = append(ids, p.ID)
	}
	sort.Strings(ids)
	return ids
}
