package openvmm

import (
	"os/exec"
	"syscall"
)

// setProcAttr has OpenVMM killed if the process that started it exits, so a
// crashed shim does not leave a VM running.
func setProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL, Setpgid: true}
}
