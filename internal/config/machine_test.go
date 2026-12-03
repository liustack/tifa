package config

import (
	"strings"
	"testing"
	"testing/fstest"
)

const gibi = 1 << 30

// The memory of the process is the lowest limit of its cgroup and the cgroups above it, below the RAM
// of the machine, else the RAM.
func TestMemoryOfReadsTheCgroupLimitElseTheRAM(t *testing.T) {
	meminfo := []byte("MemTotal:        2000000 kB\nMemFree:          100000 kB\n")
	ram := int64(2000000) << 10
	for _, c := range []struct {
		name    string
		files   fstest.MapFS
		self    string
		memory  int64
		limited bool
	}{
		{"no cgroup files", fstest.MapFS{}, "0::/user.slice/a.scope\n", ram, false},
		{"v2 without a limit", fstest.MapFS{
			"user.slice/memory.max":         {Data: []byte("max\n")},
			"user.slice/a.scope/memory.max": {Data: []byte("max\n")},
		}, "0::/user.slice/a.scope\n", ram, false},
		{"v2 limit of the unit", fstest.MapFS{
			"system.slice/app.service/memory.max": {Data: []byte("536870912\n")},
		}, "0::/system.slice/app.service\n", 512 << 20, true},
		{"v2 limit of a slice above", fstest.MapFS{
			"apps.slice/memory.max":             {Data: []byte("1073741824\n")},
			"apps.slice/app.service/memory.max": {Data: []byte("max\n")},
		}, "0::/apps.slice/app.service\n", 1 << 30, true},
		{"v2 inside a container", fstest.MapFS{
			"memory.max": {Data: []byte("805306368\n")},
		}, "0::/\n", 768 << 20, true},
		{"v2 limit above the RAM", fstest.MapFS{
			"memory.max": {Data: []byte("17179869184\n")},
		}, "0::/\n", ram, false},
		{"v1", fstest.MapFS{
			"memory/docker/abc/memory.limit_in_bytes": {Data: []byte("268435456\n")},
		}, "12:cpu,cpuacct:/docker/abc\n11:memory:/docker/abc\n", 256 << 20, true},
		{"v1 without a limit", fstest.MapFS{
			"memory/memory.limit_in_bytes": {Data: []byte("9223372036854771712\n")},
		}, "11:memory:/\n", ram, false},
	} {
		memory, limited := memoryOf(c.files, []byte(c.self), meminfo)
		if memory != c.memory || limited != c.limited {
			t.Errorf("%s: %d, %v, want %d, %v", c.name, memory, limited, c.memory, c.limited)
		}
	}
	if memory, limited := memoryOf(fstest.MapFS{}, nil, nil); memory != 0 || limited {
		t.Errorf("nothing to read: %d, %v", memory, limited)
	}
}

// ssr.vms is one VM for each CPU, as many as the memory holds and at least one, and GOMEMLIMIT is the
// memory of the process less its VMs. Where the memory is not read, ssr.vms is the CPUs up to 4 and
// there is no GOMEMLIMIT. The default is at most maxDefaultVMs.
func TestSizeFromTheMachine(t *testing.T) {
	const memo = 64 << 20
	for _, c := range []struct {
		m     Machine
		vms   int
		limit int64
	}{
		// A server with 512 MB shows about 458 MiB of RAM: one VM, also on 2 CPUs.
		{Machine{CPUs: 1, Memory: 500 << 20}, 1, 160 << 20},
		{Machine{CPUs: 2, Memory: 500 << 20}, 1, 160 << 20},
		{Machine{CPUs: 2, Memory: 512 << 20, Limited: true}, 2, 304 << 20},
		{Machine{CPUs: 2, Memory: 1000 << 20}, 2, 320 << 20},
		{Machine{CPUs: 4, Memory: 1900 << 20}, 4, 600 << 20},
		{Machine{CPUs: 8, Memory: 10 * gibi}, 8, 4096<<20 - 8*40<<20},
		// A container with a memory limit and no CPU limit sees every CPU of its host.
		{Machine{CPUs: 64, Memory: 2 * gibi, Limited: true}, 32, 256 << 20},
		// Many CPUs and the memory for them: at most 32 VMs until more are measured.
		{Machine{CPUs: 128, Memory: 1024 * gibi}, 32, 1024*gibi*2/5 - 32*40<<20},
		{Machine{CPUs: 33, Memory: 64 * gibi, Limited: true}, 32, 48*gibi - 32*40<<20},
		{Machine{CPUs: 4, Memory: 128 << 20, Limited: true}, 1, 64 << 20},
		{Machine{CPUs: 10}, 4, 0},
		{Machine{CPUs: 2}, 2, 0},
	} {
		vms, limit := Size(c.m, memo)
		if vms != c.vms || limit != c.limit {
			t.Errorf("%v: %d VMs, GOMEMLIMIT %d MiB, want %d, %d MiB", c.m, vms, limit>>20, c.vms, c.limit>>20)
		}
	}
}

// Load sizes ssr.vms for the machine unless a source sets it, and works out GOMEMLIMIT and
// GOMAXPROCS for serve unless the environment or .env sets them, each with where it comes from.
func TestLoadSizesFromTheMachineAndTheSourcesWin(t *testing.T) {
	m := Machine{CPUs: 2, Memory: 2 * gibi, Limited: true}
	c, from, err := loadOn(Read(nil, nil, ""), nil, m)
	if err != nil {
		t.Fatal(err)
	}
	if c.SSR.VMs != 2 || c.Go.MaxProcs != 3 || c.Go.MemoryLimit != 1536<<20-2*vmBudget {
		t.Errorf("defaults: %d VMs, %+v", c.SSR.VMs, c.Go)
	}
	for key, want := range map[string]string{
		"ssr.vms":    "the default for 2 CPUs and 2.0 GiB of memory (the limit of the cgroup)",
		"GOMEMLIMIT": "the default for 2.0 GiB of memory and 2 VMs",
		"GOMAXPROCS": "the default, ssr.vms + 1",
	} {
		if from[key] != want {
			t.Errorf("from[%s] = %q, want %q", key, from[key], want)
		}
	}

	// A value set wins, and GOMEMLIMIT follows the VMs set.
	c, from, err = loadOn(Read([]string{"--ssr-vms", "6"}, nil, ""), nil, m)
	if err != nil || c.SSR.VMs != 6 || from["ssr.vms"] != "flag --ssr-vms" || c.Go.MaxProcs != 7 || c.Go.MemoryLimit != 1536<<20-6*vmBudget {
		t.Errorf("--ssr-vms 6: %d VMs from %q, %+v, %v", c.SSR.VMs, from["ssr.vms"], c.Go, err)
	}
	c, from, err = loadOn(Read(nil, []string{"GOMEMLIMIT=300MiB", "GOMAXPROCS=2"}, ""), nil, m)
	if err != nil || c.Go != (Go{}) || from["GOMEMLIMIT"] != "environment variable GOMEMLIMIT" || from["GOMAXPROCS"] != "environment variable GOMAXPROCS" {
		t.Errorf("env: %+v, %q, %v", c.Go, from, err)
	}
	dir := dotenvDir(t, "GOMEMLIMIT=300MiB\n")
	c, from, err = loadOn(Read(nil, nil, dir), nil, m)
	if err != nil || c.Go.MemoryLimit != 0 || from["GOMEMLIMIT"] != ".env GOMEMLIMIT" {
		t.Errorf(".env: %+v, %q, %v", c.Go, from, err)
	}

	// More CPUs than VMs leave GOMAXPROCS to Go, and without the memory there is no GOMEMLIMIT.
	c, from, err = loadOn(Read([]string{"--ssr-vms", "2"}, nil, ""), nil, Machine{CPUs: 8})
	if out := string(Print(c, from, nil)); err != nil || c.Go != (Go{}) || !strings.Contains(out, "# GOMEMLIMIT is off: the program reads the memory on Linux only.\n# GOMAXPROCS is Go's own, the CPUs the program may use.\n") {
		t.Errorf("8 CPUs, 2 VMs, no memory: %+v, %q, %v", c.Go, from, err)
	}
	if c, from, _ := loadOn(Read(nil, nil, ""), nil, Machine{CPUs: 1}); c.SSR.VMs != 1 || from["ssr.vms"] != "the default for 1 CPU" {
		t.Errorf("1 CPU: %d VMs from %q", c.SSR.VMs, from["ssr.vms"])
	}
}

// GOMAXPROCS of .env counts as the CPUs of the machine, as one of the environment does.
func TestMachineCountsGOMAXPROCSOfDotenv(t *testing.T) {
	if got := Read(nil, nil, dotenvDir(t, "GOMAXPROCS=3\n")).machine().CPUs; got != 3 {
		t.Errorf("CPUs %d, want 3", got)
	}
}

// config prints what serve sets in the Go runtime, as comments: they are no settings of tifa.
func TestPrintShowsTheGoRuntime(t *testing.T) {
	c, from, err := loadOn(Read(nil, nil, ""), nil, Machine{CPUs: 2, Memory: 2 * gibi, Limited: true})
	if err != nil {
		t.Fatal(err)
	}
	out := string(Print(c, from, nil))
	for _, want := range []string{
		"From the default for 2 CPUs and 2.0 GiB of memory (the limit of the cgroup).\n  vms: 2\n",
		"# GOMEMLIMIT=1456MiB, from the default for 2.0 GiB of memory and 2 VMs.\n",
		"# GOMAXPROCS=3, from the default, ssr.vms + 1.\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("config prints no %q:\n%s", want, out)
		}
	}
}

// ssr.memo_size is 32MiB on a machine with less than 768 MiB of memory and 64MiB otherwise, also
// where the memory is not known. A 1 GB server reads about 960 MiB and keeps 64MiB.
func TestMemoSizeFromTheMemory(t *testing.T) {
	for _, c := range []struct {
		m    Machine
		want int64
	}{
		{Machine{CPUs: 1, Memory: 458 << 20}, 32 << 20},
		{Machine{CPUs: 2, Memory: 512 << 20, Limited: true}, 32 << 20},
		{Machine{CPUs: 1, Memory: 768<<20 - 1}, 32 << 20},
		{Machine{CPUs: 1, Memory: 768 << 20}, 64 << 20},
		{Machine{CPUs: 1, Memory: 960 << 20}, 64 << 20},
		{Machine{CPUs: 4, Memory: 8 * gibi}, 64 << 20},
		{Machine{CPUs: 2}, 64 << 20},
	} {
		if got := defaultMemoSize(c.m); got != c.want {
			t.Errorf("%v: memo %d MiB, want %d MiB", c.m, got>>20, c.want>>20)
		}
	}
}

// Load gives ssr.memo_size the default of the machine unless a source sets it, says so in from, and
// sizes ssr.vms and GOMEMLIMIT with the memo it gives.
func TestLoadSizesTheMemoFromTheMemory(t *testing.T) {
	small := Machine{CPUs: 4, Memory: 458 << 20}
	c, from, err := loadOn(Read(nil, nil, ""), nil, small)
	if err != nil || c.SSR.MemoSize != 32<<20 {
		t.Fatalf("small: memo %d MiB, %v", c.SSR.MemoSize>>20, err)
	}
	if want := "the default for 458 MiB of memory (the RAM of the machine)"; from["ssr.memo_size"] != want {
		t.Errorf("from[ssr.memo_size] = %q, want %q", from["ssr.memo_size"], want)
	}
	if vms, limit := Size(small, 32<<20); c.SSR.VMs != vms || c.Go.MemoryLimit != limit {
		t.Errorf("small: %d VMs and GOMEMLIMIT %d MiB, want %d and %d MiB", c.SSR.VMs, c.Go.MemoryLimit>>20, vms, limit>>20)
	}

	big := Machine{CPUs: 2, Memory: 960 << 20}
	if c, from, _ := loadOn(Read(nil, nil, ""), nil, big); c.SSR.MemoSize != 64<<20 || from["ssr.memo_size"] != "the default for 960 MiB of memory (the RAM of the machine)" {
		t.Errorf("1 GB: memo %d MiB from %q", c.SSR.MemoSize>>20, from["ssr.memo_size"])
	}
	cgroup := Machine{CPUs: 1, Memory: 512 << 20, Limited: true}
	if _, from, _ := loadOn(Read(nil, nil, ""), nil, cgroup); from["ssr.memo_size"] != "the default for 512 MiB of memory (the limit of the cgroup)" {
		t.Errorf("cgroup: from %q", from["ssr.memo_size"])
	}
	// Without the memory the default stays 64MiB and has no machine to name.
	if c, from, _ := loadOn(Read(nil, nil, ""), nil, Machine{CPUs: 2}); c.SSR.MemoSize != 64<<20 || from["ssr.memo_size"] != "" {
		t.Errorf("unknown memory: memo %d MiB from %q", c.SSR.MemoSize>>20, from["ssr.memo_size"])
	}
	// A source wins, also with the value of the default, and the disk tier needs the buffers either way.
	c, from, err = loadOn(Read([]string{"--ssr-memo-size", "64MiB"}, nil, ""), nil, small)
	if err != nil || c.SSR.MemoSize != 64<<20 || from["ssr.memo_size"] != "flag --ssr-memo-size" {
		t.Errorf("flag: memo %d MiB from %q, %v", c.SSR.MemoSize>>20, from["ssr.memo_size"], err)
	}
	if c, _, err := loadOn(Read([]string{"--ssr-memo-disk", "/tmp/memo"}, nil, ""), nil, small); err != nil || c.SSR.MemoSize != 32<<20 {
		t.Errorf("disk on a small machine: memo %d MiB, %v", c.SSR.MemoSize>>20, err)
	}
}
