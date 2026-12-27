package dnsprovider

import (
	"context"
	"fmt"
	"strings"

	"github.com/akam1o/arca-fabric/internal/dnsclient"
)

// ArcaDNSProvider adapts the existing arca-dns controller API client.
type ArcaDNSProvider struct {
	name   string
	client *dnsclient.Client
}

func NewArcaDNSProvider(name string, client *dnsclient.Client) *ArcaDNSProvider {
	return &ArcaDNSProvider{name: name, client: client}
}

func (p *ArcaDNSProvider) Name() string { return p.name }
func (p *ArcaDNSProvider) Type() string { return "arca-dns" }
func (p *ArcaDNSProvider) Capabilities() Capabilities {
	return Capabilities{PTR: true, CreateZone: true, DeleteZone: true}
}

func (p *ArcaDNSProvider) GetZone(ctx context.Context, zone string) (*Zone, error) {
	z, err := p.client.GetZone(ctx, zone)
	if err != nil {
		return nil, err
	}
	out := &Zone{Name: zone, Token: z.Version}
	for _, rec := range z.Records {
		out.Records = append(out.Records, Record{
			ID: rec.ID, Name: normalizeRecordName(zone, rec.Name), Type: strings.ToUpper(rec.Type), TTL: rec.TTL, Value: rec.Value,
		})
	}
	return out, nil
}

func (p *ArcaDNSProvider) CreateZone(ctx context.Context, zone string, records []Record) error {
	recs := make([]dnsclient.Record, 0, len(records))
	for _, rec := range records {
		recs = append(recs, dnsclient.Record{Name: rec.Name, Type: rec.Type, TTL: rec.TTL, Value: rec.Value})
	}
	_, err := p.client.CreateZone(ctx, zone, recs)
	return err
}

func (p *ArcaDNSProvider) ApplyRecords(ctx context.Context, zone string, current *Zone, upsert []Record, remove []Record) error {
	if current == nil {
		return fmt.Errorf("arca-dns apply: missing current zone %s", zone)
	}
	existing := map[string]Record{}
	for _, rec := range current.Records {
		existing[rec.Name+"|"+strings.ToUpper(rec.Type)] = rec
	}
	var creates []dnsclient.Record
	var updates []dnsclient.RecordUpdate
	var deletes []string
	for _, d := range upsert {
		ex, ok := existing[normalizeRecordName(zone, d.Name)+"|"+strings.ToUpper(d.Type)]
		if !ok {
			creates = append(creates, dnsclient.Record{Name: d.Name, Type: d.Type, TTL: d.TTL, Value: d.Value})
			continue
		}
		if ex.Value != d.Value || ex.TTL != d.TTL {
			updates = append(updates, dnsclient.RecordUpdate{ID: ex.ID, Name: d.Name, Type: d.Type, TTL: d.TTL, Value: d.Value})
		}
	}
	for _, old := range remove {
		for _, rec := range current.Records {
			if normalizeRecordName(zone, rec.Name) != normalizeRecordName(zone, old.Name) ||
				!strings.EqualFold(rec.Type, old.Type) || rec.Value != old.Value {
				continue
			}
			deletes = append(deletes, rec.ID)
		}
	}
	if len(creates) == 0 && len(updates) == 0 && len(deletes) == 0 {
		return nil
	}
	_, err := p.client.BulkRecords(ctx, zone, current.Token, creates, updates, deletes)
	return err
}

func (p *ArcaDNSProvider) DeleteZone(ctx context.Context, zone string, current *Zone) error {
	token := ""
	if current != nil {
		token = current.Token
	}
	return p.client.DeleteZone(ctx, zone, token)
}

func normalizeRecordName(zone, name string) string {
	z := strings.ToLower(strings.TrimSpace(zone))
	if !strings.HasSuffix(z, ".") {
		z += "."
	}
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "@" {
		return z
	}
	if strings.HasSuffix(n, ".") {
		return n
	}
	trimmed := strings.TrimSuffix(z, ".")
	if n == trimmed || strings.HasSuffix(n, "."+trimmed) {
		return n + "."
	}
	return n + "." + z
}
