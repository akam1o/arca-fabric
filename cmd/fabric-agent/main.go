package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/akam1o/arca-fabric/internal/agent"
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
	)
	flag.Parse()
	if *node == "" {
		log.Fatal("--node is required")
	}
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	a := agent.NewAgent(*node, *controller, *token, *underlayIf, *vppctl)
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
