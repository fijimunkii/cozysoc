//go:build !unix

package main

import "errors"

var errEraseUnsupported = errors.New("deleting controller data is implemented only on macOS")

func (e serviceEnv) checkErasable(string, string) error { return errEraseUnsupported }

func (e serviceEnv) eraseControllerData(string, string) ([]string, error) {
	return nil, errEraseUnsupported
}
