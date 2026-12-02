package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// installingPnpm puts a pnpm on PATH that writes its arguments into the file it returns and, when
// vite is set, installs a Vite into the node_modules of the folder it runs in.
func installingPnpm(t *testing.T, vite bool) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake pnpm is a shell script")
	}
	bin := t.TempDir()
	called := filepath.Join(bin, "called")
	script := "#!/bin/sh\necho \"$@\" > '" + called + "'\n"
	if vite {
		script += "mkdir -p node_modules/vite && echo '{\"version\":\"8.3.4\"}' > node_modules/vite/package.json\n"
	}
	if err := os.WriteFile(filepath.Join(bin, "pnpm"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return called
}

// A fresh clone has a package.json and no node_modules. On a developer's machine the packages are
// installed as the lock file has them, and pnpm install makes the lock file when there is none.
func TestEnsureInstalledInstallsAFreshClone(t *testing.T) {
	t.Setenv("CI", "")
	for lock, want := range map[bool]string{true: "install --frozen-lockfile", false: "install"} {
		called := installingPnpm(t, true)
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "package.json"), "{}")
		if lock {
			writeFile(t, filepath.Join(root, "pnpm-lock.yaml"), "lockfileVersion: '9.0'\n")
		}
		var out bytes.Buffer
		if err := ensureInstalled(root, &out, &out); err != nil {
			t.Fatalf("lock file %t: %v\n%s", lock, err, out.String())
		}
		if got := strings.TrimSpace(readText(t, called)); got != want {
			t.Errorf("lock file %t: pnpm ran with %q, want %q", lock, got, want)
		}
		if !strings.Contains(out.String(), "==> pnpm "+want+"\n") {
			t.Errorf("lock file %t: the output does not name the install:\n%s", lock, out.String())
		}
	}
}

// An install that leaves Vite missing, as when package.json does not list it, fails with that.
func TestEnsureInstalledSaysWhenViteIsStillMissing(t *testing.T) {
	t.Setenv("CI", "")
	installingPnpm(t, false)
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "package.json"), "{}")
	var out bytes.Buffer
	if err := ensureInstalled(root, &out, &out); err == nil || !strings.Contains(err.Error(), "Vite") {
		t.Errorf("got %v", err)
	}
}

// In CI, which installs in a step of its own, a missing node_modules fails with the command.
func TestEnsureInstalledInCINamesTheInstallCommand(t *testing.T) {
	called := installingPnpm(t, true)
	t.Setenv("CI", "true")
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "package.json"), "{}")
	var out bytes.Buffer
	err := ensureInstalled(root, &out, &out)
	if err == nil || !strings.Contains(err.Error(), "\n\tpnpm install --frozen-lockfile") || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("got %v, want a message ending in the install command", err)
	}
	if _, err := os.Stat(called); !os.IsNotExist(err) {
		t.Error("CI installed")
	}
}

// An app without pages has no package.json and needs no Node. An installed app passes, also when
// Vite sits in a node_modules above the app, as in a workspace. Nothing is installed for either.
func TestEnsureInstalledLeavesOtherAppsAlone(t *testing.T) {
	t.Setenv("CI", "")
	called := installingPnpm(t, true)
	var out bytes.Buffer
	if err := ensureInstalled(t.TempDir(), &out, &out); err != nil {
		t.Errorf("no package.json: %v", err)
	}
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "package.json"), "{}")
	writeFile(t, filepath.Join(root, "node_modules", "vite", "package.json"), `{"version":"1.0.0"}`)
	if err := ensureInstalled(root, &out, &out); err != nil {
		t.Errorf("installed: %v", err)
	}
	ws := t.TempDir()
	writeFile(t, filepath.Join(ws, "node_modules", "vite", "package.json"), `{"version":"1.0.0"}`)
	writeFile(t, filepath.Join(ws, "app", "package.json"), "{}")
	if err := ensureInstalled(filepath.Join(ws, "app"), &out, &out); err != nil {
		t.Errorf("workspace: %v", err)
	}
	if _, err := os.Stat(called); !os.IsNotExist(err) || out.Len() > 0 {
		t.Errorf("installed although nothing was missing:\n%s", out.String())
	}
}

// In CI tifa build and tifa dev stop on the missing packages before they analyze or start anything.
func TestBuildAndDevStopOnMissingPackagesInCI(t *testing.T) {
	t.Setenv("CI", "true")
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "package.json"), "{}")
	for name, run := range map[string]func() error{
		"build": func() error {
			c := newBuildCmd()
			c.SetArgs([]string{"--dir", root})
			return c.Execute()
		},
		"dev": func() error {
			c := newDevCmd()
			c.SetArgs([]string{"--dir", root, "--addr", "127.0.0.1:0"})
			return c.Execute()
		},
	} {
		if err := run(); err == nil || !strings.Contains(err.Error(), "\n\tpnpm install") {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

// GOOS and GOARCH describe the program that tifa build makes, not the tools that build it. With
// GOOS=linux tifa build on a Mac, the prepare script of the app runs go tool tifa gen through
// pnpm, which must build a tifa for the Mac.
func TestEnsureInstalledRunsThePackageManagerWithoutTheBuildTarget(t *testing.T) {
	t.Setenv("CI", "")
	bin := t.TempDir()
	seen := filepath.Join(bin, "seen")
	script := "#!/bin/sh\necho \"goos=$GOOS goarch=$GOARCH goarm=$GOARM keep=$KEEP\" > '" + seen + "'\nmkdir -p node_modules/vite && echo '{\"version\":\"8.3.4\"}' > node_modules/vite/package.json\n"
	if runtime.GOOS == "windows" {
		t.Skip("the fake pnpm is a shell script")
	}
	if err := os.WriteFile(filepath.Join(bin, "pnpm"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GOOS", "linux")
	t.Setenv("GOARCH", "amd64")
	t.Setenv("GOARM", "7")
	t.Setenv("KEEP", "yes")
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "package.json"), "{}")
	var out bytes.Buffer
	if err := ensureInstalled(root, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if got, want := strings.TrimSpace(readText(t, seen)), "goos= goarch= goarm= keep=yes"; got != want {
		t.Errorf("pnpm saw %q, want %q", got, want)
	}
}
