package main

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"golang.org/x/mod/semver"
)

// pnpmMinimum is the oldest pnpm tifa new takes: the pnpm-workspace.yaml of a new app sets
// minimumReleaseAge, which older versions ignore without a word.
const pnpmMinimum = "10.16.0"

// pnpmInstall is the command that installs pnpm, with the npm that comes with Node.
const pnpmInstall = "npm install -g pnpm"

// errNoPnpm says that pnpm is not on PATH, and how to install it. Tifa does not install it.
var errNoPnpm = errors.New("pnpm is not on PATH, and Tifa apps install their npm packages with pnpm. Install it with: " + pnpmInstall)

// lookPath finds a program on PATH. Tests replace it.
var lookPath = exec.LookPath

// pnpmVersion returns the version of the pnpm on PATH, such as 10.33.0, or errNoPnpm. Tests
// replace it.
var pnpmVersion = func() (string, error) {
	path, err := lookPath("pnpm")
	if err != nil {
		return "", errNoPnpm
	}
	out, err := exec.Command(path, "--version").Output()
	if err != nil {
		return "", fmt.Errorf("pnpm --version failed: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// checkPnpm returns the version of the pnpm on PATH, or an error that says how to get one that a
// new app can use.
func checkPnpm() (string, error) {
	version, err := pnpmVersion()
	if err != nil {
		return "", err
	}
	if semver.Canonical("v"+version) == "" {
		return "", fmt.Errorf("pnpm --version printed %q, which is not a version", version)
	}
	if semver.Compare("v"+version, "v"+pnpmMinimum) < 0 {
		return "", fmt.Errorf("pnpm is %s, and Tifa needs %s or later, the first that holds back packages published in the last days (minimumReleaseAge). Update it with: %s", version, pnpmMinimum, pnpmInstall)
	}
	return version, nil
}

// runPnpm runs pnpm with args in root, or says how to install it when it is not on PATH.
func runPnpm(root string, out, errOut io.Writer, args ...string) error {
	if _, err := lookPath("pnpm"); err != nil {
		return errNoPnpm
	}
	if err := runIn(root, out, errOut, nil, "pnpm", args...); err != nil {
		return fmt.Errorf("pnpm %s failed: %w", strings.Join(args, " "), err)
	}
	return nil
}
