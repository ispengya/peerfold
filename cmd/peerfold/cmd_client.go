package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/ispengya/peerfold/internal/client"
	"github.com/ispengya/peerfold/internal/config"
	"github.com/ispengya/peerfold/internal/logging"
	"github.com/ispengya/peerfold/internal/pathguard"
	"github.com/ispengya/peerfold/internal/service"
)

// cmdClient joins a server and shares local directories.
//
// The configuration is written before the connection is attempted: "peerfold
// client --share ... " is meant to feel like one command that joins, so a
// server that happens to be down must not also discard what the user just
// declared. Re-running the command later reconnects with the same settings.
func cmdClient(args []string, stdout, stderr io.Writer) int {
	return cmdClientOnce(args, stdout, stderr)
}

func cmdClientOnce(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("client", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		server    = fs.String("server", "", "server address to dial (host:port)")
		shares    = shareList{}
		excludes  = pathList{}
		name      = fs.String("name", "", "client name (default: this host's name)")
		aggregate = fs.Bool("aggregate", false, "ask to be the aggregating client")
		cfgPath   = fs.String("config", "", "config file (default: the per-user config path)")
	)
	fs.Var(&shares, "share", "share a directory as NAME=PATH (repeatable)")
	fs.Var(&excludes, "exclude", "do not scan or watch a path inside a share (repeatable)")
	fs.Usage = func() {
		fmt.Fprint(stderr, clientUsage)
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "client: unexpected argument %q\n", fs.Arg(0))
		return 2
	}

	// The config path is keyed by the client name, so several clients on one
	// machine each get their own file. The key is the -name flag when given, else
	// the host name, and it is also the fallback for the client's own name.
	keyName := *name
	if keyName == "" {
		host, err := os.Hostname()
		if err != nil {
			fmt.Fprintf(stderr, "client: determine host name: %v\n", err)
			return 1
		}
		keyName = host
	}

	path := *cfgPath
	if path == "" {
		p, err := config.ClientPath(keyName)
		if err != nil {
			fmt.Fprintf(stderr, "client: locate config: %v\n", err)
			return 1
		}
		path = p
	}

	// Open diagnostics before reading configuration, not after successful parsing.
	// A malformed or inaccessible config must leave evidence as well.
	previousLog := log.Writer()
	if f, err := logging.Open("peerfold-client-" + keyName + "/log.txt"); err == nil {
		log.SetOutput(f)
		defer f.Close()
		defer log.SetOutput(previousLog)
	} else {
		fmt.Fprintf(stderr, "client startup: cannot open component log: %v\n", err)
	}
	started := time.Now()
	logging.Infof("client startup: reading configuration path=%q pid=%d", path, os.Getpid())
	cfg, err := loadOrDefault(path)
	if err != nil {
		logging.Errorf("client startup: configuration read failed: %v", err)
		fmt.Fprintf(stderr, "client: read config %s: %v\n", path, err)
		return 1
	}

	// A flag that was not given must not erase what the config already holds.
	if *server != "" {
		cfg.Server = *server
	}
	if *name != "" {
		cfg.ClientName = *name
	}
	if *aggregate {
		cfg.Aggregate = true
	}
	if cfg.Shares == nil {
		cfg.Shares = map[string]string{}
	}
	if len(shares) > 0 {
		next := maps.Clone(cfg.Shares)
		for _, s := range shares {
			next[s.Name] = s.Path
		}
		cfg = reconcileShares(cfg, next)
	}
	// Exclude paths are stored absolute: the config outlives the directory the
	// command happened to run in, and a relative entry would silently point
	// somewhere else after a restart from another working directory.
	for _, e := range excludes {
		abs, err := filepath.Abs(e)
		if err != nil {
			fmt.Fprintf(stderr, "client: resolve exclude %q: %v\n", e, err)
			return 1
		}
		abs = filepath.Clean(abs)
		if !containsPath(cfg.Exclude, abs) {
			cfg.Exclude = append(cfg.Exclude, abs)
		}
	}

	clientName := cfg.ClientName
	if clientName == "" {
		clientName = keyName
		cfg.ClientName = clientName
	}

	logging.Infof("client startup: configuration loaded shares=%d literal_exclusions=%d pattern_groups=%d elapsed=%s", len(cfg.Shares), len(cfg.Exclude), len(cfg.ExcludePatterns), time.Since(started))

	if cfg.Server == "" {
		logging.Errorf("client startup: missing server address")
		fmt.Fprintln(stderr, "client: no server to dial: pass --server or set one in the config")
		return 2
	}
	if len(cfg.Shares) == 0 {
		logging.Errorf("client startup: no shared directories configured")
		fmt.Fprintln(stderr, "client: no directories to share: pass --share NAME=PATH")
		return 2
	}

	// Resolve the shares before saving anything. A share that does not exist is a
	// mistake in the command that was just typed, and writing it to the config would
	// make it permanent: the merge below is add-only, so every later run would fail
	// on an entry the user cannot see how to remove.
	var sh client.Shares
	logging.Infof("client startup: acquiring filesystem boundary lock")
	err = pathguard.WithLock(func() error {
		logging.Infof("client startup: filesystem boundary lock acquired; validating shared directories")
		if err := pathguard.Shares(cfg.Shares); err != nil {
			return err
		}
		var err error
		sh, err = client.NewSharesWithPatterns(shareArgs(cfg.Shares), cfg.Exclude, cfg.ExcludePatterns)
		if err != nil {
			return err
		}
		logging.Infof("client startup: shared directories validated; saving configuration")
		return config.Save(path, cfg)
	})
	if err != nil {
		logging.Errorf("client startup: validate shared folders: %v", err)
		fmt.Fprintf(stderr, "client: %v\n", err)
		return 1
	}

	dialOpts := client.Options{
		Server:    cfg.Server,
		Name:      clientName,
		Shares:    sh,
		Aggregate: cfg.Aggregate,
		OnBatch: func(sent int) {
			fmt.Fprintf(stdout, "shared %d entries\n", sent)
			if isBackground(stdout) {
				logging.Infof("client startup: published %d entries", sent)
			}
		},
	}
	if hasCredentials(cfg) {
		logging.Infof("client startup: validating saved credentials")
		// The token is bound to the enrolled name. A local name that differs
		// would authenticate as that principal and then index under a name the
		// server never registered, so it is refused here instead of failing
		// halfway through the handshake.
		if cfg.AuthName != "" && clientName != cfg.AuthName {
			logging.Errorf("client startup: configured name does not match enrolled principal")
			fmt.Fprintf(stderr, "client: name %q does not match the enrolled principal %q; use that name or re-enroll this config\n",
				clientName, cfg.AuthName)
			return 1
		}
		tlsCfg, err := credentialsTLS(cfg)
		if err != nil {
			logging.Errorf("client startup: invalid saved credentials: %v", err)
			fmt.Fprintf(stderr, "client: %v\n", err)
			return 1
		}
		dialOpts.TLSConfig = tlsCfg
		dialOpts.Token = cfg.Token
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)
	ctx, cancel, err := service.ShutdownContext(context.Background())
	if err != nil {
		fmt.Fprintln(stderr, "无法准备正常退出通知：", err)
		return 1
	}
	defer cancel()
	logging.Infof("client startup: connecting to server %s", cfg.Server)
	c, err := client.Dial(dialOpts)
	if err != nil {
		logging.Errorf("client startup: connect: %v", err)
		fmt.Fprintf(stderr, "无法连接服务端，共享未启动：%v\n", err)
		return 1
	}
	defer c.Close()
	logging.Infof("client startup: server handshake completed")
	_ = service.WriteConnectionState("client-"+clientName, service.ConnectionState{PID: os.Getpid(), Phase: "connected"})

	// First login with the server's login code answers with this machine's own
	// token. Persist it now, so later starts and reconnects do not need the
	// enrollment secret again.
	if issued := c.IssuedToken(); issued != "" {
		logging.Infof("client startup: saving issued credential (contents omitted)")
		cfg.Token = issued
		cfg.AuthName = clientName
		if err := config.Save(path, cfg); err != nil {
			logging.Errorf("client startup: could not save issued credential: %v", err)
			fmt.Fprintf(stderr, "client: enrolled, but could not save the issued token to %s: %v\n", path, err)
			fmt.Fprintln(stderr, "client: the login code remains in the config; enrollment will be repeated on the next start")
		} else {
			logging.Infof("client startup: issued credential saved")
			fmt.Fprintf(stdout, "enrolled as %s\n", clientName)
		}
	}

	stop := mergeStop(sig, ctx.Done())
	report := indexingReporter(stdout, clientName)
	if report != nil {
		report(client.SyncProgress{Phase: "counting"})
	}
	// The connection and credentials are ready. Indexing stays in this child
	// while the launcher releases the desktop operation lock immediately.
	signalRoleStarted(stdout, "正在建立索引")
	watcher, err := initializeClientSync(c, stop, report)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			logging.Infof("client startup: indexing canceled by stop request")
			return 0
		}
		logging.Errorf("client startup: directory synchronization: %v", err)
		_ = service.WriteConnectionState("client-"+clientName, service.ConnectionState{PID: os.Getpid(), Phase: "failed", Error: err.Error()})
		if isBackground(stdout) {
			_ = service.WriteIndexingState("client-"+clientName, service.IndexingState{PID: os.Getpid(), Phase: "failed", Error: err.Error()})
		}
		fmt.Fprintf(stderr, "client: start directory synchronization: %v\n", err)
		return 1
	}
	defer watcher.Close()
	logging.Infof("client startup: directory synchronization completed; ready elapsed=%s", time.Since(started))
	roleName := "client"
	if c.Aggregate() {
		roleName = "aggregating client"
	}
	fmt.Fprintf(stdout, "joined %s as %s (%s)\n", cfg.Server, c.Name(), roleName)

	// Asking to aggregate and being told no is a ruling, not a failure — v1
	// allows exactly one aggregator and the first one wins. But the line above
	// says "client" either way, so a user who passed --aggregate would be left
	// believing the flag was honored. Say it out loud instead: the flag was
	// seen, and this is why it had no effect.
	if cfg.Aggregate && !c.Aggregate() {
		fmt.Fprintln(stderr, "client: --aggregate was not granted: another client is already aggregating; "+
			"running as a plain supplier")
	}

	// Stay connected: the index belongs to this connection, so exiting would
	// withdraw the tree that was just published. The connection is what keeps
	// the share alive, so the process now waits for an interrupt — or for the
	// connection to end on its own, which is a failure and has to be reported.
	// Waiting only for the interrupt would leave a process that looks healthy
	// while the server has already withdrawn everything it published.
	// SIGTERM is what `peerfold stop client` sends. Without it the stop command
	// waits out its grace and then kills the process, which drops an upload that
	// was still in flight and gives the server no chance to answer the goodbye.
	// Windows has no SIGTERM to deliver; Ctrl-C there takes the same path as
	// SIGINT does here.
	select {
	case <-stop:
		// Stop producing changes before draining: a watcher event emitted while
		// the connection is closing would be written to a socket nobody reads.
		logging.Infof("client shutdown: stop requested pid=%d", os.Getpid())
		if err := c.ShutdownSync(watcher, client.DefaultShutdownGrace); err != nil {
			fmt.Fprintf(stderr, "client: shutdown: %v\n", err)
		}
		fmt.Fprintln(stdout, "disconnected")
		return 0
	case <-c.Done():
		if isBackground(stdout) {
			_ = watcher.Close()
			_ = c.Close()
			_ = service.WriteConnectionState("client-"+clientName, service.ConnectionState{PID: os.Getpid(), Phase: "failed", Error: "服务端连接已断开，共享已停止；请在服务端恢复后重新启动共享"})
		}
		if err := c.Err(); err != nil {
			fmt.Fprintf(stderr, "client: the connection ended: %v\n", err)
		} else {
			fmt.Fprintln(stderr, "client: the connection ended")
		}
		return 1
	}
}

// A stop during initial traversal cancels both disk work and pending network
// I/O, then joins the worker before closing logs or releasing the role lock.
func initializeClientSync(c *client.Client, stop <-chan struct{}, report func(client.SyncProgress)) (io.Closer, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		watcher io.Closer
		err     error
	}
	done := make(chan result, 1)
	go func() { w, err := c.StartSyncContext(ctx, report); done <- result{w, err} }()
	select {
	case ready := <-done:
		return ready.watcher, ready.err
	case <-stop:
		logging.Infof("client shutdown: stop requested during indexing; canceling traversal and network")
		cancel()
		_ = c.Close()
		ready := <-done
		logging.Infof("client shutdown: indexing worker stopped")
		if ready.watcher != nil {
			_ = ready.watcher.Close()
		}
		return nil, context.Canceled
	case <-c.Done():
		cancel()
		_ = c.Close()
		ready := <-done
		if ready.watcher != nil {
			_ = ready.watcher.Close()
		}
		if err := c.Err(); err != nil {
			return nil, err
		}
		return nil, errors.New("建立索引期间服务端连接已断开")
	}
}

// shareArg is one --share NAME=PATH.
type shareArg struct {
	Name string
	Path string
}

// shareList collects repeated --share flags. flag.Value would let a caller pass
// a comma-separated list, but a path may contain a comma, so NAME=PATH is the
// only accepted form.
type shareList []shareArg

func (s *shareList) String() string {
	parts := make([]string, 0, len(*s))
	for _, e := range *s {
		parts = append(parts, e.Name+"="+e.Path)
	}
	return strings.Join(parts, ",")
}

func (s *shareList) Set(v string) error {
	name, path, ok := strings.Cut(v, "=")
	if !ok {
		return fmt.Errorf("want NAME=PATH, got %q", v)
	}
	if name == "" || path == "" {
		return fmt.Errorf("want NAME=PATH with both parts set, got %q", v)
	}
	*s = append(*s, shareArg{Name: name, Path: path})
	return nil
}

// pathList collects repeated --exclude flags. Paths may contain commas and
// spaces, so one flag carries one path rather than a comma-separated list.
type pathList []string

func (p *pathList) String() string { return strings.Join(*p, ",") }

func (p *pathList) Set(v string) error {
	if v == "" {
		return fmt.Errorf("exclude needs a path")
	}
	*p = append(*p, v)
	return nil
}

// containsPath reports whether paths already holds exactly p.
func containsPath(paths []string, p string) bool {
	for _, e := range paths {
		if e == p {
			return true
		}
	}
	return false
}

// shareArgs renders a config's shares as the NAME=PATH form NewShares takes,
// in a stable order so the error a caller sees does not depend on map
// iteration order.
func shareArgs(shares map[string]string) []string {
	names := make([]string, 0, len(shares))
	for name := range shares {
		names = append(names, name)
	}
	sort.Strings(names)

	out := make([]string, 0, len(names))
	for _, name := range names {
		out = append(out, name+"="+shares[name])
	}
	return out
}

// loadOrDefault reads the config, treating a missing file as the defaults
// rather than an error: the first run of a fresh install has no file yet.
func loadOrDefault(path string) (config.Config, error) {
	cfg, err := config.Load(path)
	if err == nil {
		return cfg, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return config.Default(), nil
	}
	return config.Config{}, err
}

const clientUsage = `usage: peerfold client [flags]

Joins a server and shares local directories with it. The flags are merged into
the config file, which is written before the connection is attempted, so a
server that is down does not discard the shares you just declared.

flags:
`
