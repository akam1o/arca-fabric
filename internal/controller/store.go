package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/akam1o/arca-fabric/internal/model"
)

type Store struct {
	mu    sync.RWMutex
	path  string
	state *model.State
	// RecoveredFromBackup is true when OpenStore restored the state from the
	// previous-revision backup because the primary file was missing or invalid.
	RecoveredFromBackup bool
}

func OpenStore(path string) (*Store, error) {
	s := &Store{path: path, state: model.NewState()}
	if path == "" {
		return s, nil
	}
	st, err := loadStateFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		backupPath := path + ".bak"
		bst, berr := loadStateFile(backupPath)
		if berr != nil {
			return nil, fmt.Errorf("parse state %s: %w (backup %s: %v)", path, err, backupPath, berr)
		}
		if err := normalizeState(bst); err != nil {
			return nil, fmt.Errorf("backup state %s: %w", backupPath, err)
		}
		s.state = bst
		s.RecoveredFromBackup = true
		if err := s.writeStateFile(bst); err != nil {
			return nil, fmt.Errorf("restore state from backup: %w", err)
		}
		return s, nil
	}
	if err := normalizeState(st); err != nil {
		return nil, fmt.Errorf("state %s: %w", path, err)
	}
	s.state = st
	if migrateV0_1(st) {
		if err := s.writeStateFile(st); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func loadStateFile(path string) (*model.State, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var st model.State
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, err
	}
	if st.SchemaVersion != 1 {
		return nil, fmt.Errorf("unsupported state schema %d", st.SchemaVersion)
	}
	return &st, nil
}

func normalizeState(st *model.State) error {
	if st.Nodes == nil {
		st.Nodes = map[string]*model.Node{}
	}
	if st.Tenants == nil {
		st.Tenants = map[string]*model.Tenant{}
	}
	if st.VPCs == nil {
		st.VPCs = map[string]*model.VPC{}
	}
	if st.Subnets == nil {
		st.Subnets = map[string]*model.Subnet{}
	}
	if st.Ports == nil {
		st.Ports = map[string]*model.Port{}
	}
	if st.SecurityGroups == nil {
		st.SecurityGroups = map[string]*model.SecurityGroup{}
	}
	if st.RouteTables == nil {
		st.RouteTables = map[string]*model.RouteTable{}
	}
	if st.Gateways == nil {
		st.Gateways = map[string]*model.Gateway{}
	}
	if st.Peerings == nil {
		st.Peerings = map[string]*model.Peering{}
	}
	if st.FloatingIPs == nil {
		st.FloatingIPs = map[string]*model.FloatingIP{}
	}
	if st.NextVNI < model.FirstVNI {
		st.NextVNI = model.FirstVNI
	}
	if st.NextVRF < model.FirstVRF {
		st.NextVRF = model.FirstVRF
	}
	if st.NextTapID < model.FirstTapID {
		st.NextTapID = model.FirstTapID
	}
	return nil
}

// migrateV0_1 adds v0.2 fields (VRF and main route table) to state written by v0.1.
func migrateV0_1(st *model.State) bool {
	changed := false
	for _, v := range st.VPCs {
		if v.VRFID == 0 {
			v.VRFID = st.NextVRF
			st.NextVRF++
			changed = true
		}
		if v.RouteTableID == "" {
			id := "rt-" + v.ID
			v.RouteTableID = id
			if _, ok := st.RouteTables[id]; !ok {
				st.RouteTables[id] = &model.RouteTable{
					ID:        id,
					VPCID:     v.ID,
					Routes:    []model.Route{{Destination: v.CIDR, Target: "local"}},
					CreatedAt: v.CreatedAt,
				}
			}
			changed = true
		}
	}
	for _, sn := range st.Subnets {
		if sn.RouteTableID == "" {
			if v := st.VPCs[sn.VPCID]; v != nil {
				sn.RouteTableID = v.RouteTableID
				changed = true
			}
		}
	}
	return changed
}

func (s *Store) View(fn func(*model.State) error) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return fn(s.state)
}

// Update applies fn to a copy of the state and commits it atomically. A failed
// update leaves the in-memory state unchanged.
func (s *Store) Update(fn func(*model.State) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	clone, err := cloneState(s.state)
	if err != nil {
		return err
	}
	if err := fn(clone); err != nil {
		return err
	}
	clone.Revision++
	if err := s.persist(clone); err != nil {
		return err
	}
	s.state = clone
	return nil
}

// ReplaceIfChanged atomically replaces the local state when it differs from st.
// It is used by a standby follower to mirror a primary controller.
func (s *Store) ReplaceIfChanged(st *model.State) (bool, error) {
	if st.SchemaVersion != 1 {
		return false, fmt.Errorf("unsupported state schema %d", st.SchemaVersion)
	}
	clone, err := cloneState(st)
	if err != nil {
		return false, err
	}
	if err := normalizeState(clone); err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := json.Marshal(s.state)
	if err != nil {
		return false, err
	}
	next, err := json.Marshal(clone)
	if err != nil {
		return false, err
	}
	if bytes.Equal(cur, next) {
		return false, nil
	}
	if err := s.persist(clone); err != nil {
		return false, err
	}
	s.state = clone
	return true, nil
}

// UpdateStatus records agent health without advancing the desired-state revision.
func (s *Store) UpdateStatus(node string, status model.NodeStatus) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	clone, err := cloneState(s.state)
	if err != nil {
		return err
	}
	n, ok := clone.Nodes[node]
	if !ok {
		return fmt.Errorf("%w: node %q", ErrNotFound, node)
	}
	n.AppliedRevision = status.AppliedRevision
	n.Message = status.Message
	n.LastSeen = time.Now().UTC()
	if err := s.persist(clone); err != nil {
		return err
	}
	s.state = clone
	return nil
}

func (s *Store) persist(st *model.State) error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	// Keep the previous valid state as <state>.bak before replacing the
	// primary file. Recovery uses it when the primary file is truncated or
	// corrupted.
	if data, err := os.ReadFile(s.path); err == nil {
		if err := writeFileAtomic(s.path+".bak", data); err != nil {
			return fmt.Errorf("write state backup: %w", err)
		}
	}
	return s.writeStateFile(st)
}

func (s *Store) writeStateFile(st *model.State) error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomic(s.path, data)
}

func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".fabric-state-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	if dir, err := os.Open(filepath.Dir(path)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

func cloneState(st *model.State) (*model.State, error) {
	data, err := json.Marshal(st)
	if err != nil {
		return nil, err
	}
	var out model.State
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	if out.Nodes == nil {
		out.Nodes = map[string]*model.Node{}
	}
	if out.Tenants == nil {
		out.Tenants = map[string]*model.Tenant{}
	}
	if out.VPCs == nil {
		out.VPCs = map[string]*model.VPC{}
	}
	if out.Subnets == nil {
		out.Subnets = map[string]*model.Subnet{}
	}
	if out.Ports == nil {
		out.Ports = map[string]*model.Port{}
	}
	if out.SecurityGroups == nil {
		out.SecurityGroups = map[string]*model.SecurityGroup{}
	}
	if out.RouteTables == nil {
		out.RouteTables = map[string]*model.RouteTable{}
	}
	if out.Gateways == nil {
		out.Gateways = map[string]*model.Gateway{}
	}
	if out.Peerings == nil {
		out.Peerings = map[string]*model.Peering{}
	}
	if out.FloatingIPs == nil {
		out.FloatingIPs = map[string]*model.FloatingIP{}
	}
	return &out, nil
}
