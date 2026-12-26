module github.com/ispengya/peerfold

go 1.27.0

require (
	github.com/fsnotify/fsnotify v1.10.1
	github.com/winfsp/cgofuse v1.6.0
	golang.org/x/sys v0.13.0
)

// Pinned upstream PR #108 adds the macOS renamex callback used by FSKit.
// https://github.com/winfsp/cgofuse/pull/108
replace github.com/winfsp/cgofuse => github.com/rui-augusta/cgofuse v1.6.1-0.20260917203757-52c299a632f0
