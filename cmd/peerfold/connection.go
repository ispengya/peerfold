package main

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/ispengya/peerfold/internal/identity"
)

// Connection information wraps the existing login code and destination. The
// login code and enrollment protocol retain their existing formats.
func connectionInfo(address string, code identity.LoginCode) string {
	values := url.Values{"address": {address}, "code": {code.String()}}
	return "peerfold://join?" + values.Encode()
}

func validServerAddress(address string) bool {
	host, port, err := net.SplitHostPort(address)
	number, portErr := strconv.Atoi(port)
	return err == nil && host != "" && !strings.ContainsAny(host, " \t\r\n/?#@") && portErr == nil && number > 0 && number <= 65535
}

func parseConnectionInfo(raw string) (string, identity.LoginCode, error) {
	invalid := errors.New("连接信息格式有误，请复制完整的 peerfold://join?... 单行内容")
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme != "peerfold" || parsed.Host != "join" || parsed.Path != "" || parsed.User != nil || parsed.Fragment != "" {
		return "", identity.LoginCode{}, invalid
	}
	values, err := url.ParseQuery(parsed.RawQuery)
	if err != nil || len(values) != 2 || len(values["address"]) != 1 || len(values["code"]) != 1 {
		return "", identity.LoginCode{}, invalid
	}
	address := values.Get("address")
	if !validServerAddress(address) {
		return "", identity.LoginCode{}, invalid
	}
	code, err := identity.ParseLoginCode(values.Get("code"))
	if err != nil {
		return "", identity.LoginCode{}, invalid
	}
	return address, code, nil
}

func (u console) connection(fallback string) (string, identity.LoginCode, error) {
	for {
		raw, err := u.ask("粘贴完整连接信息，或输入服务端地址后单独填写登录码", fallback)
		if err != nil {
			return "", identity.LoginCode{}, err
		}
		if strings.HasPrefix(raw, "peerfold:") {
			address, code, err := parseConnectionInfo(raw)
			if err != nil {
				fmt.Fprintln(u.out, err)
				continue
			}
			fmt.Fprintln(u.out, "服务端地址：", address)
			return address, code, nil
		}
		if !validServerAddress(raw) {
			fmt.Fprintln(u.out, "请输入完整连接信息，或主机和端口，例如 192.168.1.20:7000。")
			continue
		}
		for {
			value, err := u.ask("粘贴服务端显示的登录码（共享和挂载共用这一次输入）", "")
			if err != nil {
				return "", identity.LoginCode{}, err
			}
			code, err := identity.ParseLoginCode(value)
			if err != nil {
				fmt.Fprintln(u.out, "登录码格式有误，请粘贴完整的 PF1. 开头内容。")
				continue
			}
			return raw, code, nil
		}
	}
}
