package main

// The settings tifa deploy recommends, and the .env of the app they go into.
//
// tifa deploy is two things on a server. It builds the machine: the ports, the sockets, the
// folders and the HTTPS of the app are its own, and the units hold them. And it recommends: it
// thinks the debug socket of tifa deploy stats and the disk tier of the render memo should be on.
// A recommendation goes into the .env of the app, never into the unit: a variable of the unit
// beats .env, so the app could not change or turn off what tifa deploy env writes. Setup writes
// the lines once, for a new app, and moves the debug socket of a unit an older setup wrote. From
// then on the lines are the app's, and setup never puts one back.

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/liustack/tifa/internal/config"
)

// recommendedEnv are the settings setup writes into the .env of a new app, in this order, by
// key. envAddBody gives each its value on the server.
var recommendedEnv = []string{"server.debug_socket", "ssr.memo_disk"}

// envAddBody runs in appBody. It appends to the .env of the app each name of $env_add that the file
// does not set yet, with its value on this server, and keeps every other line, comment and mode
// 600. The folder of the disk tier is made 0700, as the program would make it. It needs $d, $app
// and XDG_RUNTIME_DIR.
const envAddBody = `env_file="$d/shared/.env"
for n in $env_add; do
	if grep -Eq "^[[:space:]]*(export[[:space:]]+)?$n[[:space:]]*=" "$env_file"; then continue; fi
	case "$n" in
	SERVER_DEBUG_SOCKET) v="$XDG_RUNTIME_DIR/tifa-$app/debug.sock" ;;
	SSR_MEMO_DISK) install -d -m 700 "$d/memo"; v="$d/memo" ;;
	*) echo "tifa: no value for $n" >&2; exit 1 ;;
	esac
	if [ -s "$env_file" ] && [ -n "$(tail -c 1 "$env_file")" ]; then echo >> "$env_file"; fi
	printf '%s=%s\n' "$n" "$v" >> "$env_file"
done
`

// envToAdd names the recommended settings setup adds to the .env of the app on the server s: for
// a new app, with no port yet, and for an app whose service unit sets the debug socket, as an older
// setup wrote it. It leaves out a name the .env sets, a key tifa.yaml sets, which .env would beat,
// and the disk tier when the memo has no room for its write buffers as far as tifa.yaml says, or
// when the .env sets the size of the memo, which the probe does not read. Nil when there is none.
func (t deployTarget) envToAdd(s serverState) []string {
	if s.Port != 0 && !s.UnitDebugSocket {
		return nil
	}
	var names []string
	for _, key := range recommendedEnv {
		name := config.EnvName(key)
		if _, ok := t.yamlKeys[key]; ok || s.envSets(name) {
			continue
		}
		if key == "ssr.memo_disk" && (t.memoSize <= config.MemoDiskBuffers || s.envSets("SSR_MEMO_SIZE")) {
			continue
		}
		names = append(names, name)
	}
	return names
}

// envSets says the .env of the app on the server sets name.
func (s serverState) envSets(name string) bool { return slices.Contains(s.EnvNames, name) }

// envValuesText writes names with the values envAddBody gives them, as the plan shows them.
func envValuesText(app string, names []string) string {
	var parts []string
	for _, n := range names {
		switch n {
		case "SERVER_DEBUG_SOCKET":
			parts = append(parts, fmt.Sprintf("%s=/run/user/<uid of %s>/tifa-%s/debug.sock", n, deployUser, app))
		case "SSR_MEMO_DISK":
			parts = append(parts, fmt.Sprintf("%s=%s/%s/memo", n, deployHome, app))
		}
	}
	if len(parts) < 2 {
		return strings.Join(parts, "")
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}

// envMoveText is what the plan adds to the step that writes the unit of an app whose unit set the
// debug socket, empty for another app.
func envMoveText(app string, s serverState, names []string) string {
	if !s.UnitDebugSocket {
		return ""
	}
	if len(names) == 0 {
		return ". The service unit no longer sets SERVER_DEBUG_SOCKET, which tifa.yaml or shared/.env sets"
	}
	return ". The service unit no longer sets SERVER_DEBUG_SOCKET, and shared/.env gets " + envValuesText(app, names)
}

// warnEnvOverYAML warns once for each setting that tifa.yaml and the .env of the app on the server
// s both set: the line of .env wins there, which whoever edits tifa.yaml may not know. The probe
// that every deploy runs reads the names of .env, so this costs no ssh of its own.
func warnEnvOverYAML(t deployTarget, s serverState, w io.Writer) {
	for _, key := range slices.Sorted(maps.Keys(t.yamlKeys)) {
		name := config.EnvName(key)
		if !s.envSets(name) {
			continue
		}
		fmt.Fprintf(w, "warning: tifa.yaml sets %s, and so does %s in the .env of %s on %s, which wins there. To use the value of tifa.yaml, remove the line with go tool tifa deploy env unset %[2]s, or change it with go tool tifa deploy env set %[2]s\n", key, name, t.app, t.host)
	}
}
