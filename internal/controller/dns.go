package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/akam1o/arca-fabric/internal/dnsclient"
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
	Key    string
	Zone   string
	Name   string
	Type   string
	TTL    uint32
	Value  string
	PortID string
	VPCID  string
}

func dnsRecordKey(zone, fqdn, typ string) string {
	return zone + "|" + fqdn + "|" + typ
}

func desiredDNSRecords(st *model.State, ttl uint32) []dnsDesiredRecord {
	if ttl == 0 {
		ttl = 60
	}
	var out []dnsDesiredRecord
	for _, v := range st.VPCs {
		if v.DNSZone == "" {
			continue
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
				Key: dnsRecordKey(v.DNSZone, fqdn, "A"), Zone: v.DNSZone, Name: fqdn,
				Type: "A", TTL: ttl, Value: p.IP, PortID: p.ID, VPCID: v.ID,
			})
			if v.DNSReverseZone != "" {
				ptr, err := PTRFQDN(p.IP, v.DNSReverseZone)
				if err == nil && ptr != "" {
					out = append(out, dnsDesiredRecord{
						Key: dnsRecordKey(v.DNSReverseZone, ptr, "PTR"), Zone: v.DNSReverseZone, Name: ptr,
						Type: "PTR", TTL: ttl, Value: fqdn, PortID: p.ID, VPCID: v.ID,
					})
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// DNSClient is the subset of arca-dns used by the controller reconciler.
type DNSClient interface {
	GetZone(ctx context.Context, zone string) (*dnsclient.Zone, error)
	CreateZone(ctx context.Context, zone string, records []dnsclient.Record) (*dnsclient.Zone, error)
	BulkRecords(ctx context.Context, zone, version string, create []dnsclient.Record, update []dnsclient.RecordUpdate, deleteIDs []string) (*dnsclient.Zone, error)
	DeleteZone(ctx context.Context, zone, version string) error
}

// DNSReconciler reconciles Fabric DNS outbox state with arca-dns.
type DNSReconciler struct {
	Store  *Store
	Client DNSClient
	TTL    uint32
	Logf   func(format string, args ...any)
	wake   chan struct{}
}

func NewDNSReconciler(store *Store, client DNSClient, ttl uint32) *DNSReconciler {
	if ttl == 0 {
		ttl = 60
	}
	return &DNSReconciler{Store: store, Client: client, TTL: ttl, wake: make(chan struct{}, 1)}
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

func derivedDNSRecordID(rec dnsclient.Record) string {
	identity := rec.Name + "\x00" + rec.Type + "\x00" + strconv.FormatUint(uint64(rec.TTL), 10) + "\x00" + rec.Value
	sum := sha256.Sum256([]byte(identity))
	return "r" + hex.EncodeToString(sum[:])[:16]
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
	desired := desiredDNSRecords(snapshot, r.TTL)
	activeZones := map[string]bool{}
	for _, v := range snapshot.VPCs {
		if v.DNSZone != "" {
			activeZones[v.DNSZone] = true
		}
		if v.DNSReverseZone != "" {
			activeZones[v.DNSReverseZone] = true
		}
	}
	byZone := map[string][]dnsDesiredRecord{}
	zoneSet := map[string]bool{}
	for _, d := range desired {
		byZone[d.Zone] = append(byZone[d.Zone], d)
		zoneSet[d.Zone] = true
	}
	if snapshot.DNS != nil {
		for zone := range snapshot.DNS.Zones {
			zoneSet[zone] = true
		}
		for _, rec := range snapshot.DNS.Records {
			zoneSet[rec.Zone] = true
		}
	}
	if len(zoneSet) == 0 {
		return nil
	}
	zones := make([]string, 0, len(zoneSet))
	for zone := range zoneSet {
		zones = append(zones, zone)
	}
	sort.Strings(zones)

	var errs []string
	for _, zone := range zones {
		if err := r.reconcileZone(ctx, snapshot, zone, byZone[zone], activeZones[zone]); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", zone, err))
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

func (r *DNSReconciler) zoneState(snapshot *model.State, zone string) *model.DNSZoneState {
	if snapshot.DNS == nil {
		return nil
	}
	return snapshot.DNS.Zones[zone]
}

func (r *DNSReconciler) staleRecords(snapshot *model.State, zone string, desiredKeys map[string]bool) []*model.DNSRecordState {
	if snapshot.DNS == nil {
		return nil
	}
	var out []*model.DNSRecordState
	for key, rec := range snapshot.DNS.Records {
		if rec.Zone == zone && !desiredKeys[key] {
			out = append(out, rec)
		}
	}
	return out
}

func (r *DNSReconciler) reconcileZone(ctx context.Context, snapshot *model.State, zone string, desired []dnsDesiredRecord, wanted bool) error {
	desiredKeys := map[string]bool{}
	for _, d := range desired {
		desiredKeys[d.Key] = true
	}
	stale := r.staleRecords(snapshot, zone, desiredKeys)
	prev := r.zoneState(snapshot, zone)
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
			if v.DNSZone == zone || v.DNSReverseZone == zone {
				vpcID = v.ID
				break
			}
		}
	}

	if len(desired) == 0 && len(stale) == 0 && (prev == nil || !prev.Created) {
		return r.markZoneRemoved(zone)
	}

	const maxAttempts = 4
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		current, err := r.Client.GetZone(ctx, zone)
		if errors.Is(err, dnsclient.ErrNotFound) {
			if len(desired) == 0 {
				return r.markZoneRemoved(zone)
			}
			records := make([]dnsclient.Record, 0, len(desired))
			for _, d := range desired {
				records = append(records, dnsclient.Record{Name: d.Name, Type: d.Type, TTL: d.TTL, Value: d.Value})
			}
			if _, err := r.Client.CreateZone(ctx, zone, records); err != nil {
				if errors.Is(err, dnsclient.ErrConflict) {
					lastErr = err
					continue
				}
				return r.markZoneError(snapshot, zone, vpcID, prev, desired, err)
			}
			return r.markZoneSuccess(snapshot, zone, vpcID, prev, desired, true, wanted)
		}
		if err != nil {
			return r.markZoneError(snapshot, zone, vpcID, prev, desired, err)
		}

		if len(desired) == 0 && !wanted && prev != nil && prev.Created {
			if err := r.Client.DeleteZone(ctx, zone, current.Version); err != nil && !errors.Is(err, dnsclient.ErrNotFound) {
				if errors.Is(err, dnsclient.ErrConflict) {
					lastErr = err
					continue
				}
				return r.markZoneError(snapshot, zone, vpcID, prev, desired, err)
			}
			return r.markZoneRemoved(zone)
		}

		existing := map[string]dnsclient.Record{}
		for _, rec := range current.Records {
			if rec.ID == "" {
				rec.ID = derivedDNSRecordID(rec)
			}
			fqdn := normalizeDNSRecordName(zone, rec.Name)
			existing[fqdn+"|"+strings.ToUpper(rec.Type)] = rec
		}
		var creates []dnsclient.Record
		var updates []dnsclient.RecordUpdate
		var deletes []string
		for _, d := range desired {
			ex, ok := existing[d.Name+"|"+d.Type]
			if !ok {
				creates = append(creates, dnsclient.Record{Name: d.Name, Type: d.Type, TTL: d.TTL, Value: d.Value})
				continue
			}
			if ex.Value != d.Value || ex.TTL != d.TTL {
				updates = append(updates, dnsclient.RecordUpdate{ID: ex.ID, Name: d.Name, Type: d.Type, TTL: d.TTL, Value: d.Value})
			}
		}
		for _, old := range stale {
			for _, rec := range current.Records {
				if normalizeDNSRecordName(zone, rec.Name) != old.Name || !strings.EqualFold(rec.Type, old.Type) || rec.Value != old.Value {
					continue
				}
				id := rec.ID
				if id == "" {
					id = derivedDNSRecordID(rec)
				}
				deletes = append(deletes, id)
			}
		}
		deletes = uniqueStrings(deletes)
		if len(creates) == 0 && len(updates) == 0 && len(deletes) == 0 {
			return r.markZoneSuccess(snapshot, zone, vpcID, prev, desired, prev != nil && prev.Created, wanted)
		}
		if _, err := r.Client.BulkRecords(ctx, zone, current.Version, creates, updates, deletes); err != nil {
			if errors.Is(err, dnsclient.ErrConflict) {
				lastErr = err
				continue
			}
			return r.markZoneError(snapshot, zone, vpcID, prev, desired, err)
		}
		return r.markZoneSuccess(snapshot, zone, vpcID, prev, desired, prev != nil && prev.Created, wanted)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("exceeded retries")
	}
	return r.markZoneError(snapshot, zone, vpcID, prev, desired, lastErr)
}

func uniqueStrings(in []string) []string {
	if len(in) < 2 {
		return in
	}
	seen := map[string]bool{}
	out := in[:0]
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func (r *DNSReconciler) markZoneSuccess(snapshot *model.State, zone, vpcID string, prev *model.DNSZoneState, desired []dnsDesiredRecord, created, wanted bool) error {
	createdFlag := created || (prev != nil && prev.Created)
	if len(desired) == 0 && !wanted {
		return r.markZoneRemoved(zone)
	}
	// Skip state writes when the outbox already reflects the applied state.
	if snapshot.DNS != nil {
		zoneState := snapshot.DNS.Zones[zone]
		if zoneState != nil && zoneState.Status == "applied" && zoneState.Created == createdFlag && zoneState.Message == "" && zoneState.VPCID == vpcID {
			matches := true
			seen := map[string]bool{}
			for _, d := range desired {
				rec := snapshot.DNS.Records[d.Key]
				if rec == nil || rec.Status != "applied" || rec.Value != d.Value || rec.TTL != d.TTL || rec.Name != d.Name || rec.Zone != d.Zone || rec.Type != d.Type {
					matches = false
					break
				}
				seen[d.Key] = true
			}
			if matches {
				for key, rec := range snapshot.DNS.Records {
					if rec.Zone == zone && !seen[key] {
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
			if rec.Zone == zone {
				delete(st.DNS.Records, key)
			}
		}
		for _, d := range desired {
			st.DNS.Records[d.Key] = &model.DNSRecordState{
				Key: d.Key, Zone: d.Zone, Name: d.Name, Type: d.Type, TTL: d.TTL,
				Value: d.Value, PortID: d.PortID, VPCID: d.VPCID,
				Status: "applied", UpdatedAt: now,
			}
		}
		st.DNS.Zones[zone] = &model.DNSZoneState{
			Zone: zone, VPCID: vpcID, Created: createdFlag, Status: "applied", LastSyncAt: now,
		}
		st.DNS.LastSyncAt = now
		st.DNS.LastError = ""
		return nil
	})
}

func (r *DNSReconciler) markZoneError(snapshot *model.State, zone, vpcID string, prev *model.DNSZoneState, desired []dnsDesiredRecord, cause error) error {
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
			st.DNS.Records[d.Key] = &model.DNSRecordState{
				Key: d.Key, Zone: d.Zone, Name: d.Name, Type: d.Type, TTL: d.TTL,
				Value: d.Value, PortID: d.PortID, VPCID: d.VPCID,
				Status: "pending", Message: msg, UpdatedAt: now,
			}
		}
		created := prev != nil && prev.Created
		st.DNS.Zones[zone] = &model.DNSZoneState{
			Zone: zone, VPCID: vpcID, Created: created, Status: "error", Message: msg,
		}
		st.DNS.LastSyncAt = now
		st.DNS.LastError = msg
		return nil
	})
	return cause
}

func (r *DNSReconciler) markZoneRemoved(zone string) error {
	return r.Store.UpdateDNS(func(st *model.State) error {
		if st.DNS == nil {
			return nil
		}
		changed := false
		for key, rec := range st.DNS.Records {
			if rec.Zone == zone {
				delete(st.DNS.Records, key)
				changed = true
			}
		}
		if _, ok := st.DNS.Zones[zone]; ok {
			delete(st.DNS.Zones, zone)
			changed = true
		}
		if changed {
			st.DNS.LastSyncAt = time.Now().UTC()
		}
		return nil
	})
}
