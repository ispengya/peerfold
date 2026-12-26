package main

import (
	"bufio"
	"fmt"
	"io"
	"strconv"

	"github.com/ispengya/peerfold/internal/installer"
)

func menu(r *bufio.Reader, out io.Writer) (string, bool) {
	fmt.Fprintln(out, "Peerfold 维护\n\n1. 清理日志\n2. 重置设置（下次需要重新连接）\n3. 卸载程序（默认保留设置）\n4. 检查运行环境\n0. 退出")
	for {
		fmt.Fprint(out, "请选择 [0]：")
		switch answer(r) {
		case "1":
			return "clean", true
		case "2":
			return "reset", true
		case "3":
			return "uninstall", true
		case "4":
			return "doctor", true
		case "0", "":
			return "", false
		default:
			fmt.Fprintln(out, "请输入 0–4。")
		}
	}
}
func selectComponent(r *bufio.Reader, out io.Writer, components []installer.Component) (string, bool) {
	fmt.Fprintln(out, "请选择需要重置的角色：")
	for i, c := range components {
		fmt.Fprintf(out, "%d. %s\n", i+1, c.Name)
	}
	fmt.Fprintf(out, "%d. 全部\n0. 取消\n", len(components)+1)
	for {
		s := answer(r)
		if s == "" || s == "0" {
			return "", false
		}
		n, err := strconv.Atoi(s)
		if err == nil && n > 0 && n <= len(components)+1 {
			if n == len(components)+1 {
				return "all", true
			}
			return components[n-1].Name, true
		}
		fmt.Fprintln(out, "请输入列表中的编号。")
	}
}
