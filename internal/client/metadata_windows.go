package client

import (
	"os"

	"github.com/ispengya/peerfold/internal/node"
)

// Windows supplies file identity and change time, and has no Unix uid/gid.
func fillIdentity(n *node.Node, info os.FileInfo) {
	n.NoUnixOwner = true
	if st, ok := info.(linkedFileInfo); ok {
		n.Ino, n.Dev, n.Ctime = st.ino, st.dev, st.ctime
	}
}
