//go:build !unix

package main

import "os"

func lockLogShared(*os.File) {}
