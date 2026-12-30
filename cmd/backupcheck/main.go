// Command backupcheck verifies an explicitly supplied, stopped R01 snapshot.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	usage  = "用法：backupcheck --offline --data-dir <离线数据副本目录> --key-dir <独立密钥副本目录>"
	passed = "校验通过。SQLite 完整，必需表齐全，主密钥与配置匹配。"
)

// Only these fixed messages reach the terminal. Paths, flag values and SQLite
// diagnostics can all contain private information.
var (
	errOffline  = errors.New("无法确认是独立离线副本。请停服并重新复制到两个新目录。")
	errData     = errors.New("数据库文件缺失、不可读或不是独立的普通文件。")
	errKey      = errors.New("主密钥文件缺失、不可读、有链接或格式错误。")
	errDatabase = errors.New("数据库格式、长度或完整性校验失败。")
	errSchema   = errors.New("必需表或字段缺失，或版本不兼容。")
	errProof    = errors.New("配置校验失败。请核对原主密钥和备份批次。")
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("backupcheck", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	offline := fs.Bool("offline", false, "")
	data := fs.String("data-dir", "", "")
	keys := fs.String("key-dir", "", "")
	err := fs.Parse(args)
	if errors.Is(err, flag.ErrHelp) && len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Fprintln(out, usage)
		return 0
	}
	if err != nil || fs.NArg() != 0 || !*offline || strings.TrimSpace(*data) == "" || strings.TrimSpace(*keys) == "" {
		fmt.Fprintln(diag, usage)
		return 2
	}
	if err := check(*data, *keys); err != nil {
		fmt.Fprintln(diag, err)
		return 1
	}
	fmt.Fprintln(out, passed)
	return 0
}

func samePath(a, b string) bool {
	return a == b || runtime.GOOS == "windows" && strings.EqualFold(a, b)
}

// Use service paths only as a deny list. Never open a default or env-supplied path.
func offlineDir(dir string) (string, bool) {
	path, err := filepath.Abs(dir)
	if err != nil || strings.HasPrefix(filepath.ToSlash(path), "//") {
		return "", false
	}
	live := []string{os.Getenv("DATA_DIR"), os.Getenv("KEY_DIR"), "/var/lib/suixing/data", "/var/lib/suixing/private"}
	if home, err := os.UserConfigDir(); err == nil {
		for _, name := range []string{"data", "private"} {
			live = append(live, filepath.Join(home, "SuiXingAssistant", name))
		}
	}
	for _, p := range live {
		if p == "" {
			continue
		}
		if abs, err := filepath.Abs(p); err == nil && samePath(abs, path) {
			return "", false
		}
	}
	resolved, err := filepath.EvalSymlinks(path)
	return path, err == nil && samePath(path, resolved)
}

func noJournals(path string) bool {
	for _, ext := range []string{"-wal", "-shm", "-journal"} {
		// Even an empty file or a dangling symlink is cause to stop.
		if _, err := os.Lstat(path + ext); !os.IsNotExist(err) {
			return false
		}
	}
	return true
}

func unchanged(before, after os.FileInfo) bool {
	return os.SameFile(before, after) && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
}

func stillPresent(file *os.File, info os.FileInfo) bool {
	current, err := os.Lstat(file.Name())
	return err == nil && unchanged(info, current) && singleLink(file, current)
}

func openCopy(path string) (*os.File, os.FileInfo, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, false
	}
	opened, err := f.Stat()
	if err != nil || !unchanged(info, opened) || !singleLink(f, opened) {
		f.Close()
		return nil, nil, false
	}
	return f, opened, true
}

func check(dataDir, keyDir string) error {
	data, ok := offlineDir(dataDir)
	keys, keyOK := offlineDir(keyDir)
	if !ok || !keyOK || samePath(data, keys) {
		return errOffline
	}
	path := filepath.Join(data, "assistant.sqlite")
	if !noJournals(path) {
		return errOffline
	}
	db, dbInfo, ok := openCopy(path)
	if !ok {
		return errData
	}
	defer db.Close()
	key, keyInfo, ok := openCopy(filepath.Join(keys, "master.key"))
	if !ok {
		return errKey
	}
	defer key.Close()

	var raw [32]byte
	defer clear(raw[:])
	if keyInfo.Size() != int64(len(raw)) {
		return errKey
	}
	if _, err := io.ReadFull(key, raw[:]); err != nil {
		return errKey
	}
	if err := verifySQLite(db, dbInfo.Size(), raw[:]); err != nil {
		return err
	}

	// Check for replacement, concurrent changes and newly created journals.
	if !stillPresent(db, dbInfo) || !stillPresent(key, keyInfo) || !noJournals(path) {
		return errOffline
	}
	return nil
}
