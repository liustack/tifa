package config

import (
	"bufio"
	"bytes"
	"fmt"
	"io/fs"
	"math"
	"path"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

// Machine is what the program may use of the machine it runs on, which the defaults of ssr.vms,
// GOMEMLIMIT and GOMAXPROCS are sized from.
type Machine struct {
	// CPUs is GOMAXPROCS as the program started: the CPUs of the machine, the CPU limit of a
	// container, or GOMAXPROCS of the environment or .env.
	CPUs int
	// Memory is the bytes the process may use: the memory limit of its cgroup (a container, or a
	// systemd unit with MemoryMax) when there is one below the RAM of the machine, else the RAM.
	// It is 0 where the program does not read it: on systems other than Linux.
	Memory int64
	// Limited says Memory is the limit of a cgroup, which holds only this program, and not the
	// RAM of the machine, which the system and other programs share.
	Limited bool
}

// String says what the defaults were sized for, as config prints it: "2 CPUs and 1.9 GiB of memory
// (the limit of the cgroup)".
func (m Machine) String() string {
	cpus := fmt.Sprintf("%d CPUs", m.CPUs)
	if m.CPUs == 1 {
		cpus = "1 CPU"
	}
	if m.Memory == 0 {
		return cpus
	}
	return cpus + " and " + m.memoryText()
}

// memoryText says how much memory m has and where that is read from: "1.9 GiB of memory (the limit
// of the cgroup)".
func (m Machine) memoryText() string {
	if m.Limited {
		return gib(m.Memory) + " of memory (the limit of the cgroup)"
	}
	return gib(m.Memory) + " of memory (the RAM of the machine)"
}

// gib writes bytes as GiB with one decimal, or MiB below 1 GiB.
func gib(n int64) string {
	if n < 1<<30 {
		return fmt.Sprintf("%d MiB", n>>20)
	}
	return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
}

// startProcs is GOMAXPROCS as the program started, before the program changes it: Go sets it from
// the environment, else from the CPUs the process may use, which follow the CPU limit of a
// container.
var startProcs = runtime.GOMAXPROCS(0)

// hostMemory reads the memory of the machine once.
var hostMemory = sync.OnceValues(func() (int64, bool) { return readMemory() })

// machine is the machine of the process. GOMAXPROCS of .env counts as the CPUs, as Go counts one of
// the environment, since the program applies it as Go would have.
func (s *Sources) machine() Machine {
	m := Machine{CPUs: startProcs}
	if g, err := s.GoRuntime(); err == nil && g.MaxProcs != nil {
		m.CPUs = *g.MaxProcs
	}
	m.Memory, m.Limited = hostMemory()
	return m
}

// cgroupMemory is the lowest memory limit of the cgroup of the process and of the cgroups above it,
// as cgroup v2 (memory.max) or v1 (memory.limit_in_bytes) writes them, 0 for none. root holds
// /sys/fs/cgroup and selfCgroup is /proc/self/cgroup. Inside a container the path of the process's
// cgroup is usually /, and the limit of the container is in the files at the top of root.
func cgroupMemory(root fs.FS, selfCgroup []byte) int64 {
	limit := int64(0)
	lower := func(file string) {
		b, err := fs.ReadFile(root, file)
		if err != nil {
			return
		}
		n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		if err != nil || n <= 0 { // "max" in v2
			return
		}
		if limit == 0 || n < limit {
			limit = n
		}
	}
	sc := bufio.NewScanner(bytes.NewReader(selfCgroup))
	for sc.Scan() {
		// hierarchy-ID:controllers:path. v2 has the ID 0 and no controllers, v1 a line for each
		// hierarchy, the one of memory with the controller memory.
		parts := strings.SplitN(sc.Text(), ":", 3)
		if len(parts) != 3 {
			continue
		}
		var dir, file string
		switch {
		case parts[0] == "0" && parts[1] == "":
			dir, file = ".", "memory.max"
		case containsWord(parts[1], "memory"):
			dir, file = "memory", "memory.limit_in_bytes"
		default:
			continue
		}
		for p := path.Clean("/" + parts[2]); ; p = path.Dir(p) {
			lower(path.Join(dir, strings.TrimPrefix(p, "/"), file))
			if p == "/" {
				break
			}
		}
	}
	return limit
}

func containsWord(list, word string) bool {
	for _, w := range strings.Split(list, ",") {
		if w == word {
			return true
		}
	}
	return false
}

// memTotal reads MemTotal of /proc/meminfo in bytes, 0 when it is not there.
func memTotal(meminfo []byte) int64 {
	sc := bufio.NewScanner(bytes.NewReader(meminfo))
	for sc.Scan() {
		rest, ok := strings.CutPrefix(sc.Text(), "MemTotal:")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) == 2 && f[1] == "kB" {
			if n, err := strconv.ParseInt(f[0], 10, 64); err == nil && n > 0 && n < math.MaxInt64>>10 {
				return n << 10
			}
		}
	}
	return 0
}

// memoryOf is the memory of the process from the files of Linux: the limit of its cgroup when
// that is below the RAM of the machine, else the RAM. A v1 cgroup without a limit writes a number
// near the largest int64, which is above the RAM.
func memoryOf(cgroupRoot fs.FS, selfCgroup, meminfo []byte) (memory int64, limited bool) {
	total, limit := memTotal(meminfo), cgroupMemory(cgroupRoot, selfCgroup)
	if limit > 0 && (total == 0 || limit < total) {
		return limit, true
	}
	return total, false
}
