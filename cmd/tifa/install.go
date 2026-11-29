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
// does not resolve from it, which is how a fresh clone looks: pnpm install --frozen-lockfile, so
// the versions are those of the lock file, or pnpm install when there is no lock file yet. In CI,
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
	if inCI() {
		return errors.New("the npm packages of this app are not installed (Vite is not in node_modules). Install them in a step before this one:\n\tpnpm install --frozen-lockfile")
	}
	args := []string{"install"}
	if _, err := os.Stat(filepath.Join(root, "pnpm-lock.yaml")); err == nil {
		args = append(args, "--frozen-lockfile")
	}
	fmt.Fprintf(out, "==> pnpm %s\n", strings.Join(args, " "))
	if err := runPnpm(root, out, errOut, args...); err != nil {
		return err
	}
	if ok, err := bundle.ViteInstalled(root); err != nil || ok {
		return err
	}
	return errors.New("pnpm install finished and Vite is still not in node_modules: add vite to the devDependencies of package.json")
}
