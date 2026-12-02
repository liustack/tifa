// Package e2e builds the tifa CLI, runs tifa build on the applications in test/apps and checks
// the results from the outside: the executable, its HTTP behaviour, its hooks and the type check
// of the generated TypeScript. The tests are slow and skipped unless TIFA_E2E=1.
package e2e

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/liustack/tifa/internal/ssr"
	"github.com/liustack/tifa/internal/testproc"
)

var (
	cliOnce sync.Once
	cliPath string
	cliErr  error
)

func TestMain(m *testing.M) {
	// The tests run the tifa built from this checkout, in apps that replace tifa with it. Such a
	// tifa would hand every command to go tool tifa, a second build of the same code, so the
	// marker of a forwarded command keeps it running the commands itself.
	os.Setenv("TIFA_FORWARDED", "1")
	// In GitHub Actions tifa prints its findings as workflow commands in place of the lines the
	// tests read.
	os.Unsetenv("GITHUB_ACTIONS")
	code := m.Run()
	if left := leftDaemons(); len(left) > 0 {
		fmt.Fprintf(os.Stderr, "playwright-cli daemons of this run still running: %v\n", left)
		code = 1
	}
	if cliPath != "" {
		os.RemoveAll(filepath.Dir(cliPath))
	}
	os.Exit(code)
}

func skipUnlessEnabled(t *testing.T) {
	t.Helper()
	if os.Getenv("TIFA_E2E") != "1" {
		t.Skip("end-to-end test, set TIFA_E2E=1 to run it")
	}
}

// repoRoot is the framework repository, two levels above this package.
func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// cli builds the tifa command once for all tests.
func cli(t *testing.T) string {
	t.Helper()
	cliOnce.Do(func() {
		dir, err := os.MkdirTemp("", "tifa-e2e-")
		if err != nil {
			cliErr = err
			return
		}
		cliPath = filepath.Join(dir, "tifa"+exeSuffix)
		cmd := exec.Command("go", "build", "-o", cliPath, "./cmd/tifa")
		cmd.Dir = repoRoot(t)
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			cliErr = &buildError{err: err, out: out}
		}
	})
	if cliErr != nil {
		t.Fatalf("build tifa: %v", cliErr)
	}
	return cliPath
}

type buildError struct {
	err error
	out []byte
}

func (e *buildError) Error() string { return e.err.Error() + "\n" + string(e.out) }

// build runs tifa build on test/apps/<app> and returns the executable.
func build(t *testing.T, app string) (dir, exe string) {
	t.Helper()
	dir = filepath.Join(repoRoot(t), "test", "apps", app)
	return dir, buildAt(t, dir)
}

// buildAt runs tifa build on the application in dir, whose Vite runs on Node, and returns the
// executable.
func buildAt(t *testing.T, dir string) (exe string) {
	t.Helper()
	return buildWith(t, dir, os.Getenv("PATH"))
}

// buildWith runs tifa build on the application in dir with the given PATH and returns the
// executable.
func buildWith(t *testing.T, dir, path string) (exe string) {
	t.Helper()
	exe, _ = buildWithOutput(t, dir, path)
	return exe
}

// buildWithOutput is buildWith that also returns what the build printed.
func buildWithOutput(t *testing.T, dir, path string) (exe, output string) {
	t.Helper()
	app := filepath.Base(dir)
	exe = filepath.Join(t.TempDir(), app)
	before := moduleFiles(t, dir)
	cmd := exec.Command(cli(t), "build", "--dir", dir, "-o", exe)
	// The flags of the caller stay.
	cmd.Env = append(os.Environ(), "PATH="+path, "GOFLAGS="+strings.TrimSpace(os.Getenv("GOFLAGS")+" -mod=readonly"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("tifa build %s: %v\n%s", app, err, out)
	}
	if after := moduleFiles(t, dir); after != before {
		t.Errorf("tifa build changed go.mod or go.sum of %s", app)
	}
	// go mod tidy keeps every module the generated main needs, because the app lists cmd/tifa as
	// a tool, so a tidy go.mod builds with -mod=readonly and stays unchanged. It runs after the
	// build, which writes the package .tifa/tifaapp that the request tests of an app import.
	tidy := exec.Command("go", "mod", "tidy", "-diff")
	tidy.Dir = dir
	if out, err := tidy.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy would change %s: %v\n%s", app, err, out)
	}
	info, err := os.Stat(exe)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("tifa build did not produce %s: %v", exe, err)
	}
	return exe, string(out)
}

// buildPGO returns the profile go build optimized exe with, from its build info, empty for none.
func buildPGO(t *testing.T, exe string) string {
	t.Helper()
	out, err := exec.Command("go", "version", "-m", exe).CombinedOutput()
	if err != nil {
		t.Fatalf("go version -m %s: %v\n%s", exe, err, out)
	}
	for line := range strings.Lines(string(out)) {
		if setting, ok := strings.CutPrefix(strings.TrimSpace(line), "build\t-pgo="); ok {
			return setting
		}
	}
	return ""
}

// typecheck runs tsc --noEmit in the app at dir, so the generated TypeScript in .tifa and the
// app's TSX check together. It skips when the app's npm packages or node are not installed.
func typecheck(t *testing.T, dir string) {
	t.Run("tsc", func(t *testing.T) {
		tsc := filepath.Join(dir, "node_modules", ".bin", "tsc")
		if _, err := os.Stat(tsc); err != nil {
			t.Skipf("run pnpm install --frozen-lockfile in %s for the type check: %v", dir, err)
		}
		if _, err := exec.LookPath("node"); err != nil {
			t.Skip("node is not installed, skipping the type check")
		}
		cmd := exec.Command(tsc, "--noEmit")
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("tsc --noEmit: %v\n%s", err, out)
		}
	})
}

// moduleFiles returns go.mod and go.sum of the app in dir.
func moduleFiles(t *testing.T, dir string) string {
	t.Helper()
	var all string
	for _, name := range []string{"go.mod", "go.sum"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		all += string(data)
	}
	return all
}

// withoutNode returns PATH without the directories that hold a node executable.
func withoutNode(t *testing.T) string {
	t.Helper()
	var dirs []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if _, err := os.Stat(filepath.Join(dir, "node")); err != nil {
			dirs = append(dirs, dir)
		}
	}
	path := strings.Join(dirs, string(filepath.ListSeparator))
	if node, err := lookPath("node", path); err == nil {
		t.Fatalf("PATH still finds %s", node)
	}
	return path
}

// lookPath is exec.LookPath in the directories of path.
func lookPath(file, path string) (string, error) {
	for _, dir := range filepath.SplitList(path) {
		candidate := filepath.Join(dir, file)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", exec.ErrNotFound
}

// lockedBuffer collects the output of a running process. A test reads it while the process
// runs, so a line the process wrote before answering a request may not be here yet: wait for it
// with waitFor, or for the end of the output with drained.
type lockedBuffer struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	drained chan struct{} // closed once the process closed its output and all of it is here
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// waitFor waits until ok holds for the output, and fails the test after ten seconds.
func (b *lockedBuffer) waitFor(t *testing.T, ok func(output string) bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(b.String()); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("output never got there:\n%s", b)
		}
	}
}

var listening = regexp.MustCompile(`listening on (http://\S+)`)

// start runs exe on a free port and returns its base URL once it listens. Its PATH has no node:
// a built application never needs it. args are more flags for it.
func start(t *testing.T, exe string, args ...string) (base string, cmd *exec.Cmd, output *lockedBuffer) {
	t.Helper()
	output = &lockedBuffer{drained: make(chan struct{})}
	cmd = exec.Command(exe, append([]string{"--server-addr", "127.0.0.1:0"}, args...)...)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "PATH=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "PATH="+withoutNode(t))
	// Stdout and stderr share one pipe, so the output keeps the order the process wrote it in:
	// a line printed by OnStart comes before the line saying the app listens.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout, cmd.Stderr = w, w
	err = testproc.Start(cmd)
	w.Close()
	if err != nil {
		r.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	})
	found := make(chan string, 1)
	go func() {
		defer close(output.drained)
		defer r.Close()
		scanner := bufio.NewScanner(io.TeeReader(r, output))
		for scanner.Scan() {
			if m := listening.FindStringSubmatch(scanner.Text()); m != nil {
				found <- m[1]
			}
		}
		io.Copy(output, r) // a line too long for the scanner
	}()
	select {
	case base = <-found:
	case <-time.After(20 * time.Second):
		t.Fatalf("%s did not start listening:\n%s", exe, output)
	}
	return base, cmd, output
}

// dataURL is the URL of the navigation data of url: the page URL and `_tifa=<build>.<layers>`, with a
// digit for each Load on the chain of the page, from the root Layout down, 1 for the ones it asks for.
func dataURL(url, build, layers string) string {
	sep := "?"
	if strings.Contains(url, "?") {
		sep = "&"
	}
	return url + sep + "_tifa=" + build + "." + layers
}

func get(t *testing.T, url string, header ...string) (int, http.Header, string) {
	t.Helper()
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	noSlots(t, url, string(data))
	return res.StatusCode, res.Header, string(data)
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatal(err)
	}
}

func request(t *testing.T, method, url, body string) (int, http.Header, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, res.Header, string(data)
}

func TestInterfaceApp(t *testing.T) {
	skipUnlessEnabled(t)
	if runtime.GOOS == "windows" {
		t.Skip("the test stops the app with SIGINT")
	}
	// An application without pages builds without Node.
	dir := filepath.Join(repoRoot(t), "test", "apps", "api")
	exe := buildWith(t, dir, withoutNode(t))
	if _, err := os.Stat(filepath.Join(dir, ".tifa", "routes.tsx")); !os.IsNotExist(err) {
		t.Errorf("an app without pages got TypeScript: %v", err)
	}
	list := exec.Command("go", "list", "./...")
	list.Dir = dir
	if out, err := list.CombinedOutput(); err != nil || strings.Contains(string(out), ".tifa") {
		t.Errorf("go list ./... in the app: %v\n%s", err, out)
	}

	base, cmd, output := start(t, exe)
	if !strings.Contains(output.String(), "apitest: started") {
		t.Errorf("OnStart did not run before listening:\n%s", output)
	}
	for _, tc := range []struct {
		method, path, body string
		status             int
		want               string
	}{
		{"GET", "/", "", 200, "home"},
		{"GET", "/health", "", 200, `{"status":"ok"}`},
		{"GET", "/orders/7", "", 200, `{"id":"7","note":""}`},
		{"POST", "/orders/9", `{"note":"gift"}`, 201, `{"id":"9","note":"gift"}`},
		{"GET", "/orders/missing", "", 404, `{"error":"Not Found"}`},
		{"GET", "/nowhere", "", 404, `{"error":"Not Found"}`},
		{"GET", "/orders/shipped", "", 409, `{"error":"order already shipped"}`},
		{"GET", "/orders/broken", "", 503, `{"error":"try again later"}`},
		{"DELETE", "/orders/7", "", 405, `{"error":"Method Not Allowed"}`},
		{"GET", "/notes?tag=x&limit=1", "", 200, `[{"text":"hi","tag":"x"}]`},
		{"GET", "/notes?limit=many", "", 400, `{"error":"invalid query parameter \"limit\""}`},
		{"POST", "/notes", `{"text":"a","tag":"t"}`, 200, `{"text":"a","tag":"t"}`},
		{"POST", "/notes", `{"text":""}`, 422, `{"error":"Unprocessable Entity","fields":{"text":"write something"}}`},
		// A plain error from Validate goes to OnError like one from the handler, and its text does not
		// reach the caller: the OnError of this app answers 503.
		{"POST", "/notes", `{"text":"far more than twenty letters"}`, 503, `{"error":"try again later"}`},
		{"DELETE", "/notes?tag=x", "", 204, ""},
	} {
		status, header, body := request(t, tc.method, base+tc.path, tc.body)
		if status != tc.status || body != tc.want {
			t.Errorf("%s %s: %d %s, want %d %s", tc.method, tc.path, status, body, tc.status, tc.want)
		}
		wantCache := "private, no-cache"
		if tc.status >= 400 {
			wantCache = "no-store"
		}
		if got := header.Get("Cache-Control"); got != wantCache {
			t.Errorf("%s %s: Cache-Control %q, want %q", tc.method, tc.path, got, wantCache)
		}
		if tc.path == "/orders/7" && header.Get("X-Pattern") != "/orders/{order}" {
			t.Errorf("OnRequest saw pattern %q", header.Get("X-Pattern"))
		}
	}

	// HEAD, OPTIONS and TRACE of route.go, and the OPTIONS Tifa answers for a route without one.
	if status, header, _ := request(t, "HEAD", base+"/probe", ""); status != 204 || header.Get("X-Probe") != "up" {
		t.Errorf("HEAD /probe: %d %v", status, header)
	}
	if status, header, _ := request(t, "GET", base+"/probe", ""); status != 405 || header.Get("Allow") != "HEAD, OPTIONS, TRACE" {
		t.Errorf("GET /probe: %d, Allow %q", status, header.Get("Allow"))
	}
	if status, _, body := request(t, "TRACE", base+"/probe", ""); status != 200 || body != "TRACE /probe" {
		t.Errorf("TRACE /probe: %d %q", status, body)
	}
	if status, header, body := request(t, "OPTIONS", base+"/health", ""); status != 204 || header.Get("Allow") != "GET, HEAD, OPTIONS" || body != "" {
		t.Errorf("OPTIONS /health: %d, Allow %q, %q", status, header.Get("Allow"), body)
	}

	// A public file is embedded without a modification time. Its ETag is the hash of its content
	// from the build, so a browser that revalidates gets a 304 and not the whole file again.
	robots, err := os.ReadFile(filepath.Join(dir, "public", "robots.txt"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(robots)
	etag := `"` + hex.EncodeToString(sum[:16]) + `"`
	status, header, body := get(t, base+"/robots.txt")
	if status != 200 || body != string(robots) || header.Get("ETag") != etag || header.Get("Cache-Control") != "no-cache" {
		t.Errorf("GET /robots.txt: %d %v %q", status, header, body)
	}
	if status, header, body := get(t, base+"/robots.txt", "If-None-Match", etag); status != 304 || body != "" || header.Get("ETag") != etag {
		t.Errorf("GET /robots.txt with its ETag: %d %v %q", status, header, body)
	}
	if status, _, body := get(t, base+"/robots.txt", "If-None-Match", `"other"`); status != 200 || body != string(robots) {
		t.Errorf("GET /robots.txt with another ETag: %d %q", status, body)
	}

	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("app exited with %v:\n%s", err, output)
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("app did not stop after SIGINT:\n%s", output)
	}
	<-output.drained
	if !strings.Contains(output.String(), "apitest: shut down") {
		t.Errorf("OnShutdown did not run:\n%s", output)
	}
}

var (
	headTags = regexp.MustCompile(`^<link rel="stylesheet" href="/assets/style-[\w-]+\.css">(<link rel="modulepreload" href="/assets/chunk-[\w-]+\.js">)*<script type="module" src="/assets/app-[\w-]+\.js"></script>$`)
	headURL  = regexp.MustCompile(`(?:href|src)="([^"]+)"`)
)

func TestPagesApp(t *testing.T) {
	skipUnlessEnabled(t)
	dir, exe := build(t, "pages")
	for _, name := range []string{"routes.tsx", "server.ts", "client.ts", "tsconfig.json", "app/shops/shop+/route.gen.ts", "runtime/client.ts"} {
		if _, err := os.Stat(filepath.Join(dir, ".tifa", filepath.FromSlash(name))); err != nil {
			t.Errorf("generated %s: %v", name, err)
		}
	}

	typecheck(t, dir)

	// tifa build writes no profile for go build, so the program is built without PGO.
	if _, err := os.Stat(filepath.Join(dir, ".tifa", "default.pgo")); !os.IsNotExist(err) {
		t.Errorf("tifa build wrote .tifa/default.pgo: %v", err)
	}
	if pgo := buildPGO(t, exe); pgo != "" {
		t.Errorf("built with the profile %q", pgo)
	}

	base, _, output := start(t, exe)
	// A browser dates the matches it hydrates by the age of the data the server sends.
	expectDatesInBrowser(t, "tifa-e2e-pa", base+"/shops/north", true)
	var built struct{ BuildID, Head string }
	readJSON(t, filepath.Join(dir, ".tifa", "dist", "build.json"), &built)
	// The head loads the stylesheet, the shared chunks and the entry, in that order.
	if !headTags.MatchString(built.Head) {
		t.Fatalf("build.json head %s", built.Head)
	}

	// A page renders in the VM with the Loads' data.
	status, header, body := get(t, base+"/shops/north/items/apple")
	if status != 200 || header.Get("X-Tifa-Render") != "vm" {
		t.Errorf("page: %d %v", status, header)
	}
	// No Cache-Control from the app: a shared cache must not store the page.
	if got := header.Get("Cache-Control"); got != "private, no-cache" {
		t.Errorf("page Cache-Control %q", got)
	}
	checkRoutersAgree(t, base)
	// The data goes into the page as JSON through the tifa.data adapter.
	for _, want := range []string{"<html", "Apple", "Shop north", built.Head, `$_TSR.t.get("tifa.data")("{\"id\":\"north\",\"name\":\"Shop north\"}")`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %s:\n%s", want, body)
		}
	}
	// app/setup.ts runs before any route module evaluates: the root Layout reads at its
	// own top level what it set, in the VM and in the browser.
	_, _, body = get(t, base+"/")
	if !strings.Contains(body, `<nav data-setup="ran">`) {
		t.Errorf("the root Layout did not see what setup.ts set:\n%s", body)
	}
	expectSetupInBrowser(t, "tifa-e2e-su", base+"/")
	// Intl formats in the locale and the time zone the page passes, as Chromium does.
	_, _, body = get(t, base+"/receipt")
	// A -0 inside the data renders as -¥0.00, and the page carries it as -0, so the browser
	// hydrates the same text.
	for _, want := range []string{"¥1,234.50", `<p id="refunded">-¥0.00</p>`, `\"refunded\":-0,`, "2025/8/17", "2025年8月17日星期日 04:05"} {
		if !strings.Contains(body, want) {
			t.Errorf("receipt lacks %s:\n%s", want, body)
		}
	}
	// A browser reads a JSON number as a double, so tifa refuses to send an integer it would read as
	// another number. A field with `json:",string"` arrives whole, as a string, in the page and in the
	// data of a navigation. The numbers a double holds stay numbers: a time in milliseconds and a
	// float64 of any size.
	_, _, body = get(t, base+"/bigid")
	for _, want := range []string{`<p id="id">9007199254740993</p>`, `<p id="stamp">1763300000123</p>`, `<p id="big">100000000000000000</p>`, `\"id\":\"9007199254740993\",\"stamp\":1763300000123,\"big\":100000000000000000`} {
		if !strings.Contains(body, want) {
			t.Errorf("bigid lacks %s:\n%s", want, body)
		}
	}
	_, _, bigAnswer := get(t, dataURL(base+"/bigid", built.BuildID, "01"))
	if !strings.Contains(bigAnswer, `"data":{"id":"9007199254740993","stamp":1763300000123,"big":100000000000000000}`) {
		t.Errorf("bigid data request: %s", bigAnswer)
	}
	// The same id without the tag is refused: the page and its data request fail, and the log says where.
	for _, target := range []string{base + "/bigid/refused", dataURL(base+"/bigid/refused", built.BuildID, "01")} {
		if status, _, body := get(t, target); status != 500 || strings.Contains(body, "9007199254740992") {
			t.Errorf("GET %s: %d %s, want 500 and no rounded number", target, status, body)
		}
	}
	output.waitFor(t, func(out string) bool {
		return strings.Contains(out, "the Load of /bigid/refused writes the number 9007199254740993 at id, and a browser reads it as 9007199254740992")
	})
	expectBigIDInBrowser(t, "tifa-e2e-bi", base+"/bigid")
	// Data made of what could break a page reaches it, and the browser, as the text Go wrote: the
	// server fills the page with the data after the VM wrote it, in every form the page goes out in.
	_, _, answer := get(t, dataURL(base+"/hostile", built.BuildID, "001"))
	var hostileAnswer struct {
		Routes map[string]struct{ Data json.RawMessage }
	}
	if err := json.Unmarshal([]byte(answer), &hostileAnswer); err != nil || len(hostileAnswer.Routes["app/hostile/route"].Data) == 0 {
		t.Fatalf("data request: %v %s", err, answer)
	}
	hostile := hostileAnswer.Routes
	written := `$_TSR.t.get("tifa.data")("` + ssr.ScriptString(string(ssr.EscapeAboveFFFF(hostile["app/hostile/route"].Data))) + `")`
	_, firstHeader, hostileFirst := get(t, base+"/hostile")
	_, secondHeader, hostileSecond := get(t, base+"/hostile")
	if firstHeader.Get("X-Tifa-Render") != "vm" || secondHeader.Get("X-Tifa-Render") != "memo" || hostileFirst != hostileSecond {
		t.Errorf("hostile data: %s then %s, the pages are the same: %v", firstHeader.Get("X-Tifa-Render"), secondHeader.Get("X-Tifa-Render"), hostileFirst == hostileSecond)
	}
	for _, page := range []string{hostileFirst, hostileSecond} {
		for _, want := range []string{written, `<pre id="slot">~0123456789abcdef0123456789abcdef.0. ~00000000000000000000000000000000.1.</pre>`, `<p id="emoji">grin 😀 and 𝒳</p>`, `<p id="list">3</p>`} {
			if !strings.Contains(page, want) {
				t.Errorf("hostile page lacks %s:\n%s", want, page)
			}
		}
		// No script element ends early or starts, and no separator or control character is in a script.
		if strings.Contains(page, "<script>window.pwned") || strings.Count(page, "<script") != strings.Count(page, "</script>") {
			t.Errorf("hostile page has a script of the data:\n%s", page)
		}
		for _, script := range scriptBodies.FindAllStringSubmatch(page, -1) {
			if strings.ContainsRune(script[1], 0x2028) || strings.ContainsRune(script[1], 0x2029) {
				t.Errorf("a script of the hostile page has a line or paragraph separator")
			}
		}
	}
	// The error page of a Load that failed below a Layout keeps the data of the Layout, which is long
	// enough to be a slot, and carries it as the VM would have written it.
	_, _, banner := get(t, dataURL(base+"/hostile/gone", built.BuildID, "010"))
	var layoutAnswer struct {
		Routes map[string]struct{ Data json.RawMessage }
	}
	if err := json.Unmarshal([]byte(banner), &layoutAnswer); err != nil || len(layoutAnswer.Routes["app/hostile/layout"].Data) == 0 {
		t.Fatalf("data request of the Layout: %v %s", err, banner)
	}
	bannerWritten := `$_TSR.t.get("tifa.data")("` + ssr.ScriptString(string(ssr.EscapeAboveFFFF(layoutAnswer.Routes["app/hostile/layout"].Data))) + `")`
	status, _, gone := get(t, base+"/hostile/gone")
	if status != 404 {
		t.Errorf("/hostile/gone: status %d", status)
	}
	for _, want := range []string{bannerWritten, `<p id="gone">Nothing is here.</p>`, "data-tsr-stream-part"} {
		if !strings.Contains(gone, want) {
			t.Errorf("error page of /hostile/gone lacks %s:\n%s", want, gone)
		}
	}
	if strings.Count(gone, "<script") != strings.Count(gone, "</script>") {
		t.Errorf("error page of /hostile/gone has a script of the data")
	}
	// Gzip and zstd forms of the cached page are the page as well.
	for _, encoding := range []string{"gzip", "zstd"} {
		if body := encoded(t, base+"/hostile", encoding); body != hostileFirst {
			t.Errorf("hostile page as %s differs from the page", encoding)
		}
	}
	// The same data gives the same ETag, answered 304.
	if status, notModified, _ := get(t, base+"/shops/north/items/apple", "If-None-Match", header.Get("ETag")); status != 304 || notModified.Get("Cache-Control") != "private, no-cache" {
		t.Errorf("If-None-Match: %d %v", status, notModified)
	}
	// SSR = false skips the VM and carries the data.
	status, header, body = get(t, base+"/account/login")
	if status != 200 || header.Get("X-Tifa-Render") != "none" || !strings.Contains(body, `id="tifa-data"`) || !strings.Contains(body, built.Head) {
		t.Errorf("SSR = false: %d %v\n%s", status, header, body)
	}
	if got := header.Get("Cache-Control"); got != "private, no-cache" {
		t.Errorf("SSR = false Cache-Control %q", got)
	}
	// A page renders once.
	_, first, _ := get(t, base+"/shops/south")
	_, second, _ := get(t, base+"/shops/south")
	if first.Get("X-Tifa-Render") != "vm" || second.Get("X-Tifa-Render") != "memo" {
		t.Errorf("render memo: %s then %s", first.Get("X-Tifa-Render"), second.Get("X-Tifa-Render"))
	}
	// The router in the VM reads a query parameter as the browser does: the escape of a byte
	// that is no UTF-8 is U+FFFD, the same as query-cases.json says the browser reads.
	for query, want := range map[string]string{"%FF": "\uFFFD", "%C3%28": "\uFFFD("} {
		status, header, body := get(t, base+"/shops/south?sort="+query)
		if status != 200 || header.Get("X-Tifa-Render") != "vm" || !strings.Contains(body, `<p id="sort">`+want+`</p>`) {
			t.Errorf("?sort=%s: %d %s, want <p id=\"sort\">%s</p>:\n%s", query, status, header.Get("X-Tifa-Render"), want, body)
		}
	}
	// Memo = false renders on every request.
	_, roll1, rollBody1 := get(t, base+"/dice")
	_, roll2, rollBody2 := get(t, base+"/dice")
	if roll1.Get("X-Tifa-Render") != "vm" || roll2.Get("X-Tifa-Render") != "vm" || rollBody1 == rollBody2 {
		t.Errorf("Memo = false: %s then %s, equal pages: %v", roll1.Get("X-Tifa-Render"), roll2.Get("X-Tifa-Render"), rollBody1 == rollBody2)
	}
	// Requests that miss the cache at the same time share one render. Those that come after it
	// find the cache.
	checkBurst(t, base+"/shops/south?sort=desc", 20)
	// A navigation asks for the listed routes and gets their results by route ID.
	status, header, body = get(t, dataURL(base+"/shops/north/items/apple", built.BuildID, "011"))
	if status != 200 || body != `{"routes":{"app/shops/shop+/items/item+/route":{"status":200,"data":{"id":"apple","title":"Apple","price":1.5,"tags":["fruit"]}},"app/shops/shop+/layout":{"status":200,"data":{"id":"north","name":"Shop north"}}}}` {
		t.Errorf("data request: %d %v %s", status, header, body)
	}
	if got := header.Get("Cache-Control"); got != "private, no-cache" {
		t.Errorf("data request Cache-Control %q", got)
	}
	if status, _, _ := get(t, dataURL(base+"/shops/north", "old", "1")); status != 409 {
		t.Errorf("other build: %d", status)
	}
	// 404 at every level renders the right Error with status 404.
	for path, want := range map[string]string{
		"/nowhere":                "This page does not exist.",
		"/shops/north/items/pear": "No such item.",
		"/shops/closed":           "This page does not exist.",
	} {
		status, _, body := get(t, base+path)
		if status != 404 || !strings.Contains(body, want) || !strings.Contains(body, built.Head) {
			t.Errorf("%s: %d\n%s", path, status, body)
		}
	}
	// The guide's Layout sets the language of <html> through head, over the root Layout's
	// htmlAttributes, also on its 404 pages, a URL below it that matches no page among them. A
	// Layout that fails keeps the root's language. Go writes the document of a page without SSR,
	// and the browser sets them.
	for path, want := range map[string]struct {
		status int
		html   string
	}{
		"/":                       {200, `<html lang="en">`},
		"/guide/zh-CN":            {200, `<html lang="zh-CN" dir="ltr">`},
		"/guide/en-US":            {200, `<html lang="en-US" dir="ltr">`},
		"/guide/zh-CN/topics/tea": {200, `<html lang="zh-CN" dir="ltr">`},
		"/guide/zh-CN/topics/pu":  {404, `<html lang="zh-CN" dir="ltr">`},
		"/guide/xx":               {404, `<html lang="en" dir="ltr">`},
		"/guide/zh-CN/a/b":        {404, `<html lang="zh-CN" dir="ltr">`},
		"/guide/zh-CN/plain":      {200, `<html>`},
	} {
		status, _, body := get(t, base+path)
		if start := "<!DOCTYPE html>" + want.html + "<head>"; status != want.status || !strings.HasPrefix(body, start) {
			t.Errorf("%s: %d, want %d and a document starting %s:\n%.200s", path, status, want.status, start, body)
		}
	}
	// Bundle files are served with a long cache and their type.
	for _, m := range headURL.FindAllStringSubmatch(built.Head, -1) {
		status, header, _ := get(t, base+m[1])
		kind := "text/javascript"
		if strings.HasSuffix(m[1], ".css") {
			kind = "text/css"
		}
		if status != 200 || !strings.Contains(header.Get("Cache-Control"), "immutable") || !strings.HasPrefix(header.Get("Content-Type"), kind) {
			t.Errorf("%s: %d %v", m[1], status, header)
		}
	}
	checkClientOnlyKeepsItsComponent(t, base)

}

// checkBurst sends n requests for the page at url at once, with a cold cache. One
// of them renders in the VM, and the others get the same page.
func checkBurst(t *testing.T, url string, n int) {
	t.Helper()
	type answer struct {
		status int
		render string
		body   string
		err    error
	}
	answers := make([]answer, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range answers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			res, err := http.Get(url)
			if err != nil {
				answers[i].err = err
				return
			}
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			answers[i] = answer{res.StatusCode, res.Header.Get("X-Tifa-Render"), string(body), err}
		}()
	}
	close(start)
	wg.Wait()
	by := map[string]int{}
	for i, a := range answers {
		if a.err != nil || a.status != 200 || a.body != answers[0].body {
			t.Errorf("burst request %d: %d %v", i, a.status, a.err)
		}
		by[a.render]++
	}
	if by["vm"] != 1 || by["shared"]+by["memo"] != n-1 {
		t.Errorf("a burst of %d requests was answered by %v, want one render", n, by)
	}
}

// slotPattern is what the server writes into a page where the text of a Load's data goes, until it
// fills it after the render (internal/ssr/slots.go): a ~, the nonce of the render, a dot, a number and a
// dot. No page leaves the server with one.
var slotPattern = regexp.MustCompile(`~[0-9a-f]{32}\.[0-9]+\.`)

// knownFakeSlots are the two slots that the data of /hostile in the app test/apps/pages spells on
// purpose. They are not the slots of any render, so the server leaves them as they are.
var knownFakeSlots = []string{"~0123456789abcdef0123456789abcdef.0.", "~00000000000000000000000000000000.1."}

// noSlots fails the test when body, an answer for url, still has a slot, apart from the two fake ones
// that the data of /hostile holds.
func noSlots(t *testing.T, url, body string) {
	t.Helper()
	for _, fake := range knownFakeSlots {
		body = strings.ReplaceAll(body, fake, "")
	}
	if slotPattern.MatchString(body) {
		t.Errorf("GET %s: the page has a slot that was not filled: %s", url, slotPattern.FindString(body))
	}
}

// scriptBodies finds the text of every script element of a page.
var scriptBodies = regexp.MustCompile(`(?s)<script[^>]*>(.*?)</script>`)

// encoded fetches url with Accept-Encoding: encoding (gzip or zstd) and returns the page decoded.
func encoded(t *testing.T, url, encoding string) string {
	t.Helper()
	client := &http.Client{Transport: &http.Transport{DisableCompression: true}}
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept-Encoding", encoding)
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if got := res.Header.Get("Content-Encoding"); got != encoding {
		t.Fatalf("GET %s with %s: Content-Encoding %q", url, encoding, got)
	}
	var plain io.Reader
	switch encoding {
	case "gzip":
		plain, err = gzip.NewReader(res.Body)
	case "zstd":
		plain, err = zstd.NewReader(res.Body)
	}
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(plain)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
