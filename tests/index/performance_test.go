package index_test

import (
	"fmt"
	"testing"

	"github.com/ispengya/peerfold/internal/index"
	"github.com/ispengya/peerfold/internal/node"
)

func BenchmarkIndexDelete512(b *testing.B) {
	for _, count := range []int{10000, 100000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			nodes := make([]node.Node, count+1)
			nodes[0] = node.Node{Path: "S", Kind: node.KindDir}
			for i := 0; i < count; i++ {
				nodes[i+1] = node.Node{Path: fmt.Sprintf("S/f%06d", i), Kind: node.KindFile}
			}
			deleted := make([]node.Node, 512)
			for i := range deleted {
				deleted[i] = node.Node{Path: nodes[i+1].Path, Kind: node.KindDeleted}
			}
			var ix index.Index
			ix.Apply("owner", nodes)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				ix.Apply("owner", deleted)
				b.StopTimer()
				ix.Apply("owner", nodes[1:513])
				b.StartTimer()
			}
		})
	}
}
