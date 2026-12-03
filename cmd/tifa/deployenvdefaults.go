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
// key. envAddBody gives each its value on the server. ssr.memo_disk_size follows ssr.memo_disk: it is
// the size of the folder, worked out from the free disk of the server.
var recommendedEnv = []string{"server.debug_socket", "ssr.memo_disk", "ssr.memo_disk_size"}

// envAddBody runs in appBody. It adds to the .env of the app each name of $env_add that the file
// does not set yet, with its value on this server, and keeps every other line, comment and mode
// 600. The new lines go in together: the .env is copied to a file in its folder with the lines
// added, and that file replaces it, so a setup that stops halfway leaves the old .env, and the
// retry finds the names still missing. SERVER_DEBUG_SOCKET is the value the unit of an older setup
// gave the service, which won over .env: it replaces the first line of the file that sets it, in
// its place, and drops the others. The folder of the disk tier is made 0700, as the program would
// make it. With SSR_MEMO_DISK_SIZE in $env_add, the size of the disk tier is the smaller of 1 GiB
// and a fifth of the free space of the disk that holds $d, in whole MiB, read with stat -f (GNU
// and busybox) as the blocks available to the user times their size. When the free space cannot
// be read, or a fifth of it is below 128 MiB, neither SSR_MEMO_DISK nor SSR_MEMO_DISK_SIZE is
// written, and stderr says which it was. It needs $d, $app and XDG_RUNTIME_DIR.
const envAddBody = `env_file="$d/shared/.env"
memo_mib=""
case " $env_add " in *" SSR_MEMO_DISK_SIZE "*)
	memo_mib=0
	fs=$(stat -f -c '%a %S' "$d" 2>/dev/null) || fs=""
	avail=${fs% *}
	bsize=${fs#* }
	case "$avail$bsize" in
	''|*[!0-9]*) echo "tifa: the disk tier of the render memo stays off: the free disk of $d could not be read. Set SSR_MEMO_DISK and SSR_MEMO_DISK_SIZE with go tool tifa deploy env set" >&2 ;;
	*)
		mib=$((avail / 5 * bsize / 1048576))
		if [ "$mib" -gt 1024 ]; then mib=1024; fi
		if [ "$mib" -lt 128 ]; then
			echo "tifa: the disk tier of the render memo stays off: a fifth of the free disk of $d is $mib MiB, below 128 MiB. Free some disk space, then set SSR_MEMO_DISK and SSR_MEMO_DISK_SIZE with go tool tifa deploy env set" >&2
		else
			memo_mib=$mib
		fi ;;
	esac ;;
esac
add=$(mktemp "$d/shared/.env.XXXXXX")
for n in $env_add; do
	case "$n" in
	SERVER_DEBUG_SOCKET) v="$XDG_RUNTIME_DIR/tifa-$app/debug.sock" ;;
	SSR_MEMO_DISK) v="$d/memo"; [ "$memo_mib" != 0 ] || continue ;;
	SSR_MEMO_DISK_SIZE) v="${memo_mib}MiB"; [ "$memo_mib" != 0 ] || continue ;;
	*) echo "tifa: no value for $n" >&2; rm -f "$add"; exit 1 ;;
	esac
	if grep -Eq "^[[:space:]]*(export[[:space:]]+)?$n[[:space:]]*=" "$env_file"; then
		[ "$n" = SERVER_DEBUG_SOCKET ] || continue
		tmp=$(mktemp "$d/shared/.env.XXXXXX")
		awk -v n="$n" -v line="$n=$v" '
			{ s = $0; sub(/^[ \t]*(export[ \t]+)?/, "", s) }
			index(s, n) == 1 && substr(s, length(n) + 1) ~ /^[ \t]*=/ { if (!done) print line; done = 1; next }
			{ print }' "$env_file" > "$tmp"
		chmod 600 "$tmp"
		mv "$tmp" "$env_file"
		continue
	fi
	if [ "$n" = SSR_MEMO_DISK ]; then install -d -m 700 "$d/memo"; fi
	printf '%s=%s\n' "$n" "$v" >> "$add"
done
if [ -s "$add" ]; then
	tmp=$(mktemp "$d/shared/.env.XXXXXX")
	cat "$env_file" > "$tmp"
	if [ -s "$tmp" ] && [ -n "$(tail -c 1 "$tmp")" ]; then echo >> "$tmp"; fi
	cat "$add" >> "$tmp"
	chmod 600 "$tmp"
	mv "$tmp" "$env_file"
fi
rm -f "$add"
`

// envToAdd names the recommended settings setup adds to the .env of the app on the server s: for
// a new app, with no port yet, and for an app whose service unit sets the debug socket, as an older
// setup wrote it. That debug socket always goes into .env, in place of a line there: the unit won
// over .env and tifa.yaml, so its value is the one the service ran with. Else it leaves out a name
// the .env sets, a key tifa.yaml sets, which .env would beat,
// and the disk tier when the memo has no room for its write buffers as far as tifa.yaml says, or
// when the .env sets the size of the memo, which the probe does not read. The size of the disk tier
// comes with the disk tier and is left out like any other key, so an app that sets it keeps its
// value. Nil when there is none.
func (t deployTarget) envToAdd(s serverState) []string {
	if s.Port != 0 && !s.UnitDebugSocket {
		return nil
	}
	var names []string
	for _, key := range recommendedEnv {
		name := config.EnvName(key)
		if name == "SERVER_DEBUG_SOCKET" && s.UnitDebugSocket {
			// The unit won over .env and tifa.yaml: the value the service ran with goes on.
			names = append(names, name)
			continue
		}
		if _, ok := t.yamlKeys[key]; ok || s.envSets(name) {
			continue
		}
		if key == "ssr.memo_disk" && (t.memoSize <= config.MemoDiskBuffers || s.envSets("SSR_MEMO_SIZE")) {
			continue
		}
		if key == "ssr.memo_disk_size" && !slices.Contains(names, "SSR_MEMO_DISK") {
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
		case "SSR_MEMO_DISK_SIZE":
			// Worked out on the server from its free disk, which the plan cannot know.
			parts = append(parts, n+" (a fifth of the free disk, at most 1GiB, the disk tier stays off below 128MiB)")
		}
	}
	if len(parts) < 2 {
		return strings.Join(parts, "")
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}

// envMoveRestart ends the text of the move: the unit changes, so the app restarts.
const envMoveRestart = ". The app restarts and must pass the health check"

// envMoveText is what the plan adds to the step that writes the unit of an app whose unit set the
// debug socket, empty for another app. names starts with SERVER_DEBUG_SOCKET, see envToAdd.
func envMoveText(app string, s serverState, names []string) string {
	if !s.UnitDebugSocket {
		return ""
	}
	ran := envValuesText(app, names[:1]) + ", the value the service ran with"
	rest := ""
	if len(names) > 1 {
		rest = envValuesText(app, names[1:])
	}
	if s.envSets("SERVER_DEBUG_SOCKET") {
		_, value, _ := strings.Cut(ran, "=")
		text := ". The service unit no longer sets SERVER_DEBUG_SOCKET. SERVER_DEBUG_SOCKET in shared/.env: " + s.EnvDebugSocket + " -> " + value
		if rest != "" {
			text += ", and shared/.env gets " + rest
		}
		return text + envMoveRestart
	}
	text := ". The service unit no longer sets SERVER_DEBUG_SOCKET, and shared/.env gets " + ran
	if rest != "" {
		text += ", and " + rest
	}
	return text + envMoveRestart
}

// warnEnvOverYAML warns once for each setting that tifa.yaml and the .env of the app on the server
// s both set: the line of .env wins there, which whoever edits tifa.yaml may not know. The probe
// that every deploy runs reads the names of .env, so this costs no ssh of its own.
func warnEnvOverYAML(t deployTarget, s serverState, w io.Writer) {
	for _, key := range slices.Sorted(maps.Keys(t.yamlKeys)) {
		name := config.EnvName(key)
		// A name the unit sets wins over both, so it is no question of tifa.yaml against .env.
		if !s.envSets(name) || s.unitSets(t.app, name) != nil {
			continue
		}
		fmt.Fprintf(w, "warning: tifa.yaml sets %s, and so does %s in the .env of %s on %s, which wins there. To use the value of tifa.yaml, remove the line with go tool tifa deploy env unset %[2]s, or change it with go tool tifa deploy env set %[2]s\n", key, name, t.app, t.host)
	}
}
