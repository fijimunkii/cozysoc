//go:build !unix

package main

import (
	"context"
	"errors"
	"io"
)

func (e serviceEnv) eraseData(context.Context, string, eraseOptions, io.Writer) error {
	return errors.New("deleting controller data is implemented only on macOS")
}
