// Command kith-proxy runs internal/proxy as a user service; where the device file names
// no bridge, or another kith-proxy holds the lock, it exits at once.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/EugeneShtoka/kith/internal/buildinfo"
	"github.com/EugeneShtoka/kith/internal/logging"
	"github.com/EugeneShtoka/kith/internal/proxy"
)

func main() { os.Exit(start()) }

// start runs kith-proxy and returns its exit status, so deferred cleanup runs first.
func start() int {
	showVersion := flag.Bool("version", false, "print version information and exit")
	configPath := flag.String("config", "", "path to config file (default: XDG config dir)")
	flag.Parse()

	if *showVersion {
		fmt.Println(buildinfo.String("kith-proxy"))
		return 0
	}
	log := logging.New(os.Stderr, logging.Options{})
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := proxy.Run(ctx, log, *configPath, proxy.Keyring); err != nil {
		log.Error("kith-proxy stopped", "err", err)
		return 1
	}
	return 0
}
