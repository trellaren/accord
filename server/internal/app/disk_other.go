//go:build !(linux || darwin || freebsd)

package app

func freeDisk(string) (uint64, bool) { return 0, false }
