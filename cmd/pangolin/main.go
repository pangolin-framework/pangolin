package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/pangolin-framework/pangolin/internal/scaffold"
	"github.com/pangolin-framework/pangolin/tools/archguard"
	"github.com/pangolin-framework/pangolin/tools/vogen"
)

func runMiddlewareCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("middleware-check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", ".", "repository or package root directory")
	exports := fs.String("exports", "", "optional precomputed Go export file index")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return 2
	}
	report, err := archguard.CheckMiddlewareOrder(archguard.MiddlewareOrderConfig{
		RootDir: *dir,
		Exports: *exports,
	})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	for _, w := range report.Warnings {
		fmt.Fprintln(stdout, w.String())
	}
	for _, u := range report.Unanalyzed {
		fmt.Fprintf(stderr, "unanalyzed %s (%s): %s\n", u.Package, u.Dir, u.Reason)
	}
	// Advisory ordering warnings intentionally exit 0.
	return 0
}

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
	if len(os.Args) > 1 && os.Args[1] == "middleware-check" {
		os.Exit(runMiddlewareCheck(os.Args[2:], os.Stdout, os.Stderr))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	dir, err := os.Getwd()
	if err != nil {
		os.Exit(1)
	}
	os.Exit((scaffold.CLI{Dir: dir, Out: os.Stdout, Err: os.Stderr}).Run(ctx, os.Args[1:]))
}
