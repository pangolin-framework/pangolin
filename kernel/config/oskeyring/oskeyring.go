// Package oskeyring provides a pure-Go, zero-dependency SecretStore backed by
// the native operating system credential manager (Windows Credential Manager,
// macOS Keychain via /usr/bin/security -i, or Linux Secret Service via
// secret-tool). Unsupported platforms and headless environments without an
// active keyring daemon fail closed with ErrUnavailable.
package oskeyring

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/pangolin-framework/pangolin/kernel/config"
)

// WindowsMaxSecretBytes is the maximum credential blob size accepted by Windows
// Credential Manager (CRED_MAX_CREDENTIAL_BLOB_SIZE = 2560 bytes).
const WindowsMaxSecretBytes = 2560

// Sentinel errors returned by Store. Error messages never include secret values.
var (
	ErrUnavailable    = errors.New("CONFIG_OSKEYRING_UNAVAILABLE")
	ErrSecretTooLarge = errors.New("CONFIG_OSKEYRING_SECRET_TOO_LARGE")
	ErrInvalidInput   = errors.New("CONFIG_OSKEYRING_INVALID_INPUT")
)

// Options configures an OS keyring Store.
type Options struct {
	// Service is required and namespaces all credentials managed by this Store.
	Service string
}

type backend interface {
	get(ctx context.Context, service, account string) (string, error)
	set(ctx context.Context, service, account, value string) error
	del(ctx context.Context, service, account string) (bool, error)
	list(ctx context.Context, service string) ([]string, error)
	clear(ctx context.Context, service string) error
}

// Store implements config.SecretStore, config.MutableSecretStore, and
// config.ListableSecretStore over the platform credential manager.
type Store struct {
	service string
	backend backend
}

// New constructs a Store scoped to opts.Service.
func New(opts Options) (*Store, error) {
	return newWithBackend(opts.Service, defaultBackend())
}

func newWithBackend(service string, b backend) (*Store, error) {
	if err := validateKey("service", service); err != nil {
		return nil, err
	}
	if b == nil {
		return nil, fmt.Errorf("%w: nil keyring backend", ErrUnavailable)
	}
	return &Store{service: service, backend: b}, nil
}

// Get retrieves the secret stored for ref, returning config.ErrSecretNotFound
// when no matching credential exists.
func (s *Store) Get(ctx context.Context, ref string) (string, error) {
	if err := checkContext(ctx); err != nil {
		return "", err
	}
	if err := validateKey("account", ref); err != nil {
		return "", err
	}
	return s.backend.get(ctx, s.service, ref)
}

// Set stores or replaces value for ref without logging or returning value.
func (s *Store) Set(ctx context.Context, ref, value string) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	if err := validateKey("account", ref); err != nil {
		return err
	}
	return s.backend.set(ctx, s.service, ref, value)
}

// Delete removes ref and reports whether a matching entry existed.
func (s *Store) Delete(ctx context.Context, ref string) (bool, error) {
	if err := checkContext(ctx); err != nil {
		return false, err
	}
	if err := validateKey("account", ref); err != nil {
		return false, err
	}
	return s.backend.del(ctx, s.service, ref)
}

// List returns sorted account names belonging to this Store's service without
// emitting secret values.
func (s *Store) List(ctx context.Context) ([]string, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	return s.backend.list(ctx, s.service)
}

// Clear removes every account belonging to this Store's service.
func (s *Store) Clear(ctx context.Context) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	return s.backend.clear(ctx, s.service)
}

func validateKey(label, s string) error {
	if s == "" || strings.TrimSpace(s) == "" {
		return fmt.Errorf("%w: empty %s", ErrInvalidInput, label)
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return fmt.Errorf("%w: control character in %s", ErrInvalidInput, label)
		}
	}
	return nil
}

func checkContext(ctx context.Context) error {
	if isNilContext(ctx) {
		return fmt.Errorf("%w: nil context", ErrInvalidInput)
	}
	return ctx.Err()
}

func isNilContext(ctx context.Context) bool {
	if ctx == nil {
		return true
	}
	rv := reflect.ValueOf(ctx)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}

var (
	_ config.SecretStore         = (*Store)(nil)
	_ config.MutableSecretStore  = (*Store)(nil)
	_ config.ListableSecretStore = (*Store)(nil)
)
