// Package lbclient is a small client for the arca-lb Controller v2 REST API
// (VirtualIP management over mTLS).
package lbclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

var (
	ErrNotFound = errors.New("load balancer VIP not found")
	ErrConflict = errors.New("load balancer VIP conflict")
)

type Backend struct {
	Address string `json:"address"`
	Weight  int    `json:"weight,omitempty"`
}

type HTTPHealthCheck struct {
	Port   int    `json:"port"`
	Path   string `json:"path,omitempty"`
	Method string `json:"method,omitempty"`
}

type TCPHealthCheck struct {
	Port int `json:"port"`
}

type HealthCheck struct {
	Type            string           `json:"type"`
	IntervalSeconds int              `json:"intervalSeconds,omitempty"`
	TimeoutSeconds  int              `json:"timeoutSeconds,omitempty"`
	RiseCount       int              `json:"riseCount,omitempty"`
	FallCount       int              `json:"fallCount,omitempty"`
	HTTP            *HTTPHealthCheck `json:"http,omitempty"`
	TCP             *TCPHealthCheck  `json:"tcp,omitempty"`
}

type Spec struct {
	ClusterRef  string       `json:"clusterRef,omitempty"`
	Address     string       `json:"address"`
	Port        int          `json:"port"`
	Protocol    string       `json:"protocol"`
	EncapType   string       `json:"encapType,omitempty"`
	DSCP        *int         `json:"dscp,omitempty"`
	Backends    []Backend    `json:"backends,omitempty"`
	HealthCheck *HealthCheck `json:"healthCheck,omitempty"`
}

type Metadata struct {
	Name            string            `json:"name"`
	Namespace       string            `json:"namespace"`
	ResourceVersion string            `json:"resourceVersion,omitempty"`
	Annotations     map[string]string `json:"annotations,omitempty"`
}

type VirtualIP struct {
	APIVersion string     `json:"apiVersion,omitempty"`
	Kind       string     `json:"kind,omitempty"`
	Metadata   Metadata   `json:"metadata"`
	Spec       Spec       `json:"spec"`
	Status     *VIPStatus `json:"status,omitempty"`
}

type Condition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

type VIPStatus struct {
	ObservedGeneration int64       `json:"observedGeneration"`
	HealthyBackends    int         `json:"healthyBackends"`
	TotalBackends      int         `json:"totalBackends"`
	Ready              bool        `json:"ready"`
	Conditions         []Condition `json:"conditions,omitempty"`
}

type Client struct {
	BaseURL string
	HTTP    *http.Client
}

func New(baseURL string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), HTTP: httpClient}
}

func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
	var r io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, r)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if resp.StatusCode == http.StatusConflict || resp.StatusCode == http.StatusPreconditionFailed {
		return fmt.Errorf("%w: %s", ErrConflict, strings.TrimSpace(string(data)))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("arca-lb %s %s: HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("decode arca-lb response: %w", err)
		}
	}
	return nil
}

func vipPath(namespace, name string) string {
	return "/api/v1/vips/" + url.PathEscape(namespace) + "/" + url.PathEscape(name)
}

func (c *Client) GetVIP(ctx context.Context, namespace, name string) (*VirtualIP, error) {
	var out VirtualIP
	if err := c.do(ctx, http.MethodGet, vipPath(namespace, name), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CreateVIP(ctx context.Context, vip VirtualIP) (*VirtualIP, error) {
	vip.APIVersion = "arca.io/v1alpha1"
	vip.Kind = "VirtualIP"
	var out VirtualIP
	if err := c.do(ctx, http.MethodPost, "/api/v1/vips", vip, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateVIP(ctx context.Context, vip VirtualIP) (*VirtualIP, error) {
	vip.APIVersion = "arca.io/v1alpha1"
	vip.Kind = "VirtualIP"
	var out VirtualIP
	if err := c.do(ctx, http.MethodPut, vipPath(vip.Metadata.Namespace, vip.Metadata.Name), vip, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteVIP(ctx context.Context, namespace, name string) error {
	err := c.do(ctx, http.MethodDelete, vipPath(namespace, name), nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

func (c *Client) GetVIPStatus(ctx context.Context, namespace, name string) (*VIPStatus, error) {
	var out struct {
		Status VIPStatus `json:"status"`
	}
	if err := c.do(ctx, http.MethodGet, vipPath(namespace, name)+"/status", nil, &out); err != nil {
		return nil, err
	}
	return &out.Status, nil
}
