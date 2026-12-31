package openvmm

import (
	"io"
	"os"
	"os/exec"
	"syscall"
)

// lifelineScript runs OpenVMM ("$@") and kills it when its stdin, a pipe
// whose only writer is the process that started it, reaches EOF: when that
// process exits for any reason, including SIGKILL. macOS has no Pdeathsig.
// The script exits with OpenVMM's status when OpenVMM exits. Without job
// control, sh gives background jobs /dev/null as stdin, so the watcher reads
// the pipe through fd 3.
const lifelineScript = `exec 3<&0
"$@" </dev/null 3<&- & pid=$!
(read -r _ <&3; kill -9 "$pid" 2>/dev/null) &
exec 3<&-
wait "$pid"`

// setProcAttr has OpenVMM killed if the process that started it exits, so a
// crashed shim does not leave a VM running. It wraps cmd in a shell that
// holds the read end of a lifeline pipe; the returned writer must stay open
// for as long as OpenVMM should run.
func setProcAttr(cmd *exec.Cmd) (io.Closer, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Args = append([]string{"/bin/sh", "-c", lifelineScript, "openvmm"}, cmd.Args...)
	cmd.Path = "/bin/sh"
	cmd.Stdin = r
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return lifeline{r: r, w: w}, nil
}

type lifeline struct{ r, w *os.File }

// Close releases the parent's ends of the pipe; OpenVMM is then killed.
func (l lifeline) Close() error {
	_ = l.r.Close()
	return l.w.Close()
}
