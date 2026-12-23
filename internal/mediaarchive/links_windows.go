//go:build windows

package mediaarchive

import "os"

// sharedFile is whether info's file has another name too.
// shortcut: Windows' FileInfo carries no link count, so a shared copy sealed away or
// folded is still taken off used until the next start counts again; ask GetFileInformationByHandle
// if Windows bridges archive media.
func sharedFile(os.FileInfo) bool { return false }
