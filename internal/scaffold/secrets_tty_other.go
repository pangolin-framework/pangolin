//go:build !windows && !unix

package scaffold

import (
	"context"
	"io"
)

func readHiddenSecret(ctx context.Context, in io.Reader, _ io.Writer) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	val, err := readSecretLine(in)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return val, err
}
