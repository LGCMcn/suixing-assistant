package main

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Never include a secret file path or its contents in startup errors.
func adminSetting(key string) (string, error) {
	value, direct := os.LookupEnv(key)
	path, file := os.LookupEnv(key + "_FILE")
	if direct && file {
		return "", errors.New(key + " 与 " + key + "_FILE 只能设置一项")
	}
	if file {
		const limit = 4096
		badFile := errors.New(key + "_FILE 必须指向可读的普通文件，请使用绝对路径，最大 4 KiB")
		if !filepath.IsAbs(path) {
			return "", badFile
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
			return "", badFile
		}
		f, err := os.Open(path)
		if err != nil {
			return "", badFile
		}
		defer f.Close()
		opened, err := f.Stat()
		if err != nil || !os.SameFile(info, opened) {
			return "", badFile
		}
		data, err := io.ReadAll(io.LimitReader(f, limit+1))
		defer clear(data)
		if err != nil || len(data) > limit {
			return "", badFile
		}
		// Remove one line ending only. Spaces can be part of the password.
		value = string(data)
		if line, ok := strings.CutSuffix(value, "\n"); ok {
			value = strings.TrimSuffix(line, "\r")
		}
		key += "_FILE"
	}
	if strings.TrimSpace(value) == "" || !utf8.ValidString(value) || strings.ContainsAny(value, "\x00\r\n") {
		return "", errors.New(key + " 必须是非空的单行 UTF-8 文本")
	}
	return value, nil
}

// The HTTP validators signal a client error with deny. Convert just those
// errors for openApp, without including either credential in the diagnostic.
func (a *app) bootstrapPassword(password string) (salt, hash []byte, err error) {
	defer func() {
		if v := recover(); v != nil {
			p, ok := v.(problem)
			if !ok {
				panic(v)
			}
			err = errors.New("SUI_ADMIN_PASSWORD " + p.msg)
		}
	}()
	validPassword(password)
	salt = newSalt()
	return salt, a.passwordHash(password, salt), nil
}

func (a *app) bootstrapAdmin() error {
	const userKey, passwordKey = "SUI_ADMIN_USER", "SUI_ADMIN_PASSWORD"
	provided := func(key string) bool {
		_, direct := os.LookupEnv(key)
		_, file := os.LookupEnv(key + "_FILE")
		return direct || file
	}
	// Unset keeps interactive setup available. Explicitly empty is an error.
	userSet, passSet := provided(userKey), provided(passwordKey)
	if !userSet && !passSet {
		return nil
	}

	// This SQLite driver uses BEGIN IMMEDIATE for LevelSerializable. Take the
	// write lock before testing emptiness, even across concurrent processes.
	tx, err := a.db.BeginTx(context.Background(), &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return errors.New("无法开始管理员初始化事务，请检查数据库")
	}
	defer tx.Rollback()
	var occupied bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM users)").Scan(&occupied); err != nil {
		return errors.New("无法检查已有账号，请检查数据库")
	}
	if occupied {
		return nil
	}
	if !userSet || !passSet {
		return errors.New("首次初始化必须同时提供 SUI_ADMIN_USER 和 SUI_ADMIN_PASSWORD（均可用对应的 _FILE）")
	}
	name, err := adminSetting(userKey)
	if err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if !uname.MatchString(name) {
		return errors.New("SUI_ADMIN_USER 用户名限 2–40 个汉字、字母、数字、点、横线或下划线")
	}
	password, err := adminSetting(passwordKey)
	if err != nil {
		return err
	}
	salt, hash, err := a.bootstrapPassword(password)
	if err != nil {
		return err
	}
	res, err := tx.Exec("INSERT INTO users(name,admin,salt,pwhash) VALUES(?,1,?,?)", name, salt, hash)
	if err != nil {
		return errors.New("无法写入初始管理员，请检查数据库")
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.New("未能创建初始管理员，请检查数据库")
	}
	if err := tx.Commit(); err != nil {
		return errors.New("无法提交管理员初始化事务，请检查数据库")
	}
	if err := os.Remove(a.setupFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.New("管理员已创建，但无法删除初始化码，请检查密钥目录权限")
	}
	return nil
}
