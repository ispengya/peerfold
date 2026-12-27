package main

import (
	"fmt"
	"os"
	"time"

	"github.com/ispengya/peerfold/internal/service"
)

func desktopPrepareUpdate(confirm bool) error {
	if !confirm {
		return fmt.Errorf("请先确认保存文件并停止全部功能后安装更新")
	}
	roles, err := savedRoles()
	if err != nil {
		return err
	}
	for _, kind := range []string{"mount", "client", "server"} {
		for _, r := range roles {
			if r.kind != kind {
				continue
			}
			pid, alive, err := readPID(r.id())
			if err != nil {
				return err
			}
			if alive {
				if err := service.VerifyProcessExecutable(pid); err != nil {
					return err
				}
				if err := service.RequestStop(pid, 15*time.Second); err != nil {
					return fmt.Errorf("%s 停止失败：%w", r.label(), err)
				}
			}
			if err := clearPID(r.id()); err != nil && !os.IsNotExist(err) {
				return err
			}
			if err := setPaused(r, true); err != nil {
				return err
			}
		}
	}
	return service.WaitForExecutableIdle(5 * time.Second)
}
