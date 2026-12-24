package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/akam1o/arca-fabric/internal/model"
)

// Follower keeps a warm standby controller state in sync with a primary
// controller by polling its full state endpoint. When the primary is
// unreachable for longer than the failover timeout, Wait returns nil and the
// caller can promote the standby to serve the API from its local state.
type Follower struct {
	PrimaryURL string
	Token      string
	Store      *Store
	Interval   time.Duration
	Client     *http.Client
	Logf       func(format string, args ...any)
}

func NewFollower(primaryURL, token string, store *Store, interval time.Duration) *Follower {
	if interval <= 0 {
		interval = time.Second
	}
	return &Follower{
		PrimaryURL: strings.TrimRight(primaryURL, "/"),
		Token:      token,
		Store:      store,
		Interval:   interval,
		Client:     &http.Client{Timeout: 2 * time.Second},
	}
}

func (f *Follower) logf(format string, args ...any) {
	if f.Logf != nil {
		f.Logf(format, args...)
	}
}

// SyncOnce pulls the primary state and replaces the local state if it changed.
func (f *Follower) SyncOnce(ctx context.Context) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.PrimaryURL+"/v1/state", nil)
	if err != nil {
		return false, err
	}
	if f.Token != "" {
		req.Header.Set("Authorization", "Bearer "+f.Token)
	}
	client := f.Client
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return false, err
	}
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("primary state HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	var st model.State
	if err := json.Unmarshal(data, &st); err != nil {
		return false, fmt.Errorf("decode primary state: %w", err)
	}
	return f.Store.ReplaceIfChanged(&st)
}

// Wait polls the primary until ctx is cancelled or the primary has been
// unreachable for at least failoverTimeout. It returns nil when the standby
// should be promoted. A non-positive failoverTimeout keeps the process as a
// warm standby only (no automatic promotion).
func (f *Follower) Wait(ctx context.Context, failoverTimeout time.Duration) error {
	lastOK := time.Now()
	for {
		if _, err := f.SyncOnce(ctx); err != nil {
			f.logf("standby sync failed: %v", err)
			if failoverTimeout > 0 && time.Since(lastOK) >= failoverTimeout {
				return nil
			}
		} else {
			lastOK = time.Now()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(f.Interval):
		}
	}
}
