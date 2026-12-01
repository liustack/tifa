package config

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/idna"
	"golang.org/x/text/language"
)

// value parses one setting from text, whatever layer the text came from.
type value interface {
	Set(string) error
	String() string
	kind() string
}

type stringValue struct{ p *string }

func (v stringValue) Set(s string) error {
	if s == "" {
		return errors.New("must not be empty")
	}
	*v.p = s
	return nil
}
func (v stringValue) String() string { return *v.p }
func (v stringValue) kind() string   { return "string" }

// optionalValue is text that may be empty, which turns its setting off, also when a lower layer set it.
type optionalValue struct{ p *string }

func (v optionalValue) Set(s string) error { *v.p = s; return nil }
func (v optionalValue) String() string     { return *v.p }
func (v optionalValue) kind() string       { return "string" }

// domainsValue is server.tls_domains: comma-separated host names, lowercased, empty for none.
// Let's Encrypt gives certificates for names it can reach over HTTP or TLS, so wildcards (which
// need a DNS challenge), IP addresses, ports, schemes and names without a dot are refused.
type domainsValue struct{ p *[]string }

func (v domainsValue) Set(s string) error {
	if strings.TrimSpace(s) == "" {
		*v.p = nil
		return nil
	}
	var domains []string
	for _, d := range strings.Split(s, ",") {
		d = strings.ToLower(strings.TrimSpace(d))
		// A final dot names the same domain, and browsers do not send it.
		name := strings.TrimSuffix(d, ".")
		switch {
		case d == "":
			return fmt.Errorf("empty domain in %q", s)
		case strings.Contains(d, "*"):
			return fmt.Errorf("%q: wildcard certificates need a DNS challenge, which tifa does not do, list each name", d)
		case strings.Contains(d, "://") || strings.Contains(d, "/"):
			return fmt.Errorf("%q: write the host name without a scheme or path, such as example.com", d)
		case net.ParseIP(strings.Trim(name, "[]")) != nil:
			return fmt.Errorf("%q: an IP address gets no certificate this way, use a domain name", d)
		case strings.Contains(d, ":"):
			return fmt.Errorf("%q: write the host name without a port, such as example.com", d)
		}
		if !strings.Contains(name, ".") {
			return fmt.Errorf("%q: a domain needs a dot, such as example.com", d)
		}
		if slices.Contains(strings.Split(name, "."), "") {
			return fmt.Errorf("%q: a domain has no empty parts between dots", d)
		}
		// autocert compares names in this ASCII form, and drops the ones that do not convert.
		ascii, err := idna.Lookup.ToASCII(name)
		if err != nil {
			return fmt.Errorf("%q is not a valid domain name: %v", d, err)
		}
		domains = append(domains, ascii)
	}
	*v.p = domains
	return nil
}
func (v domainsValue) String() string { return strings.Join(*v.p, ",") }
func (v domainsValue) kind() string   { return "string" }

// splitList splits comma-separated text into trimmed items. Blank text is no items, and an empty
// item between commas is an error.
func splitList(s string) ([]string, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	items := strings.Split(s, ",")
	for i, item := range items {
		items[i] = strings.TrimSpace(item)
		if items[i] == "" {
			return nil, fmt.Errorf("empty item in %q", s)
		}
	}
	return items, nil
}

// originsValue is server.trusted_origins: comma-separated origins, each a scheme, a host and
// maybe a port. A browser sends an origin in lower case and without the default port of the
// scheme, and the server compares the text, so Set writes each one that way, empty for none.
type originsValue struct{ p *[]string }

func (v originsValue) Set(s string) error {
	items, err := splitList(s)
	if err != nil {
		return err
	}
	for i, item := range items {
		u, err := url.Parse(item)
		switch {
		case err != nil:
			return fmt.Errorf("invalid origin %q: %v", item, err)
		case u.Scheme == "":
			return fmt.Errorf("%q needs a scheme, such as https://admin.example.com", item)
		case u.Scheme != "http" && u.Scheme != "https":
			return fmt.Errorf("%q: the scheme must be http or https", item)
		case u.Host == "":
			return fmt.Errorf("%q needs a host, such as https://admin.example.com", item)
		case u.User != nil:
			return fmt.Errorf("%q: an origin has no user name or password", item)
		case u.Path != "":
			return fmt.Errorf("%q: an origin has no path, not even a final slash", item)
		case u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(item, "?#"):
			return fmt.Errorf("%q: an origin has no query or fragment", item)
		}
		origin, err := browserOrigin(u)
		if err != nil {
			return fmt.Errorf("%q: %v", item, err)
		}
		items[i] = origin
	}
	*v.p = items
	return nil
}
func (v originsValue) String() string { return strings.Join(*v.p, ",") }
func (v originsValue) kind() string   { return "string" }

// browserOrigin returns the origin of u as a browser sends it in Origin, for a host written in
// one of the forms that a browser sends as written: a domain name of ASCII letters, digits, '-'
// and '_' with no empty part, an IPv4 address as four decimal numbers, or an IPv6 address in its
// shortest form. Only the ASCII case of the scheme and host and a written default port may differ.
// The server compares the text, and a host a browser reads another way would match another site
// or none, so every other way of writing it is an error that says what to write instead.
func browserOrigin(u *url.URL) (string, error) {
	// Only ASCII is lowered here: strings.ToLower maps some letters outside ASCII into it, such as
	// U+0130 into i, which would trust another host.
	host := u.Hostname()
	if strings.IndexFunc(host, func(r rune) bool { return r >= utf8.RuneSelf }) < 0 {
		host = strings.ToLower(host)
	}
	if strings.HasPrefix(u.Host, "[") {
		addr, err := netip.ParseAddr(host)
		switch {
		case err != nil || !addr.Is6() || addr.Zone() != "":
			return "", fmt.Errorf("[%s] is not an IPv6 address a browser sends", host)
		case addr.Is4In6():
			return "", fmt.Errorf("[%s] is an IPv4 address in IPv6, which a browser writes in another form: such an origin cannot be trusted", host)
		case addr.String() != host:
			return "", fmt.Errorf("write the IPv6 address as a browser sends it, [%s]", addr)
		}
		host = "[" + host + "]"
	} else if err := checkOriginHost(host); err != nil {
		return "", err
	}
	origin := u.Scheme + "://" + host
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		switch {
		case err != nil || n < 1 || n > 65535:
			return "", fmt.Errorf("the port must be from 1 to 65535")
		case strconv.Itoa(n) != port:
			return "", fmt.Errorf("write the port without leading zeros, as %d", n)
		case n != map[string]int{"http": 80, "https": 443}[u.Scheme]:
			origin += ":" + port
		}
	}
	return origin, nil
}

// checkOriginHost reports why a browser would not send host, a host name with ASCII in lower case,
// as it is written. A host whose last part is a number, decimal or 0x hexadecimal, is read as an IPv4
// address, so it must be one in dotted decimal.
func checkOriginHost(host string) error {
	if strings.IndexFunc(host, func(r rune) bool { return r >= utf8.RuneSelf }) >= 0 {
		if ascii, err := idna.Lookup.ToASCII(host); err == nil && checkOriginHost(ascii) == nil {
			return fmt.Errorf("write the host as a browser sends it, %s", ascii)
		}
		return fmt.Errorf("%s is not a valid domain name", host)
	}
	parts := strings.Split(host, ".")
	for _, p := range parts {
		if p == "" {
			return fmt.Errorf("%s has an empty part between dots", host)
		}
		if strings.Trim(p, "abcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
			return fmt.Errorf("%s: a host name has only letters, digits, '-' and '_'", host)
		}
	}
	last := parts[len(parts)-1]
	if strings.Trim(last, "0123456789") == "" || strings.HasPrefix(last, "0x") && strings.Trim(last[2:], "0123456789abcdef") == "" {
		if addr, err := netip.ParseAddr(host); err != nil || !addr.Is4() || addr.String() != host {
			return fmt.Errorf("a browser reads %s as an IP address: write it as four decimal numbers, such as 192.0.2.1", host)
		}
	}
	return nil
}

// patternsValue is server.cross_site_paths: comma-separated http.ServeMux patterns, empty for
// none. A pattern that ServeMux would panic on, or that overlaps another one of the list in a
// way it rejects, fails here instead.
type patternsValue struct{ p *[]string }

func (v patternsValue) Set(s string) error {
	items, err := splitList(s)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	for _, item := range items {
		if err := tryPattern(mux, item); err != nil {
			return fmt.Errorf("invalid path pattern %q: %v", item, err)
		}
	}
	*v.p = items
	return nil
}
func (v patternsValue) String() string { return strings.Join(*v.p, ",") }
func (v patternsValue) kind() string   { return "string" }

// tryPattern registers pattern in mux and turns the panic of a bad one into an error.
func tryPattern(mux *http.ServeMux, pattern string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%v", r)
		}
	}()
	mux.Handle(pattern, http.NotFoundHandler())
	return nil
}

// caValue is server.tls_ca, the https URL of an ACME directory.
type caValue struct{ p *string }

func (v caValue) Set(s string) error {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("invalid ACME directory %q, use an https URL such as %s", s, LetsEncrypt)
	}
	*v.p = s
	return nil
}
func (v caValue) String() string { return *v.p }
func (v caValue) kind() string   { return "string" }

// httpAddrValue is server.http_addr: an address with a port, or off. Words that read as a
// switch fail with what to write.
type httpAddrValue struct{ p *string }

func (v httpAddrValue) Set(s string) error {
	switch strings.ToLower(s) {
	case "off":
		if s != "off" {
			return fmt.Errorf("%q is not a value, to turn it off, write off", s)
		}
		*v.p = s
		return nil
	case "false", "no", "none", "disable", "disabled", "0":
		return fmt.Errorf("%q is not a value, to turn it off, write off", s)
	}
	if _, _, err := net.SplitHostPort(s); err != nil {
		return fmt.Errorf("invalid address %q, use a host and port such as :80 or 0.0.0.0:80, or off", s)
	}
	*v.p = s
	return nil
}
func (v httpAddrValue) String() string { return *v.p }
func (v httpAddrValue) kind() string   { return "string" }

// cspValue is server.csp: base, on, report-only or off. Words that read as a switch fail with what
// to write.
type cspValue struct{ p *string }

func (v cspValue) Set(s string) error {
	switch s {
	case "base", "off", "on", "report-only":
		*v.p = s
		return nil
	}
	switch strings.ToLower(s) {
	case "false", "no", "none", "disable", "disabled", "0", "off":
		return fmt.Errorf("%q is not a value, to turn it off, write off", s)
	case "true", "yes", "enable", "enabled", "1", "on":
		return fmt.Errorf("%q is not a value, to turn it on, write on", s)
	}
	return fmt.Errorf("invalid value %q, use base, on, report-only or off", s)
}
func (v cspValue) String() string { return *v.p }
func (v cspValue) kind() string   { return "string" }

// policyValue is server.csp_policy: directives separated by semicolons, each a name and its
// values. It is checked only as far as it must go out as one header that browsers read as one
// policy: printable ASCII, no comma, which would start a second policy, and names of letters,
// digits and dashes. What the directives say is the app's to decide.
type policyValue struct{ p *string }

func (v policyValue) Set(s string) error {
	for _, c := range []byte(s) {
		if c < 0x20 && c != '\t' || c > 0x7e {
			return fmt.Errorf("invalid policy %q: a policy is printable ASCII, write a URL with other characters in its punycode and percent-encoded form", s)
		}
	}
	if strings.Contains(s, ",") {
		return fmt.Errorf("invalid policy %q: a comma starts a second policy, separate the directives with semicolons", s)
	}
	directives := PolicyDirectives(s)
	for _, d := range directives {
		for _, c := range []byte(d[0]) {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return fmt.Errorf("invalid policy %q: %q is not the name of a directive", s, d[0])
			}
		}
	}
	if len(directives) == 0 {
		return fmt.Errorf("the policy is empty, to send none, set server.csp to off")
	}
	*v.p = s
	return nil
}

// PolicyDirectives splits a Content-Security-Policy into its directives the way browsers parse
// one (https://www.w3.org/TR/CSP3/#parse-serialized-policy): at semicolons, and each directive at
// ASCII whitespace into its name and its sources, leaving out empty directives. The name keeps its
// case: browsers compare it in lower case.
func PolicyDirectives(policy string) [][]string {
	var directives [][]string
	for _, d := range strings.Split(policy, ";") {
		if fields := strings.FieldsFunc(d, isASCIISpace); len(fields) > 0 {
			directives = append(directives, fields)
		}
	}
	return directives
}

// isASCIISpace reports whether c is ASCII whitespace as CSP3 and the rest of the web platform
// count it: tab, line feed, form feed, carriage return and space.
func isASCIISpace(c rune) bool {
	return c == '\t' || c == '\n' || c == '\f' || c == '\r' || c == ' '
}
func (v policyValue) String() string { return *v.p }
func (v policyValue) kind() string   { return "string" }

// intValue is a whole number of at least min and, when max is not 0, at most max. why says what
// goes wrong above max.
type intValue struct {
	p        *int
	min, max int
	why      string
}

func (v intValue) Set(s string) error {
	n, err := strconv.Atoi(s)
	if err != nil {
		return fmt.Errorf("invalid integer %q", s)
	}
	if n < v.min {
		return fmt.Errorf("%d is below the minimum %d", n, v.min)
	}
	if v.max != 0 && n > v.max {
		return fmt.Errorf("%d is above the maximum %d: %s", n, v.max, v.why)
	}
	*v.p = n
	return nil
}
func (v intValue) String() string { return strconv.Itoa(*v.p) }
func (v intValue) kind() string   { return "int" }

type boolValue struct{ p *bool }

func (v boolValue) Set(s string) error {
	b, err := strconv.ParseBool(s) // also True and TRUE, which YAML reads as bools
	if err != nil {
		return fmt.Errorf("invalid bool %q, use true or false", s)
	}
	*v.p = b
	return nil
}
func (v boolValue) String() string { return strconv.FormatBool(*v.p) }
func (v boolValue) kind() string   { return "bool" }

type durationValue struct{ p *time.Duration }

func (v durationValue) Set(s string) error {
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return fmt.Errorf("invalid duration %q, use a positive value such as 3s or 500ms", s)
	}
	*v.p = d
	return nil
}
func (v durationValue) String() string { return v.p.String() }
func (v durationValue) kind() string   { return "duration" }

// ageValue is session.max_age: a duration of at least a second, the unit of the cookie's Max-Age.
type ageValue struct{ p *time.Duration }

func (v ageValue) Set(s string) error {
	d, err := time.ParseDuration(s)
	if err != nil || d < time.Second {
		return fmt.Errorf("invalid duration %q, use at least one second, such as 720h", s)
	}
	*v.p = d
	return nil
}
func (v ageValue) String() string { return v.p.String() }
func (v ageValue) kind() string   { return "duration" }

// cookieNameValue is session.cookie: a cookie name is a token (RFC 6265), so no spaces, control
// characters, separators or non-ASCII.
type cookieNameValue struct{ p *string }

func (v cookieNameValue) Set(s string) error {
	if s == "" {
		return errors.New("must not be empty")
	}
	for _, r := range s {
		if r <= ' ' || r >= 0x7f || strings.ContainsRune("()<>@,;:\\\"/[]?={}", r) {
			return fmt.Errorf("invalid cookie name %q, use letters, digits and - _ . only", s)
		}
	}
	*v.p = s
	return nil
}
func (v cookieNameValue) String() string { return *v.p }
func (v cookieNameValue) kind() string   { return "string" }

var sizeUnits = []struct {
	name string
	n    int64
}{{"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10}, {"B", 1}}

// sizeValue is a byte count written as a whole number with an optional B, KiB, MiB or GiB unit.
type sizeValue struct {
	p   *int64
	min int64
}

func (v sizeValue) Set(s string) error {
	digits, unit := s, int64(1)
	for _, u := range sizeUnits {
		if rest, ok := strings.CutSuffix(s, u.name); ok {
			digits, unit = rest, u.n
			break
		}
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || n < 0 || n > (1<<62)/unit {
		return fmt.Errorf("invalid size %q, use a whole number with B, KiB, MiB or GiB", s)
	}
	if n*unit < v.min {
		return fmt.Errorf("size %q is below the minimum %d bytes", s, v.min)
	}
	*v.p = n * unit
	return nil
}

func (v sizeValue) String() string {
	for _, u := range sizeUnits {
		if *v.p != 0 && *v.p%u.n == 0 {
			return strconv.FormatInt(*v.p/u.n, 10) + u.name
		}
	}
	return "0"
}
func (v sizeValue) kind() string { return "size" }

// rawValue is the flag of a setting in a pflag.FlagSet, which keeps the text and checks nothing:
// settings are read from the Sources.
type rawValue struct {
	s   string
	typ string
}

func (v *rawValue) Set(s string) error { v.s = s; return nil }
func (v *rawValue) String() string     { return v.s }
func (v *rawValue) Type() string       { return v.typ }

// secretValue is an option of the app that tifa.Secret defines, such as a password: text that
// Sources.apply does not take from a flag, which every user of the machine sees in the process
// list, and that Print does not write.
type secretValue struct{ p *string }

// Set takes any text and never fails: its error would carry the secret to the terminal.
func (v secretValue) Set(s string) error { *v.p = s; return nil }
func (v secretValue) String() string     { return *v.p }
func (v secretValue) kind() string       { return "string" }

// languageValue is i18n.default: a BCP 47 language tag written the way its canonical form is,
// since the tag is also a segment of URLs and a file name, which are compared as text. Empty is
// not set.
type languageValue struct{ p *string }

func (v languageValue) Set(s string) error {
	if s == "" {
		*v.p = "" // not set
		return nil
	}
	if err := CheckLanguage(s); err != nil {
		return err
	}
	*v.p = s
	return nil
}
func (v languageValue) String() string { return *v.p }
func (v languageValue) kind() string   { return "string" }

// CheckLanguage reports why s cannot name a language of an app: it is no BCP 47 language tag, or
// it is one in another spelling than its canonical form (en-us for en-US).
func CheckLanguage(s string) error {
	tag, err := language.Parse(s)
	if err != nil || tag == language.Und {
		return fmt.Errorf("%q is not a BCP 47 language tag, such as zh-CN or en-US", s)
	}
	if canonical := tag.String(); canonical != s {
		return fmt.Errorf("%q is written %q as a language tag: use that spelling", s, canonical)
	}
	return nil
}

// prefixValue is i18n.prefix: off or always.
type prefixValue struct{ p *string }

func (v prefixValue) Set(s string) error {
	if s != "off" && s != "always" {
		return fmt.Errorf("invalid value %q, use off or always", s)
	}
	*v.p = s
	return nil
}
func (v prefixValue) String() string { return *v.p }
func (v prefixValue) kind() string   { return "string" }

// devSSRValue is dev.ssr: runner or bundle.
type devSSRValue struct{ p *string }

func (v devSSRValue) Set(s string) error {
	if s != "runner" && s != "bundle" {
		return fmt.Errorf("invalid value %q, use runner or bundle", s)
	}
	*v.p = s
	return nil
}
func (v devSSRValue) String() string { return *v.p }
func (v devSSRValue) kind() string   { return "string" }

// siteURLValue is site.url: the scheme and host a site is served at, such as https://shop.example.com.
// A trailing slash is dropped. A path, a query or a fragment is refused: the pages of the app
// are below the host.
type siteURLValue struct{ p *string }

func (v siteURLValue) Set(s string) error {
	if s == "" {
		*v.p = "" // not set
		return nil
	}
	u, err := url.Parse(s)
	switch {
	case err != nil:
		return fmt.Errorf("invalid URL %q: %v", s, err)
	case u.Scheme != "http" && u.Scheme != "https", u.Host == "", u.Hostname() == "":
		return fmt.Errorf("invalid URL %q: write the scheme and the host, such as https://shop.example.com", s)
	case u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "":
		return fmt.Errorf("invalid URL %q: it is the scheme and the host only, such as https://shop.example.com", s)
	case !plainHost(u.Hostname()):
		return fmt.Errorf("invalid URL %q: the host is a name of letters, digits, hyphens and dots, such as shop.example.com, or an IP address", s)
	}
	*v.p = u.Scheme + "://" + u.Host
	return nil
}

// plainHost says host is an IP address, or a DNS name of labels of letters, digits and hyphens, with
// no hyphen at either end of a label, and one dot at the end at most. Punycode (xn--) is such a name.
// The name goes into the configuration of nginx, so no character with a meaning there passes.
func plainHost(host string) bool {
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	name := strings.TrimSuffix(host, ".")
	if name == "" {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

func (v siteURLValue) String() string { return *v.p }
func (v siteURLValue) kind() string   { return "string" }

// sharedAgeValue is cache.s_maxage: a duration of at least a second, the unit of s-maxage.
type sharedAgeValue struct{ p *time.Duration }

func (v sharedAgeValue) Set(s string) error {
	d, err := time.ParseDuration(s)
	if err != nil || d < time.Second {
		return fmt.Errorf("invalid duration %q, use at least one second, such as 1m", s)
	}
	*v.p = d
	return nil
}
func (v sharedAgeValue) String() string { return v.p.String() }
func (v sharedAgeValue) kind() string   { return "duration" }

// connectValue is deploy.connect: how this machine reaches the server over ssh. Empty means direct.
type connectValue struct{ p *string }

func (v connectValue) Set(s string) error {
	switch m := strings.ToLower(s); m {
	case "":
		*v.p = "direct"
	case "direct", "cloudflare":
		*v.p = m
	default:
		return fmt.Errorf("%q: use direct or cloudflare", s)
	}
	return nil
}
func (v connectValue) String() string { return *v.p }
func (v connectValue) kind() string   { return "string" }

// autoConnectValue is deploy.auto.connect: how the runner of GitHub Actions reaches the server.
// Empty is not written, which takes deploy.connect.
type autoConnectValue struct{ p *string }

func (v autoConnectValue) Set(s string) error {
	switch m := strings.ToLower(s); m {
	case "", "direct", "cloudflare", "tailscale":
		*v.p = m
	default:
		return fmt.Errorf("%q: use direct, cloudflare or tailscale", s)
	}
	return nil
}
func (v autoConnectValue) String() string { return *v.p }
func (v autoConnectValue) kind() string   { return "string" }

// frontValue is deploy.front: what sits between visitors and the app. It has no default: empty
// stays empty, and tifa deploy says to write one.
type frontValue struct{ p *string }

func (v frontValue) Set(s string) error {
	switch m := strings.ToLower(s); m {
	case "":
		*v.p = ""
	case "none", "cloudflare", "nginx", "external":
		*v.p = m
	default:
		return fmt.Errorf("%q: use none, cloudflare, nginx or external", s)
	}
	return nil
}
func (v frontValue) String() string { return *v.p }
func (v frontValue) kind() string   { return "string" }

// startTimeoutValue is deploy.start_timeout: a whole number of seconds, because the server asks
// once a second, from one second to MaxStartTimeout.
type startTimeoutValue struct{ p *time.Duration }

func (v startTimeoutValue) Set(s string) error {
	d, err := time.ParseDuration(s)
	if err != nil || d < time.Second || d > MaxStartTimeout || d%time.Second != 0 {
		return fmt.Errorf("invalid duration %q, use whole seconds from 1s to 10m, such as 30s or 2m", s)
	}
	*v.p = d
	return nil
}
func (v startTimeoutValue) String() string { return v.p.String() }
func (v startTimeoutValue) kind() string   { return "duration" }

// commandValue is deploy.release_command: a command of the app with its arguments, split at spaces
// and tabs, empty for none. Each word reaches the program as it is written, so quotes, which a
// shell would take away, are refused. So are a first word that is a flag and serve, with which the
// program serves instead of running a command that ends.
type commandValue struct{ p *[]string }

func (v commandValue) Set(s string) error {
	words := strings.Fields(s)
	switch {
	case strings.ContainsAny(s, `"'`):
		return fmt.Errorf("%q: write the words with spaces between them and no quotes, such as migrate --to 3: it is no shell line, and each word goes to the program as it is", s)
	case len(words) > 0 && strings.HasPrefix(words[0], "-"):
		return fmt.Errorf("%q: the first word must be a command of the app, such as migrate, not a flag", s)
	case len(words) > 0 && words[0] == "serve":
		return fmt.Errorf("%q: serve starts the server and does not end: name a command of the app that does, such as migrate", s)
	}
	if len(words) == 0 {
		words = nil
	}
	*v.p = words
	return nil
}
func (v commandValue) String() string { return strings.Join(*v.p, " ") }
func (v commandValue) kind() string   { return "string" }

// branchValue is deploy.auto.branch: one branch name. Empty means the default branch of the repository.
type branchValue struct{ p *string }

func (v branchValue) Set(s string) error {
	switch {
	case s == "":
	case strings.HasPrefix(s, "refs/"):
		return fmt.Errorf("%q: write the branch name, such as main", s)
	case strings.HasPrefix(s, "-") || strings.HasPrefix(s, "/") || strings.HasSuffix(s, "/") || strings.HasSuffix(s, ".") || strings.Contains(s, "..") || strings.Contains(s, "//") || strings.Contains(s, "@{") || strings.ContainsFunc(s, func(r rune) bool {
		return r <= ' ' || r == 0x7f || strings.ContainsRune("~^:?*[\\,", r)
	}):
		return fmt.Errorf("%q is not one branch name: write one name, such as main or release/1", s)
	}
	*v.p = s
	return nil
}
func (v branchValue) String() string { return *v.p }
func (v branchValue) kind() string   { return "string" }

// needsValue is deploy.auto.needs: the base name of a workflow file in .github/workflows, or none.
// Empty means DefaultNeeds.
type needsValue struct{ p *string }

func (v needsValue) Set(s string) error {
	switch {
	case s == "":
		*v.p = DefaultNeeds
	case s == "none":
		*v.p = s
	case strings.ContainsAny(s, "/\\") || strings.HasPrefix(s, ".") || !(strings.HasSuffix(s, ".yml") || strings.HasSuffix(s, ".yaml")) || strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' }):
		return fmt.Errorf("%q: write the name of a file in .github/workflows that ends in .yml or .yaml, such as ci.yml, or none", s)
	default:
		*v.p = s
	}
	return nil
}
func (v needsValue) String() string { return *v.p }
func (v needsValue) kind() string   { return "string" }

// dotfilesValue is build.public_dotfiles: comma-separated paths in the public folder, relative to
// it, written with / and ending in a name that starts with a dot, empty for none. Such a path
// says which dot file or dot folder tifa build copies. A path that says nothing, such as one that
// ends in a name without a dot, or that leaves the folder, is an error, and so is an empty item.
// A path is stored cleaned, without a trailing slash, and once.
type dotfilesValue struct{ p *[]string }

func (v dotfilesValue) Set(s string) error {
	items, err := splitList(s)
	if err != nil {
		return err
	}
	var paths []string
	for _, item := range items {
		switch {
		case strings.Contains(item, `\`):
			return fmt.Errorf("%q: separate folders with /", item)
		case strings.HasPrefix(item, "/") || len(item) > 1 && item[1] == ':':
			return fmt.Errorf("%q: write the path relative to public/, such as .nojekyll", item)
		case slices.Contains(strings.Split(item, "/"), ".."):
			return fmt.Errorf(`%q: no ".." in a path, it must stay inside public/`, item)
		}
		p := path.Clean(item)
		if name := path.Base(p); !strings.HasPrefix(name, ".") || name == "." {
			return fmt.Errorf("%q: a path that does not end in a name that starts with a dot is copied without being listed, such as .nojekyll or docs/.assets", item)
		}
		if !slices.Contains(paths, p) {
			paths = append(paths, p)
		}
	}
	*v.p = paths
	return nil
}
func (v dotfilesValue) String() string { return strings.Join(*v.p, ",") }
func (v dotfilesValue) kind() string   { return "string" }
