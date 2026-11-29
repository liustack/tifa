package bundle

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/liustack/tifa/internal/realpath"
)

// The versions of TanStack Router tifa is tested with. This is the one place that names them:
// tifa new writes TestedReactRouter into package.json, and a test in test/e2e checks that the
// apps of this repository install both. TestedRouterCore is the router-core that
// TestedReactRouter depends on.
//
// Tifa uses members of TanStack Router that TanStack does not document for apps (the server
// render's router.serverSsr and _serverResult, router.options.serializationAdapters, the
// window.$_TSR.h of the hydration script, and a few more), and keeps its own copy of some TanStack
// source (see TanStackCopies in tanstack_copies.go). To move to another version, change the
// constants, install it in the apps of this repository, and run TestTanStackMembersStay and
// TestGeneratedRouterIDsMatchGo in internal/codegen and TestTanStackCopiesAreUnchanged in this
// package: the first names each member that is gone, the last the Tifa function to compare again
// with the new source. docs/internals/ssr-bundle-rewrites.md has the steps.
const (
	TestedReactRouter = "1.170.46"
	TestedRouterCore  = "1.171.39"
)

// CheckTanStack returns an error when the app at root installs another @tanstack/react-router
// than TestedReactRouter, or when that react-router resolves another @tanstack/router-core than
// TestedRouterCore. It looks the packages up the way Node and Vite do, from the real directory of
// the app.
func CheckTanStack(root string) error {
	root, err := realpath.Resolve(root)
	if err != nil {
		return err
	}
	routerDir, router, err := findPackage(root, "@tanstack/react-router")
	if err != nil {
		return err
	}
	_, core, err := findPackage(routerDir, "@tanstack/router-core")
	if err != nil {
		return err
	}
	if router == TestedReactRouter && core == TestedRouterCore {
		return nil
	}
	return fmt.Errorf(`the app installs @tanstack/react-router %s with @tanstack/router-core %s, and tifa is tested with @tanstack/react-router %s and @tanstack/router-core %s.
tifa hands page data to the browser through an option of TanStack Router that is not documented (router.options.serializationAdapters). Another version may stop reading it, and then every page with object data stays blank in the browser.
Write "@tanstack/react-router": "%s" in package.json and install again. On your machine go tool tifa dev and go tool tifa check set it in package.json and install by themselves`,
		router, core, TestedReactRouter, TestedRouterCore, TestedReactRouter)
}

// findPackage finds the package name the way Node resolves it from dir: in the node_modules of
// dir and of each folder above it. It returns the real directory of the package, with symbolic
// links resolved as pnpm makes them, and its version.
func findPackage(dir, name string) (string, string, error) {
	for {
		pkg := filepath.Join(dir, "node_modules", filepath.FromSlash(name))
		data, err := os.ReadFile(filepath.Join(pkg, "package.json"))
		if err == nil {
			var meta struct {
				Version string `json:"version"`
			}
			if err := json.Unmarshal(data, &meta, packageJSON); err != nil {
				return "", "", fmt.Errorf("%s: %w", filepath.Join(pkg, "package.json"), err)
			}
			real, err := realpath.Resolve(pkg)
			return real, meta.Version, err
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", "", err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", notInstalledError{name}
		}
		dir = parent
	}
}

// notInstalledError says that findPackage found no package of that name.
type notInstalledError struct{ name string }

func (e notInstalledError) Error() string {
	return fmt.Sprintf("%s is not installed, run the install of your package manager in the app root", e.name)
}

// ViteInstalled reports whether Vite resolves from the app at root, in its node_modules or in one
// above it. It is false for an app whose packages were never installed.
func ViteInstalled(root string) (bool, error) {
	root, err := realpath.Resolve(root)
	if err != nil {
		return false, err
	}
	_, _, err = findPackage(root, "vite")
	var missing notInstalledError
	if errors.As(err, &missing) {
		return false, nil
	}
	return err == nil, err
}
