//go:build darwin

package oskeyring

import (
	"context"
	"errors"
	"fmt"
	"os/exec"

	"github.com/pangolin-framework/pangolin/kernel/config"
)

const securityBinary = "/usr/bin/security"

type darwinBackend struct {
	runner cmdRunner
}

func defaultBackend() backend {
	return &darwinBackend{runner: osCmdRunner{}}
}

func (b *darwinBackend) get(ctx context.Context, service, account string) (string, error) {
	stdout, _, exitCode, err := b.runner.run(ctx, "", securityBinary, "find-generic-password", "-s", service, "-a", account, "-w")
	if err != nil {
		return "", classifyDarwinExecErr(err)
	}
	if exitCode == 44 {
		return "", config.ErrSecretNotFound
	}
	if exitCode != 0 {
		return "", fmt.Errorf("%w: security exited with code %d", ErrUnavailable, exitCode)
	}
	return stripSingleTrailingNewline(stdout), nil
}

func (b *darwinBackend) set(ctx context.Context, service, account, value string) error {
	script := formatDarwinAddInteractive(service, account, value)
	_, _, exitCode, err := b.runner.run(ctx, script, securityBinary, "-i")
	if err != nil {
		return classifyDarwinExecErr(err)
	}
	if exitCode != 0 {
		return fmt.Errorf("%w: security exited with code %d", ErrUnavailable, exitCode)
	}
	return nil
}

func (b *darwinBackend) del(ctx context.Context, service, account string) (bool, error) {
	_, _, exitCode, err := b.runner.run(ctx, "", securityBinary, "delete-generic-password", "-s", service, "-a", account)
	if err != nil {
		return false, classifyDarwinExecErr(err)
	}
	if exitCode == 44 {
		return false, nil
	}
	if exitCode != 0 {
		return false, fmt.Errorf("%w: security exited with code %d", ErrUnavailable, exitCode)
	}
	return true, nil
}

func (b *darwinBackend) list(ctx context.Context, service string) ([]string, error) {
	stdout, _, exitCode, err := b.runner.run(ctx, "", securityBinary, "dump-keychain")
	if err != nil {
		return nil, classifyDarwinExecErr(err)
	}
	if exitCode != 0 {
		return nil, fmt.Errorf("%w: security exited with code %d", ErrUnavailable, exitCode)
	}
	return parseDarwinDumpKeychain(stdout, service), nil
}

func (b *darwinBackend) clear(ctx context.Context, service string) error {
	accounts, err := b.list(ctx, service)
	if err != nil {
		return err
	}
	for _, account := range accounts {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := b.del(ctx, service, account); err != nil {
			return err
		}
	}
	return nil
}

func classifyDarwinExecErr(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, exec.ErrNotFound) {
		return fmt.Errorf("%w: /usr/bin/security not found", ErrUnavailable)
	}
	return fmt.Errorf("%w: security execution failed: %w", ErrUnavailable, err)
}
