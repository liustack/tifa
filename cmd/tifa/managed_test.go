package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeInstaller puts a pnpm on PATH that writes its arguments into the file it returns, and fails
// when fail is set.
func fakeInstaller(t *testing.T, fail bool) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake pnpm is a shell script")
	}
	bin := t.TempDir()
	called := filepath.Join(bin, "called")
	script := "#!/bin/sh\necho \"$@\" > '" + called + "'\n"
	if fail {
		script += "exit 3\n"
	}
	if err := os.WriteFile(filepath.Join(bin, "pnpm"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return called
}

// On a developer's machine, tifa check writes the skill and the managed block of AGENTS.md again
// when they are out of date, says which files it wrote, and passes.
func TestCheckBringsTheAgentFilesAlong(t *testing.T) {
	t.Setenv("CI", "")
	dir := apiApp(t)
	if _, _, err := run(t, "agents", "--dir", dir); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(dir, ".claude", "skills", "tifa", "SKILL.md")
	want := readText(t, skill)
	writeFile(t, skill, "old")
	out, _, err := run(t, "check", "--dir", dir)
	if err != nil || !strings.Contains(out, ".claude/skills/tifa/SKILL.md: updated for this Tifa\n") || strings.Contains(out, "Run: go tool tifa agents") {
		t.Fatalf("stale skill: %v\n%s", err, out)
	}
	if readText(t, skill) != want {
		t.Error("SKILL.md was not written again")
	}
}

// An app that has neither the skill nor the block gets neither.
func TestBringAlongLeavesAnAppWithoutAgentFilesAlone(t *testing.T) {
	t.Setenv("CI", "")
	dir := existingApp(t, nil)
	var out bytes.Buffer
	if err := bringAlong(dir, &out, &out); err != nil || out.Len() > 0 {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "AGENTS.md")); !os.IsNotExist(err) {
		t.Errorf("AGENTS.md: %v, want none", err)
	}
}

// In CI the files stay as committed, and the run fails with the files and the command to run.
func TestBringAlongInCIFailsOnStaleAgentFiles(t *testing.T) {
	t.Setenv("CI", "")
	dir := existingApp(t, nil)
	if _, _, err := run(t, "agents", "--dir", dir); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(dir, ".claude", "skills", "tifa", "SKILL.md")
	writeFile(t, skill, "old")
	t.Setenv("CI", "true")
	var out bytes.Buffer
	err := bringAlong(dir, &out, &out)
	if err == nil || !strings.Contains(err.Error(), ".claude/skills/tifa/SKILL.md") || !strings.Contains(err.Error(), "go tool tifa check") {
		t.Errorf("got %v", err)
	}
	if readText(t, skill) != "old" {
		t.Error("CI wrote SKILL.md")
	}
}

// On a developer's machine, versions behind the pins of this Tifa are set and installed, and the
// rest of package.json stays. Nothing runs when the versions are those of this Tifa.
func TestBringAlongSetsPinsAndInstalls(t *testing.T) {
	t.Setenv("CI", "")
	called := fakeInstaller(t, false)
	dir := existingApp(t, map[string]string{"package.json": appPackageJSON, "pnpm-lock.yaml": ""})
	var out bytes.Buffer
	if err := bringAlong(dir, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	pins, err := pinnedPackages()
	if err != nil {
		t.Fatal(err)
	}
	text := readText(t, filepath.Join(dir, "package.json"))
	for _, name := range []string{"@tanstack/react-router", "react", "typescript"} {
		if !strings.Contains(text, `"`+name+`": "`+pins[name]+`"`) {
			t.Errorf("package.json has no %s %s:\n%s", name, pins[name], text)
		}
		if !strings.Contains(out.String(), "package.json: "+name+" ") {
			t.Errorf("no line for %s:\n%s", name, out.String())
		}
	}
	if !strings.Contains(text, `"zod": "3.0.0"`) || !strings.Contains(text, `"react-dom": "^19.2.0"`) {
		t.Errorf("other versions changed:\n%s", text)
	}
	if got := strings.TrimSpace(readText(t, called)); got != "install" {
		t.Errorf("pnpm ran with %q, want install", got)
	}
	if err := os.Remove(called); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := bringAlong(dir, &out, &out); err != nil || out.Len() > 0 {
		t.Errorf("second run: %v\n%s", err, out.String())
	}
	if _, err := os.Stat(called); !os.IsNotExist(err) {
		t.Error("the second run installed again")
	}
}

// A failed install says that package.json was already set.
func TestBringAlongReportsAFailedInstall(t *testing.T) {
	t.Setenv("CI", "")
	fakeInstaller(t, true)
	dir := existingApp(t, map[string]string{"package.json": appPackageJSON, "pnpm-lock.yaml": ""})
	var out bytes.Buffer
	if err := bringAlong(dir, &out, &out); err == nil || !strings.Contains(err.Error(), "pnpm install failed") {
		t.Errorf("got %v", err)
	}
}

// In CI package.json stays as committed, nothing is installed, and the error names each package.
func TestBringAlongInCIFailsOnOldPins(t *testing.T) {
	called := fakeInstaller(t, false)
	t.Setenv("CI", "true")
	dir := existingApp(t, map[string]string{"package.json": appPackageJSON, "pnpm-lock.yaml": ""})
	var out bytes.Buffer
	err := bringAlong(dir, &out, &out)
	if err == nil || !strings.Contains(err.Error(), "react 19.2.0") || !strings.Contains(err.Error(), "@tanstack/react-router 1.100.0") {
		t.Errorf("got %v", err)
	}
	if readText(t, filepath.Join(dir, "package.json")) != appPackageJSON {
		t.Error("CI changed package.json")
	}
	if _, err := os.Stat(called); !os.IsNotExist(err) {
		t.Error("CI installed")
	}
}

func TestInCI(t *testing.T) {
	for value, want := range map[string]bool{"": false, "true": true, "1": true, "false": false, "0": false} {
		t.Setenv("CI", value)
		if inCI() != want {
			t.Errorf("CI=%q: inCI() = %t", value, !want)
		}
	}
}

// An app with pnpm-lock.yaml and no pnpm on PATH stops with how to install pnpm: npm would write
// another lock file.
func TestBringAlongNamesHowToInstallPnpm(t *testing.T) {
	t.Setenv("CI", "")
	old := lookPath
	lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	t.Cleanup(func() { lookPath = old })
	dir := existingApp(t, map[string]string{"package.json": appPackageJSON, "pnpm-lock.yaml": "lockfileVersion: '9.0'\n"})
	var out bytes.Buffer
	if err := bringAlong(dir, &out, &out); !errors.Is(err, errNoPnpm) {
		t.Errorf("got %v, want %v", err, errNoPnpm)
	}
}
