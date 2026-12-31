//go:build windows

package scaffold

import (
	"context"
	"fmt"
	"io"
	"os"
	"syscall"
	"unsafe"
)

const winEnableEchoInput uint32 = 0x0004

var (
	winKernel32        = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode = winKernel32.NewProc("GetConsoleMode")
	procSetConsoleMode = winKernel32.NewProc("SetConsoleMode")
)

func readHiddenSecret(ctx context.Context, in io.Reader, promptOut io.Writer) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	f, ok := in.(*os.File)
	if !ok {
		return readSecretLine(in)
	}
	handle := f.Fd()
	var mode uint32
	ret, _, _ := procGetConsoleMode.Call(handle, uintptr(unsafe.Pointer(&mode)))
	if ret == 0 {
		return readSecretLine(in)
	}
	if promptOut != nil {
		fmt.Fprint(promptOut, "Secret value: ")
	}
	noEcho := mode &^ winEnableEchoInput
	_, _, _ = procSetConsoleMode.Call(handle, uintptr(noEcho))
	defer func() {
		_, _, _ = procSetConsoleMode.Call(handle, uintptr(mode))
		if promptOut != nil {
			fmt.Fprintln(promptOut)
		}
	}()
	val, err := readSecretLine(in)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return val, err
}
