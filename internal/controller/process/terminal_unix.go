//go:build linux || darwin

package process

// ignoreTerminalStderr: containerd on Unix hosts passes a stderr FIFO even
// for a process with a terminal, and does not read it; the terminal's output
// goes to stdout. The shim ignores it, as runc's shim does.
const ignoreTerminalStderr = true
