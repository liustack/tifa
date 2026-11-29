package tifatest_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/liustack/tifa/internal/analyze"
	"github.com/liustack/tifa/internal/codegen"
	"github.com/liustack/tifa/server"
	"github.com/liustack/tifa/tifatest"
	"github.com/spf13/cobra"
)

// The app runs in an empty folder of its own, so a file it makes with a relative path, such as
// the database whose path the test did not set, stays out of the package and is new for each
// test. The test goes back to its folder when it ends.
func TestStartRunsTheAppInAnEmptyFolder(t *testing.T) {
	pkg, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	var startedIn string
	app := server.App{Hooks: server.Hooks{OnStart: func(context.Context) error {
		if _, err := os.Stat("app.db"); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("app.db is there before the app made it: %v", err)
		}
		startedIn, _ = os.Getwd()
		return os.WriteFile("app.db", nil, 0o600)
	}}}
	t.Run("start", func(t *testing.T) {
		tifatest.Start(t, app)
		if startedIn == pkg {
			t.Errorf("OnStart ran in the folder of the package, %s", pkg)
		}
		if _, err := os.Stat(filepath.Join(pkg, "app.db")); !errors.Is(err, fs.ErrNotExist) {
			_ = os.Remove(filepath.Join(pkg, "app.db"))
			t.Errorf("the app wrote app.db in the folder of the package: %v", err)
		}
	})
	// A second test starts in a new empty folder.
	t.Run("again", func(t *testing.T) { tifatest.Start(t, app) })
	if wd, _ := os.Getwd(); wd != pkg {
		t.Errorf("after the test the folder is %s, want %s", wd, pkg)
	}
}

// What tifatest finds from the folder of the test, the root of the app, it still finds once Start
// moved the app to its own folder.
func TestCommandAfterStartFindsTheApp(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("testdata", "requestapp"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := analyze.Analyze(root)
	if err != nil {
		t.Fatal(err)
	}
	fp, err := codegen.AppFingerprint(root, m)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(root, "app", "hello"))
	app := signInApp()
	app.Fingerprint = fp
	app.Hooks.OnCommand = func(root *cobra.Command) {
		root.AddCommand(&cobra.Command{Use: "noop", RunE: func(*cobra.Command, []string) error { return nil }})
	}
	tifatest.Start(t, app)
	if _, err := tifatest.Command(t, app, "noop"); err != nil {
		t.Errorf("noop: %v", err)
	}
}
