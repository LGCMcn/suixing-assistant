package main

import (
	"os"
	"syscall"
)

// Windows FileInfo omits the link count. Query the already open handle.
func singleLink(file *os.File, _ os.FileInfo) bool {
	var info syscall.ByHandleFileInformation
	err := syscall.GetFileInformationByHandle(syscall.Handle(file.Fd()), &info)
	return err == nil && info.NumberOfLinks == 1
}
