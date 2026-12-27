package service

import (
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

func TestStartupProgressExtendsReadinessDeadline(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	go func() {
		for i := 0; i < 6; i++ {
			time.Sleep(40 * time.Millisecond)
			if _, err := fmt.Fprintln(w, "progress"); err != nil {
				return
			}
		}
		fmt.Fprintln(w, "ready")
	}()
	count := 0
	if err := waitRoleReady(r, 160*time.Millisecond, 3*time.Second, func() { count++ }); err != nil {
		t.Fatal(err)
	}
	if count != 6 {
		t.Fatalf("progress count = %d", count)
	}
}

func TestStartupStillRejectsStalledAndFailedChildren(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"ready\n", ""},
		{"progress\npermission denied\n", "permission denied"},
		{"progress\n", "启动完成前退出"},
	} {
		err := waitRoleReady(strings.NewReader(tc.input), time.Second, 3*time.Second, nil)
		if tc.want == "" {
			if err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("got %v, want %s", err, tc.want)
		}
	}
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	if err := waitRoleReady(r, 50*time.Millisecond, time.Second, nil); err == nil || !strings.Contains(err.Error(), "没有启动进度") {
		t.Fatalf("stalled child: %v", err)
	}
}

func TestStartupProgressCannotExceedMaximum(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	go func() {
		for {
			if _, err := fmt.Fprintln(w, "progress"); err != nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	if err := waitRoleReady(r, time.Second, 100*time.Millisecond, nil); err == nil || !strings.Contains(err.Error(), "最长启动时间") {
		t.Fatalf("unbounded startup: %v", err)
	}
}
