package openvmm

import (
	"io"
	"os/exec"
	"syscall"
)

// setProcAttr has OpenVMM killed if the process that started it exits, so a
// crashed shim does not leave a VM running.
func setProcAttr(cmd *exec.Cmd) (io.Closer, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL, Setpgid: true}
	return nil, nil
}
