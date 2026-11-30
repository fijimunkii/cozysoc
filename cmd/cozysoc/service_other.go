//go:build !darwin

package main

func newServiceEnv() (serviceEnv, error) {
	return serviceEnv{}, errServiceUnsupported
}
