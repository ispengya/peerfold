module github.com/ispengya/peerfold

go 1.27.0

require (
	github.com/fsnotify/fsnotify v1.10.1
	github.com/go-git/go-billy/v5 v5.9.2
	github.com/willscott/go-nfs v0.1.1
	github.com/winfsp/cgofuse v1.6.0
	golang.org/x/sys v0.46.0
)

require (
	github.com/google/uuid v1.6.0 // indirect
	github.com/hashicorp/golang-lru/v2 v2.0.7 // indirect
	github.com/rasky/go-xdr v0.0.0-20170124162913-1a41d1a06c93 // indirect
	github.com/willscott/go-nfs-client v0.0.0-20261119163802-435f28074572 // indirect
)

// Keep the existing Windows and Linux driver versions pinned.
replace github.com/winfsp/cgofuse => github.com/rui-augusta/cgofuse v1.6.1-0.20260917203757-52c299a632f0

replace github.com/willscott/go-nfs => github.com/ispengya/go-nfs v0.1.2-peerfold.1
