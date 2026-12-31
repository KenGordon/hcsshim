//go:build !linux && !darwin

package main

import (
	"errors"
	"time"
)

func managerMain(vmOptions, string, string, []uint32, uint32, string, time.Duration, time.Duration) error {
	return errors.New("-vmmanager needs a Linux or macOS host")
}
