//go:build !darwin && !linux

package bonjournames

import "syscall"

func shareSocket(_, _ string, _ syscall.RawConn) error { return ErrUnsupported }
