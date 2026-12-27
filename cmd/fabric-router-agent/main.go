package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/akam1o/arca-fabric/internal/ctrlurl"
	"github.com/akam1o/arca-fabric/internal/model"
	"github.com/akam1o/arca-fabric/internal/tlsutil"
)

type routerAgent struct {
	controller     string
	controllers    []string
	controllerIdx  int
	token          string
	arca           string
	vppctl         string
	appliedFIPs    map[string]model.RouterFloatingIPDesired
	hostname       string
	insideIf       string
	outsideIf      string
	outsideAddress string
	outsideGateway string
	natPool        string
	lastConfig     string
	httpClient     *http.Client
	lcpResync      bool
	runCmd         func(ctx context.Context, name string, args ...string) (string, error)
}

var junosIfRE = regexp.MustCompile(`^([a-z]+)-(\d+)/(\d+)/(\d+)(?:\.(\d+))?$`)
var lcpAddrRE = regexp.MustCompile(`inet (\d+\.\d+\.\d+\.\d+/\d+)`)

// junosToLinuxName mirrors arca-router's LCP naming conversion (ge-0/0/0 ->
// ge0-0-0, ge-0/0/0.10 -> ge0-0-0v10).
func junosToLinuxName(name string) (string, error) {
	m := junosIfRE.FindStringSubmatch(name)
	if m == nil {
		return "", fmt.Errorf("invalid Junos interface name %q", name)
	}
	out := fmt.Sprintf("%s%s-%s-%s", m[1], m[2], m[3], m[4])
	if m[5] != "" {
		out += "v" + m[5]
	}
	return out, nil
}

func (a *routerAgent) command(ctx context.Context, name string, args ...string) (string, error) {
	if a.runCmd != nil {
		return a.runCmd(ctx, name, args...)
	}
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return string(out), err
}

// resyncLCP keeps the Linux LCP interface address aligned with the Fabric
// gateway address. arca-router/LCP can leave a stale address after a gateway
// delete/recreate cycle; this removes stale IPv4 addresses on the managed
// inside LCP interface and applies the desired gateway address.
func (a *routerAgent) resyncLCP(ctx context.Context, d *model.RouterDesired) error {
	if !a.lcpResync {
		return nil
	}
	lcpIf, err := junosToLinuxName(a.insideIf)
	if err != nil {
		return nil
	}
	desired := ""
	if len(d.Gateways) == 1 {
		prefix, err := netip.ParsePrefix(d.Gateways[0].TransitCIDR)
		if err != nil {
			return fmt.Errorf("parse transit CIDR %q: %w", d.Gateways[0].TransitCIDR, err)
		}
		desired = fmt.Sprintf("%s/%d", d.Gateways[0].RouterIP, prefix.Bits())
	}
	out, err := a.command(ctx, "ip", "-o", "-4", "addr", "show", "dev", lcpIf)
	if err != nil {
		// LCP interface may not exist yet (or is not managed on this host).
		log.Printf("lcp resync skipped for %s: %v", lcpIf, strings.TrimSpace(out))
		return nil
	}
	current := map[string]bool{}
	for _, m := range lcpAddrRE.FindAllStringSubmatch(out, -1) {
		current[m[1]] = true
	}
	changed := false
	for addr := range current {
		if addr == desired {
			continue
		}
		if _, err := a.command(ctx, "ip", "addr", "del", addr, "dev", lcpIf); err != nil {
			log.Printf("lcp resync: remove stale %s from %s: %v", addr, lcpIf, err)
			continue
		}
		changed = true
	}
	if desired != "" && !current[desired] {
		if _, err := a.command(ctx, "ip", "addr", "replace", desired, "dev", lcpIf); err != nil {
			return fmt.Errorf("lcp resync: set %s on %s: %w", desired, lcpIf, err)
		}
		changed = true
	}
	if changed {
		log.Printf("lcp resync: %s address set to %q", lcpIf, desired)
	}
	return nil
}

func (a *routerAgent) fetchDesired(ctx context.Context) (*model.RouterDesired, error) {
	urls := a.controllers
	if len(urls) == 0 {
		urls = []string{strings.TrimRight(a.controller, "/")}
	}
	var lastErr error
	for i := 0; i < len(urls); i++ {
		idx := (a.controllerIdx + i) % len(urls)
		out, err := a.fetchDesiredFrom(ctx, urls[idx])
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				break
			}
			continue
		}
		if idx != a.controllerIdx {
			log.Printf("controller failover: switched to %s", urls[idx])
			a.controllerIdx = idx
			a.controller = urls[idx]
		}
		return out, nil
	}
	return nil, lastErr
}

func (a *routerAgent) fetchDesiredFrom(ctx context.Context, base string) (*model.RouterDesired, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/router/desired", nil)
	if err != nil {
		return nil, err
	}
	if a.token != "" {
		req.Header.Set("Authorization", "Bearer "+a.token)
	}
	client := a.httpClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	var out model.RouterDesired
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *routerAgent) render(d *model.RouterDesired) (string, error) {
	if len(d.Gateways) > 1 {
		return "", fmt.Errorf("only one gateway per arca-router is supported (got %d)", len(d.Gateways))
	}
	lines := []string{"set system host-name " + a.hostname}
	if len(d.Gateways) == 1 {
		gw := d.Gateways[0]
		prefix, err := netip.ParsePrefix(gw.TransitCIDR)
		if err != nil {
			return "", fmt.Errorf("parse transit CIDR %q: %w", gw.TransitCIDR, err)
		}
		lines = append(lines,
			fmt.Sprintf("set interfaces %s unit 0 family inet address %s/%d", a.insideIf, gw.RouterIP, prefix.Bits()),
			fmt.Sprintf("set routing-options static route %s next-hop %s", gw.VPCCIDR, gw.FabricGatewayIP),
		)
	}
	lines = append(lines,
		fmt.Sprintf("set interfaces %s unit 0 family inet address %s", a.outsideIf, a.outsideAddress),
		fmt.Sprintf("set routing-options static route 0.0.0.0/0 next-hop %s", a.outsideGateway),
	)
	if len(d.Gateways) == 1 {
		lines = append(lines,
			fmt.Sprintf("set forwarding-options nat44 inside-interface %s", a.insideIf),
			fmt.Sprintf("set forwarding-options nat44 outside-interface %s", a.outsideIf),
			fmt.Sprintf("set forwarding-options nat44 pool-address %s", a.natPool),
		)
	}
	return strings.Join(lines, "\n") + "\n", nil
}

func normalizeConfig(s string) string {
	lines := make([]string, 0)
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "##") {
			continue
		}
		lines = append(lines, line)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func (a *routerAgent) runningConfig(ctx context.Context) (string, error) {
	cmd := exec.CommandContext(ctx, a.arca, "show", "configuration")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("arca show configuration: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func (a *routerAgent) apply(ctx context.Context, cfg string, revision int64) error {
	running, err := a.runningConfig(ctx)
	if err == nil && normalizeConfig(running) == normalizeConfig(cfg) {
		return nil
	}
	tmp, err := os.CreateTemp("", "fabric-router-*.conf")
	if err != nil {
		return err
	}
	path := tmp.Name()
	defer os.Remove(path)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(cfg); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	script := fmt.Sprintf("configure\nrestore configuration %s\nshow | compare\ncommit check\ncommit comment \"arca-fabric revision %d\" and-quit\n", path, revision)
	cmd := exec.CommandContext(ctx, a.arca)
	cmd.Stdin = strings.NewReader(script)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	runErr := cmd.Run()
	text := out.String()
	if runErr != nil {
		if strings.Contains(text, "no configuration changes to commit") {
			return nil
		}
		return fmt.Errorf("arca apply failed: %w: %s", runErr, strings.TrimSpace(text))
	}
	if !strings.Contains(text, "commit complete") {
		return fmt.Errorf("arca commit did not complete: %s", strings.TrimSpace(text))
	}
	log.Printf("applied arca-router revision %d", revision)
	return nil
}

func (a *routerAgent) vpp(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, a.vppctl, args...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("vppctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func (a *routerAgent) mapping(ctx context.Context, proto, local, external string, del bool) {
	args := []string{"nat44", "add", "static", "mapping", proto, "local", local, "external", external}
	if del {
		args = append(args, "del")
	}
	out, err := a.vpp(ctx, args...)
	if err != nil {
		log.Printf("floating-ip mapping %s %s <-> %s: %v", proto, local, external, err)
		return
	}
	if strings.Contains(strings.ToLower(out), "failed") || strings.Contains(strings.ToLower(out), "disabled") || strings.Contains(strings.ToLower(out), "error") {
		log.Printf("floating-ip mapping %s %s <-> %s: %s", proto, local, external, strings.TrimSpace(out))
	}
}

func (a *routerAgent) reconcileFloatingIPs(ctx context.Context, desired []model.RouterFloatingIPDesired) error {
	if a.appliedFIPs == nil {
		a.appliedFIPs = map[string]model.RouterFloatingIPDesired{}
	}
	want := map[string]model.RouterFloatingIPDesired{}
	for _, f := range desired {
		want[f.ID] = f
	}
	for id, old := range a.appliedFIPs {
		if n, ok := want[id]; !ok || n.InternalIP != old.InternalIP || n.ExternalIP != old.ExternalIP {
			for _, proto := range []string{"tcp", "udp", "icmp"} {
				a.mapping(ctx, proto, old.InternalIP, old.ExternalIP, true)
			}
			delete(a.appliedFIPs, id)
		}
	}
	for id, f := range want {
		if _, ok := a.appliedFIPs[id]; ok {
			continue
		}
		for _, proto := range []string{"tcp", "udp", "icmp"} {
			a.mapping(ctx, proto, f.InternalIP, f.ExternalIP, true)
			a.mapping(ctx, proto, f.InternalIP, f.ExternalIP, false)
		}
		a.appliedFIPs[id] = f
		log.Printf("applied floating IP %s %s <-> %s", f.ID, f.ExternalIP, f.InternalIP)
	}
	return nil
}

func (a *routerAgent) sync(ctx context.Context) error {
	d, err := a.fetchDesired(ctx)
	if err != nil {
		return err
	}
	cfg, err := a.render(d)
	if err != nil {
		return err
	}
	if cfg != a.lastConfig {
		if err := a.apply(ctx, cfg, d.Revision); err != nil {
			return err
		}
		a.lastConfig = cfg
	}
	if err := a.reconcileFloatingIPs(ctx, d.FloatingIPs); err != nil {
		return err
	}
	return a.resyncLCP(ctx, d)
}

func main() {
	var (
		controller     = flag.String("controller", "http://127.0.0.1:8080", "controller URL or comma-separated list for failover")
		token          = flag.String("token", os.Getenv("FABRIC_TOKEN"), "optional bearer token")
		arca           = flag.String("arca", "arca", "path to arca CLI")
		vppctl         = flag.String("vppctl", "vppctl", "path to vppctl for floating-IP static mappings")
		hostname       = flag.String("hostname", "fabric-router", "arca-router host-name")
		insideIf       = flag.String("inside-if", "ge-0/0/0", "arca-router inside interface")
		outsideIf      = flag.String("outside-if", "ge-0/0/1", "arca-router outside interface")
		outsideAddress = flag.String("outside-address", "", "outside interface address CIDR")
		outsideGateway = flag.String("outside-gateway", "", "outside default gateway")
		natPool        = flag.String("nat-pool", "", "NAT44 pool address")
		poll           = flag.Duration("poll", 2*time.Second, "poll interval")
		once           = flag.Bool("once", false, "sync once and exit")
		tlsCA          = flag.String("tls-ca", os.Getenv("FABRIC_TLS_CA"), "CA bundle for verifying the controller (enables TLS)")
		tlsCert        = flag.String("tls-cert", os.Getenv("FABRIC_TLS_CERT"), "client certificate for mTLS")
		tlsKey         = flag.String("tls-key", os.Getenv("FABRIC_TLS_KEY"), "client private key for mTLS")
		lcpResync      = flag.Bool("lcp-resync", true, "keep the inside Linux LCP interface address aligned with the Fabric gateway")
	)
	flag.Parse()
	tlsCfg, err := tlsutil.ClientConfig(*tlsCA, *tlsCert, *tlsKey)
	if err != nil {
		log.Fatalf("tls config: %v", err)
	}
	if *outsideAddress == "" || *outsideGateway == "" || *natPool == "" {
		log.Fatal("--outside-address, --outside-gateway and --nat-pool are required")
	}
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	controllers := ctrlurl.Parse(*controller)
	if len(controllers) == 0 {
		controllers = []string{strings.TrimRight(*controller, "/")}
	}
	a := &routerAgent{
		controller: controllers[0], controllers: controllers, token: *token, arca: *arca, vppctl: *vppctl, hostname: *hostname,
		insideIf: *insideIf, outsideIf: *outsideIf,
		outsideAddress: *outsideAddress, outsideGateway: *outsideGateway, natPool: *natPool,
		lcpResync: *lcpResync,
	}
	if tlsCfg != nil {
		a.httpClient = &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: tlsCfg}}
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if *once {
		if err := a.sync(ctx); err != nil {
			log.Fatalf("sync: %v", err)
		}
		return
	}
	log.Printf("fabric-router-agent controller=%s inside=%s outside=%s", *controller, *insideIf, *outsideIf)
	for {
		if err := a.sync(ctx); err != nil {
			log.Printf("sync failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(*poll):
		}
	}
}
