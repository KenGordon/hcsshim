//go:build !linux && !darwin

package openvmm

import (
	"io"
	"os/exec"
)

func setProcAttr(*exec.Cmd) (io.Closer, error) { return nil, nil }
