package client_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/server"
)

func BenchmarkUpload5000(b *testing.B) {
	root := b.TempDir()
	for i := 0; i < 5000; i++ {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("file-%06d.txt", i)), []byte("x"), 0600); err != nil {
			b.Fatal(err)
		}
	}
	sh, err := client.NewShares([]string{"S=" + root}, nil)
	if err != nil {
		b.Fatal(err)
	}
	for _, batch := range []int{50, 500} {
		b.Run(fmt.Sprint(batch), func(b *testing.B) {
			s := server.New("127.0.0.1:0")
			if s.Addr() == nil {
				b.Fatal(s.Err())
			}
			go s.Serve()
			defer s.Close()
			c, err := client.Dial(client.Options{Server: s.Addr().String(), Name: "owner", Shares: sh, Batch: batch})
			if err != nil {
				b.Fatal(err)
			}
			defer c.Close()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := c.UploadTree(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
