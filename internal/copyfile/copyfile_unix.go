//go:build !windows

package copyfile

import (
	"context"
	"io"
	"os"
)

// CopyFile copies srcFile to destFile, failing if destFile exists unless
// overwrite is set.
func CopyFile(_ context.Context, srcFile, destFile string, overwrite bool) (err error) {
	in, err := os.Open(srcFile)
	if err != nil {
		return err
	}
	defer in.Close()
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if !overwrite {
		flags |= os.O_EXCL
	}
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(destFile, flags, fi.Mode().Perm())
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
	}()
	_, err = io.Copy(out, in)
	return err
}
