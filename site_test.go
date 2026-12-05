package tifa

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadSiteURL(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":             "module x\n",
		"tifa.yaml":          "site:\n  url: https://example.com/\n",
		"app/store/pkg/x.go": "package pkg\n",
	} {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sub := filepath.Join(root, "app", "store", "pkg")
	// Not set, as in go test: tifa.yaml of the module of the current folder, without the slash.
	if got := readSiteURL("", sub); got != "https://example.com" {
		t.Errorf("not set: %q", got)
	}
	// Set by tifa build: what it says, whatever the file says.
	if got := readSiteURL("url:https://other.example", sub); got != "https://other.example" {
		t.Errorf("set: %q", got)
	}
	if got := readSiteURL("url:https://other.example/", sub); got != "https://other.example" {
		t.Errorf("set with a slash: %q", got)
	}
	// Set and empty is an app without site.url, not a reason to read the file.
	if got := readSiteURL("url:", sub); got != "" {
		t.Errorf("set and empty: %q", got)
	}
	// No module.
	if got := readSiteURL("", t.TempDir()); got != "" {
		t.Errorf("no module: %q", got)
	}
	// A module without site.url, and one whose tifa.yaml does not load.
	if err := os.WriteFile(filepath.Join(root, "tifa.yaml"), []byte("server:\n  addr: :1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readSiteURL("", sub); got != "" {
		t.Errorf("no site.url: %q", got)
	}
	if err := os.WriteFile(filepath.Join(root, "tifa.yaml"), []byte("site:\n  url: not a url\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readSiteURL("", sub); got != "" {
		t.Errorf("invalid site.url: %q", got)
	}
}

func TestSiteURLReadsTheFlagOnce(t *testing.T) {
	siteURLOnce.Do(func() {})
	siteURL = "https://example.com"
	if got := SiteURL(); got != "https://example.com" {
		t.Errorf("SiteURL() = %q", got)
	}
}
