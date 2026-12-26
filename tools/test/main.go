// Command test runs the centrally stored tests in their original Go packages.
// A Go build overlay preserves white-box coverage without production exports,
// generated source files, symlinks, or copies in cmd/ and internal/.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

type overlay struct{ Replace map[string]string }

func main() {
	if err := run(os.Args[1:]); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			os.Exit(exit.ExitCode())
		}
		fmt.Fprintln(os.Stderr, "test:", err)
		os.Exit(1)
	}
}

func repositoryRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if b, e := os.ReadFile(filepath.Join(dir, "go.mod")); e == nil && strings.Contains(string(b), "module github.com/ispengya/peerfold\n") {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("run inside the peerfold checkout")
		}
		dir = parent
	}
}

func testOverlay(root string) (overlay, error) {
	b, err := os.ReadFile(filepath.Join(root, "tests", "packages.json"))
	if err != nil {
		return overlay{}, err
	}
	var packages map[string]string
	if err = json.Unmarshal(b, &packages); err != nil {
		return overlay{}, err
	}
	o := overlay{Replace: make(map[string]string)}
	for group, pkg := range packages {
		if filepath.IsAbs(pkg) || strings.Contains(pkg, "..") {
			return o, fmt.Errorf("invalid package path %q", pkg)
		}
		// A package containing only tests (e2e) has no tracked production
		// directory in a fresh checkout. Go still needs a working directory
		// when it starts that package's test binary. No source is generated.
		if err = os.MkdirAll(filepath.Join(root, filepath.FromSlash(pkg)), 0o755); err != nil {
			return o, err
		}
		dir := filepath.Join(root, "tests", group)
		err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), "_test.go") {
				return nil
			}
			rel, e := filepath.Rel(dir, path)
			if e != nil {
				return e
			}
			target := filepath.Join(root, filepath.FromSlash(pkg), rel)
			if _, exists := o.Replace[target]; exists {
				return fmt.Errorf("duplicate test target %s", target)
			}
			if _, e = os.Stat(target); !errors.Is(e, os.ErrNotExist) {
				return fmt.Errorf("test target already exists: %s", target)
			}
			o.Replace[target] = path
			return nil
		})
		if err != nil {
			return o, err
		}
	}
	if len(o.Replace) == 0 {
		return o, errors.New("no tests found")
	}
	return o, nil
}

func run(args []string) error {
	return runWithIO(args, os.Stdin, os.Stdout, os.Stderr)
}

func runWithIO(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	root, err := repositoryRoot()
	if err != nil {
		return err
	}
	o, err := testOverlay(root)
	if err != nil {
		return err
	}
	dir := filepath.Join(root, ".artifacts", "test")
	if err = os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "overlay-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	encodeErr := json.NewEncoder(f).Encode(o)
	closeErr := f.Close()
	if encodeErr != nil {
		return encodeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if len(args) == 0 {
		args = []string{"./..."}
	}
	command := exec.Command("go", append([]string{"test", "-overlay=" + f.Name()}, args...)...)
	// Darwin's default /var/folders is a symlink. Exercise installer path
	// checks with a real temporary root, keeping symlink rejection intact.
	if runtime.GOOS == "darwin" {
		tmp, err := filepath.EvalSymlinks(os.TempDir())
		if err != nil {
			return err
		}
		command.Env = append(os.Environ(), "TMPDIR="+tmp)
	}
	command.Dir = root
	command.Stdin, command.Stdout, command.Stderr = stdin, stdout, stderr
	fmt.Fprintf(stderr, "Running %d test files from tests/ using Go's build overlay.\n", len(o.Replace))
	return command.Run()
}
