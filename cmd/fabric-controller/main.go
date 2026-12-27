package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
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
	"github.com/akam1o/arca-fabric/internal/ctrlurl"
	"github.com/akam1o/arca-fabric/internal/dnsprovider"
	"github.com/akam1o/arca-fabric/internal/lbclient"
	"github.com/akam1o/arca-fabric/internal/tlsutil"
)

func main() {
	var (
		listen          = flag.String("listen", "0.0.0.0:8080", "HTTP listen address")
		state           = flag.String("state", "/var/lib/arca-fabric/state.json", "persistent state file (empty for memory)")
		database        = flag.String("database", "", "PostgreSQL DSN for state storage (overrides -state)")
		importState     = flag.String("import-state", "", "JSON state file to import into the database on startup")
		audit           = flag.String("audit", "", "audit log file (default: audit.log next to the state file)")
		auditMaxBytes   = flag.Int64("audit-max-bytes", 10<<20, "rotate audit log after this many bytes (0 disables rotation)")
		auditMaxFiles   = flag.Int("audit-max-files", 5, "number of rotated audit log files to keep")
		auditRetain     = flag.Duration("audit-retain", 7*24*time.Hour, "delete audit entries older than this duration (0 disables time-based retention)")
		token           = flag.String("token", os.Getenv("FABRIC_TOKEN"), "optional bootstrap bearer token")
		disableShared   = flag.Bool("disable-shared-token", false, "reject the bootstrap -token and accept only stored credentials")
		follow          = flag.String("follow", "", "primary controller URL to mirror as a warm standby (empty for active mode)")
		followInterval  = flag.Duration("follow-interval", time.Second, "standby state poll interval")
		failoverTimeout = flag.Duration("failover-timeout", 5*time.Second, "promote standby after primary is unreachable for this long (0 disables automatic promotion)")
		fenceCommand    = flag.String("fence-command", "", "shell command to run before promoting a standby or etcd leader (e.g. stop/fence the old primary)")
		etcdEndpoints   = flag.String("etcd-endpoints", "", "comma-separated etcd endpoints for leader election (enables consensus mode)")
		etcdPrefix      = flag.String("etcd-election-prefix", "/arca-fabric/controller", "etcd election key prefix")
		etcdTTL         = flag.Int("etcd-lease-ttl", 5, "etcd session lease TTL in seconds")
		tlsCert         = flag.String("tls-cert", "", "server TLS certificate file (enables HTTPS)")
		tlsKey          = flag.String("tls-key", "", "server TLS private key file")
		tlsClientCA     = flag.String("tls-client-ca", "", "CA bundle; require and verify client certificates (mTLS)")
		tlsCA           = flag.String("tls-ca", "", "CA bundle for verifying the primary controller during --follow")
		tlsClientCert   = flag.String("tls-client-cert", "", "client certificate for --follow")
		tlsClientKey    = flag.String("tls-client-key", "", "client private key for --follow")
		dnsConfig       = flag.String("dns-config", "", "DNS provider configuration JSON file (enables DNS integration)")
		dnsURL          = flag.String("dns-url", "", "arca-dns controller API URL shorthand (empty disables DNS integration unless --dns-config is set)")
		dnsAPIKey       = flag.String("dns-api-key", os.Getenv("ARCA_DNS_API_KEY"), "arca-dns admin API key")
		dnsInterval     = flag.Duration("dns-interval", 2*time.Second, "DNS outbox reconcile interval")
		dnsTTL          = flag.Uint("dns-ttl", 60, "TTL for DNS records created from ports")
		dnsTLSCA        = flag.String("dns-tls-ca", os.Getenv("ARCA_DNS_TLS_CA"), "CA bundle for verifying arca-dns")
		dnsTLSCert      = flag.String("dns-tls-cert", os.Getenv("ARCA_DNS_TLS_CERT"), "client certificate for arca-dns mTLS")
		dnsTLSKey       = flag.String("dns-tls-key", os.Getenv("ARCA_DNS_TLS_KEY"), "client private key for arca-dns mTLS")
		lbURL           = flag.String("lb-url", "", "arca-lb Controller REST API URL (empty disables load-balancer integration)")
		lbInterval      = flag.Duration("lb-interval", 2*time.Second, "load-balancer outbox reconcile interval")
		lbTLSCA         = flag.String("lb-tls-ca", os.Getenv("ARCA_LB_TLS_CA"), "CA bundle for verifying arca-lb")
		lbTLSCert       = flag.String("lb-tls-cert", os.Getenv("ARCA_LB_TLS_CERT"), "client certificate for arca-lb mTLS")
		lbTLSKey        = flag.String("lb-tls-key", os.Getenv("ARCA_LB_TLS_KEY"), "client private key for arca-lb mTLS")
	)
	flag.Parse()

	var store *controller.Store
	var err error
	if *database != "" {
		store, err = controller.OpenPostgresStore(*database)
	} else {
		store, err = controller.OpenStore(*state)
	}
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	if *importState != "" {
		if err := store.ImportFile(*importState); err != nil {
			log.Fatalf("import state %s: %v", *importState, err)
		}
		log.Printf("imported state from %s", *importState)
	}
	if store.RecoveredFromBackup {
		log.Printf("warning: primary state was invalid; recovered from backup")
	}
	auditPath := *audit
	if auditPath == "" && *state != "" {
		auditPath = filepath.Join(filepath.Dir(*state), "audit.log")
	}
	if auditPath == "" && *database != "" {
		auditPath = "/var/lib/arca-fabric/audit.log"
	}
	auditLog, err := controller.OpenAuditLogWithRetention(auditPath, *auditMaxBytes, *auditMaxFiles, *auditRetain)
	if err != nil {
		log.Fatalf("open audit log: %v", err)
	}
	serverTLS, err := tlsutil.ServerConfig(*tlsCert, *tlsKey, *tlsClientCA)
	if err != nil {
		log.Fatalf("tls config: %v", err)
	}
	followerTLS, err := tlsutil.ClientConfig(*tlsCA, *tlsClientCert, *tlsClientKey)
	if err != nil {
		log.Fatalf("follower tls config: %v", err)
	}
	api := controller.NewServer(store, *token)
	api.DisableSharedToken = *disableShared
	api.Audit = auditLog
	var dnsReconciler *controller.DNSReconciler
	if *dnsConfig != "" || *dnsURL != "" {
		var cfg *dnsprovider.ConfigFile
		if *dnsConfig != "" {
			cfg, err = dnsprovider.LoadConfig(*dnsConfig)
			if err != nil {
				log.Fatalf("dns config: %v", err)
			}
		} else {
			cfg = &dnsprovider.ConfigFile{
				DefaultProvider: "arca-dns",
				Providers: []dnsprovider.ProviderConfig{{
					Name: "arca-dns", Type: "arca-dns", URL: *dnsURL, APIKey: *dnsAPIKey,
					TLSCAFile: *dnsTLSCA, TLSCertFile: *dnsTLSCert, TLSKeyFile: *dnsTLSKey,
				}},
			}
		}
		providers, defProvider, err := dnsprovider.BuildProviders(cfg)
		if err != nil {
			log.Fatalf("dns providers: %v", err)
		}
		api.DNSProviders = dnsprovider.CapabilitiesFor(providers)
		api.DNSDefaultProvider = defProvider
		dnsReconciler = controller.NewDNSReconcilerWithProviders(store, providers, defProvider, uint32(*dnsTTL))
		dnsReconciler.Logf = log.Printf
	}
	var lbReconciler *controller.LBReconciler
	if *lbURL != "" {
		lbTLS, err := tlsutil.ClientConfig(*lbTLSCA, *lbTLSCert, *lbTLSKey)
		if err != nil {
			log.Fatalf("lb tls config: %v", err)
		}
		lbHTTP := &http.Client{Timeout: 10 * time.Second}
		if lbTLS != nil {
			lbHTTP.Transport = &http.Transport{TLSClientConfig: lbTLS}
		}
		lbReconciler = controller.NewLBReconciler(store, lbclient.New(*lbURL, lbHTTP))
		lbReconciler.Logf = log.Printf
	}
	if dnsReconciler != nil || lbReconciler != nil {
		api.OnMutation = func() {
			if dnsReconciler != nil {
				dnsReconciler.Trigger()
			}
			if lbReconciler != nil {
				lbReconciler.Trigger()
			}
		}
	}
	startDNS := func(ctx context.Context) {
		if dnsReconciler != nil {
			go dnsReconciler.Run(ctx, *dnsInterval)
		}
		if lbReconciler != nil {
			go lbReconciler.Run(ctx, *lbInterval)
		}
	}
	stateDesc := "state=" + *state
	if *database != "" {
		stateDesc = "database=postgres"
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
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

	if *etcdEndpoints != "" {
		endpoints := ctrlurl.Parse(*etcdEndpoints)
		host, _ := os.Hostname()
		identity := fmt.Sprintf("%s-%d", host, os.Getpid())
		log.Printf("arca-fabric controller consensus mode: etcd=%v prefix=%s identity=%s", endpoints, *etcdPrefix, identity)
		err := controller.Campaign(ctx, controller.ElectionConfig{
			Endpoints: endpoints,
			Prefix:    *etcdPrefix,
			Identity:  identity,
			TTL:       *etcdTTL,
			Logf:      log.Printf,
		}, func(leaderCtx context.Context) error {
			if err := store.Reload(); err != nil {
				return fmt.Errorf("reload state on leadership: %w", err)
			}
			if *fenceCommand != "" {
				if err := runFenceCommand(leaderCtx, *fenceCommand); err != nil {
					return err
				}
			}
			startDNS(leaderCtx)
			return serveAPI(leaderCtx, *listen, api, stateDesc, serverTLS)
		})
		if err != nil && !errors.Is(err, context.Canceled) {
			log.Fatal(err)
		}
		return
	}

	if *follow != "" {
		follower := controller.NewFollower(*follow, *token, store, *followInterval)
		if followerTLS != nil {
			follower.Client = &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{TLSClientConfig: followerTLS}}
		}
		follower.Logf = log.Printf
		log.Printf("arca-fabric controller standby: following %s (%s, failover-timeout=%s)", *follow, stateDesc, *failoverTimeout)
		if err := follower.Wait(ctx, *failoverTimeout); err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			log.Fatalf("standby: %v", err)
		}
		if *fenceCommand != "" {
			if err := runFenceCommand(ctx, *fenceCommand); err != nil {
				log.Fatalf("fence command failed (not promoting): %v", err)
			}
		}
		log.Printf("arca-fabric controller promoted from standby (state revision synced)")
	}
	startDNS(ctx)
	if err := serveAPI(ctx, *listen, api, stateDesc, serverTLS); err != nil {
		log.Fatal(err)
	}
}

func runFenceCommand(ctx context.Context, command string) error {
	log.Printf("running fence command: %s", command)
	out, err := exec.CommandContext(ctx, "sh", "-c", command).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	if text := strings.TrimSpace(string(out)); text != "" {
		log.Printf("fence command output: %s", text)
	}
	log.Printf("fence command succeeded")
	return nil
}

func serveAPI(ctx context.Context, listen string, api *controller.Server, stateDesc string, tlsCfg *tls.Config) error {
	srv := &http.Server{
		Addr:              listen,
		Handler:           api,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		TLSConfig:         tlsCfg,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	scheme := "http"
	if tlsCfg != nil {
		scheme = "https"
	}
	log.Printf("arca-fabric controller listening on %s (%s, %s)", listen, scheme, stateDesc)
	var err error
	if tlsCfg != nil {
		err = srv.ListenAndServeTLS("", "")
	} else {
		err = srv.ListenAndServe()
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
