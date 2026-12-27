package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/akam1o/arca-fabric/internal/lbclient"
	"github.com/akam1o/arca-fabric/internal/model"
)

const lbAnnotationOwner = "arca-fabric.io/load-balancer"

// LBClient is the subset of the arca-lb Controller REST API used by Fabric.
type LBClient interface {
	GetVIP(ctx context.Context, namespace, name string) (*lbclient.VirtualIP, error)
	CreateVIP(ctx context.Context, vip lbclient.VirtualIP) (*lbclient.VirtualIP, error)
	UpdateVIP(ctx context.Context, vip lbclient.VirtualIP) (*lbclient.VirtualIP, error)
	DeleteVIP(ctx context.Context, namespace, name string) error
}

// LBVIPName returns the deterministic arca-lb VirtualIP name for a listener.
func LBVIPName(lbID string, port int, protocol string) string {
	base := fmt.Sprintf("fabric-%s-%s-%d", strings.ToLower(lbID), strings.ToLower(protocol), port)
	var b strings.Builder
	for _, r := range base {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteRune('-')
		}
	}
	name := strings.Trim(b.String(), "-")
	if name == "" {
		name = "fabric-vip"
	}
	if len(name) > 63 {
		sum := sha256.Sum256([]byte(name))
		suffix := "-" + hex.EncodeToString(sum[:4])
		name = strings.TrimRight(name[:63-len(suffix)], "-") + suffix
	}
	return name
}

type lbDesiredVIP struct {
	Key      string
	LBID     string
	VIP      lbclient.VirtualIP
	Backends []string
}

func healthCheckDesired(hc *model.LBHealthCheck) *lbclient.HealthCheck {
	if hc == nil {
		return nil
	}
	out := &lbclient.HealthCheck{
		Type: hc.Type, IntervalSeconds: hc.IntervalSeconds, TimeoutSeconds: hc.TimeoutSeconds,
		RiseCount: hc.RiseCount, FallCount: hc.FallCount,
	}
	switch hc.Type {
	case "http", "https":
		out.HTTP = &lbclient.HTTPHealthCheck{Port: hc.HTTPPort, Path: hc.HTTPPath, Method: hc.HTTPMethod}
	case "tcp", "tls-hello":
		out.TCP = &lbclient.TCPHealthCheck{Port: hc.TCPPort}
	}
	return out
}

func desiredLBVirtualIPs(st *model.State) map[string]lbDesiredVIP {
	out := map[string]lbDesiredVIP{}
	for _, lb := range st.LoadBalancers {
		namespace := lb.Namespace
		if namespace == "" {
			namespace = "default"
		}
		clusterRef := lb.ClusterRef
		if clusterRef == "" {
			clusterRef = "default"
		}
		backends := make([]lbclient.Backend, 0, len(lb.Backends))
		backendAddrs := make([]string, 0, len(lb.Backends))
		for _, b := range lb.Backends {
			port := st.Ports[b.PortID]
			if port == nil || port.VPCID != lb.VPCID {
				continue
			}
			weight := b.Weight
			if weight == 0 {
				weight = 1
			}
			backends = append(backends, lbclient.Backend{Address: port.IP, Weight: weight})
			backendAddrs = append(backendAddrs, port.IP)
		}
		sort.Slice(backends, func(i, j int) bool { return backends[i].Address < backends[j].Address })
		sort.Strings(backendAddrs)
		for _, l := range lb.Listeners {
			name := LBVIPName(lb.ID, l.Port, l.Protocol)
			key := namespace + "/" + name
			spec := lbclient.Spec{
				ClusterRef:  clusterRef,
				Address:     lb.VIP,
				Port:        l.Port,
				Protocol:    strings.ToUpper(l.Protocol),
				EncapType:   lb.EncapType,
				Backends:    append([]lbclient.Backend(nil), backends...),
				HealthCheck: healthCheckDesired(lb.HealthCheck),
			}
			if lb.DSCP != 0 {
				dscp := lb.DSCP
				spec.DSCP = &dscp
			}
			out[key] = lbDesiredVIP{
				Key: key, LBID: lb.ID, Backends: backendAddrs,
				VIP: lbclient.VirtualIP{
					Metadata: lbclient.Metadata{
						Name: name, Namespace: namespace,
						Annotations: map[string]string{lbAnnotationOwner: lb.ID},
					},
					Spec: spec,
				},
			}
		}
	}
	return out
}

func lbSpecEqual(a, b lbclient.VirtualIP) bool {
	if a.Spec.Address != b.Spec.Address || a.Spec.Port != b.Spec.Port ||
		!strings.EqualFold(a.Spec.Protocol, b.Spec.Protocol) ||
		a.Spec.ClusterRef != b.Spec.ClusterRef ||
		!strings.EqualFold(a.Spec.EncapType, b.Spec.EncapType) {
		return false
	}
	if (a.Spec.DSCP == nil) != (b.Spec.DSCP == nil) {
		return false
	}
	if a.Spec.DSCP != nil && *a.Spec.DSCP != *b.Spec.DSCP {
		return false
	}
	if len(a.Spec.Backends) != len(b.Spec.Backends) {
		return false
	}
	for i := range a.Spec.Backends {
		if a.Spec.Backends[i].Address != b.Spec.Backends[i].Address || a.Spec.Backends[i].Weight != b.Spec.Backends[i].Weight {
			return false
		}
	}
	if (a.Spec.HealthCheck == nil) != (b.Spec.HealthCheck == nil) {
		return false
	}
	if a.Spec.HealthCheck != nil && !reflect.DeepEqual(a.Spec.HealthCheck, b.Spec.HealthCheck) {
		return false
	}
	return true
}

// LBReconciler reconciles Fabric load-balancer resources with arca-lb.
type LBReconciler struct {
	Store  *Store
	Client LBClient
	Logf   func(format string, args ...any)
	wake   chan struct{}
}

func NewLBReconciler(store *Store, client LBClient) *LBReconciler {
	return &LBReconciler{Store: store, Client: client, wake: make(chan struct{}, 1)}
}

func (r *LBReconciler) logf(format string, args ...any) {
	if r.Logf != nil {
		r.Logf(format, args...)
	}
}

func (r *LBReconciler) Trigger() {
	if r == nil || r.wake == nil {
		return
	}
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *LBReconciler) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := r.Reconcile(ctx); err != nil {
			r.logf("lb reconcile failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-r.wake:
		case <-ticker.C:
		}
	}
}

func (r *LBReconciler) Reconcile(ctx context.Context) error {
	var snapshot *model.State
	if err := r.Store.View(func(st *model.State) error {
		var err error
		snapshot, err = cloneState(st)
		return err
	}); err != nil {
		return err
	}
	desired := desiredLBVirtualIPs(snapshot)
	prev := map[string]*model.LBVirtualIPState{}
	if snapshot.LB != nil {
		for k, v := range snapshot.LB.VirtualIPs {
			prev[k] = v
		}
	}
	if len(desired) == 0 && len(prev) == 0 {
		return nil
	}
	keys := map[string]bool{}
	for k := range desired {
		keys[k] = true
	}
	for k := range prev {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	var errs []string
	for _, key := range sorted {
		if d, ok := desired[key]; ok {
			if err := r.reconcileVIP(ctx, snapshot, d); err != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", key, err))
			}
			continue
		}
		if old := prev[key]; old != nil {
			if err := r.deleteStaleVIP(ctx, snapshot, key, old); err != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", key, err))
			}
		}
	}
	lastErr := strings.Join(errs, "; ")
	_ = r.Store.UpdateLB(func(st *model.State) error {
		if st.LB == nil {
			if lastErr == "" {
				return nil
			}
			st.LB = &model.LBState{}
		}
		if st.LB.LastError != lastErr {
			st.LB.LastError = lastErr
			if lastErr != "" {
				st.LB.LastSyncAt = time.Now().UTC()
			}
		}
		return nil
	})
	if lastErr != "" {
		return errors.New(lastErr)
	}
	return nil
}

func (r *LBReconciler) reconcileVIP(ctx context.Context, snapshot *model.State, d lbDesiredVIP) error {
	const maxAttempts = 4
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		existing, err := r.Client.GetVIP(ctx, d.VIP.Metadata.Namespace, d.VIP.Metadata.Name)
		if errors.Is(err, lbclient.ErrNotFound) {
			created, err := r.Client.CreateVIP(ctx, d.VIP)
			if errors.Is(err, lbclient.ErrConflict) {
				lastErr = err
				continue
			}
			if err != nil {
				return r.markVIPPending(snapshot, d, err)
			}
			return r.markVIPApplied(snapshot, d, created)
		}
		if err != nil {
			return r.markVIPPending(snapshot, d, err)
		}
		if lbSpecEqual(*existing, d.VIP) {
			return r.markVIPApplied(snapshot, d, existing)
		}
		updated := d.VIP
		updated.Metadata.ResourceVersion = existing.Metadata.ResourceVersion
		annotations := map[string]string{}
		for k, v := range existing.Metadata.Annotations {
			annotations[k] = v
		}
		annotations[lbAnnotationOwner] = d.LBID
		updated.Metadata.Annotations = annotations
		resp, err := r.Client.UpdateVIP(ctx, updated)
		if errors.Is(err, lbclient.ErrConflict) {
			lastErr = err
			continue
		}
		if err != nil {
			return r.markVIPPending(snapshot, d, err)
		}
		return r.markVIPApplied(snapshot, d, resp)
	}
	if lastErr == nil {
		lastErr = errors.New("exceeded retries")
	}
	return r.markVIPPending(snapshot, d, lastErr)
}

func (r *LBReconciler) deleteStaleVIP(ctx context.Context, snapshot *model.State, key string, old *model.LBVirtualIPState) error {
	if err := r.Client.DeleteVIP(ctx, old.Namespace, old.Name); err != nil {
		return r.markVIPDeletePending(key, old, err)
	}
	return r.Store.UpdateLB(func(st *model.State) error {
		if st.LB == nil {
			return nil
		}
		if _, ok := st.LB.VirtualIPs[key]; ok {
			delete(st.LB.VirtualIPs, key)
			st.LB.LastSyncAt = time.Now().UTC()
		}
		return nil
	})
}

func lbStateEntryMatches(prev *model.LBVirtualIPState, d lbDesiredVIP, resp *lbclient.VirtualIP) bool {
	if prev == nil || resp == nil {
		return false
	}
	status := resp.Status
	if status == nil {
		status = &lbclient.VIPStatus{}
	}
	if prev.Status != "applied" || prev.Message != "" || prev.Key != d.Key ||
		prev.LoadBalancerID != d.LBID || prev.Namespace != d.VIP.Metadata.Namespace || prev.Name != d.VIP.Metadata.Name ||
		prev.Address != d.VIP.Spec.Address || prev.Port != d.VIP.Spec.Port || prev.Protocol != d.VIP.Spec.Protocol ||
		prev.ResourceVersion != resp.Metadata.ResourceVersion ||
		prev.Ready != status.Ready || prev.HealthyBackends != status.HealthyBackends ||
		prev.TotalBackends != status.TotalBackends {
		return false
	}
	if len(prev.Backends) != len(d.Backends) {
		return false
	}
	for i := range d.Backends {
		if prev.Backends[i] != d.Backends[i] {
			return false
		}
	}
	return true
}

func (r *LBReconciler) markVIPApplied(snapshot *model.State, d lbDesiredVIP, resp *lbclient.VirtualIP) error {
	if resp == nil {
		resp = &lbclient.VirtualIP{}
	}
	var prev *model.LBVirtualIPState
	if snapshot.LB != nil {
		prev = snapshot.LB.VirtualIPs[d.Key]
	}
	if lbStateEntryMatches(prev, d, resp) {
		return nil
	}
	status := resp.Status
	if status == nil {
		status = &lbclient.VIPStatus{}
	}
	now := time.Now().UTC()
	entry := &model.LBVirtualIPState{
		Key: d.Key, LoadBalancerID: d.LBID,
		Namespace: d.VIP.Metadata.Namespace, Name: d.VIP.Metadata.Name,
		Address: d.VIP.Spec.Address, Port: d.VIP.Spec.Port, Protocol: d.VIP.Spec.Protocol,
		Backends: append([]string(nil), d.Backends...),
		Status:   "applied", ResourceVersion: resp.Metadata.ResourceVersion,
		Ready: status.Ready, HealthyBackends: status.HealthyBackends,
		TotalBackends: status.TotalBackends, UpdatedAt: now,
	}
	return r.Store.UpdateLB(func(st *model.State) error {
		if st.LB == nil {
			st.LB = &model.LBState{}
		}
		if st.LB.VirtualIPs == nil {
			st.LB.VirtualIPs = map[string]*model.LBVirtualIPState{}
		}
		st.LB.VirtualIPs[d.Key] = entry
		st.LB.LastSyncAt = now
		st.LB.LastError = ""
		return nil
	})
}

func (r *LBReconciler) markVIPPending(snapshot *model.State, d lbDesiredVIP, cause error) error {
	now := time.Now().UTC()
	msg := cause.Error()
	entry := &model.LBVirtualIPState{
		Key: d.Key, LoadBalancerID: d.LBID,
		Namespace: d.VIP.Metadata.Namespace, Name: d.VIP.Metadata.Name,
		Address: d.VIP.Spec.Address, Port: d.VIP.Spec.Port, Protocol: d.VIP.Spec.Protocol,
		Backends: append([]string(nil), d.Backends...),
		Status:   "pending", Message: msg, UpdatedAt: now,
	}
	_ = r.Store.UpdateLB(func(st *model.State) error {
		if st.LB == nil {
			st.LB = &model.LBState{}
		}
		if st.LB.VirtualIPs == nil {
			st.LB.VirtualIPs = map[string]*model.LBVirtualIPState{}
		}
		st.LB.VirtualIPs[d.Key] = entry
		st.LB.LastSyncAt = now
		st.LB.LastError = msg
		return nil
	})
	return cause
}

func (r *LBReconciler) markVIPDeletePending(key string, old *model.LBVirtualIPState, cause error) error {
	now := time.Now().UTC()
	msg := cause.Error()
	entry := *old
	entry.Status = "pending"
	entry.Message = msg
	entry.UpdatedAt = now
	_ = r.Store.UpdateLB(func(st *model.State) error {
		if st.LB == nil {
			st.LB = &model.LBState{}
		}
		if st.LB.VirtualIPs == nil {
			st.LB.VirtualIPs = map[string]*model.LBVirtualIPState{}
		}
		st.LB.VirtualIPs[key] = &entry
		st.LB.LastSyncAt = now
		st.LB.LastError = msg
		return nil
	})
	return cause
}
