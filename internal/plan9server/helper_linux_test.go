package plan9server

import (
	"os"
	"testing"
)

// The server runs helpers by re-executing /proc/self/exe, which is the test
// binary here.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == HelperCommand {
		os.Exit(HelperMain(os.Args[2:]))
	}
	os.Exit(m.Run())
}

func requireServerPrivileges(t *testing.T) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("requires root (mount namespaces)")
	}
}
