package installer

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func digest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (e *Engine) loadManifest() (*Manifest, error) {
	if err := safePath(e.Layout.Home, e.Layout.Manifest); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(e.Layout.Manifest)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err = json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("安装记录损坏：%w", err)
	}
	if m.Schema != Schema || len(m.ID) != 24 || m.GOOS != e.GOOS || m.GOARCH != e.GOARCH {
		return nil, errors.New("安装记录版本或平台不匹配，未执行任何删除")
	}
	if _, err := hex.DecodeString(m.ID); err != nil {
		return nil, errors.New("安装 ID 无效")
	}
	allowed := map[string]bool{e.Layout.Bin: true, e.Layout.Manager: true, e.Layout.Entry: true}
	if len(m.Files) != len(e.Layout.installFiles()) && len(m.Files) != 3 {
		return nil, errors.New("安装文件清单不完整")
	}
	for _, f := range m.Files {
		if !allowed[f.Path] || len(f.Digest) != 64 {
			return nil, fmt.Errorf("非法安装文件清单项：%s", f.Path)
		}
		delete(allowed, f.Path)
		if err = safePath(e.Layout.Home, f.Path); err != nil {
			return nil, err
		}
	}
	for _, path := range e.Layout.installFiles() {
		if allowed[path] {
			return nil, errors.New("安装文件清单不完整")
		}
	}
	if err = e.validatePathEdit(m.Path, m.ID); err != nil {
		return nil, err
	}
	return &m, nil
}

func (e *Engine) checkFiles(m *Manifest) error {
	if m == nil {
		return nil
	}
	for _, f := range m.Files {
		if err := safePath(e.Layout.Home, f.Path); err != nil {
			return err
		}
		d, err := digest(f.Path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if d != f.Digest {
			return fmt.Errorf("文件在安装后被修改，已保留：%s", f.Path)
		}
		if multipleLinks(f.Path) {
			return fmt.Errorf("拒绝修改存在硬链接的安装文件：%s", f.Path)
		}
	}
	return nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(path, append(b, '\n'), 0o600)
}
func writeAtomic(path string, b []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".peerfold-write-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return replaceFile(tmp, path)
}
