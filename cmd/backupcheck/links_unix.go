//go:build unix

package main

import (
	"os"
	"syscall"
)

// A hard link can alias the live database without sharing its journal names.
func singleLink(_ *os.File, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1
}
