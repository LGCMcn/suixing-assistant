package main

import (
	"crypto/rand"
	"errors"
	"io"
	"os"
	"runtime"
)

func privateMode(mode os.FileMode) bool {
	if runtime.GOOS == "windows" {
		// Windows exposes the read-only bit, not the file's access control list.
		return mode.Perm() == 0666
	}
	return mode == 0600
}

func readPanelFile(dir *os.Root, name string, limit int64, private bool) ([]byte, os.FileInfo, error) {
	info, err := dir.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	invalid := errors.New("樱花配置文件类型、大小或权限异常")
	if !info.Mode().IsRegular() || info.Size() > limit || private && !privateMode(info.Mode()) {
		return nil, nil, invalid
	}
	f, err := dir.Open(name)
	if err != nil {
		return nil, nil, invalid
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || private && !privateMode(opened.Mode()) {
		return nil, nil, invalid
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, nil, invalid
	}
	return data, opened, nil
}

func unchanged(dir *os.Root, name string, original os.FileInfo) bool {
	info, err := dir.Lstat(name)
	return err == nil && os.SameFile(info, original) && info.Mode() == original.Mode() &&
		info.Size() == original.Size() && info.ModTime().Equal(original.ModTime())
}

func savePanelConfig(dir *os.Root, data []byte, original os.FileInfo) error {
	// New installs use exclusive creation. On password changes, replace the
	// file only after a complete private copy has been synced and closed.
	const target = "config.json"
	name := target
	if original != nil {
		name = ".config-" + rand.Text() + ".tmp"
	}
	f, err := dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errors.New("无法创建樱花配置，请检查目录权限或是否同时启动了其他进程")
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		_ = dir.Remove(name)
		return errors.New("无法写入樱花配置，请检查目录权限和可用空间")
	}
	if original != nil {
		if !unchanged(dir, target, original) || dir.Rename(name, target) != nil {
			_ = dir.Remove(name)
			return errors.New("无法替换樱花配置，请检查文件是否已变更或目录权限")
		}
	}
	return nil
}
