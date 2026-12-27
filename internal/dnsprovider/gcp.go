package dnsprovider

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

type GCPProvider struct {
	name       string
	project    string
	baseURL    string
	http       *http.Client
	zoneCreate bool
	network    string
	zoneName   string

	accessToken string
	saEmail     string
	saKey       *rsa.PrivateKey
	tokenURI    string
	mu          sync.Mutex
	token       string
	tokenExpiry time.Time
}

func NewGCPProvider(name string, cfg ProviderConfig, httpClient *http.Client) (*GCPProvider, error) {
	if cfg.Project == "" {
		return nil, fmt.Errorf("project is required for gcp")
	}
	base := cfg.URL
	if base == "" {
		base = "https://dns.googleapis.com"
	}
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	p := &GCPProvider{
		name: name, project: cfg.Project, baseURL: strings.TrimRight(base, "/"), http: httpClient,
		zoneCreate: cfg.ZoneCreation, network: cfg.Network, zoneName: cfg.ZoneID,
		accessToken: cfg.AccessToken,
	}
	if cfg.ServiceAccountFile != "" {
		data, err := os.ReadFile(cfg.ServiceAccountFile)
		if err != nil {
			return nil, fmt.Errorf("read service account file: %w", err)
		}
		var sa struct {
			ClientEmail string `json:"client_email"`
			PrivateKey  string `json:"private_key"`
			TokenURI    string `json:"token_uri"`
		}
		if err := json.Unmarshal(data, &sa); err != nil {
			return nil, fmt.Errorf("parse service account file: %w", err)
		}
		if sa.ClientEmail == "" || sa.PrivateKey == "" {
			return nil, fmt.Errorf("service account file is missing client_email or private_key")
		}
		key, err := parseRSAKey(sa.PrivateKey)
		if err != nil {
			return nil, fmt.Errorf("parse service account key: %w", err)
		}
		p.saEmail = sa.ClientEmail
		p.saKey = key
		p.tokenURI = sa.TokenURI
		if p.tokenURI == "" {
			p.tokenURI = "https://oauth2.googleapis.com/token"
		}
	}
	if p.accessToken == "" && p.saKey == nil {
		return nil, fmt.Errorf("access_token or service_account_file is required for gcp")
	}
	return p, nil
}

func parseRSAKey(pemText string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemText))
	if block == nil {
		return nil, fmt.Errorf("no PEM key found")
	}
	if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		if rsaKey, ok := key.(*rsa.PrivateKey); ok {
			return rsaKey, nil
		}
		return nil, fmt.Errorf("private key is not RSA")
	}
	return x509.ParsePKCS1PrivateKey(block.Bytes)
}

func (p *GCPProvider) Name() string { return p.name }
func (p *GCPProvider) Type() string { return "gcp" }
func (p *GCPProvider) Capabilities() Capabilities {
	return Capabilities{PTR: true, CreateZone: p.zoneCreate, DeleteZone: p.zoneCreate}
}

func (p *GCPProvider) getToken(ctx context.Context) (string, error) {
	if p.accessToken != "" {
		return p.accessToken, nil
	}
	p.mu.Lock()
	if p.token != "" && time.Now().Before(p.tokenExpiry.Add(-60*time.Second)) {
		tok := p.token
		p.mu.Unlock()
		return tok, nil
	}
	p.mu.Unlock()
	now := time.Now().Unix()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims := map[string]any{
		"iss": p.saEmail, "scope": "https://www.googleapis.com/auth/ndev.clouddns.readwrite",
		"aud": p.tokenURI, "iat": now, "exp": now + 3600,
	}
	claimsJSON, _ := json.Marshal(claims)
	payload := base64.RawURLEncoding.EncodeToString(claimsJSON)
	signingInput := header + "." + payload
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, p.saKey, crypto.SHA256, sum[:])
	if err != nil {
		return "", fmt.Errorf("sign service account JWT: %w", err)
	}
	assertion := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
	form := url.Values{}
	form.Set("grant_type", "urn:ietf:params:oauth:grant-type:jwt-bearer")
	form.Set("assertion", assertion)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.tokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := p.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("gcp token exchange: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", err
	}
	if out.AccessToken == "" {
		return "", fmt.Errorf("gcp token exchange returned no access token")
	}
	p.mu.Lock()
	p.token = out.AccessToken
	p.tokenExpiry = time.Now().Add(time.Duration(out.ExpiresIn) * time.Second)
	p.mu.Unlock()
	return out.AccessToken, nil
}

func (p *GCPProvider) do(ctx context.Context, method, path string, body any, out any) error {
	token, err := p.getToken(ctx)
	if err != nil {
		return err
	}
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
	req.Header.Set("Authorization", "Bearer "+token)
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
	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if resp.StatusCode == http.StatusConflict || resp.StatusCode == http.StatusPreconditionFailed {
		return fmt.Errorf("%w: %s", ErrConflict, strings.TrimSpace(string(data)))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("gcp dns %s %s: HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("decode gcp dns response: %w", err)
		}
	}
	return nil
}

func (p *GCPProvider) zonesPath() string {
	return "/dns/v1/projects/" + url.PathEscape(p.project) + "/managedZones"
}

type gcpRRSet struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	TTL     uint32   `json:"ttl"`
	RRDatas []string `json:"rrdatas"`
}

func (p *GCPProvider) managedZone(ctx context.Context, zone string) (string, error) {
	var out struct {
		ManagedZones []struct {
			Name    string `json:"name"`
			DNSName string `json:"dnsName"`
		} `json:"managedZones"`
	}
	path := p.zonesPath() + "?dnsName=" + url.QueryEscape(zone)
	if err := p.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return "", err
	}
	for _, mz := range out.ManagedZones {
		if normalizeRecordName(zone, mz.DNSName) == normalizeRecordName(zone, zone) {
			return mz.Name, nil
		}
	}
	return "", ErrNotFound
}

func (p *GCPProvider) GetZone(ctx context.Context, zone string) (*Zone, error) {
	mz, err := p.managedZone(ctx, zone)
	if err != nil {
		return nil, err
	}
	out := &Zone{Name: zone, Token: mz}
	pageToken := ""
	for {
		var resp struct {
			RRSets        []gcpRRSet `json:"rrsets"`
			NextPageToken string     `json:"nextPageToken"`
		}
		path := fmt.Sprintf("%s/%s/rrsets", p.zonesPath(), url.PathEscape(mz))
		if pageToken != "" {
			path += "?pageToken=" + url.QueryEscape(pageToken)
		}
		if err := p.do(ctx, http.MethodGet, path, nil, &resp); err != nil {
			return nil, err
		}
		for _, rr := range resp.RRSets {
			for _, val := range rr.RRDatas {
				out.Records = append(out.Records, Record{
					Name: normalizeRecordName(zone, rr.Name), Type: strings.ToUpper(rr.Type), TTL: rr.TTL, Value: val,
				})
			}
		}
		if resp.NextPageToken == "" {
			break
		}
		pageToken = resp.NextPageToken
	}
	return out, nil
}

func (p *GCPProvider) CreateZone(ctx context.Context, zone string, records []Record) error {
	if !p.zoneCreate {
		return fmt.Errorf("gcp provider does not have zone_creation enabled")
	}
	name := p.zoneName
	if name == "" {
		name = strings.ReplaceAll(strings.TrimSuffix(strings.ToLower(zone), "."), ".", "-")
		if len(name) > 63 {
			name = name[:63]
		}
	}
	body := map[string]any{"name": name, "dnsName": zone, "visibility": "public"}
	if p.network != "" {
		body["visibility"] = "private"
		body["privateVisibilityConfig"] = map[string]any{
			"networks": []map[string]string{{"networkUrl": p.network}},
		}
	}
	if err := p.do(ctx, http.MethodPost, p.zonesPath(), body, nil); err != nil {
		return err
	}
	if len(records) > 0 {
		var additions []gcpRRSet
		for _, rec := range records {
			additions = append(additions, gcpRRSet{Name: rec.Name, Type: rec.Type, TTL: rec.TTL, RRDatas: []string{rec.Value}})
		}
		if err := p.do(ctx, http.MethodPost, fmt.Sprintf("%s/%s/changes", p.zonesPath(), url.PathEscape(name)), map[string]any{"additions": additions}, nil); err != nil {
			return err
		}
	}
	return nil
}

func (p *GCPProvider) ApplyRecords(ctx context.Context, zone string, current *Zone, upsert []Record, remove []Record) error {
	if current == nil {
		return fmt.Errorf("gcp apply: missing current zone %s", zone)
	}
	mz := current.Token
	if mz == "" {
		var err error
		mz, err = p.managedZone(ctx, zone)
		if err != nil {
			return err
		}
	}
	byKey := map[string]gcpRRSet{}
	for _, rec := range current.Records {
		key := normalizeRecordName(zone, rec.Name) + "|" + strings.ToUpper(rec.Type)
		byKey[key] = gcpRRSet{Name: normalizeRecordName(zone, rec.Name), Type: strings.ToUpper(rec.Type), TTL: rec.TTL, RRDatas: []string{rec.Value}}
	}
	var additions, deletions []gcpRRSet
	for _, d := range upsert {
		key := normalizeRecordName(zone, d.Name) + "|" + strings.ToUpper(d.Type)
		if ex, ok := byKey[key]; ok {
			if len(ex.RRDatas) == 1 && ex.RRDatas[0] == d.Value && ex.TTL == d.TTL {
				continue
			}
			deletions = append(deletions, ex)
		}
		additions = append(additions, gcpRRSet{Name: normalizeRecordName(zone, d.Name), Type: strings.ToUpper(d.Type), TTL: d.TTL, RRDatas: []string{d.Value}})
	}
	for _, old := range remove {
		for _, rec := range current.Records {
			if normalizeRecordName(zone, rec.Name) != normalizeRecordName(zone, old.Name) ||
				!strings.EqualFold(rec.Type, old.Type) || rec.Value != old.Value {
				continue
			}
			deletions = append(deletions, gcpRRSet{Name: normalizeRecordName(zone, rec.Name), Type: strings.ToUpper(rec.Type), TTL: rec.TTL, RRDatas: []string{rec.Value}})
		}
	}
	if len(additions) == 0 && len(deletions) == 0 {
		return nil
	}
	body := map[string]any{}
	if len(additions) > 0 {
		body["additions"] = additions
	}
	if len(deletions) > 0 {
		body["deletions"] = deletions
	}
	return p.do(ctx, http.MethodPost, fmt.Sprintf("%s/%s/changes", p.zonesPath(), url.PathEscape(mz)), body, nil)
}

func (p *GCPProvider) DeleteZone(ctx context.Context, zone string, current *Zone) error {
	if !p.zoneCreate {
		return fmt.Errorf("gcp provider does not have zone_creation enabled")
	}
	mz := ""
	if current != nil {
		mz = current.Token
	}
	if mz == "" {
		var err error
		mz, err = p.managedZone(ctx, zone)
		if err != nil {
			return err
		}
	}
	return p.do(ctx, http.MethodDelete, p.zonesPath()+"/"+url.PathEscape(mz), nil, nil)
}
