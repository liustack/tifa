package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// withOnPath makes lookPath find only the programs named.
func withOnPath(t *testing.T, names ...string) {
	old := lookPath
	lookPath = func(name string) (string, error) {
		for _, n := range names {
			if n == name {
				return "/usr/bin/" + name, nil
			}
		}
		return "", exec.ErrNotFound
	}
	t.Cleanup(func() { lookPath = old })
}

// An existing app is installed with the package manager of its lock file, else the one
// packageManager of package.json names, else pnpm when it is on PATH and npm when it is not. The
// lock file of yarn is refused.
func TestAppPackageManager(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
		path  []string
		want  packageManager
	}{
		{"pnpm lock", map[string]string{"pnpm-lock.yaml": ""}, []string{"npm"}, pnpm},
		{"npm lock", map[string]string{"package-lock.json": "{}"}, []string{"pnpm", "npm"}, npm},
		{"both locks", map[string]string{"pnpm-lock.yaml": "", "package-lock.json": "{}"}, nil, pnpm},
		{"packageManager npm", map[string]string{"package.json": `{"packageManager":"npm@11.6.2"}`}, []string{"pnpm", "npm"}, npm},
		{"packageManager pnpm", map[string]string{"package.json": `{"packageManager":"pnpm@10.33.0"}`}, []string{"npm"}, pnpm},
		{"nothing, pnpm on PATH", map[string]string{"package.json": "{}"}, []string{"pnpm", "npm"}, pnpm},
		{"nothing, npm only", map[string]string{"package.json": "{}"}, []string{"npm"}, npm},
		{"yarn", map[string]string{"yarn.lock": ""}, []string{"pnpm", "npm"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withOnPath(t, tc.path...)
			root := t.TempDir()
			for name, content := range tc.files {
				writeFile(t, filepath.Join(root, name), content)
			}
			got, err := appPackageManager(root)
			if tc.want == "" && (err == nil || !strings.Contains(err.Error(), "yarn.lock")) || tc.want != "" && (err != nil || got != tc.want) {
				t.Errorf("got %q, %v, want %q", got, err, tc.want)
			}
		})
	}
}

// The notes of an app that names no package manager keep the one AGENTS.md has, whatever is on
// PATH, so a CI machine without pnpm sees the notes the developer wrote. Without either they name
// pnpm.
func TestNotesPackageManagerIgnoresPath(t *testing.T) {
	withOnPath(t, "npm")
	root := t.TempDir()
	if got, err := notesPackageManager(root); err != nil || got != pnpm {
		t.Errorf("no AGENTS.md: got %q, %v, want pnpm", got, err)
	}
	writeFile(t, filepath.Join(root, "AGENTS.md"), "| Command | What it does |\n| --- | --- |\n| `npm install` | Install |\n")
	withOnPath(t, "pnpm")
	if got, err := notesPackageManager(root); err != nil || got != npm {
		t.Errorf("AGENTS.md names npm: got %q, %v, want npm", got, err)
	}
}

// installing puts a program name on PATH that writes its arguments into the file it returns and
// installs a Vite into the node_modules of the folder it runs in.
func installing(t *testing.T, name string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake package manager is a shell script")
	}
	bin := t.TempDir()
	called := filepath.Join(bin, "called")
	script := "#!/bin/sh\necho \"$@\" > '" + called + "'\nmkdir -p node_modules/vite && echo '{\"version\":\"8.3.4\"}' > node_modules/vite/package.json\n"
	if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return called
}

// An app with package-lock.json installs with npm ci on a developer's machine, and in CI the
// message names npm ci.
func TestEnsureInstalledWithNpm(t *testing.T) {
	t.Setenv("CI", "")
	called := installing(t, "npm")
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "package.json"), "{}")
	writeFile(t, filepath.Join(root, "package-lock.json"), "{}")
	var out bytes.Buffer
	if err := ensureInstalled(root, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if got := strings.TrimSpace(readText(t, called)); got != "ci" || !strings.Contains(out.String(), "==> npm ci\n") {
		t.Errorf("npm ran with %q:\n%s", got, out.String())
	}
	t.Setenv("CI", "true")
	if err := ensureInstalled(t.TempDir(), &out, &out); err != nil {
		t.Errorf("no package.json in CI: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(root, "node_modules")); err != nil {
		t.Fatal(err)
	}
	if err := ensureInstalled(root, &out, &out); err == nil || !strings.HasSuffix(err.Error(), "\n\tnpm ci") {
		t.Errorf("in CI: %v", err)
	}
}

// The deploy workflow of an npm app installs with npm ci, and one without a lock file is refused
// with the install command of its package manager.
func TestDeployWorkflowWithNpm(t *testing.T) {
	root := githubApp(t, "", nil)
	writeFile(t, filepath.Join(root, "package.json"), `{"packageManager":"npm@11.6.2"}`)
	if _, err := workflowSpec(deployTarget{root: root}, "main", "", connDirect); err == nil || !strings.Contains(err.Error(), "no package-lock.json: run npm install") {
		t.Errorf("no lock file: %v", err)
	}
	writeFile(t, filepath.Join(root, "package-lock.json"), "{}")
	s, err := workflowSpec(deployTarget{root: root}, "main", "", connDirect)
	if err != nil {
		t.Fatal(err)
	}
	text := githubWorkflow(s)
	if !strings.Contains(text, "run: npm ci --ignore-scripts") || !strings.Contains(text, "cache: npm") || strings.Contains(text, "pnpm") {
		t.Errorf("npm workflow:\n%s", text)
	}
}
