package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/liustack/tifa/internal/toolenv"
	"golang.org/x/mod/semver"
)

// packageManager is the program that installs the npm packages of an app: pnpm, which Tifa
// recommends, or npm, which comes with Node.
type packageManager string

const (
	pnpm packageManager = "pnpm"
	npm  packageManager = "npm"
)

// pnpmMinimum is the oldest pnpm tifa new uses: the pnpm-workspace.yaml of a new app sets
// minimumReleaseAge, which older versions ignore without a word.
const pnpmMinimum = "10.16.0"

// pnpmInstall is the command that installs pnpm, with the npm that comes with Node.
const pnpmInstall = "npm install -g pnpm"

// errNoPnpm says that an app whose lock file is pnpm's needs pnpm, and how to install it. Tifa
// does not switch to npm, which would write another lock file.
var errNoPnpm = errors.New("pnpm is not on PATH, and this app installs its npm packages with pnpm (it has pnpm-lock.yaml). Install it with: " + pnpmInstall)

// errNoNpm says that neither pnpm nor npm is on PATH.
var errNoNpm = errors.New("npm is not on PATH: install Node, which comes with npm, and better pnpm too, with " + pnpmInstall)

// lookPath finds a program on PATH, which is pnpm.cmd or npm.cmd on Windows. Tests replace it.
var lookPath = exec.LookPath

// managerVersion returns the version that m --version prints, such as 10.33.0. Tests replace it.
var managerVersion = func(m packageManager) (string, error) {
	path, err := lookPath(string(m))
	if err != nil {
		return "", err
	}
	out, err := exec.Command(path, "--version").Output()
	if err != nil {
		return "", fmt.Errorf("%s --version failed: %w", m, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// lockFile is the lock file m writes.
func (m packageManager) lockFile() string {
	if m == npm {
		return "package-lock.json"
	}
	return "pnpm-lock.yaml"
}

// frozen returns the arguments that install the versions of the lock file and change nothing.
func (m packageManager) frozen() []string {
	if m == npm {
		return []string{"ci"}
	}
	return []string{"install", "--frozen-lockfile"}
}

// Run returns the command that runs a script of package.json, such as pnpm typecheck or npm run
// typecheck.
func (m packageManager) Run(script string) string {
	if m == npm {
		return "npm run " + script
	}
	return "pnpm " + script
}

// run runs m with args in root.
func (m packageManager) run(root string, out, errOut io.Writer, args ...string) error {
	if _, err := lookPath(string(m)); err != nil {
		if m == pnpm {
			return errNoPnpm
		}
		return errNoNpm
	}
	if err := runIn(root, out, errOut, toolenv.Tool(os.Environ()), string(m), args...); err != nil {
		return fmt.Errorf("%s %s failed: %w", m, strings.Join(args, " "), err)
	}
	return nil
}

// newPackageManager picks the package manager of a new app and its version: the pnpm on PATH when
// it is pnpmMinimum or later, else the npm on PATH, with a line on out that says why and how to
// get pnpm.
func newPackageManager(out io.Writer) (packageManager, string, error) {
	var why string
	switch v, err := managerVersion(pnpm); {
	case err != nil:
		why = "pnpm not found"
	case semver.Canonical("v"+v) == "":
		why = fmt.Sprintf("pnpm --version printed %q, which is not a version", v)
	case semver.Compare("v"+v, "v"+pnpmMinimum) < 0:
		why = fmt.Sprintf("pnpm is %s, older than %s", v, strings.TrimSuffix(pnpmMinimum, ".0"))
	default:
		return pnpm, v, nil
	}
	v, err := managerVersion(npm)
	if err != nil {
		return "", "", errNoNpm
	}
	if semver.Canonical("v"+v) == "" {
		return "", "", fmt.Errorf("npm --version printed %q, which is not a version", v)
	}
	fmt.Fprintf(out, "%s, so this app uses npm. pnpm is recommended: %s\n", why, pnpmInstall)
	return npm, v, nil
}

// appPackageManager returns the package manager that installs the packages of the app at root:
// the one the app names (declaredPackageManager), else pnpm when it is on PATH and npm when it is
// not. An app with the lock file of yarn or bun is refused: either would write a second lock file.
func appPackageManager(root string) (packageManager, error) {
	m, err := declaredPackageManager(root)
	if err != nil || m != "" {
		return m, err
	}
	for _, lock := range []string{"yarn.lock", "bun.lock", "bun.lockb"} {
		if _, err := os.Stat(filepath.Join(root, lock)); err == nil {
			return "", fmt.Errorf("this app has %s, and Tifa installs with pnpm or npm: delete it and node_modules, then run pnpm install (or npm install) and commit the new lock file", lock)
		}
	}
	if _, err := lookPath("pnpm"); err != nil {
		return npm, nil
	}
	return pnpm, nil
}

// declaredPackageManager returns the package manager the app at root names: the one of its lock
// file, else the one packageManager of package.json names, else "".
func declaredPackageManager(root string) (packageManager, error) {
	for _, m := range []packageManager{pnpm, npm} {
		if _, err := os.Stat(filepath.Join(root, m.lockFile())); err == nil {
			return m, nil
		}
	}
	data, err := os.ReadFile(filepath.Join(root, "package.json"))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	var p struct {
		PackageManager string `json:"packageManager"`
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return "", fmt.Errorf("package.json: %w", err)
	}
	for _, m := range []packageManager{pnpm, npm} {
		if strings.HasPrefix(p.PackageManager, string(m)+"@") {
			return m, nil
		}
	}
	return "", nil
}
