package main

import (
	"context"
	"flag"
	"fmt"
	"github.com/pangolin-framework/pangolin/tools/vogen"
	"os"
	"os/signal"

	"github.com/pangolin-framework/pangolin/internal/scaffold"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "vo" {
		fs := flag.NewFlagSet("vo", flag.ExitOnError)
		dir := fs.String("dir", ".", "package directory")
		max := fs.Int("versions", 1, "highest wire version")
		check := fs.Bool("check", false, "reject missing or stale code")
		fs.Parse(os.Args[2:])
		if fs.NArg() != 0 {
			fs.Usage()
			os.Exit(2)
		}
		if e := vogen.Generate(*dir, *max, *check); e != nil {
			fmt.Fprintln(os.Stderr, e)
			os.Exit(1)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	dir, err := os.Getwd()
	if err != nil {
		os.Exit(1)
	}
	os.Exit((scaffold.CLI{Dir: dir, Out: os.Stdout, Err: os.Stderr}).Run(ctx, os.Args[1:]))
}
