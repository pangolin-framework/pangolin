// Run from examples/basics with go run ./checkout or go run ./checkout -serve.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"

	"example.com/pangolin-basics/checkout/bootstrap"
)

func main() {
	serve := flag.Bool("serve", false, "keep the local checkout API running")
	port := flag.Int("port", 18089, "loopback port for -serve (0 selects a free port)")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var err error
	if *serve {
		err = bootstrap.Serve(ctx, *port, os.Stdout)
	} else {
		err = bootstrap.Run(ctx, os.Stdout)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
