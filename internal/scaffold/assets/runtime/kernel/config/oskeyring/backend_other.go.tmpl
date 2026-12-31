//go:build !windows && !darwin && !linux

package oskeyring

import (
	"context"
	"fmt"
)

type unavailableBackend struct{}

func defaultBackend() backend { return unavailableBackend{} }

func (unavailableBackend) get(context.Context, string, string) (string, error) {
	return "", fmt.Errorf("%w: OS keyring is not supported on this platform", ErrUnavailable)
}

func (unavailableBackend) set(context.Context, string, string, string) error {
	return fmt.Errorf("%w: OS keyring is not supported on this platform", ErrUnavailable)
}

func (unavailableBackend) del(context.Context, string, string) (bool, error) {
	return false, fmt.Errorf("%w: OS keyring is not supported on this platform", ErrUnavailable)
}

func (unavailableBackend) list(context.Context, string) ([]string, error) {
	return nil, fmt.Errorf("%w: OS keyring is not supported on this platform", ErrUnavailable)
}

func (unavailableBackend) clear(context.Context, string) error {
	return fmt.Errorf("%w: OS keyring is not supported on this platform", ErrUnavailable)
}
