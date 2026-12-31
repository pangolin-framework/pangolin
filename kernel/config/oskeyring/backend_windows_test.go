//go:build windows

package oskeyring

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"github.com/pangolin-framework/pangolin/kernel/config"
)

type fakeWinCredOps struct {
	store map[string][]byte
	err   error
}

func (f *fakeWinCredOps) read(target string) ([]byte, error) {
	if f.err != nil {
		return nil, f.err
	}
	b, ok := f.store[target]
	if !ok {
		return nil, config.ErrSecretNotFound
	}
	out := make([]byte, len(b))
	copy(out, b)
	return out, nil
}

func (f *fakeWinCredOps) write(target, _ string, blob []byte) error {
	if f.err != nil {
		return f.err
	}
	if f.store == nil {
		f.store = map[string][]byte{}
	}
	out := make([]byte, len(blob))
	copy(out, blob)
	f.store[target] = out
	return nil
}

func (f *fakeWinCredOps) delete(target string) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	_, ok := f.store[target]
	delete(f.store, target)
	return ok, nil
}

func (f *fakeWinCredOps) enumerate(filter string) ([]string, error) {
	if f.err != nil {
		return nil, f.err
	}
	prefix := strings.TrimSuffix(filter, "*")
	var out []string
	for k := range f.store {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	return out, nil
}

func TestWindowsBackend(t *testing.T) {
	ctx := context.Background()
	ops := &fakeWinCredOps{}
	b := &windowsBackend{ops: ops}

	if err := b.set(ctx, "svc", "db:pass", "win-secret"); err != nil {
		t.Fatalf("set: %v", err)
	}
	if err := b.set(ctx, "svc", "api.key", "k1"); err != nil {
		t.Fatalf("set: %v", err)
	}
	if err := b.set(ctx, "other", "foreign", "no"); err != nil {
		t.Fatalf("set other: %v", err)
	}
	if v, err := b.get(ctx, "svc", "db:pass"); err != nil || v != "win-secret" {
		t.Fatalf("get = %q err=%v", v, err)
	}
	list, err := b.list(ctx, "svc")
	if err != nil || !reflect.DeepEqual(list, []string{"api.key", "db:pass"}) {
		t.Fatalf("list = %v err=%v", list, err)
	}
	if del, err := b.del(ctx, "svc", "db:pass"); err != nil || !del {
		t.Fatalf("del = %v err=%v", del, err)
	}
	if del, err := b.del(ctx, "svc", "db:pass"); err != nil || del {
		t.Fatalf("del missing = %v err=%v", del, err)
	}
	if err := b.clear(ctx, "svc"); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if list, err := b.list(ctx, "svc"); err != nil || len(list) != 0 {
		t.Fatalf("list after clear = %v err=%v", list, err)
	}

	// Oversized secret rejected with ErrSecretTooLarge and never echoes value.
	huge := strings.Repeat("A", WindowsMaxSecretBytes+1)
	if err := b.set(ctx, "svc", "big", huge); !errors.Is(err, ErrSecretTooLarge) || strings.Contains(err.Error(), "AAAA") {
		t.Fatalf("expected ErrSecretTooLarge without leaking value, got %v", err)
	}

	// Default constructor smoke check.
	if defaultBackend() == nil {
		t.Fatal("defaultBackend returned nil")
	}

	// Canceled context and backend error paths.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := b.get(canceled, "svc", "a"); !errors.Is(err, context.Canceled) {
		t.Fatalf("get canceled = %v", err)
	}
	if err := b.set(canceled, "svc", "a", "v"); !errors.Is(err, context.Canceled) {
		t.Fatalf("set canceled = %v", err)
	}
	if _, err := b.del(canceled, "svc", "a"); !errors.Is(err, context.Canceled) {
		t.Fatalf("del canceled = %v", err)
	}
	if _, err := b.list(canceled, "svc"); !errors.Is(err, context.Canceled) {
		t.Fatalf("list canceled = %v", err)
	}

	// Pure in-memory windowsUTF16PtrToString check.
	if got := windowsUTF16PtrToString(nil); got != "" {
		t.Fatalf("windowsUTF16PtrToString(nil) = %q", got)
	}
	p, err := syscall.UTF16PtrFromString("pangolin-utf16")
	if err != nil {
		t.Fatal(err)
	}
	if got := windowsUTF16PtrToString(p); got != "pangolin-utf16" {
		t.Fatalf("windowsUTF16PtrToString = %q", got)
	}

	// RealWinCredOps exercised deterministically through winProcCaller seam (no host keyring mutation).
	var freed int
	var storedTarget *uint16
	var storedBlob []byte
	var storedCred winCredential
	fakeAPI := &stubWinProcCaller{
		readFn: func(_ *uint16, _, _ uint32, out **winCredential) (bool, error) {
			if storedTarget == nil {
				return false, winErrNotFound
			}
			storedCred.CredentialBlobSize = uint32(len(storedBlob))
			if len(storedBlob) > 0 {
				storedCred.CredentialBlob = &storedBlob[0]
			} else {
				storedCred.CredentialBlob = nil
			}
			*out = &storedCred
			return true, nil
		},
		writeFn: func(cred *winCredential, _ uint32) (bool, error) {
			storedTarget = cred.TargetName
			storedCred = *cred
			if cred.CredentialBlobSize > 0 && cred.CredentialBlob != nil {
				storedBlob = append([]byte(nil), unsafe.Slice(cred.CredentialBlob, cred.CredentialBlobSize)...)
			} else {
				storedBlob = nil
			}
			return true, nil
		},
		deleteFn: func(_ *uint16, _, _ uint32) (bool, error) {
			if storedTarget == nil {
				return false, winErrNotFound
			}
			storedTarget = nil
			storedBlob = nil
			return true, nil
		},
		enumFn: func(_ *uint16, _ uint32, count *uint32, out ***winCredential) (bool, error) {
			if storedTarget == nil {
				return false, winErrNotFound
			}
			items := []*winCredential{nil, {Type: winCredTypeGeneric, TargetName: storedTarget}}
			*count = uint32(len(items))
			*out = &items[0]
			return true, nil
		},
		freeFn: func(uintptr) { freed++ },
	}
	opsWithFake := realWinCredOps{api: fakeAPI}
	if _, err := opsWithFake.read("pangolin:svc:acct"); !errors.Is(err, config.ErrSecretNotFound) {
		t.Fatalf("read absent = %v", err)
	}
	if err := opsWithFake.write("pangolin:svc:acct", "acct", []byte("win-blob")); err != nil {
		t.Fatalf("write = %v", err)
	}
	if gotBlob, err := opsWithFake.read("pangolin:svc:acct"); err != nil || string(gotBlob) != "win-blob" {
		t.Fatalf("read = %q err=%v", string(gotBlob), err)
	}
	if targets, err := opsWithFake.enumerate("pangolin:svc:*"); err != nil || len(targets) != 1 || targets[0] != "pangolin:svc:acct" {
		t.Fatalf("enumerate = %v err=%v", targets, err)
	}
	if del, err := opsWithFake.delete("pangolin:svc:acct"); err != nil || !del {
		t.Fatalf("delete = %v err=%v", del, err)
	}
	if del, err := opsWithFake.delete("pangolin:svc:acct"); err != nil || del {
		t.Fatalf("delete missing = %v err=%v", del, err)
	}
	if items, err := opsWithFake.enumerate("pangolin:svc:*"); err != nil || len(items) != 0 {
		t.Fatalf("enumerate after delete = %v err=%v", items, err)
	}
	if freed != 2 {
		t.Fatalf("expected 2 CredFree calls, got %d", freed)
	}

	// Non-NotFound Win32 errors map to ErrUnavailable.
	errAPI := &stubWinProcCaller{
		readFn:   func(*uint16, uint32, uint32, **winCredential) (bool, error) { return false, syscall.Errno(5) },
		writeFn:  func(*winCredential, uint32) (bool, error) { return false, syscall.Errno(5) },
		deleteFn: func(*uint16, uint32, uint32) (bool, error) { return false, syscall.Errno(5) },
		enumFn:   func(*uint16, uint32, *uint32, ***winCredential) (bool, error) { return false, syscall.Errno(5) },
	}
	opsErr := realWinCredOps{api: errAPI}
	if _, err := opsErr.read("t"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("read err = %v", err)
	}
	if err := opsErr.write("t", "u", nil); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("write err = %v", err)
	}
	if _, err := opsErr.delete("t"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("delete err = %v", err)
	}
	if _, err := opsErr.enumerate("t*"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("enumerate err = %v", err)
	}
	// Empty blob read & windowsBackend error branches.
	if err := opsWithFake.write("pangolin:svc:empty", "empty", nil); err != nil {
		t.Fatalf("write empty = %v", err)
	}
	if gotBlob, err := opsWithFake.read("pangolin:svc:empty"); err != nil || len(gotBlob) != 0 {
		t.Fatalf("read empty = %q err=%v", string(gotBlob), err)
	}
	if _, err := b.get(ctx, "svc", "absent"); !errors.Is(err, config.ErrSecretNotFound) {
		t.Fatalf("b.get absent = %v", err)
	}
	errBackend := &windowsBackend{ops: &fakeWinCredOps{err: ErrUnavailable}}
	if _, err := errBackend.list(ctx, "svc"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("errBackend.list = %v", err)
	}
	if err := errBackend.clear(ctx, "svc"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("errBackend.clear = %v", err)
	}
	if (realWinCredOps{}).caller() == nil {
		t.Fatal("default caller returned nil")
	}
}

type stubWinProcCaller struct {
	readFn   func(*uint16, uint32, uint32, **winCredential) (bool, error)
	writeFn  func(*winCredential, uint32) (bool, error)
	deleteFn func(*uint16, uint32, uint32) (bool, error)
	enumFn   func(*uint16, uint32, *uint32, ***winCredential) (bool, error)
	freeFn   func(uintptr)
}

func (s *stubWinProcCaller) read(t *uint16, ct, f uint32, out **winCredential) (bool, error) {
	return s.readFn(t, ct, f, out)
}
func (s *stubWinProcCaller) write(c *winCredential, f uint32) (bool, error) {
	return s.writeFn(c, f)
}
func (s *stubWinProcCaller) delete(t *uint16, ct, f uint32) (bool, error) {
	return s.deleteFn(t, ct, f)
}
func (s *stubWinProcCaller) enumerate(flt *uint16, f uint32, cnt *uint32, out ***winCredential) (bool, error) {
	return s.enumFn(flt, f, cnt, out)
}
func (s *stubWinProcCaller) free(ptr uintptr) {
	if s.freeFn != nil {
		s.freeFn(ptr)
	}
}
