// Package config holds the settings of tifa and of the app, and reads them from their sources.
// Runtime precedence from high to low: flags, environment variables, the .env file of the
// working directory, the file named by -c, the project tifa.yaml (written into the generated
// main by tifa build), the defaults. Only the keys of tifa and of the app are read: other
// flags, variables and keys are left alone. Every invalid value fails with its source and key.
//
// A key is lower case words of letters, digits and underscores, at least two of them joined
// with dots, such as server.body_limit. Its flag replaces dots and underscores with hyphens
// (--server-body-limit) and its environment variable is the key in upper case with dots made
// underscores (SERVER_BODY_LIMIT).
package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

type Config struct {
	Build  Build
	Dev    Dev
	I18n   I18n
	Site   Site
	Server Server
	SSR    SSR
	// Cache holds the Cache-Control a page with Cache sends.
	Cache   Cache
	Session Session
	// Deploy is where tifa deploy puts the app.
	Deploy Deploy
	// Go is what serve sets in the Go runtime, which Load works out. It is no setting of tifa.
	Go Go
}

// I18n is read by the tifa CLI only, from the project tifa.yaml. Default names the default language,
// empty when the app has no more than one. Prefix is "off" or "always", see docs/reference/settings.md.
type I18n struct {
	Default string
	Prefix  string
}

// Site is read by the tifa CLI only, from the project tifa.yaml. URL is the scheme and host the
// site is served at, without a trailing slash, empty when not set.
type Site struct {
	URL string
}

// Deploy is read by the tifa CLI only, from the project tifa.yaml, for tifa deploy. The server
// is not here: tifa.yaml is committed, so tifa deploy takes it from --host, TIFA_DEPLOY_HOST or .env.
type Deploy struct {
	// Front is what sits between visitors and the app: cloudflare, none, external or nginx. It
	// has no default, empty when not written, and tifa deploy says to write it. With cloudflare the domain is the host of site.url. With nginx, an nginx that
	// tifa deploy setup installs routes by the host of site.url. With external, something of the
	// user in front, such as a load balancer, a Cloudflare of their own or a proxy, sends plain
	// HTTP to the port of the app on each server.
	Front string
	// Connect is how ssh reaches the server from the machine of the developer: direct, as
	// TIFA_DEPLOY_HOST names it (a Tailscale name included), or cloudflare, through the Cloudflare
	// Tunnel with a service token of that machine.
	Connect string
	// ReleaseCommand is a command of the app and its arguments, such as migrate, that tifa deploy
	// runs on the server with the program of the new release before it starts it, as tifa deploy
	// run does. Empty runs nothing.
	ReleaseCommand []string
	// StartTimeout is how long a new release may take to pass its health check, which the server
	// asks for once a second. The check of the release a failed deploy goes back to has the same
	// time. From MinStartTimeout to MaxStartTimeout, whole seconds.
	StartTimeout time.Duration
	// Auto says when the GitHub Actions of the repository deploy the app. The block is not there: no
	// deploys from GitHub Actions.
	Auto Auto
}

// Auto is the block deploy.auto of tifa.yaml.
type Auto struct {
	// On says the block is there.
	On bool
	// Branch is the branch that deploys. Empty is the default branch of the repository on GitHub.
	Branch string
	// Needs is the workflow file in .github/workflows that must pass first, or none to wait for
	// nothing. Without the key it is ci.yml.
	Needs string
	// Connect is how the runner of GitHub Actions reaches the server: direct, cloudflare or
	// tailscale. Empty when not written: Deploy.CIConnect then gives Deploy.Connect.
	Connect string
}

// CIConnect is how the runner of GitHub Actions reaches the server: deploy.auto.connect, and
// deploy.connect when that is not written.
func (d Deploy) CIConnect() string {
	if d.Auto.Connect != "" {
		return d.Auto.Connect
	}
	return d.Connect
}

// Build is read by the tifa CLI only. It may appear in the project tifa.yaml and nowhere else.
type Build struct {
	Public string
	// PublicDotfiles are paths of Public, relative to it and written with /, whose last name starts
	// with a dot and that tifa build copies although it leaves such names out otherwise.
	PublicDotfiles []string
	// DebugInfo keeps the DWARF debug info and the full source paths in the program tifa build
	// makes, for debuggers such as Delve. Without it the program is built with -trimpath and
	// -ldflags=-w.
	DebugInfo bool
	// I18nextCache makes the tifa Vite plugin add a cache of translations to i18next in the SSR
	// bundle, see docs/reference/i18next.md. It is on by default.
	I18nextCache bool
}

// Dev is read by tifa dev only, from the project tifa.yaml.
type Dev struct {
	// SSR is how tifa dev renders pages on the server: "runner" (the default) imports the server
	// modules from Vite's dev server through its module runner, "bundle" builds an SSR bundle on every
	// change, as tifa build does.
	SSR string
}

type Server struct {
	Addr      string
	BodyLimit int64
	// ReadTimeout limits the time to read a whole request, body included, and WriteTimeout the
	// time from the end of its header to the end of the answer. A handler that needs longer, an
	// upload or a stream, lifts them for itself with http.ResponseController.
	ReadTimeout     time.Duration
	WriteTimeout    time.Duration
	ShutdownTimeout time.Duration
	// Compress sends text answers with gzip or zstd to clients that accept them, and the
	// browser bundle as the files tifa build compressed.
	Compress bool
	// RequestLog writes one INFO line for each request of a route, through slog.
	RequestLog bool

	// HTTPS is on when TLSDomains or TLSCert is set, see HTTPS and CheckHTTPS. TLSDomains get
	// certificates from the ACME server at TLSCA (Let's Encrypt), kept in the folder TLSCache.
	// TLSCert and TLSKey are PEM files of the app's own certificate. With HTTPS on, Load makes Addr
	// :443 and TLSCache certs unless a source sets them, and the program sends HSTS.
	TLSDomains []string
	TLSEmail   string
	TLSCache   string
	TLSCA      string
	TLSCert    string
	TLSKey     string
	// HTTPAddr is the plain HTTP address that answers the http-01 challenges of the ACME server
	// and redirects everything else to HTTPS, "off" for none. It is only used with HTTPS on.
	HTTPAddr string
	// CSP is base, on, report-only or off. base (the default) sends BaseCSPPolicy as the
	// Content-Security-Policy of every answer. With on, every answer carries CSPPolicy instead, and
	// the documents tifa writes carry it with the hashes of their inline scripts and styles.
	// report-only keeps the base policy and sends CSPPolicy as Content-Security-Policy-Report-Only
	// too. off sends no Content-Security-Policy.
	CSP       string
	CSPPolicy string

	// Writes (every method but GET, HEAD and OPTIONS) that a browser sends from another site are
	// refused with 403, see server.crossSite. TrustedOrigins are the origins that may send
	// them anyway, in the form a browser writes them in the Origin header, such as
	// https://admin.example.com. CrossSitePaths are http.ServeMux patterns, such as
	// POST /auth/apple/callback, whose requests are not checked at all.
	TrustedOrigins []string
	CrossSitePaths []string

	// DebugSocket is the path of a Unix socket, mode 0600, that answers GET /stats with the JSON
	// of tifa.Stats, for the stats command of the program and tifa deploy. Empty opens none.
	DebugSocket string
}

// HTTPS reports whether Addr serves HTTPS.
func (s Server) HTTPS() bool { return len(s.TLSDomains) > 0 || s.TLSCert != "" || s.TLSKey != "" }

// CheckHTTPS reports settings of HTTPS that do not go together. Load does not call it, since
// a project file may leave out what the deployment adds: serve calls it on the merged settings.
func (s Server) CheckHTTPS() error {
	switch {
	case len(s.TLSDomains) > 0 && (s.TLSCert != "" || s.TLSKey != ""):
		return errors.New("config: server.tls_domains and server.tls_cert both turn on HTTPS, one with certificates from Let's Encrypt, the other with your own files: set only one")
	case s.TLSCert != "" && s.TLSKey == "":
		return errors.New("config: server.tls_cert needs server.tls_key, the file of its private key")
	case s.TLSKey != "" && s.TLSCert == "":
		return errors.New("config: server.tls_key needs server.tls_cert, the file of its certificate")
	case len(s.TLSDomains) == 0 && s.TLSEmail != "":
		return errors.New("config: server.tls_email is only used with server.tls_domains")
	case len(s.TLSDomains) == 0 && s.TLSCache != "":
		return errors.New("config: server.tls_cache is only used with server.tls_domains")
	}
	return nil
}

// CheckHTTPSAddr reports HTTPS on the default Addr, which only this machine reaches. It is apart
// from CheckHTTPS because it is about the address the program listens on: serve does not call it
// when systemd passes the socket of server.addr, which is listened on in its place.
func (s Server) CheckHTTPSAddr() error {
	if s.HTTPS() && s.Addr == DefaultAddr {
		return fmt.Errorf("config: HTTPS is on, but server.addr is %s, the default, which only this machine reaches: set it to the address browsers connect to, usually addr: :443", DefaultAddr)
	}
	return nil
}

// LetsEncrypt is the ACME directory of Let's Encrypt, the default server.tls_ca.
const LetsEncrypt = "https://acme-v02.api.letsencrypt.org/directory"

// BaseCSPPolicy is the Content-Security-Policy of every answer with server.csp base, the default.
// It limits nothing a page loads or runs: no plug-in content, no <base> that points elsewhere, and
// no other site showing the pages in a frame (clickjacking).
const BaseCSPPolicy = "object-src 'none'; base-uri 'self'; frame-ancestors 'self'"

// DefaultCSPPolicy is the policy of server.csp unless server.csp_policy says another. It limits
// scripts to the files of the site and the inline scripts tifa writes, whose hashes each page adds,
// and lets no other site show the pages in a frame. Styles are left alone: React writes style
// attributes, and emotion and MUI add style elements while the page runs.
const DefaultCSPPolicy = "script-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'self'"

type SSR struct {
	VMs      int
	VMMemory int64
	// VMStackDepth is how deep JavaScript calls may nest in each VM, from 1
	// to MaxVMStackDepth.
	VMStackDepth int
	Timeout      time.Duration
	QueueLimit   int
	WaitTimeout  time.Duration
	// MemoSize is the bytes the render memo may hold, 0 turns it off.
	MemoSize int64
	// MemoDisk is the folder of the disk tier of the render memo, "" for none, and MemoDiskSize
	// the bytes it may hold.
	MemoDisk     string
	MemoDiskSize int64
}

// Cache holds the settings of the Cache-Control that pages with Cache send. SMaxage is the
// s-maxage of a page that writes const Cache = true.
type Cache struct {
	SMaxage time.Duration
}

// Session holds the settings of tifa.SetSession. Cookie is the name of the session cookie, MaxAge
// how long a session lasts from the moment SetSession makes it, and MemoryLimit the bytes the
// default in-memory store may hold.
type Session struct {
	Cookie      string
	MaxAge      time.Duration
	MemoryLimit int64
}

// DefaultSessionCookie is the cookie name of a production server. tifa dev uses the name without the __Host- prefix.
const DefaultSessionCookie = "__Host-tifa_session"

// MaxVMStackDepth is the default and the largest ssr.vm_stack_depth: the deepest the engine lets calls
// nest, which internal/ssr checks. Code that recurses without end takes a few KB of stack
// per level before it throws, and the engine does not nest calls deeper than this.
const MaxVMStackDepth = 10000

// DefaultAddr is where a built app and tifa dev listen unless told otherwise.
const DefaultAddr = "127.0.0.1:9527"

// The defaults of ssr.vms and GOMEMLIMIT are sized from the machine (Size). See "Sizing the
// program from the machine" in docs/internals/decisions.md for the measurements behind the numbers.
const (
	// limitedShare is the share of a cgroup's memory limit the process sizes itself for: the
	// cgroup holds only the program, and the rest is room for the files the kernel counts in it.
	limitedShare = 0.75
	// machineShare is the share of the RAM of a whole machine, which the system and other
	// programs share.
	machineShare = 0.4
	// vmBudget is the memory one VM may take at its peak, measured as RSS: what the engine
	// allocates outside the Go heap, its stack, and the Go memory of a render.
	vmBudget = 40 << 20
	// goBase is the memory the Go side needs beside the render memo before it collects too often.
	goBase = 64 << 20
	// maxVMsUnknownMemory is the most VMs by default where the memory is not read (outside
	// Linux), as before the memory was read.
	maxVMsUnknownMemory = 4
	// maxDefaultVMs is the most VMs by default. The pool loads them as renders need them, but the
	// sizes above were measured on up to 4 CPUs, and a container with no CPU limit sees every CPU
	// of its host. The cap goes once a machine with more CPUs is measured. A value set is used as
	// it is.
	maxDefaultVMs = 32
)

// Size returns the default ssr.vms and GOMEMLIMIT for a machine and the bytes of the render memo:
// one VM for each CPU, as many as the memory holds, at least one and at most maxDefaultVMs. The
// process takes limitedShare of a cgroup's limit, or machineShare of the RAM of a machine. Each VM
// takes vmBudget of it, and the Go memory, which GOMEMLIMIT limits, the rest, at least goBase and
// the memo. memoryLimit is 0 when the memory is not known.
func Size(m Machine, memo int64) (vms int, memoryLimit int64) {
	cpus := max(m.CPUs, 1)
	if m.Memory <= 0 {
		return min(cpus, maxVMsUnknownMemory), 0
	}
	vms = int(min(int64(cpus), maxDefaultVMs, max((budget(m)-goBase-memo)/vmBudget, 1)))
	return vms, goMemoryLimit(m, vms)
}

// budget is the memory the process sizes itself for on m.
func budget(m Machine) int64 {
	if m.Limited {
		return int64(float64(m.Memory) * limitedShare)
	}
	return int64(float64(m.Memory) * machineShare)
}

// goMemoryLimit is GOMEMLIMIT for m with vms VMs: the budget less what the VMs take, which is
// outside the Go heap, and at least goBase.
func goMemoryLimit(m Machine, vms int) int64 {
	return max(budget(m)-int64(vms)*vmBudget, goBase)
}

// Default holds the defaults, with ssr.vms and ssr.memo_size sized for the machine the program runs
// on (Size, defaultMemoSize). Load sizes them again with the GOMAXPROCS of .env and the memo the
// sources set.
func Default() Config {
	host := hostMachine()
	return Config{
		Build:   Build{Public: "public", I18nextCache: true},
		Dev:     Dev{SSR: "runner"},
		I18n:    I18n{Prefix: "off"},
		Server:  Server{Addr: DefaultAddr, BodyLimit: 1 << 20, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, ShutdownTimeout: 10 * time.Second, Compress: true, RequestLog: true, TLSCA: LetsEncrypt, HTTPAddr: ":80", CSP: "base", CSPPolicy: DefaultCSPPolicy},
		SSR:     SSR{VMs: defaultVMs(host), VMMemory: 128 << 20, VMStackDepth: MaxVMStackDepth, Timeout: 3 * time.Second, QueueLimit: 32, WaitTimeout: 3 * time.Second, MemoSize: defaultMemoSize(host), MemoDiskSize: 1 << 30},
		Cache:   Cache{SMaxage: time.Minute},
		Session: Session{Cookie: DefaultSessionCookie, MaxAge: 30 * 24 * time.Hour, MemoryLimit: 64 << 20},
		Deploy:  Deploy{Connect: "direct", StartTimeout: DefaultStartTimeout, Auto: Auto{Needs: DefaultNeeds}},
	}
}

// hostMachine is the machine of the process as the environment gives it, before .env is read.
func hostMachine() Machine {
	memory, limited := hostMemory()
	return Machine{CPUs: startProcs, Memory: memory, Limited: limited}
}

// defaultVMs is ssr.vms of Default: Size for the machine and its default memo.
func defaultVMs(m Machine) int {
	vms, _ := Size(m, defaultMemoSize(m))
	return vms
}

// The default ssr.memo_size is memoSizeSmall on a machine with less than memoSmallBelow of memory,
// where the pages the memo keeps would take a third of what the process may use, and memoSizeLarge
// on any other, also where the memory is not known.
const (
	memoSizeSmall  = 32 << 20
	memoSizeLarge  = 64 << 20
	memoSmallBelow = 768 << 20
)

// defaultMemoSize is the default ssr.memo_size on m.
func defaultMemoSize(m Machine) int64 {
	if m.Memory > 0 && m.Memory < memoSmallBelow {
		return memoSizeSmall
	}
	return memoSizeLarge
}

type field struct {
	key   string // section.name as written in files
	help  string
	value value
}

// projectOnly reports whether the setting is read by the tifa CLI from the project tifa.yaml and
// nowhere else: the build settings, those of tifa dev, the languages of the app, the address of the
// site and where tifa deploy puts the app.
func (f field) projectOnly() bool {
	return strings.HasPrefix(f.key, "build.") || strings.HasPrefix(f.key, "dev.") || strings.HasPrefix(f.key, "i18n.") || strings.HasPrefix(f.key, "site.") || strings.HasPrefix(f.key, "deploy.")
}

func fields(c *Config) []field {
	return []field{
		{"build.public", "Directory of static files copied as is", stringValue{&c.Build.Public}},
		{"build.public_dotfiles", "Comma-separated paths of public/ whose names start with a dot, which are copied although dot files are left out otherwise", dotfilesValue{&c.Build.PublicDotfiles}},
		{"build.debug_info", "Keep the DWARF debug info and the full source paths in the program, for debuggers such as Delve", boolValue{&c.Build.DebugInfo}},
		{"build.i18next_cache", "Keep the strings i18next translates in the SSR bundle and give them again for the same call", boolValue{&c.Build.I18nextCache}},
		{"dev.ssr", "How tifa dev renders pages on the server: runner imports the server modules from Vite's dev server, bundle builds an SSR bundle on every change", devSSRValue{&c.Dev.SSR}},
		{"i18n.default", "Default language of the app, a BCP 47 tag such as zh-CN, needed when the app has several", languageValue{&c.I18n.Default}},
		{"i18n.prefix", "always puts the language in the URL of every route that has languages, the default one too", prefixValue{&c.I18n.Prefix}},
		{"site.url", "Scheme and host the site is served at, such as https://shop.example.com", siteURLValue{&c.Site.URL}},
		{"server.addr", "HTTP listen address", stringValue{&c.Server.Addr}},
		{"server.body_limit", "Request body limit", sizeValue{&c.Server.BodyLimit, 1}},
		{"server.read_timeout", "Time to read a whole request, body included", durationValue{&c.Server.ReadTimeout}},
		{"server.write_timeout", "Time from the end of a request header to the end of the answer", durationValue{&c.Server.WriteTimeout}},
		{"server.shutdown_timeout", "Time allowed for in-flight requests, and then for OnShutdown, after a stop signal", durationValue{&c.Server.ShutdownTimeout}},
		{"server.compress", "Compress text answers and send the compressed browser bundle", boolValue{&c.Server.Compress}},
		{"server.request_log", "Log one line for each request of a route, with its route, status, time and bytes. Files of the bundle and of public/, the built-in health check and robots.txt get none", boolValue{&c.Server.RequestLog}},
		{"server.tls_domains", "Serve HTTPS with Let's Encrypt certificates for these comma-separated domains", domainsValue{&c.Server.TLSDomains}},
		{"server.tls_email", "Contact address given to Let's Encrypt, optional", optionalValue{&c.Server.TLSEmail}},
		{"server.tls_cache", "Folder that keeps the certificates of tls_domains across restarts", optionalValue{&c.Server.TLSCache}},
		{"server.tls_ca", "ACME directory URL that tls_domains get their certificates from", caValue{&c.Server.TLSCA}},
		{"server.tls_cert", "Serve HTTPS with this certificate file (PEM), reloaded when it changes", optionalValue{&c.Server.TLSCert}},
		{"server.tls_key", "Private key file (PEM) of tls_cert", optionalValue{&c.Server.TLSKey}},
		{"server.http_addr", "With HTTPS, plain HTTP address that answers Let's Encrypt and redirects to HTTPS, off for none", httpAddrValue{&c.Server.HTTPAddr}},
		{"server.csp", "The Content-Security-Policy: base (object-src, base-uri and frame-ancestors only), on (server.csp_policy), report-only (base, plus server.csp_policy as a report) or off (none)", cspValue{&c.Server.CSP}},
		{"server.csp_policy", "The Content-Security-Policy of server.csp, to which pages add the hashes of their inline scripts", policyValue{&c.Server.CSPPolicy}},
		{"server.trusted_origins", "Comma-separated origins whose pages may send cross-site writes, such as https://admin.example.com", originsValue{&c.Server.TrustedOrigins}},
		{"server.cross_site_paths", "Comma-separated path patterns, such as POST /auth/callback, that accept cross-site writes", patternsValue{&c.Server.CrossSitePaths}},
		{"server.debug_socket", "Path of a Unix socket, readable by the user of the program only, that answers GET /stats with the stats of the program, for its stats command and tifa deploy. Empty opens none", optionalValue{&c.Server.DebugSocket}},
		{"ssr.vms", "Most JavaScript VMs, how many pages render at once. The program starts with up to 4 and loads more while renders wait. Defaults to one for each CPU, as many as the memory holds, at most 32", intValue{p: &c.SSR.VMs, min: 1}},
		{"ssr.vm_memory", "Memory limit of each VM", sizeValue{&c.SSR.VMMemory, 1}},
		{"ssr.vm_stack_depth", "How deep JavaScript calls may nest in each VM, at most 10000", intValue{p: &c.SSR.VMStackDepth, min: 1, max: MaxVMStackDepth,
			why: "the engine does not nest calls deeper"}},
		{"ssr.timeout", "Render time budget of each request", durationValue{&c.SSR.Timeout}},
		{"ssr.queue_limit", "Requests allowed to wait for a VM, 0 rejects when all VMs are busy", intValue{p: &c.SSR.QueueLimit, min: 0}},
		{"ssr.wait_timeout", "Maximum time waiting for a VM before answering 503", durationValue{&c.SSR.WaitTimeout}},
		{"ssr.memo_size", "Size of the render memo of rendered pages, 0 turns it off", sizeValue{&c.SSR.MemoSize, 0}},
		{"ssr.memo_disk", "Folder where the render memo keeps the pages it drops from memory, mode 0700, empty for none", optionalValue{&c.SSR.MemoDisk}},
		{"ssr.memo_disk_size", "Size of the folder of ssr.memo_disk, at least 128MiB", sizeValue{&c.SSR.MemoDiskSize, 128 << 20}},
		{"cache.s_maxage", "s-maxage of a page that writes const Cache = true, at least one second", sharedAgeValue{&c.Cache.SMaxage}},
		{"session.cookie", "Name of the session cookie", cookieNameValue{&c.Session.Cookie}},
		{"session.max_age", "How long a session lasts, from the moment it is set", ageValue{&c.Session.MaxAge}},
		{"session.memory_limit", "Bytes the default in-memory session store may hold", sizeValue{&c.Session.MemoryLimit, 1}},
		{"deploy.front", "What sits between visitors and the app, no default and needed by tifa deploy: cloudflare, none, external or nginx, on the host of site.url", frontValue{&c.Deploy.Front}},
		{"deploy.connect", "How this machine reaches the server over ssh: direct (as TIFA_DEPLOY_HOST names it) or cloudflare (through the Cloudflare Tunnel)", connectValue{&c.Deploy.Connect}},
		{"deploy.release_command", "A command of the app, such as migrate, that each deploy runs on the server with the new release before it starts it, while the old one still serves. Empty runs nothing", commandValue{&c.Deploy.ReleaseCommand}},
		{"deploy.start_timeout", "How long a new release may take to start and pass its health check, from 1s to 10m, 30s when left out", startTimeoutValue{&c.Deploy.StartTimeout}},
		{"deploy.auto.branch", "With the block deploy.auto, the branch that deploys from GitHub Actions, the default branch of the repository when left out", branchValue{&c.Deploy.Auto.Branch}},
		{"deploy.auto.needs", "With the block deploy.auto, the workflow file in .github/workflows that must pass before a deploy (ci.yml when left out), or none to wait for nothing", needsValue{&c.Deploy.Auto.Needs}},
		{"deploy.auto.connect", "With the block deploy.auto, how GitHub Actions reaches the server over ssh: direct, cloudflare (through the Cloudflare Tunnel) or tailscale, deploy.connect when left out", autoConnectValue{&c.Deploy.Auto.Connect}},
	}
}

func runtimeFields(c *Config) []field {
	return slices.DeleteFunc(fields(c), field.projectOnly)
}

// Keys lists the key of every setting of tifa as files write it, such as server.addr, build keys first.
func Keys() []string {
	var keys []string
	for _, f := range fields(&Config{}) {
		keys = append(keys, f.key)
	}
	return keys
}

// Load merges the runtime settings of tifa: settings holds the runtime keys of the project
// tifa.yaml as text, which tifa build checked and wrote into the generated main, and s the
// sources the program was started with. from gives the source of the value of each key that
// is not at its default, such as "env SSR_VMS", and of the defaults sized for the machine:
// ssr.vms, ssr.memo_size and, under their Go names, GOMEMLIMIT and GOMAXPROCS of c.Go. Every invalid value is
// reported, each with its source and key.
func Load(s *Sources, settings map[string]string) (c Config, from map[string]string, err error) {
	return loadOn(s, settings, s.machine())
}

// loadOn is Load on the machine m.
func loadOn(s *Sources, settings map[string]string, m Machine) (c Config, from map[string]string, err error) {
	c = Default()
	from = map[string]string{}
	var errs []error
	for _, f := range runtimeFields(&c) {
		label, ferrs := s.apply(f.key, f.value, settings)
		if label != "" {
			from[f.key] = label
		}
		errs = append(errs, ferrs...)
	}
	httpsDefaults(&c.Server, from)
	if from["ssr.memo_size"] == "" {
		c.SSR.MemoSize = defaultMemoSize(m)
		if m.Memory > 0 {
			from["ssr.memo_size"] = "the default for " + m.memoryText()
		}
	}
	if c.SSR.MemoDisk != "" && c.SSR.MemoSize <= MemoDiskBuffers {
		// tifa deploy setup writes SSR_MEMO_DISK into the .env of a deployed app, which may later
		// set a smaller memo in tifa.yaml: the error names where the disk tier was set.
		msg := "config: ssr.memo_disk"
		if src := from["ssr.memo_disk"]; src != "" {
			msg += " (" + src + ")"
		}
		msg += " needs ssr.memo_size above 2MiB, since the write buffers of the disk take 2MiB of it: raise ssr.memo_size or leave ssr.memo_disk empty"
		if strings.HasPrefix(from["ssr.memo_disk"], ".env ") {
			msg += ". On a server of tifa deploy, run tifa deploy env unset SSR_MEMO_DISK"
		}
		errs = append(errs, errors.New(msg))
	}
	c.Go = sized(s, &c, from, m)
	return c, from, errors.Join(errs...)
}

// MemoDiskBuffers is the bytes of ssr.memo_size that the two write buffers of ssr.memo_disk take.
const MemoDiskBuffers = 2 << 20

// Go holds the values serve gives the Go runtime, each 0 where it leaves Go's own: GOMEMLIMIT in
// bytes and GOMAXPROCS. They are not settings of tifa. Load works them out, as Go names them in the
// environment and .env, and from says where each comes from under its Go name.
type Go struct {
	MemoryLimit int64
	MaxProcs    int
}

// sized sizes ssr.vms for m unless a source set it, and returns GOMEMLIMIT and GOMAXPROCS for
// serve unless the environment or .env sets them. GOMAXPROCS stays above ssr.vms, so that short
// requests do not wait for the scheduler behind renders that use every P (see "A switch that lets
// renders yield the CPU" in docs/internals/decisions.md).
func sized(s *Sources, c *Config, from map[string]string, m Machine) Go {
	var g Go
	if from["ssr.vms"] == "" {
		c.SSR.VMs, _ = Size(m, c.SSR.MemoSize)
		from["ssr.vms"] = "the default for " + m.String()
	}
	if _, set := s.Lookup("GOMEMLIMIT"); set != "" {
		from["GOMEMLIMIT"] = set
	} else if m.Memory > 0 {
		g.MemoryLimit = goMemoryLimit(m, c.SSR.VMs)
		from["GOMEMLIMIT"] = fmt.Sprintf("the default for %s and %d VMs", gib(m.Memory)+" of memory", c.SSR.VMs)
	}
	if _, set := s.Lookup("GOMAXPROCS"); set != "" {
		from["GOMAXPROCS"] = set
	} else if c.SSR.VMs >= m.CPUs {
		g.MaxProcs = c.SSR.VMs + 1
		from["GOMAXPROCS"] = "the default, ssr.vms + 1"
	}
	return g
}

// httpsDefaults gives a program that serves HTTPS the address browsers and Let's Encrypt connect
// to, :443, unless a source set it, and a folder for the certificates of tls_domains, certs in the
// working directory, unless a source named one.
func httpsDefaults(s *Server, from map[string]string) {
	if !s.HTTPS() {
		return
	}
	if from["server.addr"] == "" {
		s.Addr, from["server.addr"] = HTTPSAddr, defaultWithHTTPS
	}
	if len(s.TLSDomains) > 0 && s.TLSCache == "" {
		s.TLSCache, from["server.tls_cache"] = DefaultTLSCache, defaultWithHTTPS
	}
}

// HTTPSAddr is server.addr with HTTPS on, unless a source sets it, and DefaultTLSCache the folder
// of the certificates of tls_domains. defaultWithHTTPS is where config says they come from.
const (
	HTTPSAddr        = ":443"
	DefaultTLSCache  = "certs"
	defaultWithHTTPS = "the default with HTTPS"
)

// Project reads the project tifa.yaml. It returns the settings it gives, build settings
// included, over the defaults, and the runtime keys it sets as text, which the generated main
// hands to Load. Keys that are not settings of tifa are left alone.
func Project(data []byte) (Config, map[string]string, error) {
	c := Default()
	entries, err := yamlEntries(data)
	if err != nil {
		return c, nil, fmt.Errorf("config: tifa.yaml: %w", err)
	}
	settings := map[string]string{}
	var errs []error
	for _, f := range fields(&c) {
		e, ok := entries[f.key]
		if !ok {
			continue
		}
		where := fmt.Sprintf("tifa.yaml line %d", e.line)
		if err := e.check(f.value.kind(), false); err != nil {
			if hint, ok := emptyHints[f.key]; ok && e.typ == "null" && e.err == nil {
				err = errors.New(hint)
			}
			errs = append(errs, fmt.Errorf("config: %s: %s: %w", where, f.key, err))
			continue
		}
		if err := f.value.Set(e.raw); err != nil {
			errs = append(errs, fmt.Errorf("config: %s: %s: %w", where, f.key, err))
			continue
		}
		if !f.projectOnly() {
			settings[f.key] = e.raw
		}
	}
	errs = append(errs, projectDeploy(entries, &c)...)
	errs = append(errs, unknownKeys(entries, fields(&c))...)
	return c, settings, errors.Join(errs...)
}

// unknownKeys reports the keys of tifa.yaml that are no setting of Tifa and no section of one. The
// file holds only the settings of Tifa, so a key of the app is one too: its value is read from
// .env, the environment, a flag or the file of -c. A key below an unknown section is not named
// again, and the keys below deploy.auto are checked by projectDeploy.
func unknownKeys(entries map[string]entry, fs []field) (errs []error) {
	known := map[string]bool{}
	for _, f := range fs {
		known[f.key] = true
		for i := range f.key {
			if f.key[i] == '.' {
				known[f.key[:i]] = true
			}
		}
	}
	var unknown []string
	for key := range entries {
		if !known[key] && !strings.HasPrefix(key, "deploy.auto.") {
			unknown = append(unknown, key)
		}
	}
	slices.SortFunc(unknown, func(a, b string) int { return entries[a].line - entries[b].line })
	for _, key := range unknown {
		if slices.ContainsFunc(unknown, func(o string) bool { return strings.HasPrefix(key, o+".") }) {
			continue
		}
		parent, name := "", key
		if i := strings.LastIndex(key, "."); i >= 0 {
			parent, name = key[:i+1], key[i+1:]
		}
		var siblings []string
		for _, f := range fs {
			if rest, ok := strings.CutPrefix(f.key, parent); ok {
				if first, _, _ := strings.Cut(rest, "."); !slices.Contains(siblings, first) {
					siblings = append(siblings, first)
				}
			}
		}
		msg := fmt.Sprintf("config: tifa.yaml line %d: %s is not a setting of tifa.yaml", entries[key].line, key)
		if near := nearName(name, siblings); near != "" {
			msg += ": did you mean " + parent + near + "?"
		}
		if parent != "" && len(siblings) > 0 {
			msg += fmt.Sprintf(" (the settings of %s are %s)", strings.TrimSuffix(parent, "."), strings.Join(siblings, ", "))
		}
		msg += ". tifa.yaml holds only the settings of Tifa: the options of the app go in .env, the environment, a flag or the file of -c"
		errs = append(errs, errors.New(msg))
	}
	return errs
}

// nearName returns the name in names that is one or two letters from name (one letter for names of
// four letters or fewer), or "" when none is close.
func nearName(name string, names []string) string {
	best, bestDist := "", 0
	for _, n := range names {
		limit := 2
		if min(len(name), len(n)) <= 4 {
			limit = 1
		}
		if d := EditDistance(name, n); d <= limit && (best == "" || d < bestDist) {
			best, bestDist = n, d
		}
	}
	return best
}

// EditDistance is the number of single-letter changes that turn a into b.
func EditDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}

// DefaultStartTimeout is deploy.start_timeout when it is not set. MaxStartTimeout is the longest
// one: visitors wait on the socket while the new release starts, so a longer start is a stall of
// the site, not a slow deploy.
const (
	DefaultStartTimeout = 30 * time.Second
	MaxStartTimeout     = 10 * time.Minute
)

// DefaultNeeds is the workflow deploy.auto waits for when it names none.
const DefaultNeeds = "ci.yml"

// emptyHints say what to write for a key of deploy.auto that is there with nothing after it,
// where the generic message would only say it got null.
var emptyHints = map[string]string{
	"deploy.auto.needs":  "write a workflow file such as ci.yml, or none",
	"deploy.auto.branch": "write a branch name, or leave branch out for the default branch",
}

// autoKeys are the keys of the block deploy.auto.
var autoKeys = []string{"branch", "needs", "connect"}

// projectDeploy checks what the field loop of Project cannot: the block deploy.auto, which is there when its key is, whatever its keys say.
func projectDeploy(entries map[string]entry, c *Config) (errs []error) {
	where := func(e entry) string { return fmt.Sprintf("config: tifa.yaml line %d: ", e.line) }
	// The keys of the block can be written in any form YAML has for a nested key: a mapping, or
	// dotted keys such as deploy.auto.branch. Any of them turns the block on, as the mapping does.
	var below []string
	for key := range entries {
		if strings.HasPrefix(key, "deploy.auto.") {
			below = append(below, key)
		}
	}
	slices.SortFunc(below, func(a, b string) int { return entries[a].line - entries[b].line })
	block, ok := entries["deploy.auto"]
	switch {
	case ok && !block.mapping && block.typ == "null" && block.err == nil:
		errs = append(errs, errors.New(where(block)+"deploy.auto: write auto: {} to turn it on with the defaults, or give it the keys branch, needs and connect, or delete the line"))
	case ok && !block.mapping:
		errs = append(errs, errors.New(where(block)+"deploy.auto is a block: write auto: {} to turn it on with the defaults, or give it the keys branch, needs and connect"))
	case ok || len(below) > 0:
		c.Deploy.Auto.On = true
		seen := map[string]bool{}
		for _, key := range below {
			name := "deploy.auto." + strings.Split(strings.TrimPrefix(key, "deploy.auto."), ".")[0]
			if !slices.Contains(autoKeys, strings.TrimPrefix(name, "deploy.auto.")) && !seen[name] {
				seen[name] = true
				errs = append(errs, errors.New(where(entries[key])+name+" is not a key of deploy.auto: use branch, needs or connect"))
			}
		}
	}
	return errs
}
