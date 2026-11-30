package config

import (
	"fmt"
	"strings"

	"github.com/spf13/pflag"
)

// AddFlags lists -c and the flags of the runtime settings of tifa and of the app in fs, so
// that the command line parses around them and --help shows them. Their values are not read
// from fs: every setting is read from the Sources, see Load. The caller adds the flags that are
// no settings, and fs refuses the rest.
func AddFlags(fs *pflag.FlagSet) {
	fs.StringP("config", "c", "", "Deployment config file (YAML), read over tifa.yaml")
	d := Default()
	for _, f := range runtimeFields(&d) {
		addFlag(fs, FlagName(f.key), f.value.kind(), fmt.Sprintf("%s (default %s)", f.help, f.value))
	}
	for _, s := range AppSettings() {
		addFlag(fs, FlagName(s.Key), s.Kind, s.Help)
		if s.Secret {
			// The flag stays so that the command line parses and Sources can refuse it with the
			// message that says where a secret goes, but the help does not offer it.
			fs.Lookup(FlagName(s.Key)).Hidden = true
		}
	}
}

func addFlag(fs *pflag.FlagSet, name, kind, help string) {
	fs.Var(&rawValue{typ: kind}, name, help)
	if kind == "bool" {
		fs.Lookup(name).NoOptDefVal = "true"
	}
}

// SecretsHelp lists the options of tifa.Secret with the environment variable of each, for the
// help of the program, or returns "" when the app has none. A secret has no flag in the help,
// since the program refuses a flag for it, so this is where the help says how to give one.
func SecretsHelp() string {
	var b strings.Builder
	for _, s := range AppSettings() {
		if !s.Secret {
			continue
		}
		if b.Len() == 0 {
			b.WriteString("Secrets are set in the environment or in .env, or in the file of -c, never as flags:\n")
		}
		fmt.Fprintf(&b, "  %s  (%s)", EnvName(s.Key), s.Key)
		if s.Help != "" {
			b.WriteString("  " + s.Help)
		}
		b.WriteByte('\n')
	}
	return strings.TrimSuffix(b.String(), "\n")
}
