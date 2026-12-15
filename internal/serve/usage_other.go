//go:build !unix

package serve

import "io/fs"

// allocated returns the bytes a file takes on disk: here, its size.
func allocated(fi fs.FileInfo) int64 { return fi.Size() }

// openNonblock: no FIFO to refuse here.
const openNonblock = 0
