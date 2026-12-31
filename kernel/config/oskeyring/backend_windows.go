//go:build windows

package oskeyring

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sort"
	"syscall"
	"unsafe"

	"github.com/pangolin-framework/pangolin/kernel/config"
)

const (
	winCredTypeGeneric         uint32        = 1
	winCredPersistLocalMachine uint32        = 2
	winErrNotFound             syscall.Errno = 1168
)

var (
	advapi32        = syscall.NewLazyDLL("advapi32.dll")
	procCredReadW   = advapi32.NewProc("CredReadW")
	procCredWriteW  = advapi32.NewProc("CredWriteW")
	procCredDeleteW = advapi32.NewProc("CredDeleteW")
	procCredEnumW   = advapi32.NewProc("CredEnumerateW")
	procCredFree    = advapi32.NewProc("CredFree")
)

type winFileTime struct {
	lowDateTime  uint32
	highDateTime uint32
}

type winCredential struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        winFileTime
	CredentialBlobSize uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         uintptr
	TargetAlias        *uint16
	UserName           *uint16
}

type winCredOps interface {
	read(target string) ([]byte, error)
	write(target, userName string, blob []byte) error
	delete(target string) (bool, error)
	enumerate(filter string) ([]string, error)
}

type winProcCaller interface {
	read(target *uint16, credType, flags uint32, out **winCredential) (bool, error)
	write(cred *winCredential, flags uint32) (bool, error)
	delete(target *uint16, credType, flags uint32) (bool, error)
	enumerate(filter *uint16, flags uint32, count *uint32, out ***winCredential) (bool, error)
	free(ptr uintptr)
}

type advapi32Caller struct{}

func (advapi32Caller) read(target *uint16, credType, flags uint32, out **winCredential) (bool, error) {
	ret, _, err := procCredReadW.Call(uintptr(unsafe.Pointer(target)), uintptr(credType), uintptr(flags), uintptr(unsafe.Pointer(out)))
	runtime.KeepAlive(target)
	return ret != 0, err
}

func (advapi32Caller) write(cred *winCredential, flags uint32) (bool, error) {
	ret, _, err := procCredWriteW.Call(uintptr(unsafe.Pointer(cred)), uintptr(flags))
	runtime.KeepAlive(cred)
	return ret != 0, err
}

func (advapi32Caller) delete(target *uint16, credType, flags uint32) (bool, error) {
	ret, _, err := procCredDeleteW.Call(uintptr(unsafe.Pointer(target)), uintptr(credType), uintptr(flags))
	runtime.KeepAlive(target)
	return ret != 0, err
}

func (advapi32Caller) enumerate(filter *uint16, flags uint32, count *uint32, out ***winCredential) (bool, error) {
	ret, _, err := procCredEnumW.Call(uintptr(unsafe.Pointer(filter)), uintptr(flags), uintptr(unsafe.Pointer(count)), uintptr(unsafe.Pointer(out)))
	runtime.KeepAlive(filter)
	return ret != 0, err
}

func (advapi32Caller) free(ptr uintptr) {
	_, _, _ = procCredFree.Call(ptr)
}

type realWinCredOps struct {
	api winProcCaller
}

func (o realWinCredOps) caller() winProcCaller {
	if o.api != nil {
		return o.api
	}
	return advapi32Caller{}
}

func (o realWinCredOps) read(target string) ([]byte, error) {
	targetPtr, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid target name", ErrInvalidInput)
	}
	api := o.caller()
	var cred *winCredential
	ok, callErr := api.read(targetPtr, winCredTypeGeneric, 0, &cred)
	runtime.KeepAlive(targetPtr)
	if !ok {
		if errors.Is(callErr, winErrNotFound) {
			return nil, config.ErrSecretNotFound
		}
		return nil, fmt.Errorf("%w: CredReadW failed: %w", ErrUnavailable, callErr)
	}
	defer api.free(uintptr(unsafe.Pointer(cred)))
	if cred.CredentialBlobSize == 0 || cred.CredentialBlob == nil {
		return nil, nil
	}
	src := unsafe.Slice(cred.CredentialBlob, cred.CredentialBlobSize)
	out := make([]byte, len(src))
	copy(out, src)
	return out, nil
}

func (o realWinCredOps) write(target, userName string, blob []byte) error {
	targetPtr, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return fmt.Errorf("%w: invalid target name", ErrInvalidInput)
	}
	userPtr, err := syscall.UTF16PtrFromString(userName)
	if err != nil {
		return fmt.Errorf("%w: invalid account name", ErrInvalidInput)
	}
	cred := winCredential{
		Type:       winCredTypeGeneric,
		TargetName: targetPtr,
		Persist:    winCredPersistLocalMachine,
		UserName:   userPtr,
	}
	if len(blob) > 0 {
		cred.CredentialBlobSize = uint32(len(blob))
		cred.CredentialBlob = &blob[0]
	}
	ok, callErr := o.caller().write(&cred, 0)
	runtime.KeepAlive(targetPtr)
	runtime.KeepAlive(userPtr)
	runtime.KeepAlive(blob)
	runtime.KeepAlive(&cred)
	if !ok {
		return fmt.Errorf("%w: CredWriteW failed: %w", ErrUnavailable, callErr)
	}
	return nil
}

func (o realWinCredOps) delete(target string) (bool, error) {
	targetPtr, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return false, fmt.Errorf("%w: invalid target name", ErrInvalidInput)
	}
	ok, callErr := o.caller().delete(targetPtr, winCredTypeGeneric, 0)
	runtime.KeepAlive(targetPtr)
	if !ok {
		if errors.Is(callErr, winErrNotFound) {
			return false, nil
		}
		return false, fmt.Errorf("%w: CredDeleteW failed: %w", ErrUnavailable, callErr)
	}
	return true, nil
}

func (o realWinCredOps) enumerate(filter string) ([]string, error) {
	filterPtr, err := syscall.UTF16PtrFromString(filter)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid filter", ErrInvalidInput)
	}
	api := o.caller()
	var count uint32
	var list **winCredential
	ok, callErr := api.enumerate(filterPtr, 0, &count, &list)
	runtime.KeepAlive(filterPtr)
	if !ok {
		if errors.Is(callErr, winErrNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: CredEnumerateW failed: %w", ErrUnavailable, callErr)
	}
	defer api.free(uintptr(unsafe.Pointer(list)))
	items := unsafe.Slice(list, count)
	names := make([]string, 0, len(items))
	for _, item := range items {
		if item == nil || item.Type != winCredTypeGeneric || item.TargetName == nil {
			continue
		}
		names = append(names, windowsUTF16PtrToString(item.TargetName))
	}
	return names, nil
}

func windowsUTF16PtrToString(p *uint16) string {
	if p == nil {
		return ""
	}
	var n int
	for ptr := p; *ptr != 0; ptr = (*uint16)(unsafe.Add(unsafe.Pointer(ptr), unsafe.Sizeof(*ptr))) {
		n++
	}
	return syscall.UTF16ToString(unsafe.Slice(p, n))
}

type windowsBackend struct {
	ops winCredOps
}

func defaultBackend() backend {
	return &windowsBackend{ops: realWinCredOps{}}
}

func (b *windowsBackend) get(ctx context.Context, service, account string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	blob, err := b.ops.read(winTargetName(service, account))
	if err != nil {
		return "", err
	}
	val := string(blob)
	clear(blob)
	return val, nil
}

func (b *windowsBackend) set(ctx context.Context, service, account, value string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(value) > WindowsMaxSecretBytes {
		return fmt.Errorf("%w: secret exceeds Windows Credential Manager limit of %d bytes", ErrSecretTooLarge, WindowsMaxSecretBytes)
	}
	blob := []byte(value)
	defer clear(blob)
	return b.ops.write(winTargetName(service, account), account, blob)
}

func (b *windowsBackend) del(ctx context.Context, service, account string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return b.ops.delete(winTargetName(service, account))
}

func (b *windowsBackend) list(ctx context.Context, service string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	targets, err := b.ops.enumerate(winTargetPrefix(service) + "*")
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(targets))
	for _, target := range targets {
		if account, ok := parseWinTargetAccount(service, target); ok && account != "" {
			seen[account] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for account := range seen {
		out = append(out, account)
	}
	sort.Strings(out)
	return out, nil
}

func (b *windowsBackend) clear(ctx context.Context, service string) error {
	accounts, err := b.list(ctx, service)
	if err != nil {
		return err
	}
	for _, account := range accounts {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := b.ops.delete(winTargetName(service, account)); err != nil {
			return err
		}
	}
	return nil
}
