package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

// fakeTifa writes a module that stands in for a downloaded tifa, with docs in every shape the
// index has to handle, and returns its folder.
func fakeTifa(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module github.com/liustack/tifa\n\ngo 1.27.0\n")
	docs := filepath.Join(dir, "docs")
	writeFile(t, filepath.Join(docs, "app.md"), "---\nsummary: 'Writing an app: layout, routes and pages'\naudience: app\nread_when:\n  - Writing a page\n  - \"Adding a route\"\n---\n\n# App\n")
	writeFile(t, filepath.Join(docs, "config.md"), "---\nsummary: Settings\naudience: app\nread_when: [Changing a setting, 'Reading tifa.yaml']\nsomething_else: 1\n---\n")
	writeFile(t, filepath.Join(docs, "guides", "index.md"), "---\ntitle: Guides\norder: 3\naudience: app\n---\n\n# Guides\n")
	writeFile(t, filepath.Join(docs, "no-front-matter.md"), "# Nothing\n")
	writeFile(t, filepath.Join(docs, "research", "idea.md"), "---\nsummary: Idea\n---\n")
	writeFile(t, filepath.Join(docs, "studies", "speed.md"), "---\nsummary: 'How fast it is'\naudience: dev\n---\n")
	writeFile(t, filepath.Join(docs, "studies-2.md"), "---\nsummary: Sorted by path\naudience: dev\nread_when:\n  - Checking the order\nother:\n  - not a read_when item\n---\n")
	return dir
}

// fakeApp writes an app whose go.mod replaces tifa with the module in tifaDir.
func fakeApp(t *testing.T, tifaDir string) string {
	t.Helper()
	app := t.TempDir()
	writeFile(t, filepath.Join(app, "go.mod"), "module example.com/app\n\ngo 1.27.0\n\nrequire github.com/liustack/tifa v0.0.0\n\nreplace github.com/liustack/tifa => "+tifaDir+"\n")
	return app
}

func TestDocsIndexListsSummaryAndWhenToRead(t *testing.T) {
	index, warnings, err := docsIndex(fakeTifa(t))
	if err != nil {
		t.Fatal(err)
	}
	want := `docs/app.md - Writing an app: layout, routes and pages
  Read when: Writing a page | Adding a route
docs/config.md - Settings
  Read when: Changing a setting | Reading tifa.yaml
docs/studies-2.md - Sorted by path
  Read when: Checking the order
docs/studies/speed.md - How fast it is
`
	if index != want {
		t.Errorf("index:\n%s\nwant:\n%s", index, want)
	}
	if len(warnings) != 1 || warnings[0] != "docs/no-front-matter.md has no front matter summary" {
		t.Errorf("warnings %q", warnings)
	}
}

// The index reads the docs the way scripts/docs-list.sh does, so an agent in an app sees what an
// agent in the tifa repository sees.
func TestDocsIndexMatchesDocsListScript(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	root := filepath.Join("..", "..")
	script, err := exec.Command(bash, filepath.Join(root, "scripts", "docs-list.sh")).Output()
	if err != nil {
		t.Fatal(err)
	}
	want, _, found := strings.Cut(string(script), "\nReminder:")
	if !found {
		t.Fatalf("docs-list.sh printed no reminder:\n%s", script)
	}
	got, warnings, err := docsIndex(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings %q", warnings)
	}
	if got != want {
		t.Errorf("index differs from docs-list.sh\n--- docs\n%s\n--- script\n%s", got, want)
	}
}

// tifa docs prints where the docs of the tifa module the app uses are, also when go.mod replaces
// the module with a folder, and then the index.
func TestDocsPrintsTheDocsOfTheModuleTheAppUses(t *testing.T) {
	tifaDir := fakeTifa(t)
	app := fakeApp(t, tifaDir)
	out, stderr, err := run(t, "docs", "--dir", app)
	if err != nil {
		t.Fatalf("docs: %v\n%s", err, stderr)
	}
	for _, want := range []string{
		"github.com/liustack/tifa v0.0.0",
		"Docs: " + filepath.Join(tifaDir, "docs"),
		"docs/app.md - Writing an app: layout, routes and pages\n",
		"docs/config.md - Settings\n",
		"2 more docs are about developing tifa itself: run `go tool tifa docs --all`",
		"`go tool tifa docs --when`",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the output has no %q:\n%s", want, out)
		}
	}
	for _, not := range []string{"Read when", "Sorted by path", "How fast it is", "Chinese version", "Old", "Idea", "no-front-matter"} {
		if strings.Contains(out, not) {
			t.Errorf("the output has %q:\n%s", not, out)
		}
	}
	if !strings.Contains(stderr, "docs/no-front-matter.md has no front matter summary") {
		t.Errorf("no warning for the doc without front matter:\n%s", stderr)
	}
}

func TestDocsNeedsTifaInGoMod(t *testing.T) {
	app := t.TempDir()
	writeFile(t, filepath.Join(app, "go.mod"), "module example.com/app\n\ngo 1.27.0\n")
	_, _, err := run(t, "docs", "--dir", app)
	if err == nil || !strings.Contains(err.Error(), "github.com/liustack/tifa") {
		t.Errorf("an app that does not require tifa: %v", err)
	}
}

func TestModuleWithoutDownloadedFilesSaysWhatToRun(t *testing.T) {
	_, err := parseModule([]byte(`{"Path": "github.com/liustack/tifa", "Version": "v1.2.3"}`))
	if err == nil || !strings.Contains(err.Error(), "go mod download github.com/liustack/tifa") {
		t.Errorf("a module with no Dir: %v", err)
	}
}

func TestDocsAllAndWhenListEverythingWithTheReadWhenLines(t *testing.T) {
	app := fakeApp(t, fakeTifa(t))
	out, stderr, err := run(t, "docs", "--dir", app, "--all", "--when")
	if err != nil {
		t.Fatalf("docs --all --when: %v\n%s", err, stderr)
	}
	for _, want := range []string{
		"For writing an app:\n",
		"docs/app.md - Writing an app: layout, routes and pages\n  Read when: Writing a page | Adding a route\n",
		"For developing tifa itself:\n",
		"docs/studies/speed.md - How fast it is\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the output has no %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "--all") {
		t.Errorf("the output points at --all although it lists everything:\n%s", out)
	}
}

// A tifa from before the audience field has no doc that says who it is for, and every doc is listed.
func TestDocsListsEveryDocWhenNoDocHasAnAudience(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module github.com/liustack/tifa\n\ngo 1.27.0\n")
	writeFile(t, filepath.Join(dir, "docs", "a.md"), "---\nsummary: First\n---\n")
	writeFile(t, filepath.Join(dir, "docs", "b.md"), "---\nsummary: Second\n---\n")
	out, stderr, err := run(t, "docs", "--dir", fakeApp(t, dir))
	if err != nil {
		t.Fatalf("docs: %v\n%s", err, stderr)
	}
	if !strings.Contains(out, "docs/a.md - First\n") || !strings.Contains(out, "docs/b.md - Second\n") || strings.Contains(out, "developing tifa") {
		t.Errorf("output:\n%s", out)
	}
}

// Every doc of this repository is for app authors or for people who develop Tifa, so tifa docs
// lists it in one of the two groups. A new doc without an audience fails here and in
// scripts/docs-list.sh --check.
func TestEveryDocHasAnAudience(t *testing.T) {
	docs, warnings, err := readDocs(filepath.Join("..", ".."), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings %q", warnings)
	}
	for _, d := range docs {
		if d.audience != audienceApp && d.audience != audienceDev {
			t.Errorf("%s has audience %q, want %q or %q", d.path, d.audience, audienceApp, audienceDev)
		}
	}
}

// The front matter of every doc is YAML that a YAML parser reads, whatever the readers of Tifa
// (tifa docs and scripts/docs-list.sh) accept. A read_when item that starts with a backtick is a
// plain scalar YAML does not allow, and a tool that parses the files with a real parser fails on it.
func TestDocFrontMatterIsValidYAML(t *testing.T) {
	root := filepath.Join("..", "..", "docs")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".md" {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := string(data)
		if !strings.HasPrefix(text, "---\n") {
			return nil
		}
		block, _, closed := strings.Cut(text[len("---\n"):], "\n---\n")
		if !closed {
			t.Errorf("%s: the front matter is not closed with ---", path)
			return nil
		}
		var meta map[string]any
		if err := yaml.Unmarshal([]byte(block), &meta); err != nil {
			t.Errorf("%s: the front matter is not valid YAML: %v", path, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Every app doc and its Chinese partner have a description: the line tifago.com shows under the
// title and gives search engines and link previews. It says what the reader can do once they have
// read the doc, short enough that a search result shows it whole. The summary stays what agents
// read to find a doc.
func TestEveryAppDocHasADescription(t *testing.T) {
	docs, _, err := readDocs(filepath.Join("..", ".."), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range docs {
		if d.audience != audienceApp {
			continue
		}
		zh := strings.TrimSuffix(d.path, ".md") + ".zh-CN.md"
		for _, c := range []struct {
			path     string
			min, max int
		}{{d.path, 70, 160}, {zh, 25, 80}} {
			description := docDescription(t, filepath.Join("..", "..", filepath.FromSlash(c.path)))
			if description == "" {
				t.Errorf("%s has no description in its front matter", c.path)
				continue
			}
			if n := utf8.RuneCountInString(description); n < c.min || n > c.max {
				t.Errorf("%s: the description has %d characters, want %d to %d: %q", c.path, n, c.min, c.max, description)
			}
			// The site shows it as plain text, in the page and in search results.
			if strings.Contains(description, "`") {
				t.Errorf("%s: the description has a backtick, which the page would show as it is: %q", c.path, description)
			}
			if c.path == zh && strings.ContainsAny(description, "；;—–") {
				t.Errorf("%s: the description has a semicolon or a dash: %q", c.path, description)
			}
		}
	}
}

// docDescription is the description in the front matter of the doc at path, "" without one.
func docDescription(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	block, _, _ := strings.Cut(strings.TrimPrefix(string(data), "---\n"), "\n---\n")
	var meta struct {
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal([]byte(block), &meta); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return meta.Description
}
