// Command sakura-panel initializes the official launcher and provides a local
// Docker exec command. It never serves credentials on the network.
package main

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const home = "/var/lib/suixing/sakura"

// By default the launcher generates its own password and TLS keypair.
// Only an explicit local password change may update an existing file.
const seed = `{
    "webui_host": "0.0.0.0",
    "webui_port": 7102,
    "webui_origin_mode": "strict",
    "update_interval": -1,
    "remote_management": false,
    "log_stdout": false
}
`

type config struct {
	Host string `json:"webui_host"`
	Port int    `json:"webui_port"`
	Mode string `json:"webui_origin_mode"`
	Pass string `json:"webui_pass"`
	raw  []byte
	info os.FileInfo
}

func readConfig(dir *os.Root) (config, error) {
	var c config
	data, info, err := readPanelFile(dir, "config.json", configLimit, false)
	if errors.Is(err, os.ErrNotExist) {
		return c, err
	}
	if err != nil || json.Unmarshal(data, &c) != nil {
		return c, errors.New("无法读取樱花配置，请检查权限或恢复备份")
	}
	if c.Host != "0.0.0.0" || c.Port != 7102 || c.Mode != "strict" {
		return c, errors.New("请保留官方 WebUI 的容器监听地址 0.0.0.0:7102 和 strict 同源检查，在 NAS 修改映射端口")
	}
	c.raw, c.info = data, info
	return c, nil
}

func panelCert(dir *os.Root) ([]byte, error) {
	b, err := dir.ReadFile("webui.crt")
	block, _ := pem.Decode(b)
	if err != nil || block == nil || block.Type != "CERTIFICATE" {
		return nil, errors.New("樱花面板证书尚未就绪，请等待容器启动或检查樱花卷")
	}
	return block.Bytes, nil
}

func show(dir *os.Root, out io.Writer) error {
	c, err := readConfig(dir)
	if err != nil {
		return err
	}
	cert, err := panelCert(dir)
	if err != nil {
		return err
	}
	if len(c.Pass) < 8 || !panelSingleLine(c.Pass) {
		return errors.New("樱花面板密码尚未就绪或格式异常")
	}
	_, err = fmt.Fprintf(out, "樱花 WebUI 证书 SHA-256  %X\n樱花 WebUI 密码  %s\n", sha256.Sum256(cert), c.Pass)
	return err
}

func probe(cert []byte, address string) error {
	// The launcher's self-signed certificate has no IP subjectAltName.
	// Require the exact certificate stored on this private volume instead.
	client := http.Client{
		Timeout:       2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: true,
			VerifyConnection: func(cs tls.ConnectionState) error {
				if len(cs.PeerCertificates) == 0 || !bytes.Equal(cert, cs.PeerCertificates[0].Raw) {
					return errors.New("樱花面板证书与本机记录不符")
				}
				return nil
			},
		}},
	}
	r, err := client.Get(address)
	if err != nil {
		return errors.New("无法连接或验证本机樱花面板，请检查服务和证书")
	}
	defer r.Body.Close()
	body, err := io.ReadAll(io.LimitReader(r.Body, 8192))
	if err != nil || r.StatusCode != http.StatusOK || !bytes.Contains(body, []byte("<title>SakuraFrp Launcher WebUI</title>")) {
		return errors.New("未收到樱花官方 WebUI 首页")
	}
	return nil
}

func run(args []string) error {
	if os.Getenv("SUI_FRP_ENABLED") != "panel" {
		return errors.New("当前容器未启用樱花面板")
	}
	path := os.Getenv("SUI_FRP_HOME")
	if path == "" {
		path = home
	} else if !filepath.IsAbs(path) {
		return errors.New("SUI_FRP_HOME 必须是绝对路径")
	} else if len(args) == 1 && args[0] == "init" {
		if err := os.MkdirAll(path, 0700); err != nil {
			return errors.New("无法创建 SUI_FRP_HOME，请检查目录权限")
		}
	}
	dir, err := os.OpenRoot(path)
	if err != nil {
		return errors.New("无法打开樱花配置目录，请检查 SUI_FRP_HOME 和目录权限")
	}
	defer dir.Close()
	switch {
	case len(args) == 0:
		return show(dir, os.Stdout)
	case len(args) == 1 && args[0] == "init":
		return initPanel(dir)
	case len(args) == 1 && args[0] == "check":
		cert, err := panelCert(dir)
		if err != nil {
			return err
		}
		return probe(cert, "https://127.0.0.1:7102/")
	default:
		return errors.New("用法  sakura-panel [init|check]")
	}
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
