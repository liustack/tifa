package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// load merges the settings of tifa from args, environ and a project tifa.yaml, empty for none,
// as tifa build and the program do between them. name is tifa.yaml or empty.
func load(t *testing.T, args, environ []string, name, project string) (Config, error) {
	t.Helper()
	build := Default().Build
	var settings map[string]string
	if name != "" {
		c, s, err := Project([]byte(project))
		if err != nil {
			return c, err
		}
		build, settings = c.Build, s
	}
	src := Read(args, environ, "")
	if err := src.Err(); err != nil {
		return Config{}, err
	}
	c, _, err := Load(src, settings)
	c.Build = build
	// c.Go depends on the machine and is no setting: TestLoadSizesFromTheMachineAndTheSourcesWin
	// checks it on given machines.
	c.Go = Go{}
	return c, err
}

// printed prints c with no options of the app.
func printed(c Config) []byte { return Print(c, nil, nil) }

func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLayersApplyInPrecedenceOrder(t *testing.T) {
	embedded := `
build:
  public: static
server:
  addr: 0.0.0.0:9000
  body_limit: 2MiB
ssr:
  vms: 3
  timeout: 4s
`
	file := writeFile(t, "prod.yaml", `
server:
  body_limit: 3MiB
ssr:
  vms: 5
  timeout: 5s
`)
	environ := []string{"PATH=/bin", "SSR_VMS=7", "SSR_TIMEOUT=6s"}
	c, err := load(t, []string{"--config", file, "--ssr-timeout", "7s"}, environ, "tifa.yaml", embedded)
	if err != nil {
		t.Fatal(err)
	}
	d := Default()
	checks := []struct {
		name      string
		got, want any
	}{
		{"default", c.Server.ShutdownTimeout, d.Server.ShutdownTimeout},
		{"default", c.SSR.MemoSize, d.SSR.MemoSize},
		{"embedded", c.Server.Addr, "0.0.0.0:9000"},
		{"embedded", c.Build.Public, "static"},
		{"file", c.Server.BodyLimit, int64(3 << 20)},
		{"env", c.SSR.VMs, 7},
		{"flag", c.SSR.Timeout, 7 * time.Second},
	}
	for _, check := range checks {
		if check.got != check.want {
			t.Errorf("%s layer: got %v, want %v", check.name, check.got, check.want)
		}
	}
}

// build.debug_info is a true or false of the project file, off by default.
func TestDebugInfoIsABoolOfTheProjectFile(t *testing.T) {
	if Default().Build.DebugInfo {
		t.Fatal("debug info is kept by default")
	}
	for name, content := range map[string]string{
		"tifa.yaml": "build:\n  debug_info: true\n",
	} {
		c, err := load(t, nil, nil, name, content)
		if err != nil || !c.Build.DebugInfo {
			t.Errorf("%s: %+v, %v", name, c.Build, err)
		}
	}
	if _, err := load(t, nil, nil, "tifa.yaml", "build:\n  debug_info: \"yes\"\n"); err == nil || !strings.Contains(err.Error(), "build.debug_info") || !strings.Contains(err.Error(), "expected a bool value") {
		t.Errorf("a string: %v", err)
	}
	// A deployment file has no build settings: they are left alone like any other key.
	if _, err := load(t, []string{"--config", writeFile(t, "prod.yaml", "build:\n  debug_info: true\n")}, nil, "", ""); err != nil {
		t.Errorf("in a deployment file: %v", err)
	}
}

// build.i18next_cache is a true or false of the project file, on by default.
func TestI18nextCacheIsABoolOfTheProjectFile(t *testing.T) {
	if !Default().Build.I18nextCache {
		t.Fatal("the i18next cache is off by default")
	}
	for name, content := range map[string]string{
		"tifa.yaml": "build:\n  i18next_cache: false\n",
	} {
		c, err := load(t, nil, nil, name, content)
		if err != nil || c.Build.I18nextCache {
			t.Errorf("%s: %+v, %v", name, c.Build, err)
		}
	}
	if _, err := load(t, nil, nil, "tifa.yaml", "build:\n  i18next_cache: \"yes\"\n"); err == nil || !strings.Contains(err.Error(), "build.i18next_cache") || !strings.Contains(err.Error(), "expected a bool value") {
		t.Errorf("a string: %v", err)
	}
	// A deployment file has no build settings: they are left alone like any other key.
	if _, err := load(t, []string{"--config", writeFile(t, "prod.yaml", "build:\n  i18next_cache: false\n")}, nil, "", ""); err != nil {
		t.Errorf("in a deployment file: %v", err)
	}
}

func TestNoFilesGivesDefaults(t *testing.T) {
	c, err := load(t, nil, nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c, Default()) {
		t.Fatalf("%+v", c)
	}
}

func TestErrorsNameLayerAndKey(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		environ  []string
		embedded string
		file     string
		want     []string
	}{
		{name: "flag type", args: []string{"--ssr-vms", "two"}, want: []string{"flag --ssr-vms", "ssr.vms", `"two"`}},
		{name: "flag unit", args: []string{"--server-body-limit", "1MB"}, want: []string{"flag --server-body-limit", "server.body_limit", `"1MB"`}},
		{name: "env type", environ: []string{"SERVER_SHUTDOWN_TIMEOUT=soon"}, want: []string{"env SERVER_SHUTDOWN_TIMEOUT", "server.shutdown_timeout"}},
		{name: "file unit", file: "ssr:\n  memo_size: 64MB\n", want: []string{"file prod.yaml line 2", "ssr.memo_size", `"64MB"`}},
		{name: "file range", file: "ssr:\n  vms: 0\n", want: []string{"file prod.yaml line 2", "ssr.vms"}},
		{name: "file list", file: "server:\n  addr: [a, b]\n", want: []string{"file prod.yaml line 2", "server.addr"}},
		{name: "file mapping", file: "ssr:\n  vms:\n    count: 2\n", want: []string{"file prod.yaml line 2", "ssr.vms", "expected a single value"}},
		{name: "embedded type", embedded: "ssr:\n  timeout: 3\n", want: []string{"tifa.yaml line 2", "ssr.timeout"}},
		{name: "embedded mapping", embedded: "ssr:\n  vms: {count: 2}\n", want: []string{"tifa.yaml line 2", "ssr.vms", "expected a single value"}},
		{name: "embedded list", embedded: "server:\n  tls_domains:\n    - a.com\n", want: []string{"tifa.yaml line 2", "server.tls_domains", "expected a single value"}},
		{name: "embedded syntax", embedded: "ssr: [\n", want: []string{"tifa.yaml"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := tc.args
			if tc.file != "" {
				args = append(args, "--config", writeFile(t, "prod.yaml", tc.file))
			}
			_, err := load(t, args, tc.environ, "tifa.yaml", tc.embedded)
			if err == nil {
				t.Fatal("expected an error")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not mention %q", err, want)
				}
			}
		})
	}
}

func TestExampleLoadsBackToSameValues(t *testing.T) {
	c := Default()
	c.Server.Addr = "0.0.0.0:80"
	c.SSR.MemoSize = 3 << 30
	c.SSR.VMMemory = 1536 << 10
	example := printed(c)
	for _, want := range []string{"--server-addr", "SERVER_ADDR", "server:", "body_limit: 1MiB"} {
		if !strings.Contains(string(example), want) {
			t.Errorf("example lacks %q:\n%s", want, example)
		}
	}
	if strings.Contains(string(example), "build:") {
		t.Error("example must only hold runtime settings")
	}
	got, err := load(t, []string{"--config", writeFile(t, "example.yaml", string(example))}, nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, c) {
		t.Fatalf("round trip changed values:\n%+v\n%+v", got, c)
	}
}

func TestFileValuesMustHaveTheRightType(t *testing.T) {
	cases := []struct{ name, file, content, key string }{
		{"yaml bool addr", "prod.yaml", "server:\n  addr: false\n", "server.addr"},
		{"yaml null addr", "prod.yaml", "server:\n  addr: null\n", "server.addr"},
		{"yaml empty addr", "prod.yaml", "server:\n  addr:\n", "server.addr"},
		{"yaml number addr", "prod.yaml", "server:\n  addr: 9527\n", "server.addr"},
		{"yaml quoted vms", "prod.yaml", "ssr:\n  vms: \"2\"\n", "ssr.vms"},
		{"yaml bool size", "prod.yaml", "ssr:\n  memo_size: true\n", "ssr.memo_size"},
		{"yaml number timeout", "prod.yaml", "ssr:\n  timeout: 3\n", "ssr.timeout"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := load(t, []string{"--config", writeFile(t, tc.file, tc.content)}, nil, "", "")
			if err == nil || !strings.Contains(err.Error(), "file "+tc.file) || !strings.Contains(err.Error(), tc.key) {
				t.Fatalf("got %v", err)
			}
		})
	}
	ok := []string{"server:\n  body_limit: 1048576\n", "server:\n  body_limit: \"1MiB\"\n", "ssr:\n  vms: 2\n"}
	for _, content := range ok {
		if _, err := load(t, []string{"--config", writeFile(t, "ok.yaml", content)}, nil, "", ""); err != nil {
			t.Errorf("%q: %v", content, err)
		}
	}
}

func TestFileMustHoldOneDocument(t *testing.T) {
	cases := map[string]string{
		"prod.yaml": "server:\n  addr: :1\n---\nssr:\n  vms: 0\n",
	}
	for name, content := range cases {
		_, err := load(t, []string{"--config", writeFile(t, name, content)}, nil, "", "")
		if err == nil || !strings.Contains(err.Error(), "file "+name) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	for _, content := range []string{"", "# only a comment\n", "---\nserver:\n  addr: :1\n"} {
		if _, err := load(t, []string{"--config", writeFile(t, "one.yaml", content)}, nil, "", ""); err != nil {
			t.Errorf("%q: %v", content, err)
		}
	}
}

func TestKeysListEverySetting(t *testing.T) {
	want := "build.public build.public_dotfiles build.debug_info build.i18next_cache dev.ssr i18n.default i18n.prefix site.url server.addr server.body_limit server.read_timeout server.write_timeout server.shutdown_timeout server.compress server.request_log server.tls_domains server.tls_email server.tls_cache server.tls_ca server.tls_cert server.tls_key server.http_addr server.csp server.csp_policy server.trusted_origins server.cross_site_paths server.debug_socket ssr.vms ssr.vm_memory ssr.vm_stack_depth ssr.timeout ssr.queue_limit ssr.wait_timeout ssr.memo_size ssr.memo_disk ssr.memo_disk_size cache.s_maxage session.cookie session.max_age session.memory_limit deploy.front deploy.connect deploy.release_command deploy.start_timeout deploy.auto.branch deploy.auto.needs deploy.auto.connect"
	if got := strings.Join(Keys(), " "); got != want {
		t.Fatalf("Keys: %s, want %s", got, want)
	}
}

// The read and write timeouts of a request are 10 seconds unless a source changes them, and
// like every duration of tifa they must be positive.
func TestReadAndWriteTimeouts(t *testing.T) {
	d := Default().Server
	if d.ReadTimeout != 10*time.Second || d.WriteTimeout != 10*time.Second {
		t.Fatalf("defaults: read %v, write %v", d.ReadTimeout, d.WriteTimeout)
	}
	c, err := load(t, []string{"--server-write-timeout", "2m"}, []string{"SERVER_READ_TIMEOUT=90s"}, "", "")
	if err != nil || c.Server.ReadTimeout != 90*time.Second || c.Server.WriteTimeout != 2*time.Minute {
		t.Fatalf("read %v, write %v, %v", c.Server.ReadTimeout, c.Server.WriteTimeout, err)
	}
	for _, env := range []string{"SERVER_READ_TIMEOUT=0s", "SERVER_WRITE_TIMEOUT=-1s", "SERVER_WRITE_TIMEOUT=10"} {
		if _, err := load(t, nil, []string{env}, "", ""); err == nil {
			t.Errorf("%s: no error", env)
		}
	}
}

// server.compress is on by default and turns off from every runtime source.
func TestCompressIsOnUnlessTurnedOff(t *testing.T) {
	if !Default().Server.Compress {
		t.Fatal("compression is off by default")
	}
	for name, tc := range map[string]struct {
		args, environ []string
	}{
		"flag": {args: []string{"--server-compress=false"}},
		"env":  {environ: []string{"SERVER_COMPRESS=false"}},
		"file": {args: []string{"--config", writeFile(t, "prod.yaml", "server:\n  compress: false\n")}},
	} {
		c, err := load(t, tc.args, tc.environ, "", "")
		if err != nil || c.Server.Compress {
			t.Errorf("%s: compress %v, %v", name, c.Server.Compress, err)
		}
	}
	if _, err := load(t, nil, []string{"SERVER_COMPRESS=gzip"}, "", ""); err == nil || !strings.Contains(err.Error(), "server.compress") {
		t.Errorf("a word that is not a bool: %v", err)
	}
}

// tifa dev and a built app both listen on 9527 unless told otherwise.
func TestDefaultAddr(t *testing.T) {
	if DefaultAddr != "127.0.0.1:9527" || Default().Server.Addr != DefaultAddr {
		t.Fatalf("DefaultAddr = %q, Default().Server.Addr = %q", DefaultAddr, Default().Server.Addr)
	}
}

// ssr.vm_stack_depth is a whole number from 1 to 10000, 10000 by default: the deepest the
// engine nests calls, which internal/ssr checks.
func TestVMStackDepth(t *testing.T) {
	if got := Default().SSR.VMStackDepth; got != 10000 {
		t.Fatalf("default %d", got)
	}
	c, err := load(t, nil, nil, "tifa.yaml", "ssr:\n  vm_stack_depth: 1000\n")
	if err != nil || c.SSR.VMStackDepth != 1000 {
		t.Fatalf("file: %d, %v", c.SSR.VMStackDepth, err)
	}
	c, err = load(t, []string{"--ssr-vm-stack-depth", "10000"}, nil, "", "")
	if err != nil || c.SSR.VMStackDepth != 10000 {
		t.Fatalf("10000: %d, %v", c.SSR.VMStackDepth, err)
	}
	for _, tc := range []struct {
		name, layer   string
		args, environ []string
		file          string
	}{
		{"flag", "flag --ssr-vm-stack-depth", []string{"--ssr-vm-stack-depth", "10001"}, nil, ""},
		{"env", "env SSR_VM_STACK_DEPTH", nil, []string{"SSR_VM_STACK_DEPTH=10001"}, ""},
		{"file", "file prod.yaml", nil, nil, "ssr:\n  vm_stack_depth: 100000\n"},
	} {
		args := tc.args
		if tc.file != "" {
			args = []string{"--config", writeFile(t, "prod.yaml", tc.file)}
		}
		_, err := load(t, args, tc.environ, "", "")
		if err == nil {
			t.Errorf("%s: accepted", tc.name)
			continue
		}
		for _, want := range []string{tc.layer, "ssr.vm_stack_depth", "above the maximum 10000", "the engine does not nest calls deeper"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %v lacks %q", tc.name, err, want)
			}
		}
	}
	_, err = load(t, nil, nil, "tifa.yaml", "ssr:\n  vm_stack_depth: 20000\n")
	if err == nil || !strings.Contains(err.Error(), "tifa.yaml line 2") || !strings.Contains(err.Error(), "above the maximum 10000") {
		t.Errorf("project file: %v", err)
	}
	c, err = load(t, []string{"--ssr-vm-stack-depth", "3000"}, []string{"SSR_VM_STACK_DEPTH=2000"}, "tifa.yaml", "ssr:\n  vm_stack_depth: 1000\n")
	if err != nil || c.SSR.VMStackDepth != 3000 {
		t.Fatalf("flag: %d, %v", c.SSR.VMStackDepth, err)
	}
	c, err = load(t, nil, []string{"SSR_VM_STACK_DEPTH=2000"}, "tifa.yaml", "ssr:\n  vm_stack_depth: 1000\n")
	if err != nil || c.SSR.VMStackDepth != 2000 {
		t.Fatalf("env: %d, %v", c.SSR.VMStackDepth, err)
	}
	_, err = load(t, nil, []string{"SSR_VM_STACK_DEPTH=0"}, "", "")
	if err == nil || !strings.Contains(err.Error(), "ssr.vm_stack_depth") || !strings.Contains(err.Error(), "below the minimum 1") {
		t.Fatalf("0: %v", err)
	}
}

// HTTPS is off unless server.tls_domains or server.tls_cert is set, so a program behind a proxy
// or CDN serves plain HTTP on server.addr as before.
func TestHTTPSIsOffByDefault(t *testing.T) {
	s := Default().Server
	if s.HTTPS() || s.TLSDomains != nil || s.TLSCert != "" || s.TLSKey != "" || s.TLSEmail != "" || s.TLSCache != "" {
		t.Fatalf("defaults turn HTTPS on: %+v", s)
	}
	if s.TLSCA != "https://acme-v02.api.letsencrypt.org/directory" || s.HTTPAddr != ":80" {
		t.Fatalf("tls_ca %q, http_addr %q", s.TLSCA, s.HTTPAddr)
	}
	if err := s.CheckHTTPS(); err != nil {
		t.Fatal(err)
	}
}

func TestHTTPSSettingsComeFromEveryLayer(t *testing.T) {
	c, err := load(t, nil, []string{"SERVER_TLS_DOMAINS=example.com, www.Example.com"}, "tifa.yaml",
		"server:\n  addr: :443\n  tls_cache: /var/lib/app/certs\n  tls_email: ops@example.com\n  http_addr: off\n")
	if err != nil {
		t.Fatal(err)
	}
	s := c.Server
	if !reflect.DeepEqual(s.TLSDomains, []string{"example.com", "www.example.com"}) || s.TLSCache != "/var/lib/app/certs" ||
		s.TLSEmail != "ops@example.com" || s.HTTPAddr != "off" || !s.HTTPS() {
		t.Fatalf("%+v", s)
	}
	if err := s.CheckHTTPS(); err != nil {
		t.Fatal(err)
	}
	c, err = load(t, []string{"--server-addr", ":443", "--server-tls-cert", "cert.pem", "--server-tls-key", "key.pem"}, nil, "", "")
	if err != nil || c.Server.TLSCert != "cert.pem" || c.Server.TLSKey != "key.pem" || !c.Server.HTTPS() || c.Server.CheckHTTPS() != nil {
		t.Fatalf("own files: %+v, %v", c.Server, err)
	}
	// An empty value from a higher layer turns off what a lower one set, so a deployment can
	// use its own files where the project file asks for Let's Encrypt.
	c, err = load(t, []string{"--server-addr", ":443", "--server-tls-cert", "cert.pem", "--server-tls-key", "key.pem"},
		[]string{"SERVER_TLS_DOMAINS=", "SERVER_TLS_CACHE="}, "tifa.yaml", "server:\n  tls_domains: example.com\n  tls_cache: certs\n")
	if err != nil || c.Server.TLSDomains != nil || c.Server.CheckHTTPS() != nil {
		t.Fatalf("unset domains: %+v, %v", c.Server, err)
	}
}

func TestHTTPSSettingsThatDoNotGoTogetherFail(t *testing.T) {
	for _, tc := range []struct {
		name  string
		yaml  string
		wants []string
	}{
		{"both kinds", "tls_domains: example.com\n  tls_cache: certs\n  tls_cert: c.pem\n  tls_key: k.pem\n", []string{"server.tls_domains", "server.tls_cert", "only one"}},
		{"cert alone", "tls_cert: c.pem\n", []string{"server.tls_cert", "server.tls_key"}},
		{"key alone", "tls_key: k.pem\n", []string{"server.tls_key", "server.tls_cert"}},
		{"email alone", "tls_email: ops@example.com\n", []string{"server.tls_email", "server.tls_domains"}},
		{"cache alone", "tls_cache: certs\n", []string{"server.tls_cache", "server.tls_domains"}},
		{"cache with own files", "tls_cert: c.pem\n  tls_key: k.pem\n  tls_cache: certs\n", []string{"server.tls_cache", "server.tls_domains"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A project file may leave out what the deployment adds, so it loads and only
			// CheckHTTPS, which serve calls, fails.
			c, err := load(t, nil, nil, "tifa.yaml", "server:\n  "+tc.yaml)
			if err != nil {
				t.Fatal(err)
			}
			err = c.Server.CheckHTTPS()
			if err == nil {
				t.Fatal("accepted")
			}
			for _, want := range tc.wants {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%v lacks %q", err, want)
				}
			}
		})
	}
}

func TestBadHTTPSValuesFailWithTheirLayer(t *testing.T) {
	for _, tc := range []struct{ env, want string }{
		{"SERVER_TLS_DOMAINS=*.example.com", "wildcard"},
		{"SERVER_TLS_DOMAINS=https://example.com", "scheme"},
		{"SERVER_TLS_DOMAINS=example.com:443", "port"},
		{"SERVER_TLS_DOMAINS=203.0.113.7", "IP address"},
		{"SERVER_TLS_DOMAINS=203.0.113.7.", "IP address"},
		{"SERVER_TLS_DOMAINS=localhost", "dot"},
		{"SERVER_TLS_DOMAINS=example.com,,www.example.com", "empty"},
		{"SERVER_TLS_CA=http://acme.example.com/directory", "https"},
	} {
		name, _, _ := strings.Cut(tc.env, "=")
		_, err := load(t, nil, []string{tc.env}, "", "")
		if err == nil || !strings.Contains(err.Error(), "env "+name) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", tc.env, err)
		}
	}
}

func TestExampleHoldsTheHTTPSSettings(t *testing.T) {
	c := Default()
	c.Server.TLSDomains = []string{"example.com", "www.example.com"}
	c.Server.TLSCache = "/var/lib/app/certs"
	c.Server.HTTPAddr = "off"
	example := printed(c)
	for _, want := range []string{`tls_domains: "example.com,www.example.com"`, "SERVER_TLS_CERT", `tls_cert: ""`, `http_addr: "off"`} {
		if !strings.Contains(string(example), want) {
			t.Errorf("example lacks %q:\n%s", want, example)
		}
	}
	got, err := load(t, []string{"--config", writeFile(t, "example.yaml", string(example))}, nil, "", "")
	if err != nil || !reflect.DeepEqual(got, c) {
		t.Fatalf("round trip: %+v, %v", got.Server, err)
	}
}

// Domains are stored the way autocert compares them, in ASCII without a final dot: a name
// HostWhitelist cannot convert would otherwise be dropped without a word, and a final dot would
// never match the name a browser sends.
func TestTLSDomainsAreStoredAsASCII(t *testing.T) {
	c, err := load(t, nil, []string{"SERVER_TLS_DOMAINS=Example.com., bücher.example, www.example.com"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"example.com", "xn--bcher-kva.example", "www.example.com"}; !reflect.DeepEqual(c.Server.TLSDomains, want) {
		t.Fatalf("%q, want %q", c.Server.TLSDomains, want)
	}
	for _, bad := range []string{"a_b.example.com", "-x.example.com", "exa mple.com", "example..com", "example.com.."} {
		_, err := load(t, nil, []string{"SERVER_TLS_DOMAINS=" + bad}, "", "")
		if err == nil || !strings.Contains(err.Error(), "server.tls_domains") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// server.http_addr is an address or off, in lower case like the other words of the settings.
func TestHTTPAddrIsAnAddressOrOff(t *testing.T) {
	for _, good := range []string{":80", "0.0.0.0:80", "[::]:8080", "off"} {
		c, err := load(t, nil, []string{"SERVER_HTTP_ADDR=" + good}, "", "")
		if err != nil || c.Server.HTTPAddr != good {
			t.Errorf("%q: %q, %v", good, c.Server.HTTPAddr, err)
		}
	}
	for _, tc := range []struct{ value, want string }{
		{"OFF", "write off"}, {"false", "write off"}, {"none", "write off"}, {"80", "such as :80"}, {"example.com", "such as :80"},
	} {
		_, err := load(t, nil, []string{"SERVER_HTTP_ADDR=" + tc.value}, "", "")
		if err == nil || !strings.Contains(err.Error(), "server.http_addr") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: %v", tc.value, err)
		}
	}
}

// With HTTPS on and no server.addr from any source, the program listens on :443, where browsers
// and Let's Encrypt connect, and the certificates of tls_domains are kept in ./certs. An address
// or a folder that a source sets is kept. The default address written out by hand still fails
// CheckHTTPSAddr, since only this machine reaches it. CheckHTTPSAddr is apart from CheckHTTPS, since
// a socket systemd passes for server.addr takes the place of the address.
func TestHTTPSDefaults(t *testing.T) {
	c, from, err := Load(Read(nil, []string{"SERVER_TLS_CERT=c.pem", "SERVER_TLS_KEY=k.pem"}, ""), nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Server.Addr != ":443" || c.Server.TLSCache != "" || from["server.addr"] != "the default with HTTPS" {
		t.Fatalf("own certificate: addr %q from %q, tls_cache %q", c.Server.Addr, from["server.addr"], c.Server.TLSCache)
	}
	if err := errors.Join(c.Server.CheckHTTPS(), c.Server.CheckHTTPSAddr()); err != nil {
		t.Fatal(err)
	}
	c, from, err = Load(Read(nil, []string{"SERVER_TLS_DOMAINS=example.com"}, ""), nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Server.Addr != ":443" || c.Server.TLSCache != "certs" || from["server.tls_cache"] != "the default with HTTPS" {
		t.Fatalf("Let's Encrypt: addr %q, tls_cache %q from %q", c.Server.Addr, c.Server.TLSCache, from["server.tls_cache"])
	}
	if err := errors.Join(c.Server.CheckHTTPS(), c.Server.CheckHTTPSAddr()); err != nil {
		t.Fatal(err)
	}
	// Empty is the default folder too.
	c, err = load(t, nil, []string{"SERVER_TLS_DOMAINS=example.com", "SERVER_TLS_CACHE="}, "", "")
	if err != nil || c.Server.TLSCache != "certs" || c.Server.CheckHTTPS() != nil {
		t.Fatalf("empty tls_cache: %+v, %v", c.Server, err)
	}
	// What a source sets wins.
	c, err = load(t, []string{"--server-addr", ":8443"}, []string{"SERVER_TLS_DOMAINS=example.com", "SERVER_TLS_CACHE=/var/lib/app/certs"}, "", "")
	if err != nil || c.Server.Addr != ":8443" || c.Server.TLSCache != "/var/lib/app/certs" {
		t.Fatalf("set by hand: %+v, %v", c.Server, err)
	}
	// Without HTTPS nothing changes.
	c, err = load(t, nil, nil, "", "")
	if err != nil || c.Server.Addr != DefaultAddr || c.Server.TLSCache != "" {
		t.Fatalf("plain HTTP: %+v, %v", c.Server, err)
	}
	// The default address written out by hand is refused with HTTPS.
	c, err = load(t, []string{"--server-addr", "127.0.0.1:9527"}, []string{"SERVER_TLS_CERT=c.pem", "SERVER_TLS_KEY=k.pem"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Server.CheckHTTPSAddr(); err == nil || !strings.Contains(err.Error(), "server.addr is 127.0.0.1:9527") || !strings.Contains(err.Error(), ":443") {
		t.Fatalf("default addr written out: %v", err)
	}
	c.Server.Addr = "127.0.0.1:8443"
	if err := c.Server.CheckHTTPSAddr(); err != nil {
		t.Fatalf("loopback set by hand: %v", err)
	}
}

// server.hsts is gone: the program sends HSTS whenever it serves HTTPS. A tifa.yaml that still
// sets it fails, as any key that is no setting does.
func TestHSTSIsNoSetting(t *testing.T) {
	_, err := load(t, nil, nil, "tifa.yaml", "server:\n  hsts: true\n")
	if err == nil || !strings.Contains(err.Error(), "server.hsts is not a setting of tifa.yaml") {
		t.Fatalf("server.hsts: %v", err)
	}
}

func TestSSRQueueSettings(t *testing.T) {
	c, err := load(t, nil, nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if c.SSR.QueueLimit != 32 || c.SSR.WaitTimeout != 3*time.Second {
		t.Fatalf("defaults: %+v", c.SSR)
	}
	file := writeFile(t, "deploy.yaml", "ssr:\n  queue_limit: 8\n  wait_timeout: 800ms\n")
	c, err = load(t, []string{"--config", file, "--ssr-queue-limit", "0", "--ssr-wait-timeout", "200ms"}, []string{"SSR_QUEUE_LIMIT=4", "SSR_WAIT_TIMEOUT=400ms"}, "tifa.yaml", "ssr:\n  queue_limit: 16\n  wait_timeout: 2s\n")
	if err != nil {
		t.Fatal(err)
	}
	if c.SSR.QueueLimit != 0 || c.SSR.WaitTimeout != 200*time.Millisecond {
		t.Fatalf("flags: %+v", c.SSR)
	}
	for _, setting := range []string{"queue_limit: -1", "queue_limit: 0.5", "wait_timeout: 0s", "wait_timeout: -1s", "wait_timeout: 1"} {
		t.Run(setting, func(t *testing.T) {
			if _, err := load(t, nil, nil, "tifa.yaml", "ssr:\n  "+setting+"\n"); err == nil {
				t.Fatal("accepted invalid queue setting")
			}
		})
	}
}

// Cross-site writes are refused unless the origin is trusted or the path is listed. Neither list is
// set by default, and a higher layer can empty what a lower one set.
func TestCrossSiteSettingsComeFromEveryLayer(t *testing.T) {
	c, err := load(t, nil, nil, "", "")
	if err != nil || c.Server.TrustedOrigins != nil || c.Server.CrossSitePaths != nil {
		t.Fatalf("defaults: %+v, %v", c.Server, err)
	}
	c, err = load(t, []string{"--server-cross-site-paths", "POST /auth/apple/callback"},
		[]string{"SERVER_TRUSTED_ORIGINS=https://admin.example.com, http://localhost:3000"},
		"tifa.yaml", "server:\n  trusted_origins: https://old.example.com\n  cross_site_paths: /hooks/{name}, GET /x\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"https://admin.example.com", "http://localhost:3000"}; !reflect.DeepEqual(c.Server.TrustedOrigins, want) {
		t.Errorf("trusted origins %q, want %q", c.Server.TrustedOrigins, want)
	}
	if want := []string{"POST /auth/apple/callback"}; !reflect.DeepEqual(c.Server.CrossSitePaths, want) {
		t.Errorf("cross-site paths %q, want %q", c.Server.CrossSitePaths, want)
	}
	c, err = load(t, nil, []string{"SERVER_TRUSTED_ORIGINS=", "SERVER_CROSS_SITE_PATHS="},
		"tifa.yaml", "server:\n  trusted_origins: https://old.example.com\n  cross_site_paths: /hooks/{name}\n")
	if err != nil || c.Server.TrustedOrigins != nil || c.Server.CrossSitePaths != nil {
		t.Fatalf("emptied: %+v, %v", c.Server, err)
	}
}

// An origin is a scheme, a host and maybe a port, written the way a browser sends it: lower case
// and without the default port of its scheme, or no request would ever match it. A host that a
// browser writes another way, such as one with letters outside ASCII or an IP address not in its
// shortest form, fails and names the form to write, since the server compares the text.
func TestTrustedOriginsAreWrittenTheWayABrowserSendsThem(t *testing.T) {
	c, err := load(t, nil, []string{"SERVER_TRUSTED_ORIGINS=HTTPS://Admin.Example.com:443, http://localhost:3000, http://a.test:80, https://[2001:DB8::1]:8443, http://192.0.2.1, http://example.0xg"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"https://admin.example.com", "http://localhost:3000", "http://a.test", "https://[2001:db8::1]:8443", "http://192.0.2.1", "http://example.0xg"}; !reflect.DeepEqual(c.Server.TrustedOrigins, want) {
		t.Fatalf("%q, want %q", c.Server.TrustedOrigins, want)
	}
	for _, tc := range []struct{ value, want string }{
		{"admin.example.com", "scheme"},
		{"https://", "host"},
		{"https://example.com/", "path"},
		{"https://example.com/app", "path"},
		{"https://example.com?x=1", "query"},
		{"ftp://example.com", "http or https"},
		{"https://a.test,,https://b.test", "empty"},
		{"*", "scheme"},
		{"https://İ.example", "xn--i-9bb.example"},
		{"https://bücher.example", "xn--bcher-kva.example"},
		{"https://[2001:0DB8:0:0:0:0:0:1]", "[2001:db8::1]"},
		{"https://admin.example:0443", "leading zeros"},
		{"http://010.0.0.1", "four decimal"},
		{"http://0x7f.0.0.1", "four decimal"},
		{"http://127.1", "four decimal"},
		{"http://1.2.3.256", "four decimal"},
		{"https://example.com!", "only letters"},
		{"https://[::ffff:192.0.2.1]", "IPv4"},
		{"http://1..2", "empty part"},
		{"http://example.com..", "empty part"},
		{"https://a.test:99999", "port"},
	} {
		_, err := load(t, nil, []string{"SERVER_TRUSTED_ORIGINS=" + tc.value}, "", "")
		if err == nil || !strings.Contains(err.Error(), "server.trusted_origins") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: %v, want a message with %q", tc.value, err, tc.want)
		}
	}
}

// A path pattern that http.ServeMux would panic on fails at load, with the layer and the key.
func TestCrossSitePathsAreServeMuxPatterns(t *testing.T) {
	for _, good := range []string{"/auth/callback", "POST /auth/callback", "/hooks/{name}", "/files/{path...}", "/a, POST /b"} {
		if _, err := load(t, nil, []string{"SERVER_CROSS_SITE_PATHS=" + good}, "", ""); err != nil {
			t.Errorf("%q: %v", good, err)
		}
	}
	for _, bad := range []string{"POST", "/a/{", "/a/{b}/{b}", "/a,,/b", "/a, /a"} {
		_, err := load(t, nil, []string{"SERVER_CROSS_SITE_PATHS=" + bad}, "", "")
		if err == nil || !strings.Contains(err.Error(), "server.cross_site_paths") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestExampleHoldsTheCrossSiteSettings(t *testing.T) {
	c := Default()
	c.Server.TrustedOrigins = []string{"https://admin.example.com", "http://localhost:3000"}
	out := string(printed(c))
	for _, want := range []string{`trusted_origins: "https://admin.example.com,http://localhost:3000"`, "SERVER_CROSS_SITE_PATHS", `cross_site_paths: ""`} {
		if !strings.Contains(out, want) {
			t.Errorf("example lacks %s:\n%s", want, out)
		}
	}
	back, err := load(t, nil, nil, "x.yaml", out)
	if err != nil || !reflect.DeepEqual(back.Server.TrustedOrigins, c.Server.TrustedOrigins) {
		t.Fatalf("round trip: %+v, %v", back.Server, err)
	}
}

func TestSessionSettings(t *testing.T) {
	d := Default().Session
	if d.Cookie != "__Host-tifa_session" || d.MaxAge != 720*time.Hour || d.MemoryLimit != 64<<20 {
		t.Fatalf("defaults %+v", d)
	}
	c, err := load(t, []string{"--session-cookie", "app_sid"}, []string{"SESSION_MAX_AGE=24h"}, "tifa.yaml", "session:\n  memory_limit: 8MiB\n")
	if err != nil {
		t.Fatal(err)
	}
	if c.Session.Cookie != "app_sid" || c.Session.MaxAge != 24*time.Hour || c.Session.MemoryLimit != 8<<20 {
		t.Fatalf("%+v", c.Session)
	}
}

func TestSessionSettingErrors(t *testing.T) {
	cases := []struct {
		name, file string
		want       []string
	}{
		{"cookie name", "session:\n  cookie: \"a b\"\n", []string{"session.cookie", "cookie name"}},
		{"cookie semicolon", "session:\n  cookie: \"a;b\"\n", []string{"session.cookie"}},
		{"cookie empty", "session:\n  cookie: \"\"\n", []string{"session.cookie"}},
		{"max age zero", "session:\n  max_age: 0s\n", []string{"session.max_age"}},
		{"max age under a second", "session:\n  max_age: 500ms\n", []string{"session.max_age"}},
		{"memory limit unit", "session:\n  memory_limit: 8MB\n", []string{"session.memory_limit"}},
		{"memory limit zero", "session:\n  memory_limit: 0\n", []string{"session.memory_limit"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := load(t, []string{"--config", writeFile(t, "prod.yaml", tc.file)}, nil, "", "")
			if err == nil {
				t.Fatal("no error")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("%v lacks %q", err, w)
				}
			}
		})
	}
}

// server.csp is base unless a source says another, and server.csp_policy holds the policy that
// only limits scripts. Both are runtime settings, read like the others.
func TestCSPSettings(t *testing.T) {
	d := Default().Server
	if d.CSP != "base" || d.CSPPolicy != DefaultCSPPolicy {
		t.Fatalf("defaults: csp %q, policy %q", d.CSP, d.CSPPolicy)
	}
	if DefaultCSPPolicy != "script-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'self'" {
		t.Fatalf("default policy %q", DefaultCSPPolicy)
	}
	if BaseCSPPolicy != "object-src 'none'; base-uri 'self'; frame-ancestors 'self'" {
		t.Fatalf("base policy %q", BaseCSPPolicy)
	}
	for _, mode := range []string{"base", "on", "report-only", "off"} {
		c, err := load(t, nil, []string{"SERVER_CSP=" + mode}, "", "")
		if err != nil || c.Server.CSP != mode {
			t.Errorf("%s: %q, %v", mode, c.Server.CSP, err)
		}
	}
	c, err := load(t, []string{"--config", writeFile(t, "csp.yaml", "server:\n  csp: on\n  csp_policy: \"script-src 'self' https://js.example.com; report-uri /csp\"\n")}, nil, "", "")
	if err != nil || c.Server.CSP != "on" || c.Server.CSPPolicy != "script-src 'self' https://js.example.com; report-uri /csp" {
		t.Fatalf("file: %+v, %v", c.Server, err)
	}
}

// A policy splits into directives at semicolons and into a name and sources at any ASCII
// whitespace, as browsers read it, and a policy with tabs is a valid server.csp_policy.
func TestPolicyDirectives(t *testing.T) {
	got := PolicyDirectives(" script-src\t'self'\f'sha256-a' ;;\r\nObject-Src  'none';\t")
	if want := [][]string{{"script-src", "'self'", "'sha256-a'"}, {"Object-Src", "'none'"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	var p string
	if err := (policyValue{&p}).Set("script-src\t'self';\tobject-src\t'none'"); err != nil || p == "" {
		t.Errorf("a policy with tabs: %v", err)
	}
}

// A value of server.csp that reads as a switch fails with the words to write, and a policy
// that is empty or would not go out as one header fails at start.
func TestBadCSPValues(t *testing.T) {
	for _, tc := range []struct{ env, want string }{
		{"SERVER_CSP=true", "write on"},
		{"SERVER_CSP=false", "write off"},
		{"SERVER_CSP=yes", "write on"},
		{"SERVER_CSP=On", "write on"},
		{"SERVER_CSP=report", "report-only"},
		{"SERVER_CSP=strict", "base, on, report-only or off"},
		{"SERVER_CSP_POLICY=", "server.csp to off"},
		{"SERVER_CSP_POLICY= ; ", "server.csp to off"},
		{"SERVER_CSP_POLICY=script-src 'self', object-src 'none'", "comma"},
		{"SERVER_CSP_POLICY=script-src 'self'; obj#ect-src 'none'", `"obj#ect-src"`},
		{"SERVER_CSP_POLICY=script-src 'self' https://ünicode.example", "ASCII"},
		{"SERVER_CSP_POLICY=script-src 'self'\x01", "ASCII"},
	} {
		name, _, _ := strings.Cut(tc.env, "=")
		_, err := load(t, nil, []string{tc.env}, "", "")
		if err == nil || !strings.Contains(err.Error(), "env "+name) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", tc.env, err)
		}
	}
}

// dev.ssr is runner or bundle, runner by default, and a setting of the project file only: tifa dev
// reads it, the program never does.
func TestDevSSRIsASettingOfTheProjectFile(t *testing.T) {
	if got := Default().Dev.SSR; got != "runner" {
		t.Fatalf("default dev.ssr: %q, want runner", got)
	}
	c, settings, err := Project([]byte("dev:\n  ssr: bundle\n"))
	if err != nil || c.Dev.SSR != "bundle" {
		t.Fatalf("got %+v, %v", c.Dev, err)
	}
	if len(settings) != 0 {
		t.Errorf("the program does not read it, but runtime settings are %v", settings)
	}
	for yaml, want := range map[string]string{
		"dev:\n  ssr: vite\n":   "use runner or bundle",
		"dev:\n  ssr: \"\"\n":   "use runner or bundle",
		"dev:\n  ssr: true\n":   "dev.ssr",
		"dev:\n  ssr: Runner\n": "use runner or bundle",
	} {
		if _, _, err := Project([]byte(yaml)); err == nil || !strings.Contains(err.Error(), "dev.ssr") || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", yaml, err, want)
		}
	}
	// A deployment file or the environment does not set it.
	if _, err := load(t, []string{"--config", writeFile(t, "prod.yaml", "dev:\n  ssr: vite\n")}, []string{"DEV_SSR=vite"}, "", ""); err != nil {
		t.Errorf("in a deployment file: %v", err)
	}
}

// i18n.default, i18n.prefix and site.url are settings of the project file only, like build.*.
func TestI18nAndSiteAreProjectFileSettings(t *testing.T) {
	d := Default()
	if d.I18n.Default != "" || d.I18n.Prefix != "off" || d.Site.URL != "" {
		t.Fatalf("defaults: %+v %+v", d.I18n, d.Site)
	}
	c, settings, err := Project([]byte("i18n:\n  default: zh-CN\n  prefix: always\nsite:\n  url: https://shop.example.com/\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.I18n.Default != "zh-CN" || c.I18n.Prefix != "always" || c.Site.URL != "https://shop.example.com" {
		t.Errorf("got %+v %+v", c.I18n, c.Site)
	}
	if len(settings) != 0 {
		t.Errorf("the program does not read them, but runtime settings are %v", settings)
	}
	// A deployment file or the environment does not set them.
	if _, err := load(t, []string{"--config", writeFile(t, "prod.yaml", "i18n:\n  default: en-US\n")}, []string{"I18N_DEFAULT=en-US"}, "", ""); err != nil {
		t.Errorf("in a deployment file: %v", err)
	}
	for yaml, want := range map[string]string{
		"i18n:\n  default: en_us\n":           "i18n.default",
		"i18n:\n  default: en-us\n":           "i18n.default",
		"i18n:\n  prefix: sometimes\n":        "i18n.prefix",
		"i18n:\n  prefix: true\n":             "i18n.prefix",
		"site:\n  url: shop.example.com\n":    "site.url",
		"site:\n  url: https://a.com/store\n": "site.url",
		"site:\n  url: ftp://a.com\n":         "site.url",
	} {
		if _, _, err := Project([]byte(yaml)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v", yaml, err)
		}
	}
	if _, _, err := Project([]byte("i18n:\n  prefix: off\n")); err != nil {
		t.Errorf("off: %v", err)
	}
	// The host is a plain DNS name, an IP address or localhost, with or without a port: tifa deploy
	// writes it into the configuration of nginx and asks Let's Encrypt for it, so it holds no
	// character that means something there.
	for _, url := range []string{"https://shop.example.com", "https://Shop.Example.COM", "https://my-shop.example.com:8443", "http://localhost:3000",
		"http://203.0.113.7", "http://[2001:db8::1]:8080", "https://xn--80ak6aa92e.com", "https://a.b-c.example.com.", "http://shop", "https://1.example.com"} {
		if _, _, err := Project([]byte("site:\n  url: " + url + "\n")); err != nil {
			t.Errorf("%s: %v", url, err)
		}
	}
	for _, url := range []string{"https://a;b.com", "https://*.example.com", "https://a_b.example.com", "https://-a.example.com", "https://a-.example.com",
		"https://a..example.com", "https://.example.com", "https://a{b}.com", "https://a$b.com", "https://a%20b.com", "https://a'b.com", "https://a,b.com"} {
		if _, _, err := Project([]byte("site:\n  url: \"" + url + "\"\n")); err == nil || !strings.Contains(err.Error(), "site.url") {
			t.Errorf("%s: got %v", url, err)
		}
	}
	// Empty is not set, as the example file of tifa new shows them.
	if c, _, err := Project([]byte("i18n:\n  default: \"\"\nsite:\n  url: \"\"\n")); err != nil || c.I18n.Default != "" || c.Site.URL != "" {
		t.Errorf("empty: %+v %+v, %v", c.I18n, c.Site, err)
	}
}

// deploy.front, deploy.connect and the block deploy.auto are read by tifa deploy from the project
// file only.
func TestDeployIsAProjectFileSetting(t *testing.T) {
	off := Deploy{Front: "", Connect: "direct", StartTimeout: 30 * time.Second, Auto: Auto{Needs: "ci.yml"}}
	if d := Default().Deploy; !reflect.DeepEqual(d, off) {
		t.Fatalf("defaults: %+v", d)
	}
	c, settings, err := Project([]byte("deploy:\n  front: Cloudflare\n  auto: {}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Deploy.Front != "cloudflare" || c.Deploy.Auto != (Auto{On: true, Needs: "ci.yml"}) {
		t.Errorf("got %+v", c.Deploy)
	}
	if len(settings) != 0 {
		t.Errorf("the program does not read them, but runtime settings are %v", settings)
	}
	if _, err := load(t, nil, []string{"TIFA_DEPLOY_HOST=other"}, "", ""); err != nil {
		t.Errorf("the program reads TIFA_DEPLOY_HOST: %v", err)
	}
	if c, _, err := Project([]byte("deploy:\n  front: NGINX\n")); err != nil || c.Deploy.Front != "nginx" {
		t.Errorf("nginx: %+v, %v", c.Deploy, err)
	}
	if c, _, err := Project([]byte("deploy:\n  front: External\n")); err != nil || c.Deploy.Front != "external" {
		t.Errorf("external: %+v, %v", c.Deploy, err)
	}
	// loadbalancer was the name of external before a release: no alias.
	for _, bad := range []string{"akamai", "loadbalancer"} {
		if _, _, err := Project([]byte("deploy:\n  front: " + bad + "\n")); err == nil || !strings.Contains(err.Error(), "none, cloudflare, nginx or external") {
			t.Errorf("front %s: got %v", bad, err)
		}
	}
	// Empty is not set, as the example file of tifa new shows them.
	if c, _, err := Project([]byte("deploy:\n  front: \"\"\n  connect: \"\"\n")); err != nil || !reflect.DeepEqual(c.Deploy, off) {
		t.Errorf("empty: %+v, %v", c.Deploy, err)
	}
}

// deploy.connect is how this machine reaches the server: direct or cloudflare. A Tailscale name
// is direct for this machine, so tailscale is no value of it.
func TestDeployConnect(t *testing.T) {
	for in, want := range map[string]string{"Cloudflare": "cloudflare", "direct": "direct", "": "direct"} {
		c, _, err := Project([]byte("deploy:\n  connect: \"" + in + "\"\n"))
		if err != nil || c.Deploy.Connect != want {
			t.Errorf("connect %q: %q, %v", in, c.Deploy.Connect, err)
		}
	}
	for _, bad := range []string{"proxy", "tailscale"} {
		if _, _, err := Project([]byte("deploy:\n  connect: " + bad + "\n")); err == nil || !strings.Contains(err.Error(), "deploy.connect") || !strings.Contains(err.Error(), "use direct or cloudflare") {
			t.Errorf("%s: got %v", bad, err)
		}
	}
}

// deploy.auto.connect is how the GitHub Actions runner reaches the server: direct, cloudflare or
// tailscale. Left out, it is the value of deploy.connect.
func TestDeployAutoConnect(t *testing.T) {
	for name, tc := range map[string]struct{ yaml, connect, ci string }{
		"defaults":          {"deploy:\n  auto: {}\n", "direct", "direct"},
		"from connect":      {"deploy:\n  connect: cloudflare\n  auto: {}\n", "cloudflare", "cloudflare"},
		"tailscale":         {"deploy:\n  auto:\n    connect: Tailscale\n", "direct", "tailscale"},
		"its own":           {"deploy:\n  connect: cloudflare\n  auto:\n    connect: direct\n", "cloudflare", "direct"},
		"dotted":            {"deploy.auto.connect: cloudflare\n", "direct", "cloudflare"},
		"empty is inherit":  {"deploy:\n  connect: cloudflare\n  auto:\n    connect: \"\"\n", "cloudflare", "cloudflare"},
		"no block, no auto": {"deploy:\n  connect: cloudflare\n", "cloudflare", "cloudflare"},
	} {
		c, _, err := Project([]byte(tc.yaml))
		if err != nil || c.Deploy.Connect != tc.connect || c.Deploy.CIConnect() != tc.ci {
			t.Errorf("%s: connect %q, CI %q, %v", name, c.Deploy.Connect, c.Deploy.CIConnect(), err)
		}
	}
	if _, _, err := Project([]byte("deploy:\n  auto:\n    connect: proxy\n")); err == nil || !strings.Contains(err.Error(), "deploy.auto.connect") || !strings.Contains(err.Error(), "use direct, cloudflare or tailscale") {
		t.Errorf("got %v", err)
	}
}

// deploy.port is gone: front external takes its port from server.addr.
func TestDeployPortIsGone(t *testing.T) {
	if _, _, err := Project([]byte("deploy:\n  front: external\n  port: 8080\n")); err == nil || !strings.Contains(err.Error(), "deploy.port") {
		t.Errorf("got %v", err)
	}
}

// deploy.front has no default: left out it stays empty, and tifa deploy says to write one. Only
// tifa deploy needs it, so a project without it still loads.
func TestDeployFrontHasNoDefault(t *testing.T) {
	if c, _, err := Project([]byte("site:\n  url: https://example.com\n")); err != nil || c.Deploy.Front != "" {
		t.Errorf("left out: %+v, %v", c.Deploy, err)
	}
}

// deploy.start_timeout is how long a new release may take to pass its check: a whole number of
// seconds from one second to ten minutes, 30s when not set.
func TestDeployStartTimeout(t *testing.T) {
	for in, want := range map[string]time.Duration{"1s": time.Second, "45s": 45 * time.Second, "2m": 2 * time.Minute, "10m": 10 * time.Minute} {
		c, _, err := Project([]byte("deploy:\n  start_timeout: " + in + "\n"))
		if err != nil || c.Deploy.StartTimeout != want {
			t.Errorf("start_timeout %q: %v, %v", in, c.Deploy.StartTimeout, err)
		}
	}
	if c, _, err := Project([]byte("deploy:\n  front: none\n")); err != nil || c.Deploy.StartTimeout != 30*time.Second {
		t.Errorf("default: %v, %v", c.Deploy.StartTimeout, err)
	}
	for _, bad := range []string{"0s", "-5s", "500ms", "1500ms", "11m", "1h", "soon", "30"} {
		_, _, err := Project([]byte("deploy:\n  start_timeout: " + bad + "\n"))
		if err == nil || !strings.Contains(err.Error(), "deploy.start_timeout") {
			t.Errorf("start_timeout %q: got %v", bad, err)
		}
	}
}

// deploy.release_command is a command of the app with its arguments, split at spaces, as tifa deploy
// run takes it. It is no shell line: quotes are refused, since they would reach the program as
// part of a word, and so are a first word that is a flag or serve, which start the server instead
// of a command that ends.
func TestDeployReleaseCommand(t *testing.T) {
	for in, want := range map[string][]string{
		"migrate":                       {"migrate"},
		"  migrate   --to 3 ":           {"migrate", "--to", "3"},
		"db migrate $HOME `id` a;b > x": {"db", "migrate", "$HOME", "`id`", "a;b", ">", "x"},
		`""`:                            nil,
	} {
		c, settings, err := Project([]byte("deploy:\n  release_command: " + in + "\n"))
		if err != nil || !reflect.DeepEqual(c.Deploy.ReleaseCommand, want) {
			t.Errorf("release_command %s: %q, %v, want %q", in, c.Deploy.ReleaseCommand, err, want)
		}
		if len(settings) != 0 {
			t.Errorf("release_command %s reaches the program: %v", in, settings)
		}
	}
	if c, _, err := Project([]byte("deploy:\n  front: none\n")); err != nil || c.Deploy.ReleaseCommand != nil {
		t.Errorf("default: %q, %v", c.Deploy.ReleaseCommand, err)
	}
	for bad, why := range map[string]string{
		`"migrate --to 'a b'"`: "quotes",
		`'migrate "a b"'`:      "quotes",
		"--db-path x migrate":  "first word",
		"serve":                "serve",
		"3":                    "string",
		"[migrate]":            "single value",
	} {
		_, _, err := Project([]byte("deploy:\n  release_command: " + bad + "\n"))
		if err == nil || !strings.Contains(err.Error(), "deploy.release_command") || !strings.Contains(err.Error(), why) {
			t.Errorf("release_command %s: got %v, want an error that says %q", bad, err, why)
		}
	}
}

// The block deploy.auto turns deploys from GitHub Actions on, and its keys are branch and needs.
func TestDeployAuto(t *testing.T) {
	for name, tc := range map[string]struct {
		yaml string
		want Auto
	}{
		"empty block":  {"deploy:\n  auto: {}\n", Auto{On: true, Needs: "ci.yml"}},
		"dotted key":   {"deploy.auto.branch: release\n", Auto{On: true, Branch: "release", Needs: "ci.yml"}},
		"dotted needs": {"deploy:\n  auto.needs: none\n", Auto{On: true, Needs: "none"}},
		"flow block":   {"deploy: {auto: {branch: release}}\n", Auto{On: true, Branch: "release", Needs: "ci.yml"}},
		"block lines":  {"deploy:\n  auto:\n    branch: release\n    needs: checks.yaml\n", Auto{On: true, Branch: "release", Needs: "checks.yaml"}},
		"needs none":   {"deploy:\n  auto:\n    needs: none\n", Auto{On: true, Needs: "none"}},
		"empty values": {"deploy:\n  auto:\n    branch: \"\"\n    needs: \"\"\n", Auto{On: true, Needs: "ci.yml"}},
		"no block":     {"deploy:\n  front: none\n", Auto{Needs: "ci.yml"}},
	} {
		c, _, err := Project([]byte(tc.yaml))
		if err != nil || c.Deploy.Auto != tc.want {
			t.Errorf("%s: %+v, %v", name, c.Deploy.Auto, err)
		}
	}
	for name, tc := range map[string]struct{ yaml, want string }{
		"null":            {"deploy:\n  auto:\n", "tifa.yaml line 2: deploy.auto: write auto: {} to turn it on with the defaults, or give it the keys branch, needs and connect"},
		"null with keys":  {"deploy:\n  auto: ~\n", "write auto: {}"},
		"a word":          {"deploy:\n  auto: github\n", "deploy.auto is a block"},
		"a list":          {"deploy:\n  auto: [main]\n", "deploy.auto is a block"},
		"unknown key":     {"deploy:\n  auto:\n    branch: main\n    from: github\n", "tifa.yaml line 4: deploy.auto.from is not a key of deploy.auto: use branch, needs or connect"},
		"unknown dotted":  {"deploy.auto.from: github\n", "deploy.auto.from is not a key of deploy.auto"},
		"unknown nested":  {"deploy:\n  auto:\n    x:\n      y: 1\n", "deploy.auto.x is not a key"},
		"branch list":     {"deploy:\n  auto:\n    branch: [main, dev]\n", "deploy.auto.branch"},
		"branch glob":     {"deploy:\n  auto:\n    branch: release/*\n", "deploy.auto.branch"},
		"branch ref":      {"deploy:\n  auto:\n    branch: refs/heads/main\n", "write the branch name"},
		"branch space":    {"deploy:\n  auto:\n    branch: my branch\n", "deploy.auto.branch"},
		"needs path":      {"deploy:\n  auto:\n    needs: .github/workflows/ci.yml\n", "deploy.auto.needs"},
		"needs extension": {"deploy:\n  auto:\n    needs: ci\n", "deploy.auto.needs"},
		"needs hidden":    {"deploy:\n  auto:\n    needs: ..yml\n", "deploy.auto.needs"},
		"needs list":      {"deploy:\n  auto:\n    needs: [ci.yml]\n", "deploy.auto.needs"},
	} {
		_, _, err := Project([]byte(tc.yaml))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", name, err, tc.want)
		}
	}
}

// cache.s_maxage is the time of a page that writes const Cache = true: 1m by default, and
// at least a second.
func TestCacheControlSMaxage(t *testing.T) {
	if got := Default().Cache.SMaxage; got != time.Minute {
		t.Fatalf("default %v", got)
	}
	for name, tc := range map[string]struct {
		args, environ []string
		file          string
		want          time.Duration
	}{
		"flag": {args: []string{"--cache-s-maxage", "5m"}, want: 5 * time.Minute},
		"env":  {environ: []string{"CACHE_S_MAXAGE=90s"}, want: 90 * time.Second},
		"file": {file: "cache:\n  s_maxage: 10m\n", want: 10 * time.Minute},
	} {
		file := ""
		if tc.file != "" {
			file = "tifa.yaml"
		}
		c, err := load(t, tc.args, tc.environ, file, tc.file)
		if err != nil || c.Cache.SMaxage != tc.want {
			t.Errorf("%s: %v, %v", name, c.Cache.SMaxage, err)
		}
	}
	for _, bad := range []string{"0s", "500ms", "soon"} {
		_, err := load(t, []string{"--cache-s-maxage", bad}, nil, "", "")
		if err == nil || !strings.Contains(err.Error(), "cache.s_maxage") || !strings.Contains(err.Error(), "at least one second") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// The keys of an app stay its own: a flag, the environment and the file of -c may carry them, also
// in a section of Tifa. tifa.yaml may not.
func TestKeysOfAnAppAreLeftAlone(t *testing.T) {
	if _, err := load(t, []string{"--cache-ttl=5"}, []string{"CACHE_TTL=5"}, "", ""); err != nil {
		t.Errorf("a key of the app: %v", err)
	}
}

// tifa.yaml holds only the settings of Tifa. A key that is none of them fails at its line, whatever
// section it is in, with the nearest name when one is close and where the options of an app go.
func TestUnknownKeyInTifaYamlFails(t *testing.T) {
	for name, tc := range map[string]struct {
		yaml  string
		want  []string
		avoid []string
	}{
		"old key":          {"deploy:\n  front: none\n  ssh: cloudflare\n", []string{"tifa.yaml line 3: deploy.ssh is not a setting of tifa.yaml", "the settings of deploy are front, connect, release_command, start_timeout, auto"}, []string{"did you mean"}},
		"typo":             {"deploy:\n  conect: direct\n", []string{"tifa.yaml line 2: deploy.conect is not a setting of tifa.yaml: did you mean deploy.connect?"}, nil},
		"dotted":           {"server.adr: :8080\n", []string{"tifa.yaml line 1: server.adr is not a setting of tifa.yaml: did you mean server.addr?"}, nil},
		"unknown section":  {"servr:\n  addr: :8080\n", []string{"tifa.yaml line 1: servr is not a setting of tifa.yaml: did you mean server?"}, []string{"servr.addr"}},
		"app option":       {"db:\n  url: x.db\n", []string{"tifa.yaml line 1: db is not a setting of tifa.yaml"}, []string{"db.url is not"}},
		"in a section":     {"session:\n  shards: 4\n", []string{"tifa.yaml line 2: session.shards is not a setting of tifa.yaml"}, nil},
		"where options go": {"x: 1\n", []string{".env, the environment, a flag or the file of -c"}, nil},
	} {
		_, _, err := Project([]byte(tc.yaml))
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		for _, w := range tc.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %q lacks %q", name, err, w)
			}
		}
		for _, w := range tc.avoid {
			if strings.Contains(err.Error(), w) {
				t.Errorf("%s: %q has %q", name, err, w)
			}
		}
	}
	// Every key Tifa knows, and the block deploy.auto, stay fine.
	if _, _, err := Project([]byte("server:\n  addr: :8080\nssr:\n  vms: 2\ndeploy:\n  front: none\n  auto:\n    branch: main\n")); err != nil {
		t.Errorf("known keys: %v", err)
	}
}

// build.public_dotfiles names paths of public/ whose last name starts with a dot. It is a setting
// of the project file only, and a path that cannot be one is refused with the key and the item.
func TestPublicDotfilesAreRelativePathsEndingInADotName(t *testing.T) {
	c, err := load(t, nil, nil, "tifa.yaml", "build:\n  public_dotfiles: \" .nojekyll, docs/.assets/ ,./.foo,.nojekyll\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{".nojekyll", "docs/.assets", ".foo"}; !reflect.DeepEqual(c.Build.PublicDotfiles, want) {
		t.Fatalf("%q, want %q", c.Build.PublicDotfiles, want)
	}
	if c, err := load(t, nil, nil, "tifa.yaml", ""); err != nil || len(c.Build.PublicDotfiles) != 0 {
		t.Errorf("default: %q, %v", c.Build.PublicDotfiles, err)
	}
	for _, tc := range []struct{ value, want string }{
		{"README.md", "starts with a dot"},
		{".config/site.json", "starts with a dot"},
		{"/.foo", "relative to public/"},
		{"C:/.foo", "relative to public/"},
		{"docs\\.assets", "separate folders with /"},
		{"../.foo", `no ".."`},
		{"a/../.foo", `no ".."`},
		{".foo,,.bar", "empty"},
		{".", "starts with a dot"},
	} {
		_, err := load(t, nil, nil, "tifa.yaml", "build:\n  public_dotfiles: '"+tc.value+"'\n")
		if err == nil || !strings.Contains(err.Error(), "build.public_dotfiles") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: %v, want %q", tc.value, err, tc.want)
		}
	}
}

// tifa deploy setup writes SSR_MEMO_DISK into the .env of a deployed app. When tifa.yaml later sets
// a memo too small for it, the error says where the disk tier was set and how to unset it there.
func TestTheMemoDiskErrorNamesTheDotenv(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("SSR_MEMO_DISK=/var/cache/app/memo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, s, err := Project([]byte("ssr:\n  memo_size: 0\n"))
	if err != nil {
		t.Fatal(err)
	}
	src := Read(nil, nil, dir)
	if err := src.Err(); err != nil {
		t.Fatal(err)
	}
	_, _, err = Load(src, s)
	if err == nil || !strings.Contains(err.Error(), "ssr.memo_disk (.env SSR_MEMO_DISK) needs ssr.memo_size above 2MiB") ||
		!strings.Contains(err.Error(), "tifa deploy env unset SSR_MEMO_DISK") {
		t.Errorf("err = %v, want the .env named and the command that unsets it", err)
	}
}

// The disk tier takes its write buffers out of ssr.memo_size: with no more than that, nothing
// would ever stay in memory, so nothing would reach the disk either.
func TestTheMemoDiskNeedsAMemoAboveItsBuffers(t *testing.T) {
	for _, size := range []string{"0", "1MiB", "2MiB"} {
		_, err := load(t, nil, []string{"SSR_MEMO_DISK=/var/cache/app/memo", "SSR_MEMO_SIZE=" + size}, "", "")
		if err == nil || !strings.Contains(err.Error(), "ssr.memo_disk (env SSR_MEMO_DISK) needs ssr.memo_size above 2MiB") {
			t.Errorf("memo_size %s: err = %v, want one that says where memo_disk was set and that it needs a larger memo_size", size, err)
		}
	}
	if _, err := load(t, nil, []string{"SSR_MEMO_DISK=/var/cache/app/memo", "SSR_MEMO_SIZE=3MiB"}, "", ""); err != nil {
		t.Errorf("memo_size 3MiB: %v", err)
	}
	if _, err := load(t, nil, []string{"SSR_MEMO_SIZE=1MiB"}, "", ""); err != nil {
		t.Errorf("memo_size 1MiB with no disk: %v", err)
	}
}
