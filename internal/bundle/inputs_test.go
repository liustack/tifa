package bundle

import (
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// inputs.json records the modules of the bundle inside the root, the project files, the public
// files and the content, and ChangedInputs names those that changed or are gone since.
func TestInputsNameTheChangedFiles(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"app/page.tsx":        "page",
		"components/nav.tsx":  "nav",
		"package.json":        "{}",
		"tifa.yaml":           "",
		"public/logo.svg":     "<svg/>",
		"content/blog/a.md":   "# A",
		"node_modules/x/x.js": "x",
		"README.md":           "not read by the build",
	}
	for name, data := range files {
		writeFile(t, filepath.Join(root, name), data)
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.ts")
	writeFile(t, outside, "o")
	modules := []string{filepath.Join(real, "app/page.tsx"), filepath.Join(real, "components/nav.tsx"), outside, filepath.Join(real, "virtual.ts")}
	dist := filepath.Join(root, ".tifa", "dist")
	if err := os.MkdirAll(dist, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeInputs(root, dist, filepath.Join(root, "public"), modules, ""); err != nil {
		t.Fatal(err)
	}
	if changed, err := ChangedInputs(root, dist); err != nil || len(changed) != 0 {
		t.Fatalf("right after the build: %v, %v", changed, err)
	}
	writeFile(t, filepath.Join(root, "components/nav.tsx"), "nav 2")
	writeFile(t, filepath.Join(root, "content/blog/a.md"), "# A 2")
	writeFile(t, filepath.Join(root, "README.md"), "changed, not an input")
	writeFile(t, filepath.Join(root, "node_modules/x/x.js"), "changed, not an input")
	writeFile(t, outside, "changed, not an input")
	if err := os.Remove(filepath.Join(root, "public/logo.svg")); err != nil {
		t.Fatal(err)
	}
	changed, err := ChangedInputs(root, dist)
	if want := []string{"components/nav.tsx", "content/blog/a.md", "public/logo.svg"}; err != nil || !slices.Equal(changed, want) {
		t.Fatalf("changed %v, %v, want %v", changed, err, want)
	}
	if _, err := ChangedInputs(root, t.TempDir()); !os.IsNotExist(err) {
		t.Errorf("a dist without inputs.json: %v", err)
	}
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A file that appears after the build is an input too when the build would have read it: a public
// file, a file of content/, or a project file such as tsconfig.json.
func TestInputsNameTheFilesAddedSince(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "package.json"), "{}")
	writeFile(t, filepath.Join(root, "static/logo.svg"), "<svg/>")
	dist := filepath.Join(root, ".tifa", "dist")
	if err := os.MkdirAll(dist, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeInputs(root, dist, filepath.Join(root, "static"), nil, ""); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "static/icons/new.svg"), "<svg/>")
	writeFile(t, filepath.Join(root, "content/blog/a.md"), "# A")
	writeFile(t, filepath.Join(root, "tsconfig.json"), "{}")
	writeFile(t, filepath.Join(root, "notes.txt"), "not an input")
	changed, err := ChangedInputs(root, dist)
	if want := []string{"content/blog/a.md", "static/icons/new.svg", "tsconfig.json"}; err != nil || !slices.Equal(changed, want) {
		t.Fatalf("changed %v, %v, want %v", changed, err, want)
	}
}

// inputs.json lists the modules of both bundles: a module only the browser loads, such as a
// component that renders only there, is an input of the build too.
func TestInputsListTheModulesOfTheBrowserBundle(t *testing.T) {
	root := fakeApp(t)
	writeTree(t, root, map[string]string{
		"app/page/browser.ts": "export const browser = 'only in the browser'\n",
		".tifa/client.ts": "import { browser } from '../app/page/browser'\n" +
			"import('../app/page/page').then((m) => console.log(m.default, browser))\n",
	})
	buildApp(t, root)
	var in inputs
	readJSON(t, filepath.Join(root, ".tifa", "dist", InputsFile), &in)
	for _, want := range []string{"app/page/browser.ts", "app/page/page.tsx", ".tifa/client.ts", ".tifa/server.ts"} {
		if _, ok := in.Files[want]; !ok {
			t.Errorf("inputs.json has no %s: %v", want, in.Files)
		}
	}
}

// A file the build read without making it a module is an input too, such as a stylesheet that
// another one imports, which Vite inlines.
func TestInputsListTheFilesThatStylesheetsImport(t *testing.T) {
	root := fakeApp(t)
	writeTree(t, root, map[string]string{
		"app/page/page.css":  "@import './theme.css';\n.page { color: red }\n",
		"app/page/theme.css": ".theme { color: blue }\n",
	})
	buildApp(t, root)
	var in inputs
	readJSON(t, filepath.Join(root, ".tifa", "dist", InputsFile), &in)
	if _, ok := in.Files["app/page/theme.css"]; !ok {
		t.Errorf("inputs.json has no app/page/theme.css: %v", in.Files)
	}
}

// Every file a plugin of the Vite config adds with this.addWatchFile is an input, however the
// plugin is written and however it names the file. The driver reads them from the watchFiles of
// Rolldown's bundles, which Rolldown marks experimental: when a Rolldown drops it, or stops
// putting these files in it, or Vite builds without closing a bundle of the rolldown it imports,
// this test fails, by the error of the driver or by the missing file.
func TestInputsListTheWatchFilesOfEveryPlugin(t *testing.T) {
	const file = "path.join(process.cwd(), 'extra/watched.txt')"
	for name, plugin := range map[string]string{
		// A hook that a getter returns.
		"getter": "{ name: 'getter', get buildStart() { return function () { this.addWatchFile(" + file + ") } } }",
		// A plugin that applyToEnvironment returns in place of its own.
		"environment": "{ name: 'factory', applyToEnvironment: () => ({ name: 'made', buildStart() { this.addWatchFile(" + file + ") } }) }",
		// A path relative to the working directory, which Rolldown resolves against it.
		"relative": "{ name: 'relative', buildStart() { this.addWatchFile('extra/watched.txt') } }",
		// A helper that the hook puts on its context and calls as a method.
		"helper": "{ name: 'helper', buildStart() { this.watch = function (id) { this.addWatchFile(id) }; this.watch(" + file + ") } }",
	} {
		t.Run(name, func(t *testing.T) {
			root := fakeApp(t)
			writeTree(t, root, map[string]string{
				"extra/watched.txt": "read by a plugin\n",
				"vite.config.ts": "import path from 'node:path'\nimport tifa from './.tifa/vite.js'\n" +
					"export default { plugins: [tifa(), " + plugin + "] }\n",
			})
			buildApp(t, root)
			var in inputs
			readJSON(t, filepath.Join(root, ".tifa", "dist", InputsFile), &in)
			if _, ok := in.Files["extra/watched.txt"]; !ok {
				t.Errorf("inputs.json has no extra/watched.txt: %v", in.Files)
			}
		})
	}
}

// A path the driver lists that is not absolute fails the build, rather than leaving the file out.
func TestInputsRefuseAModulePathThatIsNotAbsolute(t *testing.T) {
	root := t.TempDir()
	dist := filepath.Join(root, "dist")
	writeTree(t, root, map[string]string{"app/page.tsx": "export default 1\n", "dist/build.json": "{}\n"})
	err := writeInputs(root, dist, filepath.Join(root, "public"), []string{"app/page.tsx"}, "")
	if err == nil {
		t.Fatal("writeInputs took the relative path app/page.tsx")
	}
}

// A file under the root by the path the root was given, which may be a link, such as a path a
// plugin builds from Vite's root, is an input like one under the real root.
func TestInputsTakeAFileUnderTheLinkToTheRoot(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	writeTree(t, real, map[string]string{"extra/watched.txt": "read by a plugin\n", "dist/build.json": "{}\n"})
	root := filepath.Join(dir, "link")
	if err := os.Symlink(real, root); err != nil {
		t.Fatal(err)
	}
	dist := filepath.Join(root, "dist")
	if err := writeInputs(root, dist, filepath.Join(root, "public"), []string{filepath.Join(root, "extra", "watched.txt")}, ""); err != nil {
		t.Fatal(err)
	}
	var in inputs
	readJSON(t, filepath.Join(dist, InputsFile), &in)
	if _, ok := in.Files["extra/watched.txt"]; !ok {
		t.Errorf("inputs.json has no extra/watched.txt: %v", in.Files)
	}
}

// probeConfig is a Vite config that runs change on the prototype of the bundles of the rolldown
// that Vite imports, as bundles, before it returns the tifa plugin.
func probeConfig(change string) string {
	return "import { createRequire } from 'node:module'\nimport path from 'node:path'\nimport { pathToFileURL } from 'node:url'\n" +
		"import tifa from './.tifa/vite.js'\n" +
		"export default async () => {\n" +
		"  const vite = createRequire(path.join(process.cwd(), 'vite.config.ts')).resolve('vite')\n" +
		"  const { rolldown } = await import(pathToFileURL(createRequire(vite).resolve('rolldown')).href)\n" +
		"  const probe = await rolldown({ input: [] })\n  const bundles = Object.getPrototypeOf(probe)\n  await probe.close()\n" +
		"  " + change + "\n  return { plugins: [tifa()] }\n}\n"
}

// When the driver cannot read the watch files of Rolldown, the build still works, warns, and
// marks inputs.json as incomplete with the reason, which ChangedInputs then fails with.
func TestInputsMarkTheFilesIncompleteWithoutWatchFiles(t *testing.T) {
	for name, c := range map[string]struct{ change, reason string }{
		// A Rolldown whose bundles have no watchFiles.
		"no watchFiles": {"delete bundles.watchFiles", " has no watchFiles on its bundles"},
		// A Vite that closes no bundle the driver sees, here because each one reads as closed.
		"no bundle closed": {"Object.defineProperty(bundles, 'closed', { get: () => true })", "Vite's build closed no bundle of Rolldown "},
		// A Rolldown whose watchFiles fails.
		"watchFiles fails": {"Object.defineProperty(bundles, 'watchFiles', { get: () => Promise.reject(new Error('probe')) })", " cannot read the watchFiles of a bundle: probe"},
	} {
		t.Run(name, func(t *testing.T) {
			root := fakeApp(t)
			writeTree(t, root, map[string]string{"vite.config.ts": probeConfig(c.change)})
			var output strings.Builder
			n := NewNode(root, &output)
			defer n.Close()
			if _, err := App(n, root, filepath.Join(root, "public"), nil, true, nil); err != nil {
				t.Fatalf("App: %v", err)
			}
			dist := filepath.Join(root, ".tifa", "dist")
			var in inputs
			readJSON(t, filepath.Join(dist, InputsFile), &in)
			if !strings.Contains(in.Incomplete, c.reason) || !strings.Contains(in.Incomplete, "Rolldown 1.") {
				t.Errorf("incomplete = %q, want the reason %q and the version of Rolldown", in.Incomplete, c.reason)
			}
			if !strings.Contains(output.String(), "warning: inputs.json does not list every file the build read") {
				t.Errorf("the build gives no warning:\n%s", output.String())
			}
			if _, err := ChangedInputs(root, dist); err == nil || !strings.Contains(err.Error(), c.reason) || !strings.Contains(err.Error(), "upgrade tifa") {
				t.Errorf("ChangedInputs: %v", err)
			}
		})
	}
}

// A file the Vite config imports is an input: Vite bundles the config with Rolldown too.
func TestInputsListTheFilesTheViteConfigImports(t *testing.T) {
	root := fakeApp(t)
	writeTree(t, root, map[string]string{
		"config/plugins.ts": "export const plugins = []\n",
		"vite.config.ts": "import tifa from './.tifa/vite.js'\nimport { plugins } from './config/plugins'\n" +
			"export default { plugins: [tifa(), ...plugins] }\n",
	})
	buildApp(t, root)
	var in inputs
	readJSON(t, filepath.Join(root, ".tifa", "dist", InputsFile), &in)
	if _, ok := in.Files["config/plugins.ts"]; !ok {
		t.Errorf("inputs.json has no config/plugins.ts: %v", in.Files)
	}
	if in.Incomplete != "" {
		t.Errorf("incomplete = %q", in.Incomplete)
	}
}

// tifa dev builds the SSR bundle on a worker thread, which reads the watch files of Rolldown there:
// its inputs.json is complete and lists a file a plugin watches.
func TestDevInputsListTheWatchFiles(t *testing.T) {
	root := devApp(t)
	writeTree(t, root, map[string]string{
		"extra/watched.txt": "read by a plugin\n",
		"vite.config.ts": "import path from 'node:path'\nimport react from '@vitejs/plugin-react'\nimport tifa from './.tifa/vite.js'\n" +
			"export default { plugins: [tifa(), react(), { name: 'watch', buildStart() { this.addWatchFile(path.join(process.cwd(), 'extra/watched.txt')) } }] }\n",
	})
	d, err := NewDev(root, freePort(t), io.Discard, nil, testDevRunner)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Build(context.Background(), filepath.Join(root, "public"), nil, true, nil); err != nil {
		t.Fatalf("Build: %v", err)
	}
	var in inputs
	readJSON(t, filepath.Join(root, ".tifa", "dist", InputsFile), &in)
	if _, ok := in.Files["extra/watched.txt"]; !ok || in.Incomplete != "" {
		t.Errorf("inputs.json has no extra/watched.txt, or is incomplete (%q): %v", in.Incomplete, in.Files)
	}
}

// A locale file that appears after the build is an input too, in a _locales folder the build
// already had and in one that is new, and a file of such a folder that is no locale file is not.
func TestInputsNameTheLocaleFilesAddedSince(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "package.json"), "{}")
	writeFile(t, filepath.Join(root, "app/store/_locales/en-US.json"), "{}")
	dist := filepath.Join(root, ".tifa", "dist")
	if err := os.MkdirAll(dist, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeInputs(root, dist, filepath.Join(root, "public"), nil, ""); err != nil {
		t.Fatal(err)
	}
	if changed, err := ChangedInputs(root, dist); err != nil || len(changed) != 0 {
		t.Fatalf("right after the build: %v, %v", changed, err)
	}
	writeFile(t, filepath.Join(root, "app/store/_locales/zh-CN.json"), "{}")
	writeFile(t, filepath.Join(root, "app/admin/_locales/en-US.draft.json"), "{}")
	writeFile(t, filepath.Join(root, "app/notes/locales/en-US.json"), "{}")
	changed, err := ChangedInputs(root, dist)
	if want := []string{"app/admin/_locales/en-US.draft.json", "app/store/_locales/zh-CN.json"}; err != nil || !slices.Equal(changed, want) {
		t.Fatalf("changed %v, %v, want %v", changed, err, want)
	}
}

// Dev says which files the SSR bundle read, whatever their type: a text file imported with ?raw is
// one, and a file next to it that nothing imports is not.
func TestDevReadsTheFilesOfTheSSRBundle(t *testing.T) {
	root := devApp(t)
	writeTree(t, root, map[string]string{
		"app/page/intro.md": "# Intro\n",
		"app/page/notes.md": "# Notes\n",
		"app/page/view.tsx": "import intro from './intro.md?raw'\nexport default function View() {\n  return <p>{intro}</p>\n}\n",
	})
	d, err := NewDev(root, freePort(t), io.Discard, nil, testDevRunner)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if d.Reads()("app/page/intro.md") {
		t.Fatal("Reads names a file before the first build")
	}
	if _, err := d.Build(context.Background(), filepath.Join(root, "public"), nil, true, nil); err != nil {
		t.Fatalf("Build: %v", err)
	}
	reads := d.Reads()
	for rel, want := range map[string]bool{"app/page/view.tsx": true, "app/page/intro.md": true, "app/page/notes.md": false} {
		if reads(rel) != want {
			t.Errorf("Reads(%s) = %v, want %v", rel, !want, want)
		}
	}
}

// A symbolic link in public/ is copied as what it points to, and a public/ that is a link is
// copied too. The same files are inputs of the build.
func TestPublicLinksAreFollowed(t *testing.T) {
	root := t.TempDir()
	shared := filepath.Join(root, "shared")
	for name, text := range map[string]string{"shared/logo.svg": "<svg/>", "shared/img/a.png": "a", "real/robots.txt": "r"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for target, link := range map[string]string{
		filepath.Join(shared, "logo.svg"): "real/logo.svg",
		filepath.Join(shared, "img"):      "real/img",
		"real":                            "public",
	} {
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Skip("no symbolic links here:", err)
		}
	}
	dst := filepath.Join(root, "dist")
	if err := syncDir(filepath.Join(root, "public"), dst, nil); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"logo.svg": "<svg/>", "img/a.png": "a", "robots.txt": "r"} {
		if data, err := os.ReadFile(filepath.Join(dst, name)); err != nil || string(data) != text {
			t.Errorf("copied %s: %q %v", name, data, err)
		}
	}
	got, err := scanInputs(root, []string{"public"})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	if want := "public/img/a.png public/logo.svg public/robots.txt"; strings.Join(got, " ") != want {
		t.Errorf("inputs %q, want %q", got, want)
	}
}

// Files and folders of public/ whose names start with a dot are not copied, so a .DS_Store or a
// .env that was left there is not published. .well-known is the standard public folder and is
// copied. A dot file that an earlier sync copied is removed by the next one.
func TestPublicDotFilesAreNotCopied(t *testing.T) {
	root := t.TempDir()
	public := filepath.Join(root, "public")
	for _, name := range []string{".DS_Store", ".env", ".hidden/x.txt", ".well-known/security.txt", "ok.txt", "sub/.DS_Store", "sub/b.txt"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(public, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(public, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dst := filepath.Join(root, "dist", "public")
	// An earlier build copied a dot file.
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, ".env"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := syncDir(public, dst, nil); err != nil {
		t.Fatal(err)
	}
	var got []string
	err := filepath.WalkDir(dst, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dst, path)
			got = append(got, filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	if want := ".well-known/security.txt ok.txt sub/b.txt"; strings.Join(got, " ") != want {
		t.Errorf("copied %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(dst, ".hidden")); err == nil {
		t.Error(".hidden folder was copied")
	}
}

// publicTree writes the files of a public folder, each with its path from the folder.
func publicTree(t *testing.T, names ...string) string {
	t.Helper()
	public := filepath.Join(t.TempDir(), "public")
	for _, name := range names {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(public, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(public, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return public
}

// copiedFiles lists the files under dst, with / in their paths.
func copiedFiles(t *testing.T, dst string) string {
	t.Helper()
	var got []string
	err := filepath.WalkDir(dst, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dst, path)
			got = append(got, filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	return strings.Join(got, " ")
}

// A dot file or folder that build.public_dotfiles names is copied. The files in a named folder are
// copied as any file, and a dot name deeper in it is left out unless it is named too. .well-known
// needs no name, and is not reported.
func TestPublicDotfilesNamedAreCopied(t *testing.T) {
	public := publicTree(t, ".nojekyll", ".foo", ".env", ".DS_Store", ".well-known/security.txt", "ok.txt",
		"docs/.assets/a.txt", "docs/.assets/.secret", "docs/.assets/.keep/k.txt", "docs/.other/b.txt", ".config/.site.json")
	dst := filepath.Join(t.TempDir(), "public")
	if err := syncDir(public, dst, []string{".nojekyll", "docs/.assets", "docs/.assets/.keep"}); err != nil {
		t.Fatal(err)
	}
	if want := ".nojekyll .well-known/security.txt docs/.assets/.keep/k.txt docs/.assets/a.txt ok.txt"; copiedFiles(t, dst) != want {
		t.Errorf("copied %q, want %q", copiedFiles(t, dst), want)
	}
	scan, err := ScanPublic(public, []string{".nojekyll", "docs/.assets", "docs/.assets/.keep"})
	if err != nil {
		t.Fatal(err)
	}
	if want := ".config/ .env .foo docs/.assets/.secret docs/.other/"; strings.Join(scan.LeftOut, " ") != want {
		t.Errorf("left out %q, want %q", scan.LeftOut, want)
	}
	if len(scan.Files) != 5 {
		t.Errorf("%d files count, want 5: %v", len(scan.Files), scan.Files)
	}
}

// A dot file that a named path puts in is copied only when every dot name on its way is named.
func TestPublicDotfilesInsideAnUnnamedDotFolderNeedBothNames(t *testing.T) {
	public := publicTree(t, ".config/.site.json", ".config/other.json")
	_, err := ScanPublic(public, []string{".config/.site.json"})
	if err == nil || !strings.Contains(err.Error(), `build.public_dotfiles: ".config/.site.json"`) || !strings.Contains(err.Error(), `".config"`) {
		t.Errorf("only the file: %v", err)
	}
	dst := filepath.Join(t.TempDir(), "public")
	if err := syncDir(public, dst, []string{".config", ".config/.site.json"}); err != nil {
		t.Fatal(err)
	}
	if want := ".config/.site.json .config/other.json"; copiedFiles(t, dst) != want {
		t.Errorf("copied %q, want %q", copiedFiles(t, dst), want)
	}
}

// A name in build.public_dotfiles that is not in public/ is an error that says which.
func TestPublicDotfilesMissingIsAnError(t *testing.T) {
	public := publicTree(t, "ok.txt", ".there")
	for _, name := range []string{".foo", "docs/.assets"} {
		_, err := ScanPublic(public, []string{".there", name})
		if err == nil || !strings.Contains(err.Error(), `build.public_dotfiles: "`+name+`"`) || !strings.Contains(err.Error(), "not in public/") {
			t.Errorf("%s: %v", name, err)
		}
		if err := syncDir(public, filepath.Join(t.TempDir(), "x"), []string{name}); err == nil {
			t.Errorf("%s: syncDir copied without an error", name)
		}
	}
	// A missing public folder holds nothing to name.
	if scan, err := ScanPublic(filepath.Join(t.TempDir(), "none"), nil); err != nil || len(scan.Files) != 0 || len(scan.LeftOut) != 0 {
		t.Errorf("no folder: %v %v", scan, err)
	}
}

// What the build writes is never what it read: a plugin that watches every file of the root, as
// Tailwind does in an app whose .gitignore does not name .tifa/, lists the files of dist, and
// inputs.json, written after, would name itself as changed from then on.
func TestInputsLeaveOutTheFilesOfTheBuild(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "app/page.tsx"), "page")
	dist := filepath.Join(root, ".tifa", "dist")
	writeFile(t, filepath.Join(dist, "build.json"), "{}")
	writeFile(t, filepath.Join(dist, InputsFile), "{}")
	modules := []string{filepath.Join(root, "app/page.tsx"), filepath.Join(dist, "build.json"), filepath.Join(dist, InputsFile)}
	for range 2 {
		if err := writeInputs(root, dist, filepath.Join(root, "public"), modules, ""); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dist, "build.json"), `{"buildId": "next"}`)
		if changed, err := ChangedInputs(root, dist); err != nil || len(changed) != 0 {
			t.Fatalf("right after the build: %v, %v", changed, err)
		}
	}
	var in inputs
	readJSON(t, filepath.Join(dist, InputsFile), &in)
	if _, ok := in.Files["app/page.tsx"]; !ok || len(in.Files) != 1 {
		t.Errorf("inputs.json lists %v, want app/page.tsx alone", in.Files)
	}
}
