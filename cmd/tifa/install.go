package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/liustack/tifa/internal/bundle"
)

// ensureInstalled installs the npm packages of the app at root when it has a package.json and Vite
// does not resolve from it, which is how a fresh clone looks. It installs with the package manager
// of the app: pnpm install --frozen-lockfile or npm ci, so the versions are those of the lock file,
// or pnpm install or npm install when there is no lock file yet. In CI,
// which installs in a step of its own, it fails with the command instead. An app without a
// package.json has no pages and needs no Node, so it passes.
func ensureInstalled(root string, out, errOut io.Writer) error {
	if _, err := os.Stat(filepath.Join(root, "package.json")); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	ok, err := bundle.ViteInstalled(root)
	if err != nil || ok {
		return err
	}
	m, err := appPackageManager(root)
	if err != nil {
		return err
	}
	if inCI() {
		return fmt.Errorf("the npm packages of this app are not installed (Vite is not in node_modules). Install them in a step before this one:\n\t%s %s", m, strings.Join(m.frozen(), " "))
	}
	args := []string{"install"}
	if _, err := os.Stat(filepath.Join(root, m.lockFile())); err == nil {
		args = m.frozen()
	}
	fmt.Fprintf(out, "==> %s %s\n", m, strings.Join(args, " "))
	if err := m.run(root, out, errOut, args...); err != nil {
		return err
	}
	if ok, err := bundle.ViteInstalled(root); err != nil || ok {
		return err
	}
	return fmt.Errorf("%s %s finished and Vite is still not in node_modules: add vite to the devDependencies of package.json", m, strings.Join(args, " "))
}
