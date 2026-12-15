//go:build unix

package serve

import (
	"io/fs"
	"syscall"
)

// allocated returns the bytes a file takes on disk: its blocks, so a
// sparse file counts for what it holds.
func allocated(fi fs.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int64(st.Blocks) * 512
	}
	return fi.Size()
}
