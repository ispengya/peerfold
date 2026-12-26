package mount

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"

	"github.com/winfsp/cgofuse/fuse"
)

// CheckDriver loads the same library that Mount will use without creating a
// mount point or registering a mount with the server.
func CheckDriver() error {
	if err := probeDriver(); err != nil {
		return fmt.Errorf("%w. %s", err, driverHint())
	}
	if err := checkPlatformDriver(); err != nil {
		return err
	}
	if runtime.GOOS == "linux" {
		dev, err := os.OpenFile("/dev/fuse", os.O_RDWR, 0)
		if err != nil {
			return fmt.Errorf("%w. Check FUSE device access; containers need /dev/fuse and mount permissions", err)
		}
		dev.Close()
		if _, err := exec.LookPath("fusermount3"); err != nil && os.Geteuid() != 0 {
			return fmt.Errorf("fusermount3 missing from PATH. %s", driverHint())
		}
	}
	return nil
}

// cgofuse v1.6 panics on a missing runtime before OptParse can return an
// error. Keep recovery scoped to the probe and propagate unrelated panics.
func probeDriver() (err error) {
	defer func() {
		switch v := recover(); v {
		case nil:
		case "cgofuse: cannot find FUSE", "cgofuse: cannot find winfsp":
			err = fmt.Errorf("%s", v)
		default:
			panic(v)
		}
	}()
	_, err = fuse.OptParse(nil, "")
	return err
}

func driverHint() string {
	switch runtime.GOOS {
	case "darwin":
		return "请安装最新版 macFUSE（https://macfuse.github.io/）。Peerfold 使用 FSKit 用户态挂载，需要 macOS 15.4+，并在登录项与扩展中启用 macFUSE 文件系统扩展。无需进入恢复模式或降低启动安全策略。"
	case "windows":
		return "请在 https://winfsp.dev/ 安装 WinFsp，或运行 winget install --id WinFsp.WinFsp -e。完成后重新检查挂载。"
	default:
		return "请安装 FUSE 3（Debian/Ubuntu：sudo apt install fuse3，Fedora：sudo dnf install fuse3），完成后重新检查挂载。"
	}
}
