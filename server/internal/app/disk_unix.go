//go:build linux || darwin || freebsd

package app

import "golang.org/x/sys/unix"

func freeDisk(path string) (uint64, bool) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, false
	}
	return uint64(st.Bavail) * uint64(st.Bsize), true
}
