// Package bootstrap composes the HTTP root and its checkout dependency.
package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"io"

	"example.com/pangolin-basics/checkout/internal/demo"
	"github.com/pangolin-framework/pangolin/kernel/app"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
)

// Run drives the API through the same host as Serve.
func Run(ctx context.Context, out io.Writer) error {
	return serve(ctx, 0, func(ctx context.Context, url string) error {
		return demo.Run(ctx, url, out)
	})
}

func Serve(ctx context.Context, port int, out io.Writer) error {
	return serve(ctx, port, func(ctx context.Context, url string) error {
		if _, err := fmt.Fprintln(out, url); err != nil {
			return err
		}
		<-ctx.Done()
		return nil
	})
}

func serve(parent context.Context, port int, drive func(context.Context, string) error, opts ...app.RunOption) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	root := &HTTPModule{port: port, work: runtime.NewWorkGroup(), cancel: cancel}
	var finished chan error
	opts = append(opts, app.Participants(root.work), app.OnReady(func() {
		root.ready.Store(true)
		finished = make(chan error, 1)
		go func() {
			defer cancel()
			finished <- drive(ctx, root.url)
		}()
	}))
	hostErr := app.Run(ctx, root, opts...)
	if finished == nil {
		return hostErr
	}
	return errors.Join(<-finished, hostErr)
}
