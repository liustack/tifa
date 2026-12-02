// Package codegen writes the generated part of a tifa application into its .tifa directory: the
// Go main with the route registration, and the TypeScript route tree, the route.gen modules, the
// two entries, the tsconfig and the JavaScript runtime, and the profile go build optimizes with.
// It reads only the route manifest, the source files' exports, the project config and the
// profile. The output depends on nothing else, so the same input gives the same bytes.
package codegen

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/liustack/tifa/internal/analyze"
	"github.com/liustack/tifa/internal/bundle"
	tifaconfig "github.com/liustack/tifa/internal/config"
)

// Dir is the directory, relative to the application root, that holds the generated files.
const Dir = ".tifa"

// Exports returns the names each of files exports, by file, such as bundle.Node.Exports. Types and
// names re-exported with export * from another module are left out.
type Exports func(files []string) (map[string][]string, error)

// Generate returns the generated files of the application at root, by path relative to Dir with
// forward slashes. dev selects the browser entry of tifa dev, which also loads the reload client
// of the dev server, and the main of tifa dev, which calls server.DevMain. exports reads the
// exports of page.tsx and layout.tsx. It is not called for an application without pages.
func Generate(root string, m *analyze.Manifest, dev bool, exports Exports) (map[string][]byte, error) {
	files := map[string][]byte{}
	// The file is checked now, and its runtime settings go into the generated main.
	settings, runtimeSettings, err := project(root)
	if err != nil {
		return nil, err
	}
	if err := checkPublic(root, settings.Build.Public); err != nil {
		return nil, err
	}
	goFiles, err := generateGo(m, runtimeSettings, dev)
	if err != nil {
		return nil, err
	}
	maps.Copy(files, goFiles)
	public, err := publicPaths(root, settings.Build.Public)
	if err != nil {
		return nil, err
	}
	tsFiles, err := generateTS(root, m, dev, exports, viteSettings{i18nextCache: settings.Build.I18nextCache}, public)
	if err != nil {
		return nil, err
	}
	maps.Copy(files, tsFiles)
	return files, nil
}

// BuildSettings returns the build section of the project tifa.yaml, the defaults without one.
func BuildSettings(root string) (tifaconfig.Build, error) {
	cfg, _, err := project(root)
	return cfg.Build, err
}

// ProjectSettings returns the settings of the project tifa.yaml over the defaults. tifa dev
// reads the server section to know how long the app may take to stop.
func ProjectSettings(root string) (tifaconfig.Config, error) {
	cfg, _, err := project(root)
	return cfg, err
}

// ProjectWithKeys is ProjectSettings with the settings tifa.yaml sets that the program reads, by
// key, as written in the file.
func ProjectWithKeys(root string) (tifaconfig.Config, map[string]string, error) {
	return project(root)
}

// project reads tifa.yaml in the application root, see tifaconfig.Project. Without one it gives
// the defaults.
func project(root string) (tifaconfig.Config, map[string]string, error) {
	data, err := os.ReadFile(filepath.Join(root, "tifa.yaml"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return tifaconfig.Config{}, nil, err
	}
	return tifaconfig.Project(data)
}

// DistDir is the directory under Dir that the bundle step owns. Write leaves it alone.
const DistDir = "dist"

// LockFile is the file under Dir that tifa dev and tifa build lock, see cmd/tifa. Write leaves it alone.
const LockFile = "dev.lock"

// LogFile is the file under Dir that holds the output of a tifa dev started with --background. Write
// leaves it alone.
const LogFile = "dev.log"

// Write makes root/.tifa hold exactly files besides dist/, the lock file and the log file: it writes the files whose content
// changed and removes the files that are no longer generated, so tools watching the directory
// see only real changes.
func Write(root string, files map[string][]byte) error {
	dir := filepath.Join(root, Dir)
	var stale []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && path == dir {
			return filepath.SkipAll
		}
		if err != nil {
			return err
		}
		if d.IsDir() && path == filepath.Join(dir, DistDir) {
			return filepath.SkipDir
		}
		if d.IsDir() && strings.HasPrefix(d.Name(), bundle.DriverDirPrefix) && filepath.Dir(path) == dir {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if rel == LockFile || rel == LogFile {
			return nil
		}
		if _, ok := files[filepath.ToSlash(rel)]; !ok {
			stale = append(stale, path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, path := range stale {
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	if err := removeEmptyDirs(dir); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, files[name]) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, files[name], 0o644); err != nil {
			return err
		}
	}
	return nil
}

// removeEmptyDirs removes the directories under dir that hold no files, deepest first.
func removeEmptyDirs(dir string) error {
	var dirs []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && path == dir {
			return filepath.SkipAll
		}
		if err == nil && d.IsDir() && strings.HasPrefix(d.Name(), bundle.DriverDirPrefix) && filepath.Dir(path) == dir {
			return filepath.SkipDir
		}
		if err == nil && d.IsDir() && path != dir {
			dirs = append(dirs, path)
		}
		return err
	})
	if err != nil {
		return err
	}
	for _, d := range slices.Backward(dirs) {
		entries, err := os.ReadDir(d)
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			if err := os.Remove(d); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkPublic refuses a file under __tifa in the public folder: tifa answers /__tifa/ itself, so
// the file would never be served.
func checkPublic(root, public string) error {
	dir := filepath.Join(root, public, "__tifa")
	var found string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && path == dir {
				return filepath.SkipAll
			}
			return err
		}
		if !d.IsDir() {
			found = path
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return err
	}
	if found != "" {
		rel, err := filepath.Rel(root, found)
		if err != nil {
			rel = found
		}
		return fmt.Errorf("%s: the path /__tifa/ is reserved for tifa itself, so a file there is never served: move it out of the __tifa folder of the public folder", filepath.ToSlash(rel))
	}
	return nil
}
