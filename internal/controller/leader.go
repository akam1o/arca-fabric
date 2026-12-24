package controller

import (
	"context"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
	"go.etcd.io/etcd/client/v3/concurrency"
)

type ElectionConfig struct {
	Endpoints []string
	Prefix    string
	Identity  string
	TTL       int
	Logf      func(format string, args ...any)
}

// Campaign runs an etcd-backed leader election loop. onLeader is called only
// while this instance holds the lease and is cancelled when leadership is lost.
func Campaign(ctx context.Context, cfg ElectionConfig, onLeader func(context.Context) error) error {
	if cfg.TTL <= 0 {
		cfg.TTL = 5
	}
	if cfg.Prefix == "" {
		cfg.Prefix = "/arca-fabric/controller"
	}
	logf := cfg.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	cli, err := clientv3.New(clientv3.Config{
		Endpoints:   cfg.Endpoints,
		DialTimeout: 5 * time.Second,
	})
	if err != nil {
		return err
	}
	defer cli.Close()
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		sess, err := concurrency.NewSession(cli, concurrency.WithTTL(cfg.TTL))
		if err != nil {
			logf("etcd session failed: %v", err)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
				continue
			}
		}
		el := concurrency.NewElection(sess, cfg.Prefix)
		if err := el.Campaign(ctx, cfg.Identity); err != nil {
			_ = sess.Close()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			logf("election campaign failed: %v", err)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
				continue
			}
		}
		logf("elected leader identity=%s prefix=%s", cfg.Identity, cfg.Prefix)
		leaderCtx, cancel := context.WithCancel(ctx)
		go func() {
			select {
			case <-sess.Done():
				cancel()
			case <-ctx.Done():
				cancel()
			}
		}()
		err = onLeader(leaderCtx)
		cancel()
		resignCtx, resignCancel := context.WithTimeout(context.Background(), time.Second)
		_ = el.Resign(resignCtx)
		resignCancel()
		_ = sess.Close()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		logf("leadership lost identity=%s; re-entering election", cfg.Identity)
	}
}
