package tifatest_test

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/liustack/tifa"
	"github.com/liustack/tifa/server"
	"github.com/liustack/tifa/tifatest"
)

// Start runs the app in an empty folder, and tifa.Languages reads the languages from the folder of
// the first call, once for the test binary. A first call in OnStart or in a handler found nothing
// there, and the app had no language for the rest of the binary. The test runs in a process of its
// own, in a folder whose app has two languages, so that nothing called tifa.Languages before.
func TestLanguagesInTheAppThatStartRuns(t *testing.T) {
	if os.Getenv("TIFATEST_LANGUAGES_CHILD") == "" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		c := exec.Command(exe, "-test.run=^TestLanguagesInTheAppThatStartRuns$", "-test.count=1")
		c.Dir = filepath.Join("testdata", "languagesapp", "app")
		c.Env = append(os.Environ(), "TIFATEST_LANGUAGES_CHILD=1")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	want := []string{"zh", "en"}
	var atStart []string
	app := server.App{
		Hooks: server.Hooks{OnStart: func(context.Context) error {
			atStart = tifa.Languages()
			return nil
		}},
		Routes: []server.Route{{ID: "app/languages/route", Path: "/languages", GET: func(c *tifa.Ctx) error {
			return c.Text(200, strings.Join(tifa.Languages(), ","))
		}}},
	}
	srv := tifatest.Start(t, app)
	res, err := srv.Client().Get(srv.URL + "/languages")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if !slices.Equal(atStart, want) || string(body) != strings.Join(want, ",") {
		t.Errorf("tifa.Languages() is %q in OnStart and %q in a handler, want %q", atStart, body, want)
	}
}
