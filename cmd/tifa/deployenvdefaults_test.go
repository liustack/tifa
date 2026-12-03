package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// createdApp deploys the app at root, whose tifa.yaml is yaml, to a prepared fake server that has
// no folder for it yet, and returns the home of the deploy user there.
func createdApp(t *testing.T, yaml string) (root, home string) {
	t.Helper()
	return createdAppWithDisk(t, yaml, "")
}

// createdAppWithDisk is createdApp on a server whose df says freeKiB are free, as the machine does
// when it is empty.
func createdAppWithDisk(t *testing.T, yaml, freeKiB string) (root, home string) {
	t.Helper()
	root, home, _, _ = createdAppOutput(t, yaml, freeKiB)
	return root, home
}

// createdAppOutput is createdAppWithDisk that also returns what the deploy printed.
func createdAppOutput(t *testing.T, yaml, freeKiB string) (root, home, out, stderr string) {
	t.Helper()
	root = t.TempDir()
	writeFile(t, filepath.Join(root, "tifa.yaml"), yaml)
	writeShopApp(t, root)
	t.Setenv(deployHostEnv, "vps")
	home = t.TempDir()
	prepareFakeServer(t, home)
	switch freeKiB {
	case "":
	case "fail": // the free disk cannot be read
		writeFile(t, filepath.Join(home, ".run", "df-fail"), "\n")
	default:
		writeFile(t, filepath.Join(home, ".run", "df-kb"), freeKiB+"\n")
	}
	fakeServer(t, home, nil)
	oldNow, oldBuild := deployNow, buildForServer
	t.Cleanup(func() { deployNow, buildForServer = oldNow, oldBuild })
	clock := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	deployNow = func() time.Time { c := clock; clock = clock.Add(time.Hour); return c }
	buildForServer = func(_ context.Context, _, _, _, out string, _, _ io.Writer) error {
		return os.WriteFile(out, []byte("program"), 0o755)
	}
	out, stderr, err := run(t, "deploy", "--dir", root)
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, stderr)
	}
	return root, home, out, stderr
}

func readEnvFile(t *testing.T, home string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, "shop", "shared", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A new app gets the settings tifa deploy recommends in its .env, with concrete paths: the debug
// socket in the run folder systemd makes for the service, and the disk tier of the render memo in
// a folder next to shared/, mode 0700. The unit sets neither.
func TestNewAppGetsTheRecommendedEnv(t *testing.T) {
	_, home := createdAppWithDisk(t, "deploy:\n  front: none\n", "20000000")
	want := "SERVER_DEBUG_SOCKET=" + filepath.Join(home, ".run", "tifa-shop", "debug.sock") + "\nSSR_MEMO_DISK=" + filepath.Join(home, "shop", "memo") + "\nSSR_MEMO_DISK_SIZE=1024MiB\n"
	if got := readEnvFile(t, home); !strings.HasSuffix(got, want) {
		t.Errorf(".env:\n%s\nwant it to end with\n%s", got, want)
	}
	if st, err := os.Stat(filepath.Join(home, "shop", "shared", ".env")); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf(".env: %v %v", st.Mode(), err)
	}
	if st, err := os.Stat(filepath.Join(home, "shop", "memo")); err != nil || !st.IsDir() || st.Mode().Perm() != 0o700 {
		t.Errorf("memo folder: %v", err)
	}
	service, _ := os.ReadFile(filepath.Join(home, ".config", "systemd", "user", "tifa-shop.service"))
	if strings.Contains(string(service), "SERVER_DEBUG_SOCKET") || strings.Contains(string(service), "SSR_MEMO_DISK") || !strings.Contains(string(service), "RuntimeDirectory=tifa-shop\n") {
		t.Errorf("service unit:\n%s", service)
	}
}

// The disk tier gets the smaller of 1 GiB and a fifth of the free disk, in whole MiB.
func TestNewAppSizesTheDiskTierFromTheFreeDisk(t *testing.T) {
	for _, c := range []struct{ freeKiB, size string }{
		{"20000000", "1024MiB"}, // 19 GiB free: a fifth is more than 1 GiB
		{"5242880", "1024MiB"},  // 5 GiB free: a fifth is exactly 1 GiB
		{"1782579", "348MiB"},   // 1.7 GiB free: 356515 KiB, 348.16 MiB
		{"655360", "128MiB"},    // 640 MiB free: the least
	} {
		_, home := createdAppWithDisk(t, "deploy:\n  front: none\n", c.freeKiB)
		want := "SSR_MEMO_DISK=" + filepath.Join(home, "shop", "memo") + "\nSSR_MEMO_DISK_SIZE=" + c.size + "\n"
		if got := readEnvFile(t, home); !strings.HasSuffix(got, want) {
			t.Errorf("%s KiB free, .env:\n%s\nwant it to end with\n%s", c.freeKiB, got, want)
		}
	}
}

// Below 128 MiB the disk tier stays off, and setup says why. The debug socket still goes in.
func TestNewAppLeavesTheDiskTierOffOnASmallDisk(t *testing.T) {
	_, home, out, stderr := createdAppOutput(t, "deploy:\n  front: none\n", "655359")
	if want := "the disk tier of the render memo stays off: a fifth of the free disk of " + filepath.Join(home, "shop") + " is 127 MiB, below 128 MiB"; !strings.Contains(stderr, want) {
		t.Errorf("stderr:\n%s\nwant %q", stderr, want)
	}
	if line := createdLine(out); strings.Contains(line, "SSR_MEMO_DISK") || !strings.Contains(line, "SERVER_DEBUG_SOCKET") {
		t.Errorf("the created line names what the .env did not get: %q", line)
	}
	got := readEnvFile(t, home)
	if strings.Contains(got, "SSR_MEMO_DISK") || !strings.Contains(got, "SERVER_DEBUG_SOCKET=") {
		t.Errorf(".env: %q", got)
	}
	if _, err := os.Stat(filepath.Join(home, "shop", "memo")); err == nil {
		t.Error("made the memo folder")
	}
}

// A free disk that cannot be read leaves the tier off with a message that says so, not one about a
// small disk.
func TestNewAppLeavesTheDiskTierOffWhenTheFreeDiskIsUnreadable(t *testing.T) {
	_, home, _, stderr := createdAppOutput(t, "deploy:\n  front: none\n", "fail")
	if !strings.Contains(stderr, "the free disk of "+filepath.Join(home, "shop")+" could not be read") || strings.Contains(stderr, "below 128 MiB") {
		t.Errorf("stderr:\n%s", stderr)
	}
	if got := readEnvFile(t, home); strings.Contains(got, "SSR_MEMO_DISK") || !strings.Contains(got, "SERVER_DEBUG_SOCKET=") {
		t.Errorf(".env: %q", got)
	}
}

// The lines of one setup land together through one replacement of the .env, and no file of the
// script stays in shared/.
func TestNewAppEnvLinesLandTogether(t *testing.T) {
	_, home := createdAppWithDisk(t, "deploy:\n  front: none\n", "20000000")
	entries, err := os.ReadDir(filepath.Join(home, "shop", "shared"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != ".env" {
			t.Errorf("shared/ holds %s", e.Name())
		}
	}
}

// An .env that sets the size of the disk tier already keeps that line and gets no second one, while
// the app set up before gets the disk folder it lacked.
func TestSetupKeepsTheDiskTierSizeOfEnv(t *testing.T) {
	root, home, _ := envApp(t, "200")
	prepareFakeServer(t, home)
	env := filepath.Join(home, "shop", "shared", ".env")
	writeFile(t, env, "SSR_MEMO_DISK_SIZE=300MiB\n")
	if err := os.Chmod(env, 0o600); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(home, ".config", "systemd", "user", "tifa-shop.service"), oldService("shop"))
	tg, err := loadDeployTarget(root, nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s, err := tg.state(ctx, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	add := tg.envToAdd(s)
	if strings.Contains(strings.Join(add, " "), "SSR_MEMO_DISK_SIZE") {
		t.Errorf("env_add names the size: %v", add)
	}
	var out strings.Builder
	if err := tg.ssh(ctx, deployUser, appScript("shop", 9531, "", "", false, false, false, true, 1, add), nil, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	got := readEnvFile(t, home)
	if strings.Count(got, "SSR_MEMO_DISK_SIZE") != 1 || !strings.Contains(got, "SSR_MEMO_DISK_SIZE=300MiB\n") || !strings.Contains(got, "SSR_MEMO_DISK="+filepath.Join(home, "shop", "memo")+"\n") {
		t.Errorf(".env:\n%s", got)
	}
}

// The size of the disk tier that tifa.yaml or the .env sets is the app's, and setup does not
// write one beside it.
func TestNewAppKeepsTheDiskTierSizeTheAppSets(t *testing.T) {
	_, home := createdAppWithDisk(t, "deploy:\n  front: none\nssr:\n  memo_disk_size: 256MiB\n", "20000000")
	got := readEnvFile(t, home)
	if !strings.Contains(got, "SSR_MEMO_DISK=") || strings.Contains(got, "SSR_MEMO_DISK_SIZE") {
		t.Errorf("tifa.yaml sets the size, .env: %q", got)
	}
	// Even a small disk leaves the tier on when the app chose its size.
	_, home = createdAppWithDisk(t, "deploy:\n  front: none\nssr:\n  memo_disk_size: 128MiB\n", "100")
	if got := readEnvFile(t, home); !strings.Contains(got, "SSR_MEMO_DISK=") || strings.Contains(got, "SSR_MEMO_DISK_SIZE") {
		t.Errorf("small disk, tifa.yaml sets the size, .env: %q", got)
	}
}

// A key tifa.yaml sets stays out of the .env: the program has it already, and .env would win over
// it. The disk tier stays off when tifa.yaml leaves the memo no room for its write buffers.
func TestNewAppEnvLeavesOutWhatTifaYAMLSets(t *testing.T) {
	_, home := createdApp(t, "deploy:\n  front: none\nserver:\n  debug_socket: /run/shop.sock\nssr:\n  memo_disk: /var/cache/shop\n")
	if got := readEnvFile(t, home); got != "" {
		t.Errorf(".env: %q", got)
	}
	if _, err := os.Stat(filepath.Join(home, "shop", "memo")); err == nil {
		t.Error("made the memo folder")
	}
	_, home = createdApp(t, "deploy:\n  front: none\nssr:\n  memo_size: 0\n")
	if got := readEnvFile(t, home); strings.Contains(got, "SSR_MEMO_DISK") || !strings.Contains(got, "SERVER_DEBUG_SOCKET=") {
		t.Errorf("memo off, .env: %q", got)
	}
}

// oldService is the service unit an older setup wrote: it set the debug socket itself.
func oldService(app string) string {
	return strings.Replace(unitsOf(app, 9531, "", false, false).service, "RuntimeDirectoryMode=0700\n", "RuntimeDirectoryMode=0700\nEnvironment=SERVER_DEBUG_SOCKET=%t/tifa-"+app+"/debug.sock\n", 1)
}

// An app set up before keeps its .env lines and gets the debug socket moved there from its unit,
// once: when setup writes the unit again. The lines are the app's from then on, and a run after a
// line was deleted does not bring it back.
func TestSetupMovesTheDebugSocketIntoEnvOnce(t *testing.T) {
	root, home, _ := envApp(t, "200")
	prepareFakeServer(t, home)
	writeFile(t, filepath.Join(home, ".run", "df-kb"), "20000000\n")
	env := filepath.Join(home, "shop", "shared", ".env")
	writeFile(t, env, "# mine\nA=1")
	if err := os.Chmod(env, 0o600); err != nil {
		t.Fatal(err)
	}
	unit := filepath.Join(home, ".config", "systemd", "user", "tifa-shop.service")
	writeFile(t, unit, oldService("shop"))
	tg, err := loadDeployTarget(root, nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	apply := func() {
		t.Helper()
		s, err := tg.state(ctx, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		if err := tg.ssh(ctx, deployUser, appScript("shop", 9531, "", "", false, false, false, true, 1, tg.envToAdd(s)), nil, &out, &out); err != nil {
			t.Fatalf("%v\n%s", err, out.String())
		}
	}
	s, err := tg.state(ctx, io.Discard)
	if err != nil || !s.UnitDebugSocket || strings.Join(s.EnvNames, " ") != "A" {
		t.Fatalf("the probe read %+v, %v", s, err)
	}
	apply()
	want := "# mine\nA=1\nSERVER_DEBUG_SOCKET=" + filepath.Join(home, ".run", "tifa-shop", "debug.sock") + "\nSSR_MEMO_DISK=" + filepath.Join(home, "shop", "memo") + "\nSSR_MEMO_DISK_SIZE=1024MiB\n"
	if got := readEnvFile(t, home); got != want {
		t.Errorf(".env:\n%s\nwant\n%s", got, want)
	}
	if st, _ := os.Stat(env); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode().Perm())
	}
	if data, _ := os.ReadFile(unit); strings.Contains(string(data), "SERVER_DEBUG_SOCKET") {
		t.Errorf("the unit still sets it:\n%s", data)
	}
	// The app removes the line of the disk tier: setup leaves it out from then on.
	// (A line of .env that the unit beat is replaced: see TestMigrationKeepsTheValueTheServiceRanWith.)
	writeFile(t, env, "# mine\nA=1\nSERVER_DEBUG_SOCKET=/run/elsewhere.sock\n")
	s, err = tg.state(ctx, io.Discard)
	if err != nil || s.UnitDebugSocket || tg.envToAdd(s) != nil {
		t.Fatalf("after the move: %+v, %v", s, err)
	}
	apply()
	if got := readEnvFile(t, home); got != "# mine\nA=1\nSERVER_DEBUG_SOCKET=/run/elsewhere.sock\n" {
		t.Errorf("a second run changed .env:\n%s", got)
	}
}

// An .env that set the debug socket while the unit set it too had a value the service never ran
// with. The migration writes the value of the unit in its place, where the line was.
func TestMigrationKeepsTheValueTheServiceRanWith(t *testing.T) {
	root, home, _ := envApp(t, "200")
	prepareFakeServer(t, home)
	writeFile(t, filepath.Join(home, ".run", "df-kb"), "20000000\n")
	writeFile(t, filepath.Join(home, "shop", "shared", ".env"), "SERVER_DEBUG_SOCKET=/missing/dir/debug.sock\nA=1\n")
	writeFile(t, filepath.Join(home, ".config", "systemd", "user", "tifa-shop.service"), oldService("shop"))
	tg, err := loadDeployTarget(root, nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s, err := tg.state(ctx, io.Discard)
	if err != nil || s.EnvDebugSocket != "/missing/dir/debug.sock" {
		t.Fatalf("the probe read %q, %v", s.EnvDebugSocket, err)
	}
	var out strings.Builder
	if err := tg.ssh(ctx, deployUser, appScript("shop", 9531, "", "", false, false, false, true, 1, tg.envToAdd(s)), nil, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	want := "SERVER_DEBUG_SOCKET=" + filepath.Join(home, ".run", "tifa-shop", "debug.sock") + "\nA=1\nSSR_MEMO_DISK=" + filepath.Join(home, "shop", "memo") + "\nSSR_MEMO_DISK_SIZE=1024MiB\n"
	if got := readEnvFile(t, home); got != want {
		t.Errorf(".env:\n%s\nwant\n%s", got, want)
	}
	if st, _ := os.Stat(filepath.Join(home, "shop", "shared", ".env")); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode().Perm())
	}
}

// What setup adds to .env of an app it set up before, as the plan says it and as the script of the
// app gets it: both settings when the unit set the debug socket, without those .env or tifa.yaml
// set, and nothing for a unit of this Tifa.
func TestSetupPlanSaysWhatMovesIntoEnv(t *testing.T) {
	old := "unit-env SERVER_DEBUG_SOCKET\n"
	for _, c := range []struct {
		name, yaml, facts string
		plan              []string // what the plan says, nil for no word on .env
		add               string   // env_add of the script
	}{
		{"old unit", "", old, []string{"again. The service unit no longer sets SERVER_DEBUG_SOCKET, and shared/.env gets SERVER_DEBUG_SOCKET=/run/user/<uid of tifa>/tifa-shop/debug.sock, the value the service ran with, and SSR_MEMO_DISK=/srv/tifa/shop/memo and SSR_MEMO_DISK_SIZE (a fifth of the free disk, at most 1GiB, the disk tier stays off below 128MiB). The app restarts and must pass the health check\n"}, "SERVER_DEBUG_SOCKET SSR_MEMO_DISK SSR_MEMO_DISK_SIZE"},
		{".env sets the disk", "", old + "env SSR_MEMO_DISK\n", []string{"shared/.env gets SERVER_DEBUG_SOCKET=/run/user/<uid of tifa>/tifa-shop/debug.sock, the value the service ran with. The app restarts and must pass the health check\n"}, "SERVER_DEBUG_SOCKET"},
		// The unit won over .env: the value the service ran with replaces the line of .env.
		{".env sets the socket", "", old + "env SERVER_DEBUG_SOCKET\nenv-debug-socket /missing/dir/debug.sock\n", []string{"again. The service unit no longer sets SERVER_DEBUG_SOCKET. SERVER_DEBUG_SOCKET in shared/.env: /missing/dir/debug.sock -> /run/user/<uid of tifa>/tifa-shop/debug.sock, the value the service ran with, and shared/.env gets SSR_MEMO_DISK=/srv/tifa/shop/memo and SSR_MEMO_DISK_SIZE (a fifth of the free disk, at most 1GiB, the disk tier stays off below 128MiB). The app restarts and must pass the health check\n"}, "SERVER_DEBUG_SOCKET SSR_MEMO_DISK SSR_MEMO_DISK_SIZE"},
		// The unit won over tifa.yaml too.
		{"tifa.yaml sets both", "server:\n  debug_socket: /run/s.sock\nssr:\n  memo_disk: /m\n", old, []string{"shared/.env gets SERVER_DEBUG_SOCKET=/run/user/<uid of tifa>/tifa-shop/debug.sock, the value the service ran with. The app restarts and must pass the health check\n"}, "SERVER_DEBUG_SOCKET"},
		{"unit of this Tifa", "", "", nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := setupApp(t, "deploy:\n  front: none\n"+c.yaml, nil)
			facts := factsOf("shop", 80, c.facts)
			if c.facts != "" {
				// The unit of the older setup, so setup writes it again.
				facts = strings.Replace(facts, "unit-service ", "unit-service 0", 1)
			}
			srv := newSetupServer(t, "", facts)
			out, err := runSetup(t, root, false, "", "--yes")
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			for _, w := range c.plan {
				if !strings.Contains(out, w) {
					t.Errorf("plan lacks %q:\n%s", w, out)
				}
			}
			if c.plan == nil && strings.Contains(out, ".env gets") {
				t.Errorf("plan:\n%s", out)
			}
			// The script goes to sh -c in quotes of its own.
			if want := strings.ReplaceAll("env_add="+shellQuote(c.add)+"\n", "'", `'\''`); c.plan != nil && !strings.Contains(srv.argv(), want) {
				t.Errorf("env_add is not %q:\n%s", c.add, srv.argv())
			}
		})
	}
}

// The plan of a new app names what its .env gets.
func TestSetupPlanOfANewAppNamesItsEnv(t *testing.T) {
	root := setupApp(t, "deploy:\n  front: none\n", nil)
	newSetupServer(t, "", "os Linux\narch x86_64\nhome /srv/tifa\nbus yes\nlinger yes\nmachine m\n"+hostKeysFact)
	out, _ := runSetup(t, root, false, "")
	if want := "add     app: /srv/tifa/shop with SERVER_DEBUG_SOCKET=/run/user/<uid of tifa>/tifa-shop/debug.sock, SSR_MEMO_DISK=/srv/tifa/shop/memo and SSR_MEMO_DISK_SIZE (a fifth of the free disk, at most 1GiB, the disk tier stays off below 128MiB) in shared/.env, serving visitors"; !strings.Contains(out, want) {
		t.Errorf("plan lacks %q:\n%s", want, out)
	}
}

// Each deploy warns when tifa.yaml and the .env on the server set the same setting: the line of
// .env wins, which the one who edits tifa.yaml may not know.
func TestDeployWarnsWhenTifaYAMLAndEnvSetAKey(t *testing.T) {
	root, _ := createdApp(t, "deploy:\n  front: none\n")
	_, stderr, err := run(t, "deploy", "--dir", root)
	if err != nil || strings.Contains(stderr, "warning") {
		t.Fatalf("%v\n%s", err, stderr)
	}
	writeFile(t, filepath.Join(root, "tifa.yaml"), "deploy:\n  front: none\nssr:\n  memo_disk: /var/cache/shop\n  vms: 2\n")
	_, stderr, err = run(t, "deploy", "--dir", root)
	want := "warning: tifa.yaml sets ssr.memo_disk, and so does SSR_MEMO_DISK in the .env of shop on vps, which wins there. To use the value of tifa.yaml, remove the line with go tool tifa deploy env unset SSR_MEMO_DISK, or change it with go tool tifa deploy env set SSR_MEMO_DISK\n"
	if err != nil || !strings.Contains(stderr, want) || strings.Contains(stderr, "ssr.vms") {
		t.Errorf("%v\n%s\nwant %s", err, stderr, want)
	}
}

// The warning leaves out the names the units of the app set: the unit wins over both, so neither
// the line of .env nor tifa.yaml decides, and env set refuses them.
func TestDeployWarnsNotOfWhatTheUnitSets(t *testing.T) {
	root, home := createdApp(t, "deploy:\n  front: external\nserver:\n  addr: :9527\n")
	env := filepath.Join(home, "shop", "shared", ".env")
	data, err := os.ReadFile(env)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, env, string(data)+"SERVER_ADDR=:8080\n")
	_, stderr, err := run(t, "deploy", "--dir", root)
	if err != nil || strings.Contains(stderr, "warning") {
		t.Errorf("%v\n%s", err, stderr)
	}
}

// createdLine is the line of out that says what setup created.
func createdLine(out string) string {
	for line := range strings.Lines(out) {
		if strings.HasPrefix(line, "created ") {
			return line
		}
	}
	return ""
}
