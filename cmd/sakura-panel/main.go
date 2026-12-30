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
	"strings"
	"time"
)

const home = "/var/lib/suixing/sakura"

// Leave the password and TLS keypair to the official launcher. The launcher
// persists additional fields on first boot. Do not marshal over them on upgrade.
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
}

func readConfig(dir *os.Root) (config, error) {
	var c config
	fi, err := dir.Lstat("config.json")
	if err != nil {
		return c, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > 4<<20 {
		return c, errors.New("请检查樱花卷中的 config.json 文件")
	}
	data, err := dir.ReadFile("config.json")
	if err != nil || json.Unmarshal(data, &c) != nil {
		return c, errors.New("无法读取樱花配置，请检查权限或恢复备份")
	}
	if c.Host != "0.0.0.0" || c.Port != 7102 || c.Mode != "strict" {
		return c, errors.New("请保留官方 WebUI 的容器监听地址 0.0.0.0:7102 和 strict 同源检查，在 NAS 修改映射端口")
	}
	return c, nil
}

func initPanel(dir *os.Root) error {
	if _, err := readConfig(dir); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, name := range []string{"config.json.bak", "webui.crt", "webui.key"} {
		if _, err := dir.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			return errors.New("检测到旧樱花数据但缺少 config.json，请先恢复备份")
		}
	}
	f, err := dir.OpenFile("config.json", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.WriteString(f, seed)
	return errors.Join(err, f.Close())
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
	if len(c.Pass) < 8 || strings.ContainsAny(c.Pass, "\n\r\x1b") {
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
		return err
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
	dir, err := os.OpenRoot(home)
	if err != nil {
		return err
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
