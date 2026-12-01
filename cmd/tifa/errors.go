package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/liustack/tifa/internal/codegen"
	"github.com/liustack/tifa/internal/deverrors"
	"github.com/spf13/cobra"
)

// errorsWait bounds how long tifa errors waits for tifa dev, which answers once the build that
// runs has ended. The first build of an app can take a minute.
const errorsWait = 3 * time.Minute

func newErrorsCmd() *cobra.Command {
	var dir string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "errors",
		Short: "Print the errors tifa dev saw since the last build",
		Long: `errors asks the tifa dev that runs in the application for the errors since its last build
started: a build that failed or an app that did not start or stopped, the unexpected errors of
requests, the errors of the browser that its pages reported (hydration mismatches, uncaught
errors, unhandled rejections, what the Content-Security-Policy blocked) and pages whose two renders differ. Run it after changing code and
after opening or reloading the pages you changed. A file saved just before goes into a build first,
and during a build it waits for the build to end.

Errors of the browser come only from pages that loaded in a browser. A last line names the pages
that did since the last build, or says that none did and the browser was not checked.

The warnings of the last build are listed after the errors. They do not change the exit status.

It exits with status 0 when there is no error, 1 when there are errors, and 2 when no tifa dev
runs in the application.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root, err := filepath.Abs(dir)
			if err != nil {
				return err
			}
			holder, err := devRecord(root)
			if err != nil {
				return &exitError{code: 2, err: err}
			}
			if holder.URL == "" || !processAlive(holder.PID) {
				return &exitError{code: 2, err: errNotRunning}
			}
			report, err := askDev(holder)
			if err != nil {
				return &exitError{code: 2, err: err}
			}
			out := cmd.OutOrStdout()
			if asJSON {
				indented, err := json.Marshal(report.Normal(), jsontext.WithIndent("  "))
				if err != nil {
					return err
				}
				_, err = out.Write(append(indented, '\n'))
			} else {
				_, err = io.WriteString(out, errorsText(report))
			}
			if err != nil {
				return err
			}
			if !report.Empty() {
				return &exitError{code: 1}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&dir, "dir", ".", "application root, the directory holding go.mod and app/")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the errors as JSON")
	return cmd
}

// testHookDevRecord lets tests act once tifa errors has looked at .tifa/dev.lock.
var testHookDevRecord func()

// errNotRunning says that no tifa dev runs in the app.
var errNotRunning = errors.New("tifa dev is not running in this app. Start it with go tool tifa dev")

// devRecord reads what the holder of the lock of the app at root wrote into .tifa/dev.lock. It does
// not take the lock, which a tifa dev or tifa build that starts meanwhile would then fail to get,
// and does not create .tifa. The record stays after its holder ended: a zero record means there is
// none, and the caller checks that its process lives and that the address answers for it.
func devRecord(root string) (lockHolder, error) {
	var holder lockHolder
	data, err := os.ReadFile(filepath.Join(root, codegen.Dir, codegen.LockFile))
	if testHookDevRecord != nil {
		testHookDevRecord()
	}
	if errors.Is(err, fs.ErrNotExist) {
		return holder, nil
	}
	if err != nil {
		return holder, err
	}
	// A holder that is still writing its record leaves one that does not parse: no address yet.
	_ = json.Unmarshal(data, &holder)
	return holder, nil
}

// askDev gets the report of the tifa dev that holder names. An address where nothing answers, or
// an answer that does not name the process of holder, as from a program that took the port of a
// tifa dev that ended, means no tifa dev runs.
func askDev(holder lockHolder) (deverrors.Report, error) {
	var report deverrors.Report
	url := holder.URL
	client := &http.Client{Timeout: errorsWait}
	resp, err := client.Get(url + deverrors.Path)
	if err != nil {
		return report, fmt.Errorf("%w (nothing answers at %s: %v)", errNotRunning, url, err)
	}
	defer resp.Body.Close()
	if resp.Header.Get(deverrors.PIDHeader) != strconv.Itoa(holder.PID) {
		return report, fmt.Errorf("%w (the program at %s is not the tifa dev of .tifa/dev.lock)", errNotRunning, url)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return report, fmt.Errorf("reading the answer of tifa dev at %s: %w", url, err)
	}
	if resp.StatusCode != http.StatusOK {
		return report, fmt.Errorf("tifa dev at %s answered %s: %s", url, resp.Status, strings.TrimSpace(string(body)))
	}
	if err := json.Unmarshal(body, &report); err != nil {
		return report, fmt.Errorf("tifa dev at %s answered no report: %w", url, err)
	}
	return report, nil
}

// errorsText writes each error as a heading line with its text below, indented, and a blank line
// between errors.
func errorsText(r deverrors.Report) string {
	if r.Empty() {
		return "No errors since the last build.\n" + browserText(r) + warningsText(r.Warnings, "\n")
	}
	var entries []string
	entry := func(heading string, count int, lines ...string) {
		if count > 1 {
			heading += fmt.Sprintf(" (×%d)", count)
		}
		var b strings.Builder
		b.WriteString(heading + "\n")
		for _, text := range lines {
			for line := range strings.SplitSeq(strings.TrimRight(ansiColor.ReplaceAllString(text, ""), "\n"), "\n") {
				b.WriteString(strings.TrimRight("  "+line, " ") + "\n")
			}
		}
		entries = append(entries, b.String())
	}
	if f := r.Failure; f != nil {
		entry(f.Title, 1, f.Error)
	}
	for _, e := range r.Requests {
		var lines []string
		if e.Message != http.StatusText(e.Status) {
			lines = append(lines, "Users see: "+e.Message)
		}
		entry(fmt.Sprintf("Request failed: %s %s, %d %s", e.Method, e.URL, e.Status, http.StatusText(e.Status)), e.Count, append(lines, e.Error)...)
	}
	for _, e := range r.Browser {
		entry(fmt.Sprintf("%s in the browser: %s", e.Title, e.URL), e.Count, e.Text)
	}
	for _, e := range r.Renders {
		entry(fmt.Sprintf("Renders differently each time: %s %s", e.Method, e.URL), e.Count, e.Text)
	}
	text := strings.Join(entries, "\n")
	if browser := browserText(r); browser != "" {
		text += "\n" + browser
	}
	return text + warningsText(r.Warnings, "\n")
}

// browserText says which pages loaded in a browser since the last build, or that none did, so the
// errors of the browser were not checked. An app without pages has no such line.
func browserText(r deverrors.Report) string {
	if !r.HasPages {
		return ""
	}
	if len(r.BrowserPages) == 0 {
		return "Browser not checked: no page loaded in a browser since the last build. Open the pages you changed.\n"
	}
	paths := make([]string, len(r.BrowserPages))
	for i, page := range r.BrowserPages {
		paths[i] = pagePath(page)
	}
	return "Loaded in a browser since the last build: " + strings.Join(paths, ", ") + ".\n"
}

// pagePath returns the path and query of the address of a page, the address as it is when it has
// none.
func pagePath(page string) string {
	u, err := url.Parse(page)
	if err != nil || u.Path == "" {
		return page
	}
	return u.RequestURI()
}

// warningsText lists the warnings under a heading, after the lead, nothing when there are none.
func warningsText(warnings []string, lead string) string {
	if len(warnings) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(lead + "Warnings (they do not fail anything):\n")
	for _, w := range warnings {
		b.WriteString(strings.TrimRight("  "+ansiColor.ReplaceAllString(w, ""), " ") + "\n")
	}
	return b.String()
}

// ansiColor matches the color codes in the messages of Vite and the Go compiler.
var ansiColor = regexp.MustCompile(`\x1b\[[0-9;]*m`)
