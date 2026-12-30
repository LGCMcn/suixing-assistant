package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	nextPassword  = "webui-password.next"
	passwordLimit = 512
	tokenLimit    = 4096
	configLimit   = 4 << 20
)

// Only init on a fresh volume reads these settings. Never return the path,
// the file contents or an OS error containing the path to the command line.
func panelSetting(key string) (string, error) {
	value, direct := os.LookupEnv(key)
	path, file := os.LookupEnv(key + "_FILE")
	if !direct && !file {
		return "", nil
	}
	if direct && file {
		return "", errors.New(key + " 与 " + key + "_FILE 只能设置一项")
	}
	if file {
		badFile := errors.New(key + "_FILE 必须指向可读的普通文件，请使用绝对路径，最大 4 KiB")
		if !filepath.IsAbs(path) {
			return "", badFile
		}
		parent, err := os.OpenRoot(filepath.Dir(path))
		if err != nil {
			return "", badFile
		}
		defer parent.Close()
		data, _, err := readPanelFile(parent, filepath.Base(path), tokenLimit, false)
		defer clear(data)
		if err != nil {
			return "", badFile
		}
		value = string(data)
		if line, ok := strings.CutSuffix(value, "\n"); ok {
			value = strings.TrimSuffix(line, "\r")
		}
		key += "_FILE"
	}
	if len(value) > tokenLimit || strings.TrimSpace(value) == "" || !panelSingleLine(value) {
		return "", errors.New(key + " 必须是非空的单行 UTF-8 文本，不含控制字符，最大 4 KiB")
	}
	return value, nil
}

func panelSingleLine(value string) bool {
	return utf8.ValidString(value) && strings.IndexFunc(value, unicode.IsControl) < 0 &&
		!strings.ContainsAny(value, "\u2028\u2029")
}

func initPanel(dir *os.Root) error {
	current, err := readConfig(dir)
	if errors.Is(err, os.ErrNotExist) {
		for _, name := range []string{"config.json.bak", "webui.crt", "webui.key"} {
			if _, err := dir.Lstat(name); !errors.Is(err, os.ErrNotExist) {
				return errors.New("检测到旧樱花数据但缺少 config.json，请先恢复备份")
			}
		}
		current.raw = []byte(seed)
	} else if err != nil {
		return err
	}

	// A pending change is the only exception to first-run-only credentials.
	// Do not strip even one newline from this private handoff file.
	pending, info, err := readPanelFile(dir, nextPassword, passwordLimit, true)
	defer clear(pending)
	var password, token string
	source := nextPassword
	switch {
	case err == nil:
		password = string(pending)
	case !errors.Is(err, os.ErrNotExist):
		return errors.New(nextPassword + " 必须是权限 0600 的可读普通文件，最大 512 字节")
	case current.info != nil:
		return nil
	default:
		source = "SUI_FRP_WEBUI_PASSWORD"
		password, err = panelSetting(source)
		if err != nil {
			return err
		}
	}
	if info != nil || password != "" {
		if len(password) > passwordLimit || !panelSingleLine(password) || utf8.RuneCountInString(strings.TrimSpace(password)) < 8 {
			return errors.New(source + " 必须为单行 UTF-8，去除首尾空白后至少 8 个字符，原文最多 512 字节，不能包含控制字符或换行")
		}
	}
	if current.info == nil {
		token, err = panelSetting("SUI_FRP_TOKEN")
		if err != nil {
			return err
		}
		if strings.IndexFunc(token, unicode.IsSpace) >= 0 {
			return errors.New("SUI_FRP_TOKEN 不能含有空白字符")
		}
	}

	if current.info == nil || current.Pass != password {
		data, err := panelConfig(current.raw, password, token)
		if err != nil {
			return err
		}
		if err := savePanelConfig(dir, data, current.info); err != nil {
			return err
		}
	}
	if info != nil {
		if !unchanged(dir, nextPassword, info) || dir.Remove(nextPassword) != nil {
			return errors.New("樱花密码已写入，未能清除原 webui-password.next，请检查文件是否已替换或目录权限")
		}
	}
	return nil
}

// RawMessage keeps launcher-specific fields, including large numeric IDs.
func panelConfig(raw []byte, password, token string) ([]byte, error) {
	if password == "" && token == "" {
		return raw, nil
	}
	var cfg map[string]json.RawMessage
	if json.Unmarshal(raw, &cfg) != nil || cfg == nil {
		return nil, errors.New("无法解析樱花配置")
	}
	if password != "" {
		cfg["webui_pass"], _ = json.Marshal(password)
	}
	if token != "" {
		cfg["token"], _ = json.Marshal(token)
	}
	data, err := json.MarshalIndent(cfg, "", "    ")
	if err != nil || len(data) > configLimit {
		return nil, errors.New("樱花配置无法保存或超过 4 MiB")
	}
	return data, nil
}
