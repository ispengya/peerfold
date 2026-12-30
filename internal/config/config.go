package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ispengya/peerfold/internal/paths"
)

// Config is the on-disk configuration for both the server and the client.
//
// Save and Load are exact inverses: neither fills in defaults nor normalizes
// Shares, so Load(Save(c)) equals c field for field. Shares is therefore nil
// for a config that declares no shares; a caller that needs an initialized
// map should start from Default.
type Config struct {
	// Paused records an explicit menu pause across launches and logins.
	Paused bool `json:"paused,omitempty"`

	Listen     string            `json:"listen"`
	Server     string            `json:"server"`
	ClientName string            `json:"client_name"`
	Shares     map[string]string `json:"shares"`
	Aggregate  bool              `json:"aggregate"`

	// Exclude lists absolute paths whose subtrees are neither scanned nor
	// watched. It is how a share that contains build output (node_modules,
	// dist) avoids paying to index tens of thousands of files nobody
	// asked to see. Paths are matched by prefix, so excluding a directory
	// excludes everything under it.
	Exclude []string `json:"exclude"`

	// ExcludePatterns contains relative glob rules keyed by share name. Literal
	// Exclude entries keep their meaning, even when a filename contains * or ?.
	ExcludePatterns map[string][]string `json:"exclude_patterns,omitempty"`
	// SavedPatterns keeps inactive rules keyed by directory, not by reusable share name.
	SavedPatterns map[string][]string `json:"saved_patterns,omitempty"`

	// MountPoint is where `peerfold mount` mounts when --mount is not given.
	// Empty means "the platform's default", which is resolved at mount time
	// rather than stored: the default is under the user's home directory, and
	// writing an absolute path into a config file makes the file wrong as soon as
	// it is copied to another machine.
	MountPoint string `json:"mount_point"`

	// TLSFingerprint is the pinned SHA-256 of the server certificate, and
	// Token is the bearer credential for AuthName. They arrive together in the
	// server's login code; Token is replaced by this machine's own token after
	// the first enrollment.
	//
	// The file is written 0600 because of Token. Windows ignores most of the
	// mode, but the per-user profile directory's ACL is the effective boundary
	// there.
	TLSFingerprint string `json:"tls_fingerprint,omitempty"`
	AuthName       string `json:"auth_name,omitempty"`
	Token          string `json:"token,omitempty"`

	// BufferLimit and BufferTotal are the D3 pair: the read cache for one open
	// file and for all of them together. Zero means "use the mount package's
	// default", which is what an omitted key gets.
	//
	// They are in the config at all because the right numbers depend on the
	// machine: a 4 GiB laptop and a 64 GiB workstation should not be told the
	// same limits by a program that could have asked.
	BufferLimit int `json:"buffer_limit"`
	BufferTotal int `json:"buffer_total"`

	// ChunkSize is how many bytes one ranged read asks for. It is the knob
	// that trades first-byte latency against throughput on a high-RTT link;
	// zero means "use the mount package's default".
	ChunkSize int `json:"chunk_size"`
}

// Default returns the values used when no config file exists yet.
//
// The buffer numbers are the mount package's defaults written down, not a
// second opinion. They are duplicated rather than imported so that this package
// stays free of the mount package's dependencies, and the consequence is that
// changing either one alone leaves the pair disagreeing;
// TestConfigMountDefaultsAgreeWithTheMount in cmd/peerfold fails when that
// happens, which is where the pair can be compared without the import.
func Default() Config {
	return Config{
		// All interfaces, not loopback: a server that only answers on
		// 127.0.0.1 is unreachable from the machines whose trees it is meant
		// to aggregate. Deployments that must stay local pass --listen
		// 127.0.0.1:7000; TLS and token authentication stay on either way.
		Listen: "0.0.0.0:7000",
		Shares: map[string]string{},

		// Left empty because it is resolved from the home directory at mount
		// time: a stored absolute path is wrong as soon as the config is copied
		// to another machine.
		MountPoint: "",

		BufferLimit: 64 << 20,
		BufferTotal: 256 << 20,
		ChunkSize:   512 << 10,
	}
}

// Load reads a config file verbatim: it merges no defaults and normalizes
// nothing, so an omitted key stays at its zero value and Save/Load are exact
// inverses. Callers that want defaults start from Default and overlay the
// loaded values.
//
// A missing file reports an error satisfying errors.Is(err, os.ErrNotExist).
func Load(path string) (Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return Config{}, err
	}
	return c, nil
}

// Save writes the config file, creating its parent directory if needed: the
// default paths share the per-user Peerfold directory.
func Save(path string, c Config) error {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	// 0600: the file can hold the server's bearer token. WriteFile does not
	// change the mode of an existing file, so an older 0644 config is tightened
	// explicitly.
	if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// ServerPath returns the server configuration under the shared data directory.
func ServerPath() (string, error) { return componentPath("server") }

func ClientPath(name string) (string, error) { return componentPath("client-" + name) }

func MountPath() (string, error) { return componentPath("mount") }

func MountProfilePath(component string) (string, error) {
	if component != "mount" && !strings.HasPrefix(component, "mount-") {
		return "", fmt.Errorf("invalid mount component %q", component)
	}
	return componentPath(component)
}

func componentPath(component string) (string, error) {
	dir, err := paths.UserComponentDir(component)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}
