package dnsprovider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

type CloudflareProvider struct {
	name    string
	token   string
	baseURL string
	http    *http.Client
	mu      sync.Mutex
	zoneIDs map[string]string
}

func NewCloudflareProvider(name, token, baseURL string, httpClient *http.Client) *CloudflareProvider {
	if baseURL == "" {
		baseURL = "https://api.cloudflare.com/client/v4"
	}
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	return &CloudflareProvider{name: name, token: token, baseURL: strings.TrimRight(baseURL, "/"), http: httpClient, zoneIDs: map[string]string{}}
}

func (p *CloudflareProvider) Name() string { return p.name }
func (p *CloudflareProvider) Type() string { return "cloudflare" }
func (p *CloudflareProvider) Capabilities() Capabilities {
	return Capabilities{PTR: false, CreateZone: false, DeleteZone: false, OwnershipMetadata: true}
}

type cfError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type cfEnvelope struct {
	Success    bool            `json:"success"`
	Errors     []cfError       `json:"errors"`
	Result     json.RawMessage `json:"result"`
	ResultInfo struct {
		Page       int `json:"page"`
		TotalPages int `json:"total_pages"`
	} `json:"result_info"`
}

func (p *CloudflareProvider) do(ctx context.Context, method, path string, body any, out any) error {
	var r io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.baseURL+path, r)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	var env cfEnvelope
	if len(data) > 0 && json.Unmarshal(data, &env) == nil {
		if resp.StatusCode == http.StatusNotFound {
			return ErrNotFound
		}
		if !env.Success || resp.StatusCode < 200 || resp.StatusCode >= 300 {
			msg := strings.TrimSpace(string(data))
			if len(env.Errors) > 0 {
				msg = env.Errors[0].Message
			}
			return fmt.Errorf("cloudflare %s %s: HTTP %d: %s", method, path, resp.StatusCode, msg)
		}
		if out != nil && len(env.Result) > 0 {
			if err := json.Unmarshal(env.Result, out); err != nil {
				return fmt.Errorf("decode cloudflare response: %w", err)
			}
		}
		return nil
	}
	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("cloudflare %s %s: HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

func (p *CloudflareProvider) zoneID(ctx context.Context, zone string) (string, error) {
	name := strings.TrimSuffix(strings.ToLower(zone), ".")
	p.mu.Lock()
	id := p.zoneIDs[name]
	p.mu.Unlock()
	if id != "" {
		return id, nil
	}
	var zones []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := p.do(ctx, http.MethodGet, "/zones?name="+url.QueryEscape(name), nil, &zones); err != nil {
		return "", err
	}
	for _, z := range zones {
		if strings.EqualFold(strings.TrimSuffix(z.Name, "."), name) {
			p.mu.Lock()
			p.zoneIDs[name] = z.ID
			p.mu.Unlock()
			return z.ID, nil
		}
	}
	return "", ErrNotFound
}

type cfRecord struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	TTL     uint32 `json:"ttl"`
	Content string `json:"content"`
	Comment string `json:"comment,omitempty"`
}

func (p *CloudflareProvider) GetZone(ctx context.Context, zone string) (*Zone, error) {
	id, err := p.zoneID(ctx, zone)
	if err != nil {
		return nil, err
	}
	out := &Zone{Name: zone, Token: id}
	for page := 1; ; page++ {
		var recs []cfRecord
		path := fmt.Sprintf("/zones/%s/dns_records?per_page=100&page=%d", url.PathEscape(id), page)
		var env struct {
			Result     []cfRecord `json:"result"`
			ResultInfo struct {
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
		}
		// do() unwraps envelope.Result, so request the raw envelope here.
		if err := p.doList(ctx, path, &recs, &env.ResultInfo.TotalPages); err != nil {
			return nil, err
		}
		for _, rec := range recs {
			out.Records = append(out.Records, Record{
				ID: rec.ID, Name: normalizeRecordName(zone, rec.Name), Type: strings.ToUpper(rec.Type), TTL: rec.TTL, Value: rec.Content,
			})
		}
		if env.ResultInfo.TotalPages <= page || len(recs) == 0 {
			break
		}
	}
	return out, nil
}

func (p *CloudflareProvider) doList(ctx context.Context, path string, out *[]cfRecord, totalPages *int) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Accept", "application/json")
	resp, err := p.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	var env struct {
		Success    bool       `json:"success"`
		Errors     []cfError  `json:"errors"`
		Result     []cfRecord `json:"result"`
		ResultInfo struct {
			TotalPages int `json:"total_pages"`
		} `json:"result_info"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		return fmt.Errorf("decode cloudflare records: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if !env.Success || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(data))
		if len(env.Errors) > 0 {
			msg = env.Errors[0].Message
		}
		return fmt.Errorf("cloudflare GET %s: HTTP %d: %s", path, resp.StatusCode, msg)
	}
	*out = env.Result
	if totalPages != nil {
		*totalPages = env.ResultInfo.TotalPages
	}
	return nil
}

func (p *CloudflareProvider) CreateZone(ctx context.Context, zone string, records []Record) error {
	return fmt.Errorf("cloudflare provider does not support creating zones")
}

func (p *CloudflareProvider) ApplyRecords(ctx context.Context, zone string, current *Zone, upsert []Record, remove []Record) error {
	if current == nil {
		return fmt.Errorf("cloudflare apply: missing current zone %s", zone)
	}
	id := current.Token
	if id == "" {
		var err error
		id, err = p.zoneID(ctx, zone)
		if err != nil {
			return err
		}
	}
	byKey := map[string]Record{}
	for _, rec := range current.Records {
		byKey[normalizeRecordName(zone, rec.Name)+"|"+strings.ToUpper(rec.Type)] = rec
	}
	for _, d := range upsert {
		body := map[string]any{
			"type": strings.ToUpper(d.Type), "name": strings.TrimSuffix(normalizeRecordName(zone, d.Name), "."),
			"content": d.Value, "ttl": d.TTL, "comment": "managed-by-arca-fabric",
		}
		if ex, ok := byKey[normalizeRecordName(zone, d.Name)+"|"+strings.ToUpper(d.Type)]; ok {
			if err := p.do(ctx, http.MethodPut, fmt.Sprintf("/zones/%s/dns_records/%s", url.PathEscape(id), url.PathEscape(ex.ID)), body, nil); err != nil {
				return err
			}
		} else {
			if err := p.do(ctx, http.MethodPost, fmt.Sprintf("/zones/%s/dns_records", url.PathEscape(id)), body, nil); err != nil {
				return err
			}
		}
	}
	for _, old := range remove {
		for _, rec := range current.Records {
			if normalizeRecordName(zone, rec.Name) != normalizeRecordName(zone, old.Name) ||
				!strings.EqualFold(rec.Type, old.Type) || rec.Value != old.Value {
				continue
			}
			if err := p.do(ctx, http.MethodDelete, fmt.Sprintf("/zones/%s/dns_records/%s", url.PathEscape(id), url.PathEscape(rec.ID)), nil, nil); err != nil && err != ErrNotFound {
				return err
			}
		}
	}
	return nil
}

func (p *CloudflareProvider) DeleteZone(ctx context.Context, zone string, current *Zone) error {
	return fmt.Errorf("cloudflare provider does not support deleting zones")
}
