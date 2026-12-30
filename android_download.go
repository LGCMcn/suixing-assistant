package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// Only the immutable, pre-signed package in the image is public. A source
// checkout without the bundle has neither a download nor an install link.
type androidDownload struct {
	Size   int64
	SHA256 string
	path   string
	info   os.FileInfo
}

func loadAndroid(path string) (*androidDownload, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() < 4 {
		return nil, errors.New("invalid APK")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	sum := sha256.New()
	n, err := io.Copy(sum, file)
	digest := hex.EncodeToString(sum.Sum(nil))
	expected, readErr := os.ReadFile(path + ".sha256")
	if err != nil || n != info.Size() || readErr != nil || strings.TrimSpace(string(expected)) != digest {
		return nil, errors.New("APK checksum mismatch")
	}
	return &androidDownload{Size: n, SHA256: digest, path: path, info: info}, nil
}

func (pkg *androidDownload) serve(w http.ResponseWriter, r *http.Request) {
	if pkg == nil {
		http.NotFound(w, r)
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "仅支持 GET 和 HEAD", http.StatusMethodNotAllowed)
		return
	}
	file, err := os.Open(pkg.path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !os.SameFile(info, pkg.info) || info.Size() != pkg.Size || !info.ModTime().Equal(pkg.info.ModTime()) {
		http.NotFound(w, r)
		return
	}
	// The API's 25 s deadline is too short for a cellular download.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(15 * time.Minute))
	w.Header().Set("Content-Type", "application/vnd.android.package-archive")
	w.Header().Set("Content-Disposition", "attachment; filename=\"suixing.apk\"")
	w.Header().Set("X-Checksum-SHA256", pkg.SHA256)
	w.Header().Set("ETag", "\""+pkg.SHA256+"\"")
	http.ServeContent(w, r, "suixing.apk", info.ModTime(), file)
}
