package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/akam1o/arca-fabric/internal/agent"
	"github.com/akam1o/arca-fabric/internal/tlsutil"
)

func main() {
	var (
		node       = flag.String("node", "", "compute node name (must exist in the controller)")
		controller = flag.String("controller", "http://127.0.0.1:8080", "controller URL or comma-separated list for failover")
		token      = flag.String("token", os.Getenv("FABRIC_TOKEN"), "optional bearer token")
		underlayIf = flag.String("underlay-if", "ens19", "Linux interface used as the VPP VXLAN underlay")
		vppctl     = flag.String("vppctl", "vppctl", "path to vppctl")
		poll       = flag.Duration("poll", 2*time.Second, "reconcile poll interval")
		once       = flag.Bool("once", false, "reconcile once and exit")
		tlsCA      = flag.String("tls-ca", os.Getenv("FABRIC_TLS_CA"), "CA bundle for verifying the controller (enables TLS)")
		tlsCert    = flag.String("tls-cert", os.Getenv("FABRIC_TLS_CERT"), "client certificate for mTLS")
		tlsKey     = flag.String("tls-key", os.Getenv("FABRIC_TLS_KEY"), "client private key for mTLS")
	)
	flag.Parse()
	if *node == "" {
		log.Fatal("--node is required")
	}
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	tlsCfg, err := tlsutil.ClientConfig(*tlsCA, *tlsCert, *tlsKey)
	if err != nil {
		log.Fatalf("tls config: %v", err)
	}

	a := agent.NewAgent(*node, *controller, *token, *underlayIf, *vppctl)
	if tlsCfg != nil {
		a.Client.HTTP = &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: tlsCfg}}
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if *once {
		if err := a.Sync(ctx); err != nil {
			log.Fatalf("sync: %v", err)
		}
		return
	}
	log.Printf("arca-fabric agent node=%s controller=%s underlay=%s poll=%s", *node, *controller, *underlayIf, *poll)
	for {
		if err := a.Sync(ctx); err != nil {
			log.Printf("sync failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(*poll):
		}
	}
}
