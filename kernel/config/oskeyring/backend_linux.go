//go:build linux

package oskeyring

import (
	"context"
	"errors"
	"fmt"

	"github.com/pangolin-framework/pangolin/kernel/config"
)

const secretToolBinary = "secret-tool"

type linuxBackend struct {
	runner cmdRunner
}

func defaultBackend() backend {
	return &linuxBackend{runner: osCmdRunner{}}
}

func (b *linuxBackend) get(ctx context.Context, service, account string) (string, error) {
	stdout, stderr, exitCode, err := b.runner.run(ctx, "", secretToolBinary, "lookup", "service", service, "account", account)
	if err != nil || exitCode != 0 {
		return "", classifySecretToolErr(exitCode, stderr, err)
	}
	return stripSingleTrailingNewline(stdout), nil
}

func (b *linuxBackend) set(ctx context.Context, service, account, value string) error {
	label := fmt.Sprintf("pangolin:%s:%s", service, account)
	_, stderr, exitCode, err := b.runner.run(ctx, value, secretToolBinary, "store", "--label", label, "service", service, "account", account)
	if err != nil || exitCode != 0 {
		return classifySecretToolErr(exitCode, stderr, err)
	}
	return nil
}

func (b *linuxBackend) del(ctx context.Context, service, account string) (bool, error) {
	_, err := b.get(ctx, service, account)
	if errors.Is(err, config.ErrSecretNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, stderr, exitCode, runErr := b.runner.run(ctx, "", secretToolBinary, "clear", "service", service, "account", account)
	if runErr != nil || exitCode != 0 {
		return false, classifySecretToolErr(exitCode, stderr, runErr)
	}
	return true, nil
}

func (b *linuxBackend) list(ctx context.Context, service string) ([]string, error) {
	stdout, stderr, exitCode, err := b.runner.run(ctx, "", secretToolBinary, "search", "--all", "service", service)
	raw := []byte(stdout)
	defer clear(raw)
	if err != nil || exitCode != 0 {
		classified := classifySecretToolErr(exitCode, stderr, err)
		if errors.Is(classified, config.ErrSecretNotFound) {
			return nil, nil
		}
		return nil, classified
	}
	return parseSecretToolSearchAccounts(string(raw), service), nil
}

func (b *linuxBackend) clear(ctx context.Context, service string) error {
	accounts, err := b.list(ctx, service)
	if err != nil {
		return err
	}
	for _, account := range accounts {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, stderr, exitCode, runErr := b.runner.run(ctx, "", secretToolBinary, "clear", "service", service, "account", account)
		if runErr != nil || exitCode != 0 {
			return classifySecretToolErr(exitCode, stderr, runErr)
		}
	}
	return nil
}
