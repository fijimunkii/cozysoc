//go:build !darwin

package main

// bootSession is unavailable here; automatic checks run only on macOS.
func bootSession() (string, bool) { return "", false }
