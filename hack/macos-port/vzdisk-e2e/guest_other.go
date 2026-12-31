//go:build !windows && !(linux && vzguest)

package main

import "errors"

func guest() error {
	return errors.New("guest mode requires a GOOS=linux -tags vzguest build")
}
