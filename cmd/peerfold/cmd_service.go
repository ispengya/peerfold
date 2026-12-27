package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ispengya/peerfold/internal/config"
	"github.com/ispengya/peerfold/internal/paths"
	"github.com/ispengya/peerfold/internal/viewer"
)

// statusQueryTimeout bounds the status command's conversation with the server.
// Status is a snapshot and must stay quick even when the address in the config
// points at a machine that is down or gone.
const statusQueryTimeout = 2 * time.Second

// ── PID management ─────────────────────────────────────────
//
// Portable: the pid file layout is the same on every platform. Whether a pid
// is alive and how a process is launched live in proc_windows.go / proc_unix.go.

// pidFilePath returns the PID file for a component ("server" or "client-<name>").
// ── Interactive prompts ────────────────────────────────────
//
// The prompts share one *bufio.Reader for the whole interactive session. A
// fresh Scanner per question would read ahead past the newline and swallow
// the next answers whenever input arrives as a block (a pipe, a test, a
// here-doc). One reader keeps the leftovers for the next prompt.

func promptString(in *bufio.Reader, out io.Writer, label, defaultVal string) string {
	if defaultVal != "" {
		fmt.Fprintf(out, "  %s [%s]: ", label, defaultVal)
	} else {
		fmt.Fprintf(out, "  %s: ", label)
	}
	line, err := in.ReadString('\n')
	line = strings.TrimSpace(line)
	if err != nil && line == "" {
		return defaultVal
	}
	if line == "" {
		return defaultVal
	}
	return line
}

func promptChoice(in *bufio.Reader, out io.Writer, label string, options []string, defaultIdx int) int {
	for i, opt := range options {
		marker := " "
		if i == defaultIdx {
			marker = ">"
		}
		fmt.Fprintf(out, "  %s %s\n", marker, opt)
	}
	fmt.Fprintf(out, "  Choose [1-%d, default %d]: ", len(options), defaultIdx+1)
	line, _ := in.ReadString('\n')
	line = strings.TrimSpace(line)
	if n, err := strconv.Atoi(line); err == nil && n >= 1 && n <= len(options) {
		return n - 1
	}
	return defaultIdx
}

func promptBool(in *bufio.Reader, out io.Writer, label string, defaultVal bool) bool {
	hint := "y/N"
	if defaultVal {
		hint = "Y/n"
	}
	fmt.Fprintf(out, "  %s [%s]: ", label, hint)
	line, _ := in.ReadString('\n')
	line = strings.ToLower(strings.TrimSpace(line))
	switch line {
	case "y", "yes":
		return true
	case "n", "no":
		return false
	}
	return defaultVal
}

// ── The service commands ───────────────────────────────────

// cmdStatus shows running state of all peerfold components.
func cmdStatus(args []string, stdout, stderr io.Writer) int {
	home, _ := os.UserHomeDir()

	fmt.Fprintf(stdout, "\n  peerfold status\n")
	fmt.Fprintf(stdout, "  ------------------------------------\n\n")

	// Ask the configured server first. Its reachability decides whether the
	// Server line describes a local process or the remote aggregation this
	// machine belongs to: "stopped" here means "no local server", and on a
	// machine that only mounts or supplies that would be misleading.
	statusCfg, hasStatusConfig := statusServerConfig()
	addr := ""
	if hasStatusConfig {
		addr = statusCfg.Server
		if addr == "" && statusCfg.Listen != "" {
			// An older config predates the listen/server split.
			addr = dialAddress(statusCfg.Listen)
		}
	}
	var (
		remoteMounts    []viewer.Mount
		remoteClients   []viewer.Client
		mountsErr       error
		clientsErr      error
		remoteReachable bool
	)
	if addr != "" {
		dialCfg, cfgErr := viewerDialConfig(statusCfg)
		if cfgErr == nil {
			if v, err := viewer.DialTimeoutWithConfig(addr, credentialName(statusCfg), statusQueryTimeout, dialCfg); err == nil {
				remoteReachable = true
				remoteMounts, mountsErr = v.ListMounts()
				remoteClients, clientsErr = v.ListClients()
				v.Close()
			}
		}
	}

	// A local server config means this machine is meant to run the server.
	// Only then are the log path and auto-start line about anything here.
	localServerConfigured := false
	if path, err := config.ServerPath(); err == nil {
		if _, err := config.Load(path); err == nil {
			localServerConfigured = true
		}
	}

	// Server
	serverPID, serverAlive, _ := readPID("server")
	fmt.Fprintf(stdout, "  Server:  ")
	switch {
	case serverAlive:
		fmt.Fprintf(stdout, "running (PID %d)\n", serverPID)
	case remoteReachable:
		// A reachable server is the fact that matters, whether it is this
		// machine's process or another one's. The log and auto-start lines
		// describe a local server and are omitted: they would point at a
		// process that is not the one answering.
		fmt.Fprintf(stdout, "running at %s (remote)\n", addr)
	case localServerConfigured:
		fmt.Fprintf(stdout, "stopped\n")
	case addr != "":
		fmt.Fprintf(stdout, "unreachable (%s)\n", addr)
	default:
		fmt.Fprintf(stdout, "stopped\n")
	}
	if localServerConfigured && (serverAlive || !remoteReachable) {
		fmt.Fprintf(stdout, "           Log: %s\n", filepath.Join(paths.Root(home), "server", "log.txt"))
		if hasAutoStart("server") {
			fmt.Fprintf(stdout, "           Auto-start: enabled\n")
		}
	}

	// Clients: the local processes plus the suppliers the server reports. The
	// name is the identity, so a client that is both local and connected is
	// printed once, as local. A local config whose process is stopped is
	// skipped when the server still reports that name: the connection is the
	// fact that matters.
	clientDirs, _ := paths.ClientDirs(home)
	remoteByName := make(map[string]viewer.Client, len(remoteClients))
	for _, c := range remoteClients {
		remoteByName[c.Name] = c
	}
	fmt.Fprintf(stdout, "\n")
	shown := make(map[string]bool, len(clientDirs)+len(remoteClients))
	for _, dir := range clientDirs {
		name := filepath.Base(dir)
		pid, alive, _ := readPID("client-" + name)
		switch {
		case alive:
			fmt.Fprintf(stdout, "  Client:  %s (running, PID %d)\n", name, pid)
			shown[name] = true
		case remoteByName[name].Name == "":
			fmt.Fprintf(stdout, "  Client:  %s (stopped)\n", name)
			shown[name] = true
		}
	}
	for _, c := range remoteClients {
		if shown[c.Name] {
			continue
		}
		fmt.Fprintf(stdout, "  Client:  %s (remote)\n", c.Name)
		shown[c.Name] = true
	}
	if len(shown) == 0 {
		fmt.Fprintf(stdout, "  Client:  (none configured)\n")
	}

	// Mount. It is a foreground process, so the pid file is the only way to
	// see it from another terminal. The values come from the running mount's
	// state file when it left one: --server and --mount need not match the
	// config, and status should report what was dialled, not what was saved.
	mountPID, mountAlive, _ := readPID("mount")
	state, stateErr := readMountState()
	var (
		mountCfg    config.Config
		mountCfgErr error
	)
	if path, err := config.MountPath(); err != nil {
		mountCfgErr = err
	} else {
		mountCfg, mountCfgErr = config.Load(path)
	}
	point := mountCfg.MountPoint
	if stateErr == nil {
		point = state.MountPoint
	}

	fmt.Fprintf(stdout, "\n")
	switch {
	case mountAlive:
		fmt.Fprintf(stdout, "  Mount:   running (PID %d)\n", mountPID)
	case mountCfgErr == nil || stateErr == nil:
		fmt.Fprintf(stdout, "  Mount:   stopped\n")
	default:
		fmt.Fprintf(stdout, "  Mount:   (none configured)\n")
	}
	if point != "" {
		fmt.Fprintf(stdout, "           Point:   %s\n", point)
	}

	if roles, err := savedRoles(); err == nil {
		for _, r := range roles {
			if r.kind != "mount" || r.id() == "mount" {
				continue
			}
			pid, alive, _ := readPID(r.id())
			label := "stopped"
			if alive {
				label = fmt.Sprintf("running, PID %d", pid)
			}
			fmt.Fprintf(stdout, "  Mount:   %s (%s)\n           Server:  %s\n           Point:   %s\n", r.id(), label, r.cfg.Server, r.cfg.MountPoint)
		}
	}

	// Other machines' mounts. This machine's own mount is filtered out by its
	// point: it is already the Mount line above, and listing it twice under two
	// names (local and server view) reads like two mounts.
	var others []viewer.Mount
	for _, m := range remoteMounts {
		if mountAlive && point != "" && m.MountPoint == point {
			continue
		}
		others = append(others, m)
	}
	if len(others) > 0 {
		fmt.Fprintf(stdout, "\n  Remote mounts:\n")
		for _, m := range others {
			name := m.Name
			if name == "" {
				name = "(unnamed)"
			}
			fmt.Fprintf(stdout, "    %s  %s\n", name, m.MountPoint)
		}
	}

	// A server from before these queries existed answers with "not
	// implemented". One line says the fix; the rest of the output is already
	// accurate.
	if remoteReachable && statusUnsupported(mountsErr) && statusUnsupported(clientsErr) {
		fmt.Fprintf(stdout, "\n  Remote details: (server does not support them; update and restart it)\n")
	}

	fmt.Fprintf(stdout, "\n")
	return 0
}

// statusUnsupported reports whether err is an older server's answer to a query
// it does not implement.
func statusUnsupported(err error) bool {
	return err != nil && strings.Contains(err.Error(), "not implemented")
}

// statusServerConfig returns the config whose mounts and clients status should
// ask about, or false when no local config names a server.
//
// The server's own config comes first: on the machine that aggregates, that is
// the authority. Then the mount config and any client config, so a machine that
// runs only one role still reports the federation it belongs to. The whole
// config is returned because the query also needs its credentials, not only
// the address.
func statusServerConfig() (config.Config, bool) {
	configPaths := make([]string, 0, 3)
	if path, err := config.ServerPath(); err == nil {
		configPaths = append(configPaths, path)
	}
	if path, err := config.MountPath(); err == nil {
		configPaths = append(configPaths, path)
	}
	home, _ := os.UserHomeDir()
	dirs, _ := paths.ClientDirs(home)
	for _, dir := range dirs {
		configPaths = append(configPaths, filepath.Join(dir, "config.json"))
	}

	var fallback config.Config
	found := false
	for _, path := range configPaths {
		cfg, err := config.Load(path)
		if err != nil || (cfg.Server == "" && cfg.Listen == "") {
			continue
		}
		if !found {
			fallback, found = cfg, true
		}
		// A config that can actually authenticate is more useful than one
		// that merely names an address: on a machine that runs both a server
		// and a mount, the mount's enrolled token is the one that can query it.
		if hasCredentials(cfg) {
			return cfg, true
		}
	}
	return fallback, found
}

// cmdStop stops a running component.
func cmdStop(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: peerfold stop <server|client|mount|all>")
		return 2
	}

	target := args[0]
	switch target {
	case "all":
		stopped := 0
		// The mount goes first: it is the consumer, and unmounting before the
		// server disappears lets it flush and go away cleanly instead of
		// entering its reconnect loop on the way out.
		if roles, err := savedRoles(); err == nil {
			for _, r := range roles {
				if r.kind == "mount" && stopComponent(r.id(), stdout) {
					stopped++
				}
			}
		}
		if stopComponent("server", stdout) {
			stopped++
		}
		home, _ := os.UserHomeDir()
		dirs, _ := paths.ClientDirs(home)
		for _, dir := range dirs {
			name := filepath.Base(dir)
			if stopComponent("client-"+name, stdout) {
				stopped++
			}
		}
		fmt.Fprintf(stdout, "\n  Stopped %d component(s).\n", stopped)
		return 0

	case "server":
		if stopComponent("server", stdout) {
			fmt.Fprintf(stdout, "\n  Server stopped.\n")
		} else {
			fmt.Fprintf(stdout, "\n  Server is not running.\n")
		}
		return 0

	case "client":
		if len(args) < 2 {
			fmt.Fprintln(stderr, "usage: peerfold stop client <name>")
			return 2
		}
		component := "client-" + args[1]
		if stopComponent(component, stdout) {
			fmt.Fprintf(stdout, "\n  Client %s stopped.\n", args[1])
		} else {
			fmt.Fprintf(stdout, "\n  Client %s is not running.\n", args[1])
		}
		return 0

	case "mount":
		component := "mount"
		if len(args) > 1 {
			component = "mount-" + args[1]
			if _, err := config.MountProfilePath(component); err != nil {
				fmt.Fprintln(stderr, err)
				return 2
			}
		}
		if stopComponent(component, stdout) {
			fmt.Fprintf(stdout, "\n  Mount stopped.\n")
		} else {
			fmt.Fprintf(stdout, "\n  Mount is not running.\n")
		}
		return 0

	default:
		fmt.Fprintf(stderr, "unknown target %q\n", target)
		return 2
	}
}

func stopComponent(component string, out io.Writer) bool {
	pid, alive, err := readPID(component)
	if err != nil || !alive {
		clearPID(component)
		return false
	}
	fmt.Fprintf(out, "  Stopping %s (PID %d)...", component, pid)
	if err := killProcess(pid); err != nil {
		fmt.Fprintf(out, " force killed\n")
	} else {
		fmt.Fprintf(out, " done\n")
	}
	clearPID(component)
	return true
}

// cmdRestart restarts a component in background mode.
func cmdRestart(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: peerfold restart <server|client> [name]")
		return 2
	}

	// Stop first
	_ = cmdStop(args, stdout, stderr)
	time.Sleep(500 * time.Millisecond)

	// Start in background using saved config
	switch args[0] {
	case "server":
		cfgPath, _ := config.ServerPath()
		cfg, err := config.Load(cfgPath)
		if err != nil {
			fmt.Fprintf(stderr, "  [X] No config found. Run 'peerfold server' first.\n")
			return 1
		}
		listen := cfg.Listen
		if listen == "" {
			listen = config.Default().Listen
		}
		pid, err := launchBackground([]string{"server", "--daemon", "--listen", listen})
		if err != nil {
			fmt.Fprintf(stderr, "  [X] Failed to start: %v\n", err)
			return 1
		}
		writePID("server", pid)
		fmt.Fprintf(stdout, "\n  [OK] Server restarted (PID %d)\n", pid)
		fmt.Fprintf(stdout, "       Address: %s\n\n", listen)
		return 0

	case "client":
		name := ""
		if len(args) > 1 {
			name = args[1]
		}
		if name == "" {
			fmt.Fprintln(stderr, "usage: peerfold restart client <name>")
			return 2
		}
		cfgPath, _ := config.ClientPath(name)
		cfg, err := config.Load(cfgPath)
		if err != nil {
			fmt.Fprintf(stderr, "  [X] No config found for client '%s'.\n", name)
			return 1
		}
		cliArgs := []string{"client", "--daemon", "--server", cfg.Server, "--name", cfg.ClientName}
		for s, p := range cfg.Shares {
			cliArgs = append(cliArgs, "--share", fmt.Sprintf("%s=%s", s, p))
		}
		pid, err := launchBackground(cliArgs)
		if err != nil {
			fmt.Fprintf(stderr, "  [X] Failed to start: %v\n", err)
			return 1
		}
		writePID("client-"+cfg.ClientName, pid)
		fmt.Fprintf(stdout, "\n  [OK] Client '%s' restarted (PID %d)\n\n", cfg.ClientName, pid)
		return 0

	default:
		fmt.Fprintf(stderr, "unknown target %q\n", args[0])
		return 2
	}
}
