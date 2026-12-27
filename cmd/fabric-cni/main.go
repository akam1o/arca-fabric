package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/akam1o/arca-fabric/internal/ctrlurl"
	"github.com/akam1o/arca-fabric/internal/tlsutil"
)

const (
	netnsDir    = "/var/run/netns"
	defaultWait = 30 * time.Second
)

type netConf struct {
	CNIVersion     string   `json:"cniVersion"`
	Name           string   `json:"name"`
	Type           string   `json:"type"`
	Controller     string   `json:"controller"`
	Token          string   `json:"token"`
	Tenant         string   `json:"tenant,omitempty"`
	VPC            string   `json:"vpc,omitempty"`
	Subnet         string   `json:"subnet"`
	Node           string   `json:"node"`
	SecurityGroups []string `json:"securityGroups,omitempty"`
	IP             string   `json:"ip,omitempty"`
	TLSCA          string   `json:"tlsCA,omitempty"`
	TLSCert        string   `json:"tlsCert,omitempty"`
	TLSKey         string   `json:"tlsKey,omitempty"`
}

type apiClient struct {
	base   string
	bases  []string
	active int
	token  string
	http   *http.Client
}

type httpStatusError struct {
	status int
	body   string
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.status, e.body)
}

func (c *apiClient) do(method, path string, body any, out any) error {
	var payload []byte
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = data
	}
	bases := c.bases
	if len(bases) == 0 {
		bases = []string{c.base}
	}
	var lastErr error
	for i := 0; i < len(bases); i++ {
		idx := (c.active + i) % len(bases)
		if err := c.doBase(bases[idx], method, path, payload, out); err != nil {
			lastErr = err
			continue
		}
		if idx != c.active {
			c.active = idx
			c.base = bases[idx]
		}
		return nil
	}
	return lastErr
}

func (c *apiClient) doBase(base, method, path string, payload []byte, out any) error {
	var r io.Reader
	if payload != nil {
		r = bytes.NewReader(payload)
	}
	req, err := http.NewRequest(method, base+path, r)
	if err != nil {
		return err
	}
	if payload != nil {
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
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &httpStatusError{status: resp.StatusCode, body: strings.TrimSpace(string(data))}
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("decode %s: %w", path, err)
		}
	}
	return nil
}

func isNotFound(err error) bool {
	var he *httpStatusError
	return errors.As(err, &he) && he.status == http.StatusNotFound
}

type portBinding struct {
	Type   string `json:"type"`
	Node   string `json:"node"`
	NetNS  string `json:"netns,omitempty"`
	IfName string `json:"ifname,omitempty"`
}

type port struct {
	ID        string      `json:"id"`
	SubnetID  string      `json:"subnet_id"`
	IP        string      `json:"ip"`
	MAC       string      `json:"mac"`
	Binding   portBinding `json:"binding"`
	CreatedAt string      `json:"created_at"`
}

type subnet struct {
	ID   string `json:"id"`
	CIDR string `json:"cidr"`
	VNI  int    `json:"vni"`
}

type createPortReq struct {
	ID               string      `json:"id"`
	Name             string      `json:"name,omitempty"`
	Subnet           string      `json:"subnet_id"`
	IP               string      `json:"ip,omitempty"`
	Binding          portBinding `json:"binding"`
	SecurityGroupIDs []string    `json:"security_groups,omitempty"`
}

type stateResp struct {
	Revision int64 `json:"revision"`
}

type nodeResp struct {
	Name            string `json:"name"`
	AppliedRevision int64  `json:"applied_revision"`
	Message         string `json:"message"`
}

type cniIPConfig struct {
	Interface *int   `json:"interface,omitempty"`
	Address   string `json:"address"`
	Gateway   string `json:"gateway,omitempty"`
}

type cniRoute struct {
	Dst string `json:"dst"`
	GW  string `json:"gw,omitempty"`
}

type cniInterface struct {
	Name    string `json:"name"`
	Mac     string `json:"mac,omitempty"`
	Sandbox string `json:"sandbox,omitempty"`
}

type cniResult struct {
	CNIVersion string         `json:"cniVersion"`
	Interfaces []cniInterface `json:"interfaces"`
	IPs        []cniIPConfig  `json:"ips"`
	Routes     []cniRoute     `json:"routes"`
	DNS        struct{}       `json:"dns"`
}

type legacyIPConfig struct {
	IP      string     `json:"ip"`
	Gateway string     `json:"gateway,omitempty"`
	Routes  []cniRoute `json:"routes,omitempty"`
}

type legacyResult struct {
	CNIVersion string          `json:"cniVersion"`
	IP4        *legacyIPConfig `json:"ip4,omitempty"`
	DNS        struct{}        `json:"dns"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "fabric-cni:", err)
		os.Exit(1)
	}
}

func run() error {
	cmd := os.Getenv("CNI_COMMAND")
	if cmd == "VERSION" {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"cniVersion":        "1.0.0",
			"supportedVersions": []string{"0.3.1", "0.4.0", "1.0.0"},
		})
	}
	if cmd == "" {
		return errors.New("CNI_COMMAND is not set")
	}
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		return fmt.Errorf("read stdin: %w", err)
	}
	var cfg netConf
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return fmt.Errorf("parse CNI config: %w", err)
	}
	if cfg.Controller == "" {
		cfg.Controller = os.Getenv("FABRIC_CONTROLLER")
	}
	if cfg.Token == "" {
		cfg.Token = os.Getenv("FABRIC_TOKEN")
	}
	if cfg.Node == "" {
		cfg.Node = os.Getenv("FABRIC_NODE")
	}
	if cfg.TLSCA == "" {
		cfg.TLSCA = os.Getenv("FABRIC_TLS_CA")
	}
	if cfg.TLSCert == "" {
		cfg.TLSCert = os.Getenv("FABRIC_TLS_CERT")
	}
	if cfg.TLSKey == "" {
		cfg.TLSKey = os.Getenv("FABRIC_TLS_KEY")
	}
	if cfg.CNIVersion == "" {
		cfg.CNIVersion = "1.0.0"
	}
	if cfg.Controller == "" {
		return errors.New("controller is required in CNI config or FABRIC_CONTROLLER")
	}
	if cfg.Subnet == "" {
		return errors.New("subnet is required in CNI config")
	}
	containerID := os.Getenv("CNI_CONTAINERID")
	ifname := os.Getenv("CNI_IFNAME")
	if containerID == "" || ifname == "" {
		return errors.New("CNI_CONTAINERID and CNI_IFNAME are required")
	}
	bases := ctrlurl.Parse(cfg.Controller)
	if len(bases) == 0 {
		bases = []string{strings.TrimRight(cfg.Controller, "/")}
	}
	tlsCfg, err := tlsutil.ClientConfig(cfg.TLSCA, cfg.TLSCert, cfg.TLSKey)
	if err != nil {
		return fmt.Errorf("tls config: %w", err)
	}
	httpClient := &http.Client{Timeout: 10 * time.Second}
	if tlsCfg != nil {
		httpClient.Transport = &http.Transport{TLSClientConfig: tlsCfg}
	}
	api := &apiClient{
		base:  bases[0],
		bases: bases,
		token: cfg.Token,
		http:  httpClient,
	}
	if cfg.Node == "" {
		host, _ := os.Hostname()
		cfg.Node = resolveNode(api, os.Getenv("KUBERNETES_NODE_NAME"), host)
	}
	if cfg.Node == "" {
		return errors.New("node is required in CNI config, FABRIC_NODE, or resolvable from KUBERNETES_NODE_NAME/hostname")
	}
	idHash := shortHash(containerID + "|" + ifname)
	portID := "cni-" + idHash
	alias := "fabric-cni-" + idHash
	switch cmd {
	case "ADD":
		return cmdAdd(api, cfg, portID, alias, ifname, os.Getenv("CNI_NETNS"))
	case "DEL":
		return cmdDel(api, cfg.Node, portID, alias)
	case "CHECK":
		return cmdCheck(api, cfg, portID, alias, ifname)
	default:
		return fmt.Errorf("unsupported CNI_COMMAND %q", cmd)
	}
}

func resolveNode(api *apiClient, hints ...string) string {
	var nodes []struct {
		Name     string `json:"name"`
		Hostname string `json:"hostname"`
	}
	if err := api.do(http.MethodGet, "/v1/nodes", nil, &nodes); err != nil {
		return ""
	}
	for _, hint := range hints {
		if hint == "" {
			continue
		}
		for _, n := range nodes {
			if n.Name == hint || (n.Hostname != "" && n.Hostname == hint) {
				return n.Name
			}
		}
	}
	return ""
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

func cmdAdd(api *apiClient, cfg netConf, portID, alias, ifname, netnsPath string) error {
	if netnsPath == "" {
		return errors.New("CNI_NETNS is required for ADD")
	}
	if err := mountNetNS(netnsPath, alias); err != nil {
		return err
	}
	rollback := func() {
		_ = api.do(http.MethodDelete, "/v1/ports/"+portID, nil, nil)
		unmountNetNS(alias)
	}
	req := createPortReq{
		ID:     portID,
		Name:   portID,
		Subnet: cfg.Subnet,
		IP:     cfg.IP,
		Binding: portBinding{
			Type:   "netns",
			Node:   cfg.Node,
			NetNS:  alias,
			IfName: ifname,
		},
		SecurityGroupIDs: cfg.SecurityGroups,
	}
	var p port
	err := api.do(http.MethodPost, "/v1/ports", req, &p)
	if err != nil {
		var he *httpStatusError
		if errors.As(err, &he) && he.status == http.StatusConflict {
			// ADD retry: reuse an existing port only if it is the same attachment.
			var existing port
			if getErr := api.do(http.MethodGet, "/v1/ports/"+portID, nil, &existing); getErr != nil {
				rollback()
				return fmt.Errorf("port %s already exists but cannot be read: %w", portID, getErr)
			}
			if existing.SubnetID != cfg.Subnet || existing.Binding.Node != cfg.Node ||
				existing.Binding.NetNS != alias || existing.Binding.IfName != ifname {
				rollback()
				return fmt.Errorf("port %s exists with a different binding", portID)
			}
			p = existing
		} else {
			rollback()
			return fmt.Errorf("create port %s: %w", portID, err)
		}
	}
	var sn subnet
	if err := api.do(http.MethodGet, "/v1/subnets/"+cfg.Subnet, nil, &sn); err != nil {
		rollback()
		return fmt.Errorf("read subnet %s: %w", cfg.Subnet, err)
	}
	prefix, err := netip.ParsePrefix(sn.CIDR)
	if err != nil {
		rollback()
		return fmt.Errorf("parse subnet CIDR %q: %w", sn.CIDR, err)
	}
	gateway := prefix.Addr().Next().String()
	prefixLen := prefix.Bits()

	if err := waitNodeApplied(api, cfg.Node, defaultWait); err != nil {
		rollback()
		return err
	}
	result := buildResult(cfg.CNIVersion, ifname, p.MAC, os.Getenv("CNI_NETNS"), p.IP, prefixLen, gateway)
	return json.NewEncoder(os.Stdout).Encode(result)
}

func cmdDel(api *apiClient, node, portID, alias string) error {
	err := api.do(http.MethodDelete, "/v1/ports/"+portID, nil, nil)
	if err != nil && !isNotFound(err) {
		return fmt.Errorf("delete port %s: %w", portID, err)
	}
	// Best effort: wait for the node to apply the deletion so the TAP and IP
	// are released before a subsequent ADD reuses the address.
	_ = waitNodeApplied(api, node, 10*time.Second)
	unmountNetNS(alias)
	return nil
}

func cmdCheck(api *apiClient, cfg netConf, portID, alias, ifname string) error {
	var p port
	if err := api.do(http.MethodGet, "/v1/ports/"+portID, nil, &p); err != nil {
		return fmt.Errorf("port %s: %w", portID, err)
	}
	if p.Binding.Node != cfg.Node || p.Binding.NetNS != alias || p.Binding.IfName != ifname {
		return fmt.Errorf("port %s binding does not match this attachment", portID)
	}
	var n nodeResp
	if err := api.do(http.MethodGet, "/v1/nodes/"+cfg.Node, nil, &n); err != nil {
		return fmt.Errorf("node %s: %w", cfg.Node, err)
	}
	if n.Message != "in sync" {
		return fmt.Errorf("node %s is not in sync: %s", cfg.Node, n.Message)
	}
	return nil
}

func waitNodeApplied(api *apiClient, node string, timeout time.Duration) error {
	var st stateResp
	if err := api.do(http.MethodGet, "/v1/state", nil, &st); err != nil {
		return fmt.Errorf("read state: %w", err)
	}
	deadline := time.Now().Add(timeout)
	last := ""
	for time.Now().Before(deadline) {
		var n nodeResp
		if err := api.do(http.MethodGet, "/v1/nodes/"+node, nil, &n); err == nil {
			last = fmt.Sprintf("applied=%d desired=%d status=%q", n.AppliedRevision, st.Revision, n.Message)
			if n.AppliedRevision >= st.Revision && n.Message == "in sync" {
				return nil
			}
		} else {
			last = err.Error()
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for node %s to apply revision %d (%s)", node, st.Revision, last)
}

func buildResult(version, ifname, mac, sandbox, ip string, prefixLen int, gateway string) any {
	address := fmt.Sprintf("%s/%d", ip, prefixLen)
	routes := []cniRoute{{Dst: "0.0.0.0/0", GW: gateway}}
	if strings.HasPrefix(version, "0.") {
		return legacyResult{
			CNIVersion: version,
			IP4:        &legacyIPConfig{IP: address, Gateway: gateway, Routes: routes},
		}
	}
	idx := 0
	return cniResult{
		CNIVersion: version,
		Interfaces: []cniInterface{{Name: ifname, Mac: mac, Sandbox: sandbox}},
		IPs:        []cniIPConfig{{Interface: &idx, Address: address, Gateway: gateway}},
		Routes:     routes,
	}
}

func mountNetNS(netnsPath, alias string) error {
	if err := os.MkdirAll(netnsDir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", netnsDir, err)
	}
	target := netnsDir + "/" + alias
	_ = syscall.Unmount(target, 0)
	_ = os.Remove(target)
	f, err := os.OpenFile(target, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return fmt.Errorf("create netns mountpoint: %w", err)
	}
	_ = f.Close()
	if err := syscall.Mount(netnsPath, target, "", syscall.MS_BIND, ""); err != nil {
		_ = os.Remove(target)
		return fmt.Errorf("bind mount netns %s to %s: %w", netnsPath, target, err)
	}
	return nil
}

func unmountNetNS(alias string) {
	target := netnsDir + "/" + alias
	_ = syscall.Unmount(target, 0)
	_ = os.Remove(target)
}
