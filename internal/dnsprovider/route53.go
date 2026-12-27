package dnsprovider

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

type Route53Provider struct {
	name       string
	region     string
	baseURL    string
	http       *http.Client
	accessKey  string
	secretKey  string
	session    string
	zoneCreate bool
	zoneID     string
	zoneIDs    map[string]string
	mu         sync.Mutex
	cache      map[string]string
}

func NewRoute53Provider(name string, cfg ProviderConfig, httpClient *http.Client) (*Route53Provider, error) {
	accessKey, secretKey, session := cfg.AccessKeyID, cfg.SecretAccessKey, cfg.SessionToken
	region := cfg.Region
	if cfg.CredentialsFile != "" {
		data, err := os.ReadFile(cfg.CredentialsFile)
		if err != nil {
			return nil, fmt.Errorf("read credentials file: %w", err)
		}
		var creds struct {
			AccessKeyID     string `json:"access_key_id"`
			SecretAccessKey string `json:"secret_access_key"`
			SessionToken    string `json:"session_token"`
			Region          string `json:"region"`
		}
		if err := json.Unmarshal(data, &creds); err != nil {
			return nil, fmt.Errorf("parse credentials file: %w", err)
		}
		if accessKey == "" {
			accessKey = creds.AccessKeyID
		}
		if secretKey == "" {
			secretKey = creds.SecretAccessKey
		}
		if session == "" {
			session = creds.SessionToken
		}
		if region == "" {
			region = creds.Region
		}
	}
	if accessKey == "" {
		accessKey = os.Getenv("AWS_ACCESS_KEY_ID")
	}
	if secretKey == "" {
		secretKey = os.Getenv("AWS_SECRET_ACCESS_KEY")
	}
	if session == "" {
		session = os.Getenv("AWS_SESSION_TOKEN")
	}
	if region == "" {
		region = os.Getenv("AWS_REGION")
	}
	if region == "" {
		region = "us-east-1"
	}
	if accessKey == "" || secretKey == "" {
		return nil, fmt.Errorf("access_key_id and secret_access_key (or credentials_file) are required for route53")
	}
	base := cfg.URL
	if base == "" {
		base = "https://route53.amazonaws.com"
	}
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	return &Route53Provider{
		name: name, region: region, baseURL: strings.TrimRight(base, "/"), http: httpClient,
		accessKey: accessKey, secretKey: secretKey, session: session,
		zoneCreate: cfg.ZoneCreation, zoneID: cfg.ZoneID, zoneIDs: cfg.ZoneIDs,
		cache: map[string]string{},
	}, nil
}

func (p *Route53Provider) Name() string { return p.name }
func (p *Route53Provider) Type() string { return "route53" }
func (p *Route53Provider) Capabilities() Capabilities {
	return Capabilities{PTR: true, CreateZone: p.zoneCreate, DeleteZone: p.zoneCreate}
}

func hmacSHA256(key, data []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write(data)
	return h.Sum(nil)
}

func (p *Route53Provider) sign(req *http.Request, payload []byte) {
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	date := amzDate[:8]
	payloadHash := sha256.Sum256(payload)
	payloadHex := hex.EncodeToString(payloadHash[:])
	req.Header.Set("X-Amz-Date", amzDate)
	if p.session != "" {
		req.Header.Set("X-Amz-Security-Token", p.session)
	}
	host := req.URL.Host
	headers := map[string]string{"host": host, "x-amz-date": amzDate}
	if p.session != "" {
		headers["x-amz-security-token"] = p.session
	}
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sort.Strings(names)
	var canonicalHeaders strings.Builder
	for _, k := range names {
		canonicalHeaders.WriteString(k + ":" + strings.TrimSpace(headers[k]) + "\n")
	}
	signedHeaders := strings.Join(names, ";")
	canonicalQuery := req.URL.Query().Encode()
	canonicalRequest := strings.Join([]string{
		req.Method, req.URL.EscapedPath(), canonicalQuery, canonicalHeaders.String(), signedHeaders, payloadHex,
	}, "\n")
	crHash := sha256.Sum256([]byte(canonicalRequest))
	scope := date + "/" + p.region + "/route53/aws4_request"
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256", amzDate, scope, hex.EncodeToString(crHash[:]),
	}, "\n")
	kDate := hmacSHA256([]byte("AWS4"+p.secretKey), []byte(date))
	kRegion := hmacSHA256(kDate, []byte(p.region))
	kService := hmacSHA256(kRegion, []byte("route53"))
	kSigning := hmacSHA256(kService, []byte("aws4_request"))
	signature := hex.EncodeToString(hmacSHA256(kSigning, []byte(stringToSign)))
	req.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s", p.accessKey, scope, signedHeaders, signature))
}

func (p *Route53Provider) do(ctx context.Context, method, path string, query url.Values, body []byte, out any) error {
	target := p.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "text/xml")
	}
	p.sign(req, body)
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
		return fmt.Errorf("route53 %s %s: HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil && len(data) > 0 {
		if err := xml.Unmarshal(data, out); err != nil {
			return fmt.Errorf("decode route53 response: %w", err)
		}
	}
	return nil
}

func (p *Route53Provider) resolveZone(ctx context.Context, zone string) (string, error) {
	norm := normalizeRecordName(zone, zone)
	if id := p.zoneIDs[norm]; id != "" {
		return strings.TrimPrefix(id, "/hostedzone/"), nil
	}
	if id := p.zoneIDs[strings.TrimSuffix(norm, ".")]; id != "" {
		return strings.TrimPrefix(id, "/hostedzone/"), nil
	}
	if p.zoneID != "" {
		return strings.TrimPrefix(p.zoneID, "/hostedzone/"), nil
	}
	p.mu.Lock()
	if id := p.cache[norm]; id != "" {
		p.mu.Unlock()
		return id, nil
	}
	p.mu.Unlock()
	var out struct {
		HostedZones []struct {
			ID   string `xml:"Id"`
			Name string `xml:"Name"`
		} `xml:"HostedZones>HostedZone"`
	}
	q := url.Values{}
	q.Set("dnsname", strings.TrimSuffix(norm, "."))
	if err := p.do(ctx, http.MethodGet, "/2013-04-01/hostedzone", q, nil, &out); err != nil {
		return "", err
	}
	for _, hz := range out.HostedZones {
		if normalizeRecordName(zone, hz.Name) == norm {
			id := strings.TrimPrefix(hz.ID, "/hostedzone/")
			p.mu.Lock()
			p.cache[norm] = id
			p.mu.Unlock()
			return id, nil
		}
	}
	return "", ErrNotFound
}

type r53RRSet struct {
	Name            string   `xml:"Name"`
	Type            string   `xml:"Type"`
	TTL             uint32   `xml:"TTL,omitempty"`
	ResourceRecords []string `xml:"ResourceRecords>ResourceRecord>Value,omitempty"`
}

type r53Change struct {
	Action            string   `xml:"Action"`
	ResourceRecordSet r53RRSet `xml:"ResourceRecordSet"`
}

func (p *Route53Provider) GetZone(ctx context.Context, zone string) (*Zone, error) {
	id, err := p.resolveZone(ctx, zone)
	if err != nil {
		return nil, err
	}
	out := &Zone{Name: zone, Token: id}
	q := url.Values{}
	q.Set("maxitems", "1000")
	for {
		var resp struct {
			IsTruncated        bool       `xml:"IsTruncated"`
			NextRecordName     string     `xml:"NextRecordName"`
			NextRecordType     string     `xml:"NextRecordType"`
			ResourceRecordSets []r53RRSet `xml:"ResourceRecordSets>ResourceRecordSet"`
		}
		if err := p.do(ctx, http.MethodGet, "/2013-04-01/hostedzone/"+url.PathEscape(id)+"/rrset", q, nil, &resp); err != nil {
			return nil, err
		}
		for _, rr := range resp.ResourceRecordSets {
			for _, val := range rr.ResourceRecords {
				out.Records = append(out.Records, Record{
					Name: normalizeRecordName(zone, rr.Name), Type: strings.ToUpper(rr.Type), TTL: rr.TTL, Value: val,
				})
			}
		}
		if !resp.IsTruncated || resp.NextRecordName == "" {
			break
		}
		q.Set("name", resp.NextRecordName)
		q.Set("type", resp.NextRecordType)
	}
	return out, nil
}

func (p *Route53Provider) change(ctx context.Context, zoneID string, changes []r53Change) error {
	if len(changes) == 0 {
		return nil
	}
	type batch struct {
		Comment string      `xml:"Comment,omitempty"`
		Changes []r53Change `xml:"Changes>Change"`
	}
	reqBody := struct {
		XMLName xml.Name `xml:"https://route53.amazonaws.com/doc/2013-04-01/ ChangeResourceRecordSetsRequest"`
		Batch   batch    `xml:"ChangeBatch"`
	}{Batch: batch{Comment: "managed-by-arca-fabric", Changes: changes}}
	data, err := xml.Marshal(reqBody)
	if err != nil {
		return err
	}
	var resp struct {
		ChangeInfo struct {
			ID     string `xml:"Id"`
			Status string `xml:"Status"`
		} `xml:"ChangeInfo"`
	}
	if err := p.do(ctx, http.MethodPost, "/2013-04-01/hostedzone/"+url.PathEscape(zoneID)+"/rrset", nil, data, &resp); err != nil {
		return err
	}
	changeID := resp.ChangeInfo.ID
	if changeID == "" || resp.ChangeInfo.Status == "INSYNC" {
		return nil
	}
	changeID = strings.TrimPrefix(changeID, "/change/")
	for i := 0; i < 20; i++ {
		var st struct {
			ChangeInfo struct {
				Status string `xml:"Status"`
			} `xml:"ChangeInfo"`
		}
		if err := p.do(ctx, http.MethodGet, "/2013-04-01/change/"+url.PathEscape(changeID), nil, nil, &st); err != nil {
			return nil
		}
		if st.ChangeInfo.Status == "INSYNC" {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return nil
}

func (p *Route53Provider) ApplyRecords(ctx context.Context, zone string, current *Zone, upsert []Record, remove []Record) error {
	if current == nil {
		return fmt.Errorf("route53 apply: missing current zone %s", zone)
	}
	zoneID := current.Token
	if zoneID == "" {
		var err error
		zoneID, err = p.resolveZone(ctx, zone)
		if err != nil {
			return err
		}
	}
	var changes []r53Change
	for _, d := range upsert {
		name := normalizeRecordName(zone, d.Name)
		changes = append(changes, r53Change{
			Action:            "UPSERT",
			ResourceRecordSet: r53RRSet{Name: name, Type: strings.ToUpper(d.Type), TTL: d.TTL, ResourceRecords: []string{d.Value}},
		})
	}
	for _, old := range remove {
		for _, rec := range current.Records {
			if normalizeRecordName(zone, rec.Name) != normalizeRecordName(zone, old.Name) ||
				!strings.EqualFold(rec.Type, old.Type) || rec.Value != old.Value {
				continue
			}
			changes = append(changes, r53Change{
				Action:            "DELETE",
				ResourceRecordSet: r53RRSet{Name: normalizeRecordName(zone, rec.Name), Type: strings.ToUpper(rec.Type), TTL: rec.TTL, ResourceRecords: []string{rec.Value}},
			})
		}
	}
	return p.change(ctx, zoneID, changes)
}

func (p *Route53Provider) CreateZone(ctx context.Context, zone string, records []Record) error {
	if !p.zoneCreate {
		return fmt.Errorf("route53 provider does not have zone_creation enabled")
	}
	reqBody := struct {
		XMLName          xml.Name `xml:"https://route53.amazonaws.com/doc/2013-04-01/ CreateHostedZoneRequest"`
		Name             string   `xml:"Name"`
		CallerReference  string   `xml:"CallerReference"`
		HostedZoneConfig struct {
			Comment string `xml:"Comment,omitempty"`
		} `xml:"HostedZoneConfig"`
	}{Name: zone, CallerReference: fmt.Sprintf("arca-fabric-%d", time.Now().UnixNano())}
	reqBody.HostedZoneConfig.Comment = "managed-by-arca-fabric"
	data, err := xml.Marshal(reqBody)
	if err != nil {
		return err
	}
	var resp struct {
		HostedZone struct {
			ID string `xml:"Id"`
		} `xml:"HostedZone"`
	}
	if err := p.do(ctx, http.MethodPost, "/2013-04-01/hostedzone", nil, data, &resp); err != nil {
		return err
	}
	if len(records) > 0 {
		id := strings.TrimPrefix(resp.HostedZone.ID, "/hostedzone/")
		var changes []r53Change
		for _, rec := range records {
			changes = append(changes, r53Change{
				Action:            "UPSERT",
				ResourceRecordSet: r53RRSet{Name: normalizeRecordName(zone, rec.Name), Type: strings.ToUpper(rec.Type), TTL: rec.TTL, ResourceRecords: []string{rec.Value}},
			})
		}
		if err := p.change(ctx, id, changes); err != nil {
			return err
		}
	}
	return nil
}

func (p *Route53Provider) DeleteZone(ctx context.Context, zone string, current *Zone) error {
	if !p.zoneCreate {
		return fmt.Errorf("route53 provider does not have zone_creation enabled")
	}
	zoneID := ""
	if current != nil {
		zoneID = current.Token
	}
	if zoneID == "" {
		var err error
		zoneID, err = p.resolveZone(ctx, zone)
		if err != nil {
			return err
		}
	}
	return p.do(ctx, http.MethodDelete, "/2013-04-01/hostedzone/"+url.PathEscape(zoneID), nil, nil, nil)
}
