package controller

import (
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
}

func OpenStore(path string) (*Store, error) {
	s := &Store{path: path, state: model.NewState()}
	if path == "" {
		return s, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	var st model.State
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("parse state %s: %w", path, err)
	}
	if st.SchemaVersion != 1 {
		return nil, fmt.Errorf("unsupported state schema %d", st.SchemaVersion)
	}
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
	migrated := migrateV0_1(&st)
	s.state = &st
	if migrated {
		if err := s.persist(s.state); err != nil {
			return nil, err
		}
	}
	return s, nil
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
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".fabric-state-*")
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
	return os.Rename(tmpName, s.path)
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
