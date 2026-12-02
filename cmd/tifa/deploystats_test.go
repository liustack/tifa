package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liustack/tifa"
)

// healthyStats is a program that serves well: a memo that hits, no 503, no VM replaced.
func healthyStats() tifa.ServerStats {
	return tifa.ServerStats{
		SSR:       tifa.SSRStats{VMs: 2, Renders: 400, RenderTime: 400 * 12 * time.Millisecond, Memory: 40e6},
		Memo:      tifa.MemoStats{Entries: 30, Hits: 3600, Misses: 400, Routes: map[string]tifa.MemoRouteStats{"/store": {Hits: 3000, Misses: 100}, "/store/products/{product}": {Hits: 600, Misses: 300}}},
		MemoBytes: 5 << 20, MemoSize: 64 << 20,
		Runtime: tifa.RuntimeStats{Goroutines: 12, GOMAXPROCS: 2, LiveHeapBytes: 30e6, HeapGoalBytes: 60e6, TotalMemoryBytes: 120e6, GCCycles: 50,
			GCPauses: 100, GCPauseP50Time: 100 * time.Microsecond, GCPauseP99Time: 400 * time.Microsecond, GCPauseMaxTime: time.Millisecond,
			GOGC: 100, GOMEMLIMITBytes: 900e6, CPUTime: 60 * time.Second, GCCPUTime: 3 * time.Second},
		Process: tifa.ProcessStats{PID: 812, Started: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC), UpTime: 3 * time.Hour, Module: "example.com/shop",
			Revision: "ccc333aaa111bbb222", Tifa: "v0.10.3", GoVersion: "go1.27.2"},
	}
}

func liveOf(t *testing.T, s tifa.ServerStats) liveStats {
	t.Helper()
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	l, err := parseLiveStats(data)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func kinds(fs []finding) string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Kind+" "+f.Route)
	}
	return strings.Join(out, ", ")
}

// A program that serves well gets no finding. Each check speaks from its threshold on, and not
// below it.
func TestChecksSpeakOnlyPastTheirThresholds(t *testing.T) {
	if got := checksOf(liveOf(t, healthyStats())); len(got) != 0 {
		t.Errorf("healthy: %s", kinds(got))
	}
	for _, c := range []struct {
		name  string
		edit  func(*tifa.ServerStats)
		want  string // kinds, "" for none
		words []string
	}{
		{"data changes", func(s *tifa.ServerStats) {
			s.Memo.Routes["/store/products/{product}"] = tifa.MemoRouteStats{Hits: 2, Misses: 200, SamePage: 180}
		}, "memo-data-changes /store/products/{product}", []string{"180 of its 200 renders", "tifatest.StartPages"}},
		{"data changes, few misses", func(s *tifa.ServerStats) {
			s.Memo.Routes["/a"] = tifa.MemoRouteStats{Misses: 19, SamePage: 19}
		}, "", nil},
		{"data changes, less than half", func(s *tifa.ServerStats) {
			s.Memo.Routes["/a"] = tifa.MemoRouteStats{Misses: 100, SamePage: 49}
		}, "", nil},
		{"data changes, the route hits anyway", func(s *tifa.ServerStats) {
			s.Memo.Routes["/a"] = tifa.MemoRouteStats{Hits: 100, Misses: 100, SamePage: 100}
		}, "", nil},
		{"memo full", func(s *tifa.ServerStats) { s.MemoBytes, s.Memo.Evictions = 60<<20, 100 }, "memo-full ", []string{"60.0 MiB of 64.0 MiB", "dropped 100 pages", "ssr.memo_size"}},
		{"memo full, few drops", func(s *tifa.ServerStats) { s.MemoBytes, s.Memo.Evictions = 60<<20, 39 }, "", nil},
		{"memo with room", func(s *tifa.ServerStats) { s.MemoBytes, s.Memo.Evictions = 50<<20, 1000 }, "", nil},
		{"turned away", func(s *tifa.ServerStats) { s.SSR.Rejected = 10 }, "turned-away ", []string{"10 requests were turned away with 503", "of 410 that needed a render", "ssr.vms", "ssr.queue_limit"}},
		{"turned away, few", func(s *tifa.ServerStats) { s.SSR.Rejected = 9 }, "", nil},
		{"turned away, one in a thousand", func(s *tifa.ServerStats) { s.SSR.Rejected, s.SSR.Renders = 10, 9990 }, "turned-away ", []string{"of 10000 that needed a render"}},
		{"turned away, a smaller share", func(s *tifa.ServerStats) { s.SSR.Rejected, s.SSR.Renders = 10, 9991 }, "", nil},
		{"replaced often", func(s *tifa.ServerStats) { s.SSR.Replaced = 7 }, "vms-replaced ", []string{"7 VMs were replaced", "one every 26m", "ssr.vm_memory"}},
		{"replaced now and then", func(s *tifa.ServerStats) { s.SSR.Replaced = 6 }, "", nil},
		{"replaced twice", func(s *tifa.ServerStats) { s.SSR.Replaced, s.Process.UpTime = 2, time.Minute }, "", nil},
		{"failed", func(s *tifa.ServerStats) { s.SSR.Failed = 5 }, "renders-failed ", []string{"5 of 400 renders failed", "tifa deploy logs"}},
		{"failed, few", func(s *tifa.ServerStats) { s.SSR.Failed = 4 }, "", nil},
		{"failed, a small share", func(s *tifa.ServerStats) { s.SSR.Failed, s.SSR.Renders = 9, 1000 }, "", nil},
		{"near GOMEMLIMIT", func(s *tifa.ServerStats) { s.Runtime.TotalMemoryBytes = 810e6 }, "go-memory-limit ", []string{"810.0 MB of its limit of 900.0 MB", "5% of the CPU time"}},
		{"below GOMEMLIMIT", func(s *tifa.ServerStats) { s.Runtime.TotalMemoryBytes = 800e6 }, "", nil},
		{"no GOMEMLIMIT", func(s *tifa.ServerStats) { s.Runtime.GOMEMLIMITBytes, s.Runtime.TotalMemoryBytes = math.MaxInt64, 5e9 }, "", nil},
	} {
		s := healthyStats()
		c.edit(&s)
		got := checksOf(liveOf(t, s))
		if k := kinds(got); k != c.want {
			t.Errorf("%s: %q, want %q", c.name, k, c.want)
			continue
		}
		for _, w := range c.words {
			if !strings.Contains(got[0].Says+" "+got[0].Do, w) {
				t.Errorf("%s: lacks %q: %+v", c.name, w, got[0])
			}
		}
	}
}

// liveApp makes the app of the fake server at home answer stats as a program of this Tifa does:
// its .env sets the debug socket as setup writes it, the socket file is there, and the program of
// the release prints s, and writes the folder it runs in and its arguments into .run/stats-args.
// Like the real program, it reads the path from the .env of the folder it runs in, and says that
// the setting is empty or that nothing answers in the words of server/debugsocket.go.
func liveApp(t *testing.T, home string, s tifa.ServerStats) {
	t.Helper()
	writeFile(t, filepath.Join(home, ".config", "systemd", "user", "tifa-shop.service"), unitsOf("shop", 9531, "", false, false).service)
	// The service runs, unless the test said otherwise.
	if _, err := os.Stat(filepath.Join(home, ".run", "show")); err != nil {
		writeFile(t, filepath.Join(home, ".run", "show"), activeShow)
	}
	sock := filepath.Join(home, ".run", "tifa-shop", "debug.sock")
	writeFile(t, sock, "")
	writeFile(t, filepath.Join(home, "shop", "shared", ".env"), "# mine\nSERVER_DEBUG_SOCKET="+sock+"\n")
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	current, err := filepath.EvalSymlinks(filepath.Join(home, "shop", "current"))
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(current, "shop")
	writeFile(t, program, fmt.Sprintf(`#!/bin/sh
if [ "$1" = version ]; then printf 'example.com/shop v0.0.0\ntifa v0.12.0\ngo1.27.2\n'; exit 0; fi
echo "$PWD $*" > %s
sock=$(sed -n 's/^SERVER_DEBUG_SOCKET=//p' .env)
if [ -z "$sock" ]; then echo "server.debug_socket is empty, so the program opens no debug socket: set it" >&2; exit 1; fi
if [ ! -e "$sock" ]; then echo "nothing answers on $sock: the program does not run, or runs with another server.debug_socket (connect: no such file or directory)" >&2; exit 1; fi
cat <<'EOF'
%s
EOF
`, shellQuote(filepath.Join(home, ".run", "stats-args")), data))
	if err := os.Chmod(program, 0o755); err != nil {
		t.Fatal(err)
	}
}

const activeShow = "ActiveState=active\nActiveEnterTimestamp=Fri 2026-11-20 12:00:05 UTC\nMainPID=0\n"

// status ends with the checks of the program, read from its debug socket by the program of the
// release, in the folder of the service and with the path of the socket.
func TestDeployStatusChecks(t *testing.T) {
	root, home := statusApp(t, activeShow)
	liveApp(t, home, healthyStats())
	out, _, err := run(t, "deploy", "status", "--dir", root)
	if err != nil || !strings.HasSuffix(out, "  checks   nothing to change (render memo, render queue, VMs, Go memory)\n") {
		t.Fatalf("%v\n%s", err, out)
	}
	args, _ := os.ReadFile(filepath.Join(home, ".run", "stats-args"))
	if want := filepath.Join(home, "shop", "shared") + " stats\n"; string(args) != want {
		t.Errorf("the program ran as %q, want %q", args, want)
	}

	s := healthyStats()
	s.SSR.Rejected = 12
	s.Memo.Routes["/store/products/{product}"] = tifa.MemoRouteStats{Hits: 2, Misses: 200, SamePage: 180}
	liveApp(t, home, s)
	out, _, err = run(t, "deploy", "status", "--dir", root)
	if err != nil || !strings.Contains(out, "  checks   2 to look at\n           - /store/products/{product}: 180 of its 200 renders") || !strings.Contains(out, "           - 12 requests were turned away with 503") {
		t.Errorf("%v\n%s", err, out)
	}
	out, _, err = run(t, "deploy", "status", "--json", "--dir", root)
	var got struct{ Checks checksReport }
	if err != nil || json.Unmarshal([]byte(out), &got) != nil || !got.Checks.Read || kinds(got.Checks.Found) != "memo-data-changes /store/products/{product}, turned-away " {
		t.Errorf("--json: %v %+v\n%s", err, got, out)
	}
}

// Without a socket to read, status says why in one line and does not fail: no app, the setting
// empty, a release from an older Tifa, a service that does not run, a program that opens no socket.
func TestDeployStatusChecksNotRead(t *testing.T) {
	root, home := statusApp(t, activeShow)
	out, _, err := run(t, "deploy", "status", "--dir", root)
	if err != nil || !strings.HasSuffix(out, "  checks   not read: the app has no service on this server: run go tool tifa deploy\n") {
		t.Errorf("no unit: %v\n%s", err, out)
	}
	liveApp(t, home, healthyStats())
	env := filepath.Join(home, "shop", "shared", ".env")
	writeFile(t, env, "# mine\nSERVER_DEBUG_SOCKET=\n")
	out, _, err = run(t, "deploy", "status", "--dir", root)
	if want := "  checks   not read: server.debug_socket is empty for shop, so its program opens no debug socket. An app set up by an older Tifa gets it from go tool tifa deploy setup, run once. Else turn it on: go tool tifa deploy env set SERVER_DEBUG_SOCKET, with the value " + filepath.Join(home, ".run", "tifa-shop", "debug.sock") + "\n"; err != nil || !strings.HasSuffix(out, want) {
		t.Errorf("empty: %v\n%s\nwant %s", err, out, want)
	}
	current, _ := filepath.EvalSymlinks(filepath.Join(home, "shop", "current"))
	writeFile(t, filepath.Join(current, "shop"), "#!/bin/sh\necho 'unknown command \"stats\" for \"shop\"' >&2\nexit 1\n")
	out, _, err = run(t, "deploy", "status", "--json", "--dir", root)
	var got struct{ Checks checksReport }
	if err != nil || json.Unmarshal([]byte(out), &got) != nil || got.Checks.Read || !strings.Contains(got.Checks.Reason, "older than v0.10.3") || got.Checks.Found == nil {
		t.Errorf("old release: %v %+v\n%s", err, got, out)
	}
	liveApp(t, home, healthyStats())
	if err := os.Remove(filepath.Join(home, ".run", "tifa-shop", "debug.sock")); err != nil {
		t.Fatal(err)
	}
	out, _, err = run(t, "deploy", "status", "--dir", root)
	if err != nil || !strings.HasSuffix(out, "  checks   not read: the program runs but nothing answers on its debug socket: it started before .env set server.debug_socket, or it was built with a Tifa older than v0.10.3. Deploy again\n") {
		t.Errorf("no socket: %v\n%s", err, out)
	}
	writeFile(t, filepath.Join(home, ".run", "show"), "ActiveState=failed\nActiveEnterTimestamp=\nMainPID=0\n")
	out, _, err = run(t, "deploy", "status", "--dir", root)
	if err != nil || !strings.HasSuffix(out, "  checks   not read: the service does not run\n") {
		t.Errorf("stopped: %v\n%s", err, out)
	}
}

// stats prints the numbers of the program, its routes by requests, the Go runtime and the
// sections of the app, and --json one object with the stats as the program wrote them.
func TestDeployStats(t *testing.T) {
	root, home := statusApp(t, activeShow)
	s := healthyStats()
	s.App = map[string]any{"sqlite": struct {
		OpenConns  int
		WaitTime   time.Duration
		CacheBytes int64
		LastVacuum string
	}{4, 1500 * time.Microsecond, 2e6, "never"}}
	liveApp(t, home, s)
	out, _, err := run(t, "deploy", "stats", "--dir", root)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{
		"shop on vps, up 3h0m, commit ccc333aaa111, Tifa v0.10.3, go1.27.2\n",
		"  renders  400, 12ms each on average, 0 failed, 0 turned away with 503\n",
		"  vms      2 loaded, 0 busy, 0 renders waiting, 0 replaced for memory, 40.0 MB held\n",
		"  memo     90% of requests hit (3600 of 4000), 30 pages in 5.0 MiB of 64.0 MiB, 0 dropped to make room\n",
		"  routes       hits   misses   shared same page  route\n               3000      100        0         0  /store\n                600      300        0         0  /store/products/{product}\n",
		"  go       12 goroutines, GOMAXPROCS 2, heap 30.0 MB live and 60.0 MB goal, 120.0 MB mapped of GOMEMLIMIT 900.0 MB\n",
		"  gc       50 cycles, pauses p50 100µs, p99 400µs, max 1ms, 5% of 1m0s CPU time\n",
		"  sqlite   CacheBytes 2.0 MB, LastVacuum \"never\", OpenConns 4, WaitTime 1.5ms\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	out, _, err = run(t, "deploy", "stats", "--json", "--dir", root)
	var got struct {
		App     string
		Servers []struct {
			Server serverRef
			Stats  map[string]json.RawMessage
			Error  string
		}
		Total struct {
			Servers int
			SSR     tifa.SSRStats `json:"ssr"`
			Memo    liveMemo      `json:"memo"`
		}
	}
	if err != nil || json.Unmarshal([]byte(out), &got) != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got.App != "shop" || len(got.Servers) != 1 || got.Servers[0].Server.Host != "vps" || got.Servers[0].Stats["sqlite"] == nil || got.Total.Servers != 1 || got.Total.SSR.Renders != 400 || got.Total.Memo.MemoSize != 64<<20 || got.Total.Memo.Routes["/store"].Hits != 3000 {
		t.Errorf("%+v\n%s", got, out)
	}
}

// With several servers stats prints each and then the sum of the renders, VMs and memo, and a
// server that cannot be read fails the command after the others printed.
func TestDeployStatsSeveralServers(t *testing.T) {
	root, home1, home2, _ := twoServers(t, "deploy:\n  front: external\n", nil)
	t.Setenv(deployHostEnv, "vps,vps2")
	if out, _, err := run(t, "deploy", "--dir", root); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	liveApp(t, home1, healthyStats())
	liveApp(t, home2, healthyStats())
	out, _, err := run(t, "deploy", "stats", "--dir", root)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"shop on vps, up", "shop on vps2, up", "shop on 2 of 2 servers, summed\n  renders  800, 12ms each on average", "  memo     90% of requests hit (7200 of 8000), 60 pages in 10.0 MiB of 128.0 MiB", "    6000      200        0         0  /store\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "  routes ") != 1 {
		t.Errorf("the routes should be summed only:\n%s", out)
	}
	if err := os.Remove(filepath.Join(home2, ".run", "tifa-shop", "debug.sock")); err != nil {
		t.Fatal(err)
	}
	out, _, err = run(t, "deploy", "stats", "--dir", root)
	if err == nil || !strings.Contains(err.Error(), "vps2: the program runs but nothing answers on its debug socket") || !strings.Contains(out, "shop on vps2: not read: ") || !strings.Contains(out, "shop on 1 of 2 servers, summed") {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestMibWritesSmallSizesInKiB(t *testing.T) {
	for n, want := range map[int64]string{0: "0.0 KiB", 2427: "2.4 KiB", 1 << 20: "1.0 MiB", 64 << 20: "64.0 MiB"} {
		if got := mib(n); got != want {
			t.Errorf("mib(%d) = %q, want %q", n, got, want)
		}
	}
}

// A release whose Tifa has no stats command of its own may have a command of the app named stats,
// which Tifa allowed before v0.10.3: deploy stats asks the program its Tifa version first, with
// the version command that no app can take, and runs stats only from v0.10.3 on, or with a Tifa
// replaced by a folder.
func TestDeployStatsRunsOnlyTifasStats(t *testing.T) {
	for version, runs := range map[string]bool{
		"v0.10.2":                               false,
		"v0.10.3-0.20261201000000-abcdef123456": false,
		"v0.9.12":                               false,
		"(devel)":                               false,
		"":                                      false,
		"v0.10.3":                               true,
		"v0.10.4-0.20261202000000-abcdef123456": true,
		"v0.11.0":                               true,
		"v1.0.0":                                true,
		"v0.0.0-00010101000000-000000000000 => ../..": true,
	} {
		root, home := statusApp(t, activeShow)
		liveApp(t, home, healthyStats())
		current, _ := filepath.EvalSymlinks(filepath.Join(home, "shop", "current"))
		ran := filepath.Join(home, "ran-stats")
		tifa := ""
		if version != "" {
			tifa = "tifa " + version + "\\n"
		}
		writeFile(t, filepath.Join(current, "shop"), fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = version ]; then printf 'example.com/shop v0.0.0\\n%sgo1.27.2\\n'; exit 0; fi\ntouch %s\necho '{}'\n", tifa, shellQuote(ran)))
		out, _, err := run(t, "deploy", "stats", "--dir", root)
		_, statErr := os.Stat(ran)
		if (statErr == nil) != runs {
			t.Errorf("%q: ran stats %v, want %v\n%v\n%s", version, statErr == nil, runs, err, out)
		}
		if !runs && (err == nil || !strings.Contains(out, "not read: the release that runs was built with a Tifa older than v0.10.3")) {
			t.Errorf("%q: %v\n%s", version, err, out)
		}
	}
}

// stats says what status says: an app set up without a release has no release yet, and a service
// that does not run does not run, whatever its .env sets.
func TestDeployStatsNoReleaseAndStopped(t *testing.T) {
	root, home := statusApp(t, "ActiveState=inactive\nActiveEnterTimestamp=\nMainPID=0\n")
	liveApp(t, home, healthyStats())
	writeFile(t, filepath.Join(home, "shop", "shared", ".env"), "SERVER_DEBUG_SOCKET=\n")
	out, _, err := run(t, "deploy", "stats", "--dir", root)
	if err == nil || !strings.Contains(out, "shop on vps: not read: the service does not run\n") {
		t.Errorf("stopped: %v\n%s", err, out)
	}
	if err := os.Remove(filepath.Join(home, "shop", "current")); err != nil {
		t.Fatal(err)
	}
	out, _, err = run(t, "deploy", "stats", "--dir", root)
	if err == nil || !strings.Contains(out, "shop on vps: not read: the app has no release yet: run go tool tifa deploy\n") {
		t.Errorf("no release: %v\n%s", err, out)
	}
}

// The disk tier of the memo has a line when it is on, and none without ssr.memo_disk.
func TestPoolTextShowsTheDiskTier(t *testing.T) {
	base := healthyStats()
	if got := poolText(sumStats([]liveStats{liveOf(t, base)})); strings.Contains(got, "  disk ") {
		t.Errorf("a line for a disk that is off:\n%s", got)
	}
	on := healthyStats()
	on.Memo.Disk = tifa.MemoDiskStats{Ready: true, Entries: 120, Bytes: 4 << 20, Hits: 30, Writes: 150, Dropped: 2, Errors: 0}
	want := "  disk     ready, 120 pages in 4.0 MiB, 30 hits, 150 written, 2 dropped, 0 errors\n"
	if got := poolText(sumStats([]liveStats{liveOf(t, on)})); !strings.Contains(got, want) {
		t.Errorf("lacks %q:\n%s", want, got)
	}
	off := healthyStats()
	off.Memo.Disk = tifa.MemoDiskStats{Entries: 120, Bytes: 4 << 20, Errors: 1}
	if got := poolText(sumStats([]liveStats{liveOf(t, off)})); !strings.Contains(got, "  disk     off after an error, 120 pages") {
		t.Errorf("no line for a disk an error turned off:\n%s", got)
	}
}
