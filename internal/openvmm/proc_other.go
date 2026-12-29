//go:build !linux

package openvmm

import "os/exec"

func setProcAttr(*exec.Cmd) {}
