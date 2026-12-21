// Command labherd queries the Controller and checks personal execution targets.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/forlwow/labherd/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "labherd:", err)
		if errors.Is(err, cli.ErrUnverified) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}
