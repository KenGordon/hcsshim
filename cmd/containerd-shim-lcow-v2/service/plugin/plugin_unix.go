//go:build linux || darwin

package plugin

// initPlatform does nothing: logging is set up by main.
func initPlatform() {}
