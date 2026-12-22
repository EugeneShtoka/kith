//go:build !windows

package mediaarchive

import (
	"os"
	"syscall"
)

// sharedFile is whether info's file has another name too.
func sharedFile(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Nlink > 1
}
