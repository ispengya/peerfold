package client

import (
	"os"
	"syscall"

	"github.com/ispengya/peerfold/internal/node"
)

func fillIdentity(n *node.Node, info os.FileInfo) {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		n.Ino, n.Dev = uint64(st.Ino), uint64(st.Dev)
		n.Uid, n.Gid = st.Uid, st.Gid
		n.Ctime = st.Ctimespec.Sec*1e9 + st.Ctimespec.Nsec
	}
}
