//go:build unix

package scaffold

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
)

func readHiddenSecret(ctx context.Context, in io.Reader, promptOut io.Writer) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	f, ok := in.(*os.File)
	if !ok {
		return readSecretLine(in)
	}
	info, err := f.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return readSecretLine(in)
	}
	if promptOut != nil {
		fmt.Fprint(promptOut, "Secret value: ")
	}
	off := exec.Command("stty", "-echo")
	off.Stdin = f
	if err := off.Run(); err != nil {
		return "", err
	}
	defer func() {
		on := exec.Command("stty", "echo")
		on.Stdin = f
		_ = on.Run()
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
