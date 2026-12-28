//go:build !linux && !darwin && !windows

package client

import (
	"os"

	"github.com/ispengya/peerfold/internal/node"
)

func fillIdentity(n *node.Node, info os.FileInfo) {}
