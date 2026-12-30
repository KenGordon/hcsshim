//go:build windows && (lcow || wcow)

package process

// ignoreTerminalStderr: containerd on Windows passes no stderr for a process
// with a terminal, so one is an error.
const ignoreTerminalStderr = false
