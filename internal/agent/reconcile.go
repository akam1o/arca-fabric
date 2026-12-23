package agent

import (
	"context"
	"fmt"
	"log"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/akam1o/arca-fabric/internal/model"
)

var (
	vxlanLineRE = regexp.MustCompile(`src (\S+) dst (\S+).*vni (\d+)`)
	tapNameRE   = regexp.MustCompile(`^tap(\d+)$`)
	bdLineRE    = regexp.MustCompile(`^\s*(\d+)\s+\d+\s+`)
	linkNameRE  = regexp.MustCompile(`^\d+:\s+([^:@]+)`)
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
	return &Agent{
		Node:              node,
		ControllerURL:     controllerURL,
		Token:             token,
		UnderlayInterface: underlayIf,
		VPPCTL:            vppctl,
		Runner:            ExecRunner{},
		Client:            NewClient(controllerURL, token),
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
			a.postStatus(ctx, d.Revision, "in sync")
			return nil
		}
	}
	if err := a.Apply(ctx, d); err != nil {
		a.postStatus(ctx, d.Revision, "error: "+err.Error())
		return err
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
	for _, s := range []string{"already exists", "already present", "exists", "no such", "not found", "not in use", "no vxlan", "no bridge", "no interfaces"} {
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
	for _, p := range d.Ports {
		if !haveIf[fmt.Sprintf("tap%d", p.TapID)] {
			return false, nil
		}
		if p.BindingType == "netns" && !netnsExists(ctx, a.Runner, p.NetNS) {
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
		for _, s := range d.Subnets {
			for _, peer := range s.Peers {
				if !haveTunnel[peer+"|"+strconv.Itoa(s.VNI)] {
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
	if err := a.cleanup(ctx, localIP); err != nil {
		return err
	}

	vniBySubnet := map[string]int{}
	for _, s := range d.Subnets {
		vniBySubnet[s.ID] = s.VNI
		vni := strconv.Itoa(s.VNI)
		if _, err := a.vpp(ctx, "create", "bridge-domain", vni); err != nil {
			return err
		}
		for _, peer := range s.Peers {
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
			if _, err := a.vpp(ctx, "set", "interface", "l2", "bridge", name, vni); err != nil {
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
		args := []string{"create", "tap", "id", strconv.Itoa(p.TapID)}
		if p.BindingType == "netns" {
			if p.NetNS == "" {
				return fmt.Errorf("port %s has empty netns", p.ID)
			}
			if _, err := a.Runner.Run(ctx, "ip", "netns", "add", p.NetNS); err != nil && !benignOutput(err.Error()) {
				// If the namespace still exists, continue; the tap can be
				// recreated in it after cleanup.
				if !netnsExists(ctx, a.Runner, p.NetNS) {
					return fmt.Errorf("create netns %s: %w", p.NetNS, err)
				}
			}
			args = append(args, "host-ns", p.NetNS)
		}
		args = append(args, "host-if-name", p.TapName, "hw-addr", p.MAC)
		out, err := a.vpp(ctx, args...)
		if err != nil {
			return err
		}
		vppTap := firstLine(out)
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
		if p.BindingType == "netns" {
			if err := a.configureNetNS(ctx, p); err != nil {
				return err
			}
		} else {
			if _, err := a.Runner.Run(ctx, "ip", "link", "set", "dev", p.TapName, "address", p.MAC, "mtu", strconv.Itoa(p.MTU), "up"); err != nil {
				return fmt.Errorf("configure kvm tap %s: %w", p.TapName, err)
			}
		}
	}
	return nil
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
	for _, c := range cmds {
		if _, err := a.Runner.Run(ctx, c[0], c[1:]...); err != nil {
			return fmt.Errorf("configure netns %s: %w", p.NetNS, err)
		}
	}
	return nil
}

func (a *Agent) cleanup(ctx context.Context, localIP string) error {
	// Delete managed VXLAN tunnels.
	out, _ := a.vpp(ctx, "show", "vxlan", "tunnel")
	for _, line := range strings.Split(out, "\n") {
		m := vxlanLineRE.FindStringSubmatch(line)
		if m == nil || m[1] != localIP {
			continue
		}
		if _, err := a.vpp(ctx, "create", "vxlan", "tunnel", "src", m[1], "dst", m[2], "vni", m[3], "del"); err != nil {
			return err
		}
	}

	// Delete managed TAP interfaces.
	out, _ = a.vpp(ctx, "show", "interface")
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		m := tapNameRE.FindStringSubmatch(fields[0])
		if m == nil {
			continue
		}
		id, _ := strconv.Atoi(m[1])
		if id < model.FirstTapID {
			continue
		}
		a.vppIgnore(ctx, "delete", "tap", fields[0])
	}

	// Delete managed bridge domains.
	out, _ = a.vpp(ctx, "show", "bridge-domain")
	for _, line := range strings.Split(out, "\n") {
		m := bdLineRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		id, _ := strconv.Atoi(m[1])
		if id < model.FirstVNI {
			continue
		}
		a.vppIgnore(ctx, "create", "bridge-domain", m[1], "del")
	}

	// Delete managed namespaces.
	out, _ = a.Runner.Run(ctx, "ip", "netns", "list")
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || !strings.HasPrefix(fields[0], "fabric-") {
			continue
		}
		_, _ = a.Runner.Run(ctx, "ip", "netns", "del", fields[0])
	}

	// Delete managed KVM TAP interfaces left in the root namespace.
	out, _ = a.Runner.Run(ctx, "ip", "-o", "link", "show")
	for _, line := range strings.Split(out, "\n") {
		m := linkNameRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if regexp.MustCompile(`^fabric\d+$`).MatchString(m[1]) {
			_, _ = a.Runner.Run(ctx, "ip", "link", "del", m[1])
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
