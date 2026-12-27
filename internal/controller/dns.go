package controller

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/akam1o/arca-fabric/internal/dnsprovider"
	"github.com/akam1o/arca-fabric/internal/model"
)

var dnsLabelRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// NormalizeDNSZone lowercases a DNS zone and ensures a trailing dot.
func NormalizeDNSZone(value string) (string, error) {
	z := strings.ToLower(strings.TrimSpace(value))
	if z == "" {
		return "", nil
	}
	if !strings.HasSuffix(z, ".") {
		z += "."
	}
	if len(z) > 254 {
		return "", fmt.Errorf("%w: DNS zone %q is too long", ErrInvalid, value)
	}
	labels := strings.Split(strings.TrimSuffix(z, "."), ".")
	if len(labels) < 2 {
		return "", fmt.Errorf("%w: DNS zone %q must have at least two labels", ErrInvalid, value)
	}
	for _, label := range labels {
		if !dnsLabelRE.MatchString(label) {
			return "", fmt.Errorf("%w: invalid DNS zone %q", ErrInvalid, value)
		}
	}
	return z, nil
}

func validateDNSRelativeName(name string) (string, error) {
	n := strings.ToLower(strings.TrimSpace(name))
	n = strings.TrimSuffix(n, ".")
	if n == "" || len(n) > 253 {
		return "", fmt.Errorf("%w: invalid DNS name %q", ErrInvalid, name)
	}
	for _, label := range strings.Split(n, ".") {
		if !dnsLabelRE.MatchString(label) {
			return "", fmt.Errorf("%w: invalid DNS name %q", ErrInvalid, name)
		}
	}
	return n, nil
}

// PortFQDN expands a port DNS name under a VPC DNS zone.
func PortFQDN(zone, name string) (string, error) {
	z := strings.ToLower(strings.TrimSpace(zone))
	if z == "" {
		return "", fmt.Errorf("%w: VPC has no DNS zone", ErrInvalid)
	}
	if !strings.HasSuffix(z, ".") {
		z += "."
	}
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return "", nil
	}
	if strings.HasSuffix(n, ".") {
		if n != z && !strings.HasSuffix(n, "."+z) {
			return "", fmt.Errorf("%w: DNS name %q is outside zone %s", ErrInvalid, name, z)
		}
		return n, nil
	}
	trimmedZone := strings.TrimSuffix(z, ".")
	if n == trimmedZone || strings.HasSuffix(n, "."+trimmedZone) {
		return n + ".", nil
	}
	fqdn := n + "." + z
	if len(fqdn) > 254 {
		return "", fmt.Errorf("%w: DNS name %q is too long", ErrInvalid, name)
	}
	return fqdn, nil
}

// PTRFQDN returns the reverse-DNS owner name for an IPv4 address inside a
// reverse zone such as "1.40.10.in-addr.arpa.".
func PTRFQDN(ip, reverseZone string) (string, error) {
	z := strings.ToLower(strings.TrimSpace(reverseZone))
	if z == "" {
		return "", nil
	}
	if !strings.HasSuffix(z, ".") {
		z += "."
	}
	parts := strings.Split(ip, ".")
	if len(parts) != 4 {
		return "", fmt.Errorf("%w: invalid IPv4 address %q for PTR", ErrInvalid, ip)
	}
	fqdn := parts[3] + "." + parts[2] + "." + parts[1] + "." + parts[0] + ".in-addr.arpa."
	if fqdn != z && !strings.HasSuffix(fqdn, "."+z) {
		return "", fmt.Errorf("%w: IP %s is outside reverse zone %s", ErrInvalid, ip, z)
	}
	return fqdn, nil
}

func normalizeDNSRecordName(zone, name string) string {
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

type dnsDesiredRecord struct {
	Key      string
	Provider string
	Zone     string
	Name     string
	Type     string
	TTL      uint32
	Value    string
	PortID   string
	VPCID    string
}

func dnsZoneKey(provider, zone string) string {
	return provider + "|" + zone
}

func dnsRecordKey(provider, zone, fqdn, typ string) string {
	return provider + "|" + zone + "|" + fqdn + "|" + typ
}

func desiredDNSRecords(st *model.State, ttl uint32, defaultProvider string) []dnsDesiredRecord {
	if ttl == 0 {
		ttl = 60
	}
	if defaultProvider == "" {
		defaultProvider = "arca-dns"
	}
	var out []dnsDesiredRecord
	for _, v := range st.VPCs {
		if v.DNSZone == "" {
			continue
		}
		provider := v.DNSProvider
		if provider == "" {
			provider = defaultProvider
		}
		for _, p := range st.Ports {
			if p.VPCID != v.ID || p.DNSName == "" {
				continue
			}
			fqdn, err := PortFQDN(v.DNSZone, p.DNSName)
			if err != nil || fqdn == "" {
				continue
			}
			out = append(out, dnsDesiredRecord{
				Key: dnsRecordKey(provider, v.DNSZone, fqdn, "A"), Provider: provider,
				Zone: v.DNSZone, Name: fqdn, Type: "A", TTL: ttl, Value: p.IP, PortID: p.ID, VPCID: v.ID,
			})
			if v.DNSReverseZone != "" {
				ptr, err := PTRFQDN(p.IP, v.DNSReverseZone)
				if err == nil && ptr != "" {
					out = append(out, dnsDesiredRecord{
						Key: dnsRecordKey(provider, v.DNSReverseZone, ptr, "PTR"), Provider: provider,
						Zone: v.DNSReverseZone, Name: ptr, Type: "PTR", TTL: ttl, Value: fqdn, PortID: p.ID, VPCID: v.ID,
					})
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// DNSReconciler reconciles Fabric DNS outbox state with one or more DNS providers.
type DNSReconciler struct {
	Store           *Store
	Providers       map[string]dnsprovider.Provider
	DefaultProvider string
	TTL             uint32
	Logf            func(format string, args ...any)
	wake            chan struct{}
}

// NewDNSReconciler creates a single-provider reconciler for backward
// compatibility with the v1.1 arca-dns integration.
func NewDNSReconciler(store *Store, provider dnsprovider.Provider, ttl uint32) *DNSReconciler {
	name := "arca-dns"
	if provider != nil && provider.Name() != "" {
		name = provider.Name()
	}
	return NewDNSReconcilerWithProviders(store, map[string]dnsprovider.Provider{name: provider}, name, ttl)
}

func NewDNSReconcilerWithProviders(store *Store, providers map[string]dnsprovider.Provider, defaultProvider string, ttl uint32) *DNSReconciler {
	if ttl == 0 {
		ttl = 60
	}
	if defaultProvider == "" {
		if _, ok := providers["arca-dns"]; ok {
			defaultProvider = "arca-dns"
		} else {
			for name := range providers {
				if defaultProvider == "" || name < defaultProvider {
					defaultProvider = name
				}
			}
		}
	}
	return &DNSReconciler{Store: store, Providers: providers, DefaultProvider: defaultProvider, TTL: ttl, wake: make(chan struct{}, 1)}
}

func (r *DNSReconciler) defaultProvider() string {
	if r.DefaultProvider != "" {
		return r.DefaultProvider
	}
	if _, ok := r.Providers["arca-dns"]; ok {
		return "arca-dns"
	}
	names := make([]string, 0, len(r.Providers))
	for n := range r.Providers {
		names = append(names, n)
	}
	sort.Strings(names)
	if len(names) > 0 {
		return names[0]
	}
	return "arca-dns"
}

func (r *DNSReconciler) logf(format string, args ...any) {
	if r.Logf != nil {
		r.Logf(format, args...)
	}
}

func (r *DNSReconciler) Trigger() {
	if r == nil || r.wake == nil {
		return
	}
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *DNSReconciler) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := r.Reconcile(ctx); err != nil {
			r.logf("dns reconcile failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-r.wake:
		case <-ticker.C:
		}
	}
}

func (r *DNSReconciler) effectiveProvider(provider string) string {
	if provider == "" {
		return r.defaultProvider()
	}
	return provider
}

func (r *DNSReconciler) Reconcile(ctx context.Context) error {
	var snapshot *model.State
	if err := r.Store.View(func(st *model.State) error {
		var err error
		snapshot, err = cloneState(st)
		return err
	}); err != nil {
		return err
	}
	def := r.defaultProvider()
	desired := desiredDNSRecords(snapshot, r.TTL, def)
	activeZones := map[string]bool{}
	for _, v := range snapshot.VPCs {
		provider := v.DNSProvider
		if provider == "" {
			provider = def
		}
		if v.DNSZone != "" {
			activeZones[dnsZoneKey(provider, v.DNSZone)] = true
		}
		if v.DNSReverseZone != "" {
			activeZones[dnsZoneKey(provider, v.DNSReverseZone)] = true
		}
	}
	byZone := map[string][]dnsDesiredRecord{}
	zoneSet := map[string]bool{}
	for _, d := range desired {
		zk := dnsZoneKey(d.Provider, d.Zone)
		byZone[zk] = append(byZone[zk], d)
		zoneSet[zk] = true
	}
	if snapshot.DNS != nil {
		for _, z := range snapshot.DNS.Zones {
			zoneSet[dnsZoneKey(r.effectiveProvider(z.Provider), z.Zone)] = true
		}
		for _, rec := range snapshot.DNS.Records {
			zoneSet[dnsZoneKey(r.effectiveProvider(rec.Provider), rec.Zone)] = true
		}
	}
	if len(zoneSet) == 0 {
		return nil
	}
	zones := make([]string, 0, len(zoneSet))
	for zk := range zoneSet {
		zones = append(zones, zk)
	}
	sort.Strings(zones)

	var errs []string
	for _, zk := range zones {
		parts := strings.SplitN(zk, "|", 2)
		if len(parts) != 2 {
			continue
		}
		providerName, zone := parts[0], parts[1]
		provider := r.Providers[providerName]
		var err error
		if provider == nil {
			err = fmt.Errorf("DNS provider %q is not configured", providerName)
			_ = r.markZoneError(snapshot, providerName, zone, "", nil, byZone[zk], err)
		} else {
			err = r.reconcileZone(ctx, snapshot, provider, providerName, zone, byZone[zk], activeZones[zk])
		}
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", zk, err))
		}
	}
	lastErr := strings.Join(errs, "; ")
	_ = r.Store.UpdateDNS(func(st *model.State) error {
		if st.DNS == nil {
			if lastErr == "" {
				return nil
			}
			st.DNS = &model.DNSState{}
		}
		if st.DNS.LastError != lastErr {
			st.DNS.LastError = lastErr
			if lastErr != "" {
				st.DNS.LastSyncAt = time.Now().UTC()
			}
		}
		return nil
	})
	if lastErr != "" {
		return errors.New(lastErr)
	}
	return nil
}

func (r *DNSReconciler) zoneState(snapshot *model.State, providerName, zone string) *model.DNSZoneState {
	if snapshot.DNS == nil {
		return nil
	}
	if z := snapshot.DNS.Zones[dnsZoneKey(providerName, zone)]; z != nil {
		return z
	}
	if z := snapshot.DNS.Zones[zone]; z != nil && r.effectiveProvider(z.Provider) == providerName {
		return z
	}
	return nil
}

func (r *DNSReconciler) staleRecords(snapshot *model.State, providerName, zone string, desiredKeys map[string]bool) []*model.DNSRecordState {
	if snapshot.DNS == nil {
		return nil
	}
	var out []*model.DNSRecordState
	for key, rec := range snapshot.DNS.Records {
		if rec.Zone != zone || r.effectiveProvider(rec.Provider) != providerName {
			continue
		}
		effKey := dnsRecordKey(providerName, rec.Zone, rec.Name, rec.Type)
		if desiredKeys[effKey] {
			continue
		}
		copied := *rec
		if copied.Provider == "" {
			copied.Provider = providerName
		}
		if copied.Key == "" || copied.Key == key {
			copied.Key = effKey
		}
		out = append(out, &copied)
	}
	return out
}

func (r *DNSReconciler) reconcileZone(ctx context.Context, snapshot *model.State, provider dnsprovider.Provider, providerName, zone string, desired []dnsDesiredRecord, wanted bool) error {
	desiredKeys := map[string]bool{}
	for _, d := range desired {
		desiredKeys[d.Key] = true
	}
	stale := r.staleRecords(snapshot, providerName, zone, desiredKeys)
	prev := r.zoneState(snapshot, providerName, zone)
	vpcID := ""
	for _, d := range desired {
		if vpcID == "" {
			vpcID = d.VPCID
		}
	}
	if vpcID == "" && prev != nil {
		vpcID = prev.VPCID
	}
	if vpcID == "" {
		for _, v := range snapshot.VPCs {
			p := v.DNSProvider
			if p == "" {
				p = r.defaultProvider()
			}
			if p == providerName && (v.DNSZone == zone || v.DNSReverseZone == zone) {
				vpcID = v.ID
				break
			}
		}
	}
	if len(desired) == 0 && len(stale) == 0 && (prev == nil || !prev.Created) {
		return r.markZoneRemoved(providerName, zone)
	}

	const maxAttempts = 4
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		current, err := provider.GetZone(ctx, zone)
		if errors.Is(err, dnsprovider.ErrNotFound) {
			if len(desired) == 0 {
				return r.markZoneRemoved(providerName, zone)
			}
			if !provider.Capabilities().CreateZone {
				err := fmt.Errorf("DNS zone %s does not exist and provider %s cannot create zones", zone, providerName)
				return r.markZoneError(snapshot, providerName, zone, vpcID, prev, desired, err)
			}
			records := make([]dnsprovider.Record, 0, len(desired))
			for _, d := range desired {
				records = append(records, dnsprovider.Record{Name: d.Name, Type: d.Type, TTL: d.TTL, Value: d.Value})
			}
			if err := provider.CreateZone(ctx, zone, records); err != nil {
				if errors.Is(err, dnsprovider.ErrConflict) {
					lastErr = err
					continue
				}
				return r.markZoneError(snapshot, providerName, zone, vpcID, prev, desired, err)
			}
			return r.markZoneSuccess(snapshot, providerName, zone, vpcID, prev, desired, true, wanted)
		}
		if err != nil {
			return r.markZoneError(snapshot, providerName, zone, vpcID, prev, desired, err)
		}

		if len(desired) == 0 && !wanted && prev != nil && prev.Created {
			if err := provider.DeleteZone(ctx, zone, current); err != nil && !errors.Is(err, dnsprovider.ErrNotFound) {
				if errors.Is(err, dnsprovider.ErrConflict) {
					lastErr = err
					continue
				}
				return r.markZoneError(snapshot, providerName, zone, vpcID, prev, desired, err)
			}
			return r.markZoneRemoved(providerName, zone)
		}

		existing := map[string]dnsprovider.Record{}
		for _, rec := range current.Records {
			key := normalizeDNSRecordName(zone, rec.Name) + "|" + strings.ToUpper(rec.Type)
			existing[key] = rec
		}
		var upserts []dnsprovider.Record
		for _, d := range desired {
			key := normalizeDNSRecordName(zone, d.Name) + "|" + strings.ToUpper(d.Type)
			ex, ok := existing[key]
			if !ok || ex.Value != d.Value || ex.TTL != d.TTL {
				upserts = append(upserts, dnsprovider.Record{Name: d.Name, Type: d.Type, TTL: d.TTL, Value: d.Value})
			}
		}
		var removes []dnsprovider.Record
		for _, old := range stale {
			for _, rec := range current.Records {
				if normalizeDNSRecordName(zone, rec.Name) != old.Name || !strings.EqualFold(rec.Type, old.Type) || rec.Value != old.Value {
					continue
				}
				removes = append(removes, dnsprovider.Record{ID: rec.ID, Name: rec.Name, Type: rec.Type, TTL: rec.TTL, Value: rec.Value})
			}
		}
		if len(upserts) == 0 && len(removes) == 0 {
			return r.markZoneSuccess(snapshot, providerName, zone, vpcID, prev, desired, prev != nil && prev.Created, wanted)
		}
		if err := provider.ApplyRecords(ctx, zone, current, upserts, removes); err != nil {
			if errors.Is(err, dnsprovider.ErrConflict) {
				lastErr = err
				continue
			}
			return r.markZoneError(snapshot, providerName, zone, vpcID, prev, desired, err)
		}
		return r.markZoneSuccess(snapshot, providerName, zone, vpcID, prev, desired, prev != nil && prev.Created, wanted)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("exceeded retries")
	}
	return r.markZoneError(snapshot, providerName, zone, vpcID, prev, desired, lastErr)
}

func (r *DNSReconciler) markZoneSuccess(snapshot *model.State, providerName, zone, vpcID string, prev *model.DNSZoneState, desired []dnsDesiredRecord, created, wanted bool) error {
	createdFlag := created || (prev != nil && prev.Created)
	if len(desired) == 0 && !wanted {
		return r.markZoneRemoved(providerName, zone)
	}
	if snapshot.DNS != nil {
		zoneState := r.zoneState(snapshot, providerName, zone)
		if zoneState != nil && zoneState.Status == "applied" && zoneState.Created == createdFlag && zoneState.Message == "" && zoneState.VPCID == vpcID {
			matches := true
			seen := map[string]bool{}
			for _, d := range desired {
				rec := snapshot.DNS.Records[d.Key]
				if rec == nil {
					// Legacy v1.1 record keyed without provider.
					for _, cand := range snapshot.DNS.Records {
						if r.effectiveProvider(cand.Provider) == providerName && cand.Zone == d.Zone && cand.Name == d.Name && strings.EqualFold(cand.Type, d.Type) {
							rec = cand
							break
						}
					}
				}
				if rec == nil || rec.Status != "applied" || rec.Value != d.Value || rec.TTL != d.TTL || rec.Name != d.Name || rec.Zone != d.Zone || !strings.EqualFold(rec.Type, d.Type) {
					matches = false
					break
				}
				seen[dnsRecordKey(providerName, rec.Zone, rec.Name, rec.Type)] = true
			}
			if matches {
				for _, rec := range snapshot.DNS.Records {
					if r.effectiveProvider(rec.Provider) == providerName && rec.Zone == zone && !seen[dnsRecordKey(providerName, rec.Zone, rec.Name, rec.Type)] {
						matches = false
						break
					}
				}
			}
			if matches {
				return nil
			}
		}
	}
	now := time.Now().UTC()
	return r.Store.UpdateDNS(func(st *model.State) error {
		if st.DNS == nil {
			st.DNS = &model.DNSState{}
		}
		if st.DNS.Records == nil {
			st.DNS.Records = map[string]*model.DNSRecordState{}
		}
		if st.DNS.Zones == nil {
			st.DNS.Zones = map[string]*model.DNSZoneState{}
		}
		for key, rec := range st.DNS.Records {
			if rec.Zone == zone && r.effectiveProvider(rec.Provider) == providerName {
				delete(st.DNS.Records, key)
			}
		}
		for _, d := range desired {
			st.DNS.Records[d.Key] = &model.DNSRecordState{
				Key: d.Key, Provider: providerName, Zone: d.Zone, Name: d.Name, Type: d.Type, TTL: d.TTL,
				Value: d.Value, PortID: d.PortID, VPCID: d.VPCID,
				Status: "applied", UpdatedAt: now,
			}
		}
		for key, z := range st.DNS.Zones {
			if z.Zone == zone && r.effectiveProvider(z.Provider) == providerName {
				delete(st.DNS.Zones, key)
			}
		}
		st.DNS.Zones[dnsZoneKey(providerName, zone)] = &model.DNSZoneState{
			Zone: zone, Provider: providerName, VPCID: vpcID, Created: createdFlag, Status: "applied", LastSyncAt: now,
		}
		st.DNS.LastSyncAt = now
		st.DNS.LastError = ""
		return nil
	})
}

func (r *DNSReconciler) markZoneError(snapshot *model.State, providerName, zone, vpcID string, prev *model.DNSZoneState, desired []dnsDesiredRecord, cause error) error {
	now := time.Now().UTC()
	msg := cause.Error()
	_ = r.Store.UpdateDNS(func(st *model.State) error {
		if st.DNS == nil {
			st.DNS = &model.DNSState{}
		}
		if st.DNS.Records == nil {
			st.DNS.Records = map[string]*model.DNSRecordState{}
		}
		if st.DNS.Zones == nil {
			st.DNS.Zones = map[string]*model.DNSZoneState{}
		}
		for _, d := range desired {
			for key, rec := range st.DNS.Records {
				if rec.Zone == d.Zone && r.effectiveProvider(rec.Provider) == providerName &&
					normalizeDNSRecordName(d.Zone, rec.Name) == normalizeDNSRecordName(d.Zone, d.Name) &&
					strings.EqualFold(rec.Type, d.Type) {
					delete(st.DNS.Records, key)
				}
			}
			st.DNS.Records[d.Key] = &model.DNSRecordState{
				Key: d.Key, Provider: providerName, Zone: d.Zone, Name: d.Name, Type: d.Type, TTL: d.TTL,
				Value: d.Value, PortID: d.PortID, VPCID: d.VPCID,
				Status: "pending", Message: msg, UpdatedAt: now,
			}
		}
		created := prev != nil && prev.Created
		for key, z := range st.DNS.Zones {
			if z.Zone == zone && r.effectiveProvider(z.Provider) == providerName {
				delete(st.DNS.Zones, key)
			}
		}
		st.DNS.Zones[dnsZoneKey(providerName, zone)] = &model.DNSZoneState{
			Zone: zone, Provider: providerName, VPCID: vpcID, Created: created, Status: "error", Message: msg,
		}
		st.DNS.LastSyncAt = now
		st.DNS.LastError = msg
		return nil
	})
	return cause
}

func (r *DNSReconciler) markZoneRemoved(providerName, zone string) error {
	return r.Store.UpdateDNS(func(st *model.State) error {
		if st.DNS == nil {
			return nil
		}
		changed := false
		for key, rec := range st.DNS.Records {
			if rec.Zone == zone && r.effectiveProvider(rec.Provider) == providerName {
				delete(st.DNS.Records, key)
				changed = true
			}
		}
		for key, z := range st.DNS.Zones {
			if z.Zone == zone && r.effectiveProvider(z.Provider) == providerName {
				delete(st.DNS.Zones, key)
				changed = true
			}
		}
		if changed {
			st.DNS.LastSyncAt = time.Now().UTC()
		}
		return nil
	})
}
