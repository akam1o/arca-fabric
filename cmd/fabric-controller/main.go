package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/akam1o/arca-fabric/internal/controller"
)

func main() {
	var (
		listen          = flag.String("listen", "0.0.0.0:8080", "HTTP listen address")
		state           = flag.String("state", "/var/lib/arca-fabric/state.json", "persistent state file (empty for memory)")
		audit           = flag.String("audit", "", "audit log file (default: audit.log next to the state file)")
		auditMaxBytes   = flag.Int64("audit-max-bytes", 10<<20, "rotate audit log after this many bytes (0 disables rotation)")
		auditMaxFiles   = flag.Int("audit-max-files", 5, "number of rotated audit log files to keep")
		auditRetain     = flag.Duration("audit-retain", 7*24*time.Hour, "delete audit entries older than this duration (0 disables time-based retention)")
		token           = flag.String("token", os.Getenv("FABRIC_TOKEN"), "optional bearer token")
		follow          = flag.String("follow", "", "primary controller URL to mirror as a warm standby (empty for active mode)")
		followInterval  = flag.Duration("follow-interval", time.Second, "standby state poll interval")
		failoverTimeout = flag.Duration("failover-timeout", 5*time.Second, "promote standby after primary is unreachable for this long (0 disables automatic promotion)")
		fenceCommand    = flag.String("fence-command", "", "shell command to run before promoting a standby (e.g. stop/fence the old primary)")
	)
	flag.Parse()

	store, err := controller.OpenStore(*state)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	if store.RecoveredFromBackup {
		log.Printf("warning: primary state %s was invalid; recovered from %s.bak", *state, *state)
	}
	auditPath := *audit
	if auditPath == "" && *state != "" {
		auditPath = filepath.Join(filepath.Dir(*state), "audit.log")
	}
	auditLog, err := controller.OpenAuditLogWithRetention(auditPath, *auditMaxBytes, *auditMaxFiles, *auditRetain)
	if err != nil {
		log.Fatalf("open audit log: %v", err)
	}
	api := controller.NewServer(store, *token)
	api.Audit = auditLog
	srv := &http.Server{
		Addr:              *listen,
		Handler:           api,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if *follow != "" {
		follower := controller.NewFollower(*follow, *token, store, *followInterval)
		follower.Logf = log.Printf
		log.Printf("arca-fabric controller standby: following %s (state=%s, failover-timeout=%s)", *follow, *state, *failoverTimeout)
		if err := follower.Wait(ctx, *failoverTimeout); err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			log.Fatalf("standby: %v", err)
		}
		if *fenceCommand != "" {
			log.Printf("running fence command before promotion: %s", *fenceCommand)
			out, err := exec.CommandContext(ctx, "sh", "-c", *fenceCommand).CombinedOutput()
			if err != nil {
				log.Fatalf("fence command failed (not promoting): %v: %s", err, strings.TrimSpace(string(out)))
			}
			if text := strings.TrimSpace(string(out)); text != "" {
				log.Printf("fence command output: %s", text)
			}
			log.Printf("fence command succeeded")
		}
		log.Printf("arca-fabric controller promoted from standby (state revision synced)")
	}
	if *auditRetain > 0 && auditPath != "" {
		go func() {
			ticker := time.NewTicker(time.Hour)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case now := <-ticker.C:
					if err := auditLog.Prune(now.UTC()); err != nil {
						log.Printf("audit retention prune failed: %v", err)
					}
				}
			}
		}()
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	log.Printf("arca-fabric controller listening on %s (state=%s)", *listen, *state)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
