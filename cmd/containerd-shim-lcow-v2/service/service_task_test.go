//go:build (windows && lcow) || linux || darwin

package service

import (
	"errors"
	"fmt"
	"testing"

	"github.com/containerd/errdefs"
)

// A Create that fails on an unimplemented feature must not reach containerd
// as Unimplemented, which it treats as a missing task API version.
func TestCreateError_NotImplemented(t *testing.T) {
	err := createError(fmt.Errorf("plan9 share: %w", errdefs.ErrNotImplemented))
	if errdefs.IsNotImplemented(err) || !errdefs.IsFailedPrecondition(err) {
		t.Errorf("createError = %v, want a failed precondition", err)
	}
	if other := errors.New("other"); createError(other) != other {
		t.Error("createError changed an unrelated error")
	}
}
