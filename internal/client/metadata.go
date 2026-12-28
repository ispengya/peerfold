package client

import (
	"os"

	"github.com/ispengya/peerfold/internal/node"
)

func nodeFromInfo(path string, info os.FileInfo) node.Node {
	n := node.Node{Path: path, Kind: classify(info.Mode(), info.IsDir()), Mode: uint32(info.Mode()), Mtime: info.ModTime().UnixNano(), Nlink: metadataLinks(info)}
	if n.Kind == node.KindFile {
		n.Size = info.Size()
	}
	fillIdentity(&n, info)
	return n
}

func (f *FS) metadata(path string) (node.Node, error) {
	share, rel := shareOf(path), restOf(path)
	var root *os.Root
	var name string
	var err error
	if rel == "" {
		root, err = f.shares.openRoot(share)
		name = "."
	} else {
		root, name, err = f.parentRoot(share, rel)
	}
	if err != nil {
		return node.Node{}, err
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if err != nil {
		return node.Node{}, err
	}
	info, err = enrichLinkInfo(root, name, info)
	if err != nil {
		return node.Node{}, err
	}
	return nodeFromInfo(path, info), nil
}
