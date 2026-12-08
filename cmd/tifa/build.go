package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/liustack/tifa/internal/analyze"
	"github.com/liustack/tifa/internal/bundle"
	"github.com/liustack/tifa/internal/codegen"
	"github.com/liustack/tifa/internal/config"
	"github.com/liustack/tifa/internal/content"
	"github.com/spf13/cobra"
	"golang.org/x/mod/module"
)

func newBuildCmd() *cobra.Command {
	var dir, output string
	cmd := &cobra.Command{
		Use:   "build",
		Short: "Build the application into a single executable",
		Long: `build checks the routing conventions, generates the main package and the TypeScript
route tree into .tifa/, bundles the browser and SSR code into .tifa/dist with the application's
Vite and compiles the executable, which embeds .tifa/dist, with CGO_ENABLED=0.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root, err := filepath.Abs(dir)
			if err != nil {
				return err
			}
			if err := ensureInstalled(root, cmd.OutOrStdout(), cmd.ErrOrStderr()); err != nil {
				return err
			}
			// 1. Static analysis. It only reads, so a failed one leaves no .tifa behind.
			if err := checkDeploySettings(root); err != nil {
				return err
			}
			if err := checkPublic(root, cmd.ErrOrStderr()); err != nil {
				return err
			}
			m, err := analyzeApp(cmd, root)
			if err != nil {
				return err
			}
			// tifa dev writes into .tifa/dist too.
			lock, err := lockApp(root)
			if err != nil {
				return err
			}
			defer lock.Close()
			// Node runs the application's Vite. It starts only for an application with pages.
			node := bundle.NewNode(root, cmd.ErrOrStderr())
			defer node.Close()
			// 2. Code generation.
			files, err := generateApp(root, m, node)
			if err != nil {
				return err
			}
			if err := checkLangAttribute(root, m, node.LangKeys); err != nil {
				return err
			}
			_, pages := files["client.ts"]
			if err := checkForeign(root, pages, cmd.ErrOrStderr(), node.Foreign); err != nil {
				return err
			}
			// 3. Bundles: the browser and SSR bundles and the public files, into .tifa/dist.
			settings, err := codegen.BuildSettings(root)
			if err != nil {
				return err
			}
			if err := warnPublicImports(root, settings.Public, pages, cmd.ErrOrStderr()); err != nil {
				return err
			}
			if err := checkTanStack(root, pages); err != nil {
				return err
			}
			if err := checkReact(root, pages); err != nil {
				return err
			}
			id, err := bundle.App(node, root, filepath.Join(root, settings.Public), settings.PublicDotfiles, pages, contentOf(m, m.Content, settings.Public, m.SiteURL))
			if err != nil {
				return err
			}
			if err := node.Close(); err != nil {
				return fmt.Errorf("node: %w", err)
			}
			// 4. go build, which embeds .tifa/dist.
			goos, err := goEnvOS(cmd.Context(), root)
			if err != nil {
				return err
			}
			out, err := outputPath(output, root, m.Module, goos)
			if err != nil {
				return err
			}
			flags, err := buildFlags(cmd.Context(), root, withDebugInfoFlag(cmd, settings), programLDFlags(m))
			if err != nil {
				return err
			}
			if _, err := goBuild(cmd.Context(), root, out, flags, cmd.OutOrStdout(), cmd.ErrOrStderr()); err != nil {
				return fmt.Errorf("go build: %w", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "built %s (build %s)\n", out, id)
			return nil
		},
	}
	cmd.Flags().StringVar(&dir, "dir", ".", "application root, the directory holding go.mod and app/")
	addDebugInfoFlag(cmd)
	cmd.Flags().StringVarP(&output, "output", "o", "", "executable path (default bin/<name of the module>, with .exe on Windows)")
	return cmd
}

// generateApp writes the generated code of the analyzed app into .tifa/ and returns the files. It
// starts Node when the app has pages, which reads their exports.
func generateApp(root string, m *analyze.Manifest, node *bundle.Node) (map[string][]byte, error) {
	files, err := codegen.Generate(root, m, false, node.Exports)
	if err != nil {
		return nil, err
	}
	return files, codegen.Write(root, files)
}

// generateShared is generateApp for the commands that do not take the app lock for their whole
// run, check and gen. It writes .tifa/ in the form of a production build only while it holds the
// lock for the write. When tifa dev or tifa build holds it, they keep .tifa/ up to date, and
// writing the production form would replace what tifa dev needs (its main.go and its reload
// client). Then it writes nothing and returns the holder, which is not an error: the files it
// returns are the ones it generated in memory.
func generateShared(root string, m *analyze.Manifest, node *bundle.Node) (files map[string][]byte, busy *busyError, err error) {
	files, err = codegen.Generate(root, m, false, node.Exports)
	if err != nil {
		return nil, nil, err
	}
	lock, err := lockApp(root)
	if errors.As(err, &busy) {
		return files, busy, nil
	}
	if err != nil {
		return nil, nil, err
	}
	defer lock.Close()
	return files, nil, codegen.Write(root, files)
}

// leftAlone is the line that says generateShared wrote nothing, because holder keeps .tifa/.
func leftAlone(holder *busyError) string {
	return strings.TrimSpace(holder.who()+" in this app "+holder.Detail()) + ". It keeps .tifa up to date, so .tifa is left as it is"
}

// checkTanStack checks the TanStack Router of an app with pages, see bundle.CheckTanStack.
func checkTanStack(root string, pages bool) error {
	if !pages {
		return nil
	}
	return bundle.CheckTanStack(root)
}

// checkReact checks the React of an app with pages, see bundle.CheckReact.
func checkReact(root string, pages bool) error {
	if !pages {
		return nil
	}
	return bundle.CheckReact(root)
}

// analyzeApp runs the static analysis and prints each convention violation on its own line, and
// the warnings about the content and the entries that wait for their date. The entries without a
// translation are not printed here: tifa check lists them.
func analyzeApp(cmd *cobra.Command, root string) (*analyze.Manifest, error) {
	// Idioms of other frameworks come first: they name the Tifa way, where the analysis only
	// says that a name or a signature is wrong.
	foreignErrs, err := scanForeign(root, cmd.ErrOrStderr())
	if err != nil {
		return nil, err
	}
	for _, line := range foreignErrs {
		fmt.Fprintln(cmd.ErrOrStderr(), line)
	}
	m, err := analyze.Analyze(root)
	var violations analyze.Errors
	if errors.As(err, &violations) {
		for _, v := range violations {
			if !annotate(cmd.ErrOrStderr(), false, v.Pos.Filename, v.Pos.Line, v.Pos.Column, v.Msg) {
				fmt.Fprintln(cmd.ErrOrStderr(), v)
			}
		}
		return nil, fmt.Errorf("found %d convention violation(s)", len(violations)+len(foreignErrs))
	}
	if err == nil && len(foreignErrs) > 0 {
		return nil, fmt.Errorf("found %d convention violation(s)", len(foreignErrs))
	}
	if err == nil {
		for _, w := range m.Warnings {
			if !annotate(cmd.ErrOrStderr(), true, w.Pos.Filename, w.Pos.Line, w.Pos.Column, w.Msg) {
				fmt.Fprintf(cmd.ErrOrStderr(), "%s (warning)\n", w)
			}
		}
	}
	if err == nil && m.Content != nil {
		for _, w := range m.Content.Warnings {
			fmt.Fprintf(cmd.ErrOrStderr(), "tifa: content: %s (warning)\n", w)
		}
		// Entries whose date is still to come are no mistake, and their dates are worth a look.
		for _, line := range m.Content.File.Waiting(time.Now()) {
			fmt.Fprintf(cmd.ErrOrStderr(), "tifa: content: %s\n", line)
		}
	}
	return m, err
}

// contentOf returns the content collections of an analysis for the build, nil without any. public
// is build.public, and site is site.url for tifa build and empty for tifa dev, whose Markdown keeps
// the URLs of the machine.
func contentOf(m *analyze.Manifest, c *analyze.Content, public, site string) *bundle.Content {
	if c == nil {
		return nil
	}
	return &bundle.Content{File: c.File, Markdown: c.Markdown, Links: linksOf(m, public), Site: site}
}

// linksOf returns the languages of the routes of m and the public folder for the links in
// Markdown, nil for an app without languages.
func linksOf(m *analyze.Manifest, public string) *content.Links {
	if m.I18n == nil {
		return nil
	}
	l := &content.Links{Default: m.I18n.Default, Always: m.I18n.Always, Languages: m.I18n.Languages, Public: publicDir(public)}
	for _, r := range m.Routes {
		l.Routes = append(l.Routes, content.LinkRoute{Path: r.Path, Languages: append([]string{}, r.Languages...)})
	}
	return l
}

// goBuild compiles the generated main of the application at root into output with
// CGO_ENABLED=0 and the given flags of go build, see buildFlags. It returns what go
// build printed on stderr, which also goes to stderr. go build leaves go.mod and go.sum as they are.
func goBuild(ctx context.Context, root, output string, flags []string, stdout, stderr io.Writer) (string, error) {
	args := append([]string{"build", "-o", output}, flags...)
	gobuild := exec.CommandContext(ctx, "go", append(args, "./"+codegen.Dir)...)
	gobuild.Dir = root
	gobuild.Env = append(os.Environ(), "CGO_ENABLED=0")
	var printed bytes.Buffer
	gobuild.Stdout = stdout
	gobuild.Stderr = io.MultiWriter(stderr, &printed)
	if err := gobuild.Run(); err != nil {
		return printed.String(), fmt.Errorf("%w%s", err, missingDependencyHint(printed.String()))
	}
	return printed.String(), nil
}

// languagesVar is the variable of package tifa that tifa.Languages reads, which tifa build and tifa
// dev set with -X.
const languagesVar = "github.com/liustack/tifa.languagesFlag"

// languagesLDFlag is the -X flag that gives the program the languages of the manifest. An app
// without languages sets the variable to the empty list, which tifa.Languages tells from not being
// set.
func languagesLDFlag(m *analyze.Manifest) string {
	list := ""
	if m.I18n != nil {
		list = strings.Join(m.I18n.Languages, ",")
	}
	return "-X " + languagesVar + "=list:" + list
}

// siteURLVar is the variable of package tifa that tifa.SiteURL reads, which tifa build and tifa dev
// set with -X.
const siteURLVar = "github.com/liustack/tifa.siteURLFlag"

// siteURLLDFlag is the -X flag that gives the program site.url of the manifest. An app without
// site.url sets the variable to the empty URL, which tifa.SiteURL tells from not being set.
func siteURLLDFlag(m *analyze.Manifest) string {
	return "-X " + siteURLVar + "=url:" + m.SiteURL
}

// programLDFlags are the -X flags tifa build and tifa dev give the program: the languages and the
// site URL.
func programLDFlags(m *analyze.Manifest) string {
	return languagesLDFlag(m) + " " + siteURLLDFlag(m)
}

// addDebugInfoFlag gives cmd the flag --debug-info, which sets build.debug_info for one run.
func addDebugInfoFlag(cmd *cobra.Command) {
	cmd.Flags().Bool("debug-info", false, "keep the DWARF debug info in the program for a debugger such as Delve, over build.debug_info of tifa.yaml (--debug-info=false leaves it out)")
}

// withDebugInfoFlag returns settings with build.debug_info replaced by --debug-info when cmd was
// given it.
func withDebugInfoFlag(cmd *cobra.Command, settings config.Build) config.Build {
	if cmd.Flags().Changed("debug-info") {
		settings.DebugInfo, _ = cmd.Flags().GetBool("debug-info")
	}
	return settings
}

// devBuildFlags are the flags of go build in tifa dev: those of buildFlags without -trimpath, so
// that a panic, a debugger and an editor see the full path of a file. -w follows build.debug_info.
func devBuildFlags(ctx context.Context, root string, settings config.Build, x string) ([]string, error) {
	goflags, err := goEnvFlags(ctx, root)
	if err != nil {
		return nil, err
	}
	return ldflags(goflags, !settings.DebugInfo, x)
}

// buildFlags are the flags of go build in tifa build: -trimpath and the ldflags of GOFLAGS with -w,
// unless build.debug_info keeps the DWARF debug info and the paths a debugger reads, and with x,
// which the program needs (see programLDFlags). -trimpath takes the folders of the machine that
// builds out of the program, so its panics name a file by its path in its module. It is left out
// when GOFLAGS already has -trimpath, in any form, since a flag on the command line would win over it.
func buildFlags(ctx context.Context, root string, settings config.Build, x string) ([]string, error) {
	goflags, err := goEnvFlags(ctx, root)
	if err != nil {
		return nil, err
	}
	flags, err := ldflags(goflags, !settings.DebugInfo, x)
	if err != nil || settings.DebugInfo {
		return flags, err
	}
	words, err := splitQuoted(goflags)
	if err != nil {
		return nil, fmt.Errorf("GOFLAGS: %w", err)
	}
	for _, word := range words {
		if name, _, _ := strings.Cut(trimDashes(word), "="); name == "trimpath" {
			return flags, nil
		}
	}
	return append([]string{"-trimpath"}, flags...), nil
}

// goEnvFlags returns GOFLAGS as the go command sees it in root: go env also reads it from the
// file go env -w writes.
func goEnvFlags(ctx context.Context, root string) (string, error) {
	goenv := exec.CommandContext(ctx, "go", "env", "GOFLAGS")
	goenv.Dir = root
	out, err := goenv.Output()
	if err != nil {
		return "", fmt.Errorf("go env GOFLAGS: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// ldflags returns the -ldflags of tifa build: those of goflags, then -w when drop is set, which
// leaves the DWARF debug info out of the program (it still has the line table of the Go runtime,
// which panics, runtime.Caller and pprof read), then x, the flags the program needs, such as the
// -X of the languages. For each package, go build uses the last -ldflags that matches it, and the
// command line comes after GOFLAGS, so this one replaces those of goflags and holds the last of
// them. -w is left out when those flags already have -w or -s. A flag for the pattern all counts as
// a plain one, since it matches the main package. Any other pattern is an error: only the go
// command can match it against the main package, and dropping its flags would lose them.
func ldflags(goflags string, drop bool, x string) ([]string, error) {
	words, err := splitQuoted(goflags)
	if err != nil {
		return nil, fmt.Errorf("GOFLAGS: %w", err)
	}
	user := ""
	for _, word := range words {
		value, ok := strings.CutPrefix(trimDashes(word), "ldflags=")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		if value != "" && !strings.HasPrefix(value, "-") {
			// pattern=flags. Only "all" is known to match the main package.
			name, rest, _ := strings.Cut(value, "=")
			if name != "all" {
				return nil, fmt.Errorf("GOFLAGS: -ldflags=%s is for a package pattern, and tifa cannot tell whether it matches the main package, whose flags it must merge with its own: use -ldflags=all=... or a plain -ldflags", value)
			}
			value = strings.TrimSpace(rest)
		}
		user = value
	}
	flags, err := splitQuoted(user)
	if err != nil {
		return nil, fmt.Errorf("GOFLAGS: -ldflags: %w", err)
	}
	for _, flag := range flags {
		name, _, _ := strings.Cut(trimDashes(flag), "=")
		if name == "w" || name == "s" {
			drop = false
		}
	}
	if !drop && x == "" {
		return nil, nil // nothing to add to the flags of GOFLAGS
	}
	var parts []string
	if user != "" {
		parts = append(parts, user)
	}
	if drop {
		parts = append(parts, "-w")
	}
	if x != "" {
		parts = append(parts, x)
	}
	if len(parts) == 0 {
		return nil, nil
	}
	return []string{"-ldflags=" + strings.Join(parts, " ")}, nil
}

// trimDashes takes the one or two dashes off a flag, as Go's flag package reads -x and --x alike.
func trimDashes(flag string) string {
	return strings.TrimPrefix(strings.TrimPrefix(flag, "-"), "-")
}

// splitQuoted splits s at spaces as the go command splits GOFLAGS and -ldflags: a word that
// starts with a single or double quote runs to the next such quote, without escapes.
func splitQuoted(s string) ([]string, error) {
	var words []string
	for {
		s = strings.TrimLeft(s, " \t\n\r")
		if s == "" {
			return words, nil
		}
		if quote := s[0]; quote == '"' || quote == '\'' {
			end := strings.IndexByte(s[1:], quote)
			if end < 0 {
				return nil, fmt.Errorf("unterminated %c string", quote)
			}
			words = append(words, s[1:1+end])
			s = s[2+end:]
			continue
		}
		end := strings.IndexAny(s, " \t\n\r")
		if end < 0 {
			end = len(s)
		}
		words = append(words, s[:end])
		s = s[end:]
	}
}

// missingDependencyHint tells what to run when go build misses requirements of the generated
// main. An application that lists cmd/tifa as a tool has all of them after go mod tidy (see deps.go).
func missingDependencyHint(stderr string) string {
	for _, marker := range []string{"missing go.sum entry", "no required module provides", "updates to go.mod needed"} {
		if strings.Contains(stderr, marker) {
			return "\nthe application's go.mod lacks dependencies of the generated main, list the tifa command as a tool:\n\tgo get -tool github.com/liustack/tifa/cmd/tifa\n\tgo mod tidy"
		}
	}
	return ""
}

// outputPath is where tifa build writes the executable: the value of -o, which when relative is
// against the working directory (go build runs at the root of the application), or the default.
func outputPath(output, root, modulePath, goos string) (string, error) {
	if output == "" {
		return defaultOutput(root, modulePath, goos), nil
	}
	return filepath.Abs(output)
}

// defaultOutput is where tifa build writes the executable without -o: bin/ of the application,
// named as go build names it, after the last element of the module path that is not a major
// version (shop for example.com/shop/v2), with .exe added when goos, the system the build is for,
// is windows: Windows does not run a file without it.
func defaultOutput(root, modulePath, goos string) string {
	if prefix, _, ok := module.SplitPathVersion(modulePath); ok {
		modulePath = prefix
	}
	name := path.Base(modulePath)
	if goos == "windows" {
		name += ".exe"
	}
	return filepath.Join(root, "bin", name)
}

// goEnvOS returns GOOS as the go command sees it in root: the environment, or the file go env -w
// writes, or else the system tifa runs on. It is the system tifa build writes the program for.
func goEnvOS(ctx context.Context, root string) (string, error) {
	goenv := exec.CommandContext(ctx, "go", "env", "GOOS")
	goenv.Dir = root
	out, err := goenv.Output()
	if err != nil {
		return "", fmt.Errorf("go env GOOS: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}
