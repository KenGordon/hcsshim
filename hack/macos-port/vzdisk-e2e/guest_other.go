//go:build !windows && !(linux && virtioguest)

package main

import "errors"

func guest() error {
	return errors.New("guest mode requires a GOOS=linux -tags virtioguest build")
}
