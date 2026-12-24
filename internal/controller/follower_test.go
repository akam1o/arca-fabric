package controller

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/akam1o/arca-fabric/internal/model"
)

func TestFollowerSyncAndFailover(t *testing.T) {
	primary, err := OpenStore("")
	if err != nil {
		t.Fatal(err)
	}
	if err := primary.Update(func(st *model.State) error {
		_, err := CreateTenant(st, "t1", "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	primarySrv := NewServer(primary, "tok")
	ts := httptest.NewServer(primarySrv)

	standby, err := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	f := NewFollower(ts.URL, "tok", standby, 10*time.Millisecond)
	changed, err := f.SyncOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("expected initial sync to change standby state")
	}
	_ = standby.View(func(st *model.State) error {
		if _, ok := st.Tenants["t1"]; !ok {
			t.Fatal("standby did not receive tenant t1")
		}
		if st.Revision != 2 {
			t.Fatalf("standby revision = %d, want 2", st.Revision)
		}
		return nil
	})
	changed, err = f.SyncOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Fatal("expected unchanged state to be a no-op")
	}

	ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	if err := f.Wait(ctx, 50*time.Millisecond); err != nil {
		t.Fatalf("Wait should promote after failover timeout, got %v", err)
	}
	if time.Since(start) < 50*time.Millisecond {
		t.Fatal("promoted before failover timeout elapsed")
	}
}
