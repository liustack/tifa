package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/liustack/tifa/internal/config"
)

// devAppMarker is one app of TestDevSeveralApps: the page it edits and the text it puts there.
type devAppMarker struct {
	name, module, file, path, old string
	run                           *devRun
	dir                           string
	marker                        string
}

// markerTest is a test of an app that renders path with tifatest.StartPages and wants its own
// marker in the page and none of the others.
func markerTest(module, path, want string, others []string) string {
	quoted := func(s []string) string {
		var b strings.Builder
		for _, o := range s {
			fmt.Fprintf(&b, "%q, ", o)
		}
		return b.String()
	}
	return fmt.Sprintf(`package tifacheck_test

import (
	"io"
	"strings"
	"testing"

	"%s/.tifa/tifaapp"
	"github.com/liustack/tifa/tifatest"
)

func TestMarker(t *testing.T) {
	srv := tifatest.StartPages(t, tifaapp.App)
	res, err := srv.Client().Get(srv.URL + %q)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || !strings.Contains(string(body), %q) {
		t.Errorf("want 200 with %%q, got %%d:\n%%s", %q, res.StatusCode, body)
	}
	for _, other := range []string{%s} {
		if strings.Contains(string(body), other) {
			t.Errorf("the page has %%q of another app:\n%%s", other, body)
		}
	}
}
`, module, path, want, want, quoted(others))
}

// Three apps under tifa dev on one machine at once: each page, each edit, each module Vite serves
// and each go test with tifatest.StartPages reaches the tifa dev, the dev server and the app of
// its own app. A build.json left by a tifa dev that stopped, whose runner address now answers for
// another app's tifa dev, fails the test of its app and says its tifa dev is not running, and
// never renders the modules of the other app.
func TestDevSeveralApps(t *testing.T) {
	skipUnlessEnabled(t)
	apps := []*devAppMarker{
		{name: "pages", module: "example.com/pagestest", file: "app/page.tsx", path: "/", old: "North shop"},
		{name: "tailwind", module: "example.com/tailwindtest", file: "app/page.tsx", path: "/", old: "Release notes"},
		{name: "i18n", module: "example.com/i18ntest", file: "app/projects/page.tsx", path: "/projects", old: "projects go="},
	}
	for _, a := range apps {
		a.dir = copyApp(t, a.name)
	}
	for _, a := range apps {
		a.run = startDev(t, a.dir)
		go func() { // keep the status channel from filling up
			for range a.run.statuses {
			}
		}()
	}
	for _, a := range apps {
		a.run.waitLog(t, 0, ready)
	}
	markers := func(round int) {
		marks := make([]int, len(apps))
		// The edits land at once, so the three bundle steps and dev servers work side by side.
		for i, a := range apps {
			next := fmt.Sprintf(" %s-mark-%d", a.name, round)
			marks[i] = a.run.edit(t, a.file, a.old, a.old+next)
			a.old, a.marker = a.old+next, strings.TrimSpace(next)
		}
		for i, a := range apps {
			if out := a.run.waitLog(t, marks[i], ready); buildFailed.MatchString(out) {
				t.Fatalf("%s: edit %d failed:\n%s", a.name, round, out)
			}
		}
	}
	others := func(a *devAppMarker) (o []string) {
		for _, b := range apps {
			if b != a {
				o = append(o, b.name+"-mark-")
			}
		}
		return o
	}
	check := func() {
		for _, a := range apps {
			for _, url := range []string{a.run.base + a.path, a.run.base + "/__tifa/vite/" + a.file} {
				status, _, body := get(t, url)
				if status != 200 || !strings.Contains(body, a.marker) {
					t.Fatalf("%s: GET %s: %d, want 200 with %q:\n%.600s\n%s", a.name, url, status, a.marker, body, a.run.log)
				}
				for _, other := range others(a) {
					if strings.Contains(body, other) {
						t.Fatalf("%s: GET %s has %q of another app:\n%.600s", a.name, url, other, body)
					}
				}
			}
		}
	}
	goTest := func(a *devAppMarker) (string, error) {
		write(t, filepath.Join(a.dir, "tifacheck", "marker_test.go"), markerTest(a.module, a.path, a.marker, others(a)))
		cmd := exec.Command("go", "test", "-count=1", "./tifacheck/")
		cmd.Dir = a.dir
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	for round := 1; round <= 3; round++ {
		markers(round)
		check()
	}
	for _, a := range apps {
		if out, err := goTest(a); err != nil {
			t.Fatalf("%s: go test while the three tifa devs run: %v\n%s", a.name, err, out)
		}
	}
	// One more edit each: the tests of the apps see it.
	markers(4)
	check()
	for _, a := range apps {
		if out, err := goTest(a); err != nil {
			t.Fatalf("%s: go test after the edits: %v\n%s", a.name, err, out)
		}
	}

	if !devRunnerMode() {
		return
	}
	// tifa dev of the tailwind app stops, and the runner address in its build.json is now that of
	// the pages app's tifa dev, as when that one took the port after.
	tw, pages := apps[1], apps[0]
	release, err := interruptDev(tw.run.cmd.Process)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := <-tw.run.exited; err != nil {
		t.Fatalf("tifa dev exited with %v\n%s", err, tw.run.log)
	}
	addr := devBuildOf(t, pages.dir).Dev.Runner.Addr
	file := filepath.Join(tw.dir, ".tifa", "dist", "build.json")
	var b map[string]any
	readJSON(t, file, &b)
	b["dev"].(map[string]any)["runner"].(map[string]any)["addr"] = addr
	data, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := goTest(tw)
	if err == nil || !strings.Contains(out, "the tifa dev of this app is not running") || !strings.Contains(out, addr) {
		t.Fatalf("go test with the runner address of another app's tifa dev: %v\n%s", err, out)
	}
	if strings.Contains(out, "North shop") || strings.Contains(out, pages.marker) {
		t.Fatalf("go test rendered the pages app:\n%s", out)
	}
	// The pages app goes on.
	if out, err := goTest(pages); err != nil {
		t.Fatalf("pages: go test after the other tifa dev stopped: %v\n%s", err, out)
	}
}

// devBuildOf reads the dev field of the build.json tifa dev wrote in dir.
func devBuildOf(t *testing.T, dir string) (b struct {
	Dev struct {
		Runner struct{ Addr, Token string }
	}
}) {
	t.Helper()
	readJSON(t, filepath.Join(dir, ".tifa", "dist", "build.json"), &b)
	if b.Dev.Runner.Addr == "" {
		t.Fatalf("the build.json of %s has no runner address", dir)
	}
	return b
}

// devRunnerMode reports whether the tests run tifa dev with the module runner, see devArgs.
func devRunnerMode() bool {
	if ssr := os.Getenv("TIFA_E2E_DEV_SSR"); ssr != "" {
		return ssr == "runner"
	}
	return config.Default().Dev.SSR == "runner"
}

// devArgs is the command line args of tifa with --ssr added after dev when the environment
// variable TIFA_E2E_DEV_SSR names the server render the tests run tifa dev with, runner or bundle.
// Without it tifa dev runs as it does by default. The commands under dev, such as dev stop, are left
// as they are.
func devArgs(t *testing.T, args ...string) []string {
	t.Helper()
	ssr := os.Getenv("TIFA_E2E_DEV_SSR")
	switch {
	case ssr != "" && ssr != "runner" && ssr != "bundle":
		t.Fatalf("TIFA_E2E_DEV_SSR=%q: use runner or bundle", ssr)
	case ssr == "" || len(args) == 0 || args[0] != "dev" || len(args) > 1 && !strings.HasPrefix(args[1], "-"):
		return args
	}
	return slices.Concat([]string{"dev", "--ssr=" + ssr}, args[1:])
}
