// Package dnsclient is a small client for the arca-dns controller API used by
// arca-fabric to reconcile private DNS records.
package dnsclient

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
	ErrNotFound = errors.New("dns zone not found")
	ErrConflict = errors.New("dns zone version conflict")
)

type Record struct {
	ID    string `json:"id,omitempty"`
	Name  string `json:"name"`
	Type  string `json:"type"`
	TTL   uint32 `json:"ttl"`
	Value string `json:"value"`
}

type RecordUpdate struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Type  string `json:"type"`
	TTL   uint32 `json:"ttl"`
	Value string `json:"value"`
}

type Zone struct {
	Name    string   `json:"name"`
	Version string   `json:"version"`
	Records []Record `json:"records"`
}

type SOA struct {
	MName   string `json:"mname"`
	RName   string `json:"rname"`
	Serial  uint32 `json:"serial"`
	Refresh uint32 `json:"refresh"`
	Retry   uint32 `json:"retry"`
	Expire  uint32 `json:"expire"`
	Minimum uint32 `json:"minimum"`
}

type Client struct {
	BaseURL string
	APIKey  string
	HTTP    *http.Client
}

func New(baseURL, apiKey string, httpClient *http.Client) *Client {
	base := strings.TrimRight(baseURL, "/")
	if !strings.HasSuffix(base, "/api/v1") {
		base += "/api/v1"
	}
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	return &Client{BaseURL: base, APIKey: apiKey, HTTP: httpClient}
}

func (c *Client) zonePath(zone string) string {
	return c.BaseURL + "/zones/" + url.PathEscape(zone)
}

func (c *Client) do(ctx context.Context, method, path string, body any, ifMatch string, out any) (string, error) {
	var r io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return "", err
		}
		r = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, path, r)
	if err != nil {
		return "", err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if c.APIKey != "" {
		req.Header.Set("X-API-Key", c.APIKey)
	}
	if ifMatch != "" {
		req.Header.Set("If-Match", `"`+strings.Trim(ifMatch, `"`)+`"`)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode == http.StatusNotFound {
		return "", ErrNotFound
	}
	if resp.StatusCode == http.StatusConflict || resp.StatusCode == http.StatusPreconditionFailed {
		return "", fmt.Errorf("%w: %s", ErrConflict, strings.TrimSpace(string(data)))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("arca-dns %s %s: HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	etag := strings.Trim(resp.Header.Get("ETag"), `"`)
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return etag, fmt.Errorf("decode arca-dns response: %w", err)
		}
	}
	return etag, nil
}

// GetZone fetches the current records and version of a zone. It returns
// ErrNotFound when the zone does not exist.
func (c *Client) GetZone(ctx context.Context, zone string) (*Zone, error) {
	var resp struct {
		Records []Record `json:"records"`
	}
	etag, err := c.do(ctx, http.MethodGet, c.zonePath(zone)+"/records", nil, "", &resp)
	if err != nil {
		return nil, err
	}
	return &Zone{Name: zone, Version: etag, Records: resp.Records}, nil
}

// CreateZone creates a zone with the supplied records. arca-dns requires an
// apex NS record, so a default one is added when the caller did not provide it.
func (c *Client) CreateZone(ctx context.Context, zone string, records []Record) (*Zone, error) {
	hasApexNS := false
	for _, rec := range records {
		if strings.EqualFold(rec.Type, "NS") && (rec.Name == "@" || rec.Name == zone) {
			hasApexNS = true
			break
		}
	}
	if !hasApexNS {
		records = append(append([]Record(nil), records...), Record{
			Name: "@", Type: "NS", TTL: 300, Value: "ns1." + zone,
		})
	}
	body := map[string]any{
		"name": zone,
		"soa": SOA{
			MName: "ns1", RName: "hostmaster",
			Refresh: 3600, Retry: 1800, Expire: 604800, Minimum: 300,
		},
		"records": records,
	}
	var out Zone
	etag, err := c.do(ctx, http.MethodPost, c.BaseURL+"/zones", body, "", &out)
	if err != nil {
		return nil, err
	}
	if out.Version == "" {
		out.Version = etag
	}
	return &out, nil
}

// BulkRecords applies create/update/delete operations atomically to a zone.
func (c *Client) BulkRecords(ctx context.Context, zone, version string, create []Record, update []RecordUpdate, deleteIDs []string) (*Zone, error) {
	body := map[string]any{}
	if len(create) > 0 {
		body["create"] = create
	}
	if len(update) > 0 {
		body["update"] = update
	}
	if len(deleteIDs) > 0 {
		del := make([]map[string]string, 0, len(deleteIDs))
		for _, id := range deleteIDs {
			del = append(del, map[string]string{"id": id})
		}
		body["delete"] = del
	}
	var out Zone
	etag, err := c.do(ctx, http.MethodPost, c.zonePath(zone)+"/records/batch", body, version, &out)
	if err != nil {
		return nil, err
	}
	if out.Version == "" {
		out.Version = etag
	}
	return &out, nil
}

// DeleteZone deletes a zone using optimistic concurrency.
func (c *Client) DeleteZone(ctx context.Context, zone, version string) error {
	_, err := c.do(ctx, http.MethodDelete, c.zonePath(zone), nil, version, nil)
	return err
}
