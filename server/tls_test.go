package server

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/liustack/tifa"
	"github.com/liustack/tifa/internal/config"
)

// testDomain is the name the certificates of these tests are for. autocert wants a dot in it.
const testDomain = "app.example.test"

// selfSigned returns a certificate for testDomain that is its own CA, in PEM, and its serial.
func selfSigned(t *testing.T) (certPEM, keyPEM []byte, serial *big.Int) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err = rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: testDomain}, DNSNames: []string{testDomain},
		IPAddresses: []net.IP{net.ParseIP("2001:db8::1")},
		NotBefore:   time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, IsCA: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), serial
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// httpsServer is a Server serving HTTPS on main and its plain HTTP address on plain, as Run
// does, on ports of the loopback.
type httpsServer struct {
	main, plain string
	stop        func() error // cancels serving and returns what serve returned
}

func startHTTPS(t *testing.T, s *server) httpsServer {
	t.Helper()
	tlsConfig, plain, ready, err := s.https()
	if err != nil {
		t.Fatal(err)
	}
	if tlsConfig == nil {
		t.Fatal("HTTPS is off")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	plainLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- s.serveBoth(ctx, ln, tlsConfig, plainLn, plain) }()
	ready()
	var once sync.Once
	var serveErr error
	stop := func() error {
		once.Do(func() {
			cancel()
			select {
			case serveErr = <-served:
			case <-time.After(10 * time.Second):
				serveErr = errors.New("serve did not stop")
			}
		})
		return serveErr
	}
	t.Cleanup(func() { stop() })
	return httpsServer{main: ln.Addr().String(), plain: plainLn.Addr().String(), stop: stop}
}

// h2Client trusts roots, sends testDomain as the server name and speaks HTTP/2. Every request
// gets a new connection, so it sees the certificate the server has now.
func h2Client(roots *x509.CertPool) *http.Client {
	return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		TLSClientConfig:   &tls.Config{RootCAs: roots, ServerName: testDomain},
		ForceAttemptHTTP2: true, DisableKeepAlives: true, DisableCompression: true,
	}}
}

func pool(t *testing.T, certPEM []byte) *x509.CertPool {
	t.Helper()
	p := x509.NewCertPool()
	if !p.AppendCertsFromPEM(certPEM) {
		t.Fatal("no certificate in PEM")
	}
	return p
}

// getTLS returns the answer to a GET of path, whose body is read, and the serial of the
// certificate the server showed.
func getTLS(t *testing.T, client *http.Client, url string) (*http.Response, string, *big.Int) {
	t.Helper()
	res, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, string(body), res.TLS.PeerCertificates[0].SerialNumber
}

func certConfig(t *testing.T) (cfg config.Config, certPath, keyPath string, certPEM []byte, serial *big.Int) {
	t.Helper()
	dir := t.TempDir()
	certPath, keyPath = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	certPEM, keyPEM, serial := selfSigned(t)
	writeFile(t, certPath, certPEM)
	writeFile(t, keyPath, keyPEM)
	cfg = config.Default()
	cfg.Server.Addr = "127.0.0.1:0" // HTTPS refuses the default address
	cfg.Server.TLSCert, cfg.Server.TLSKey = certPath, keyPath
	return cfg, certPath, keyPath, certPEM, serial
}

func hello(c *tifa.Ctx) error {
	_, err := io.WriteString(c.Writer(), "hello over "+c.Request().Proto)
	return err
}

// With server.tls_cert, browsers get HTTP/2, which they speak only over TLS.
func TestOwnCertificateServesHTTP2(t *testing.T) {
	cfg, _, _, certPEM, serial := certConfig(t)
	s := newServer(cfg, Hooks{})
	s.handle("GET", "/hello", hello)
	srv := startHTTPS(t, s)
	res, body, got := getTLS(t, h2Client(pool(t, certPEM)), "https://"+srv.main+"/hello")
	if res.StatusCode != 200 || res.ProtoMajor != 2 || body != "hello over HTTP/2.0" {
		t.Fatalf("%d %s %q", res.StatusCode, res.Proto, body)
	}
	if got.Cmp(serial) != 0 {
		t.Fatalf("serial %v, want %v", got, serial)
	}
	if err := srv.stop(); err != nil {
		t.Fatal(err)
	}
}

// A renewed certificate takes effect at the next connection, whether the files are written
// again in place or replaced, as certbot replaces the links of its live folder. Files that do not
// load, such as a certificate written before its key, leave the certificate loaded before.
func TestCertificateFilesLoadAgainWhenTheyChange(t *testing.T) {
	cfg, certPath, keyPath, firstPEM, first := certConfig(t)
	s := newServer(cfg, Hooks{})
	s.handle("GET", "/hello", hello)
	srv := startHTTPS(t, s)
	url := "https://" + srv.main + "/hello"
	if _, _, got := getTLS(t, h2Client(pool(t, firstPEM)), url); got.Cmp(first) != 0 {
		t.Fatalf("serial %v, want %v", got, first)
	}

	// Written in place. The time moves on, as it would between two renewals.
	secondPEM, secondKey, second := selfSigned(t)
	writeFile(t, certPath, secondPEM)
	writeFile(t, keyPath, secondKey)
	later := time.Now().Add(time.Minute)
	for _, p := range []string{certPath, keyPath} {
		if err := os.Chtimes(p, later, later); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, got := getTLS(t, h2Client(pool(t, secondPEM)), url); got.Cmp(second) != 0 {
		t.Fatalf("written in place: serial %v, want %v", got, second)
	}

	// Half done: the new certificate is there, its key not yet.
	thirdPEM, thirdKey, third := selfSigned(t)
	writeFile(t, certPath+".new", thirdPEM)
	if err := os.Rename(certPath+".new", certPath); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, _, got := getTLS(t, h2Client(pool(t, secondPEM)), url); got.Cmp(second) != 0 {
			t.Fatalf("half replaced: serial %v, want the one before, %v", got, second)
		}
	}

	// Replaced by a rename, as certbot and Kubernetes secrets do.
	writeFile(t, keyPath+".new", thirdKey)
	if err := os.Rename(keyPath+".new", keyPath); err != nil {
		t.Fatal(err)
	}
	if _, _, got := getTLS(t, h2Client(pool(t, thirdPEM)), url); got.Cmp(third) != 0 {
		t.Fatalf("replaced: serial %v, want %v", got, third)
	}
}

// Files that do not load stop the program before OnStart, with the setting in the error.
func TestRunFailsOnCertificateFilesThatDoNotLoad(t *testing.T) {
	cfg, _, keyPath, _, _ := certConfig(t)
	_, otherKey, _ := selfSigned(t)
	writeFile(t, keyPath, otherKey)
	cfg.Server.Addr = "127.0.0.1:0"
	started := false
	err := newServer(cfg, Hooks{OnStart: func(context.Context) error { started = true; return nil }}).run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "server.tls_cert") || started {
		t.Fatalf("err %v, OnStart ran: %v", err, started)
	}
	cfg.Server.TLSCert = filepath.Join(t.TempDir(), "missing.pem")
	err = newServer(cfg, Hooks{}).run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "missing.pem") {
		t.Fatalf("missing file: %v", err)
	}
}

// Settings that do not go together stop the program before OnStart.
func TestRunChecksTheHTTPSSettings(t *testing.T) {
	cfg := config.Default()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Server.TLSDomains, cfg.Server.TLSCert, cfg.Server.TLSKey = []string{testDomain}, "c.pem", "k.pem"
	started := false
	err := newServer(cfg, Hooks{OnStart: func(context.Context) error { started = true; return nil }}).run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "only one") || started {
		t.Fatalf("err %v, OnStart ran: %v", err, started)
	}
}

// server.http_addr redirects every request to the same URL over HTTPS, on port 443: the port
// browsers use, also when server.addr names another one, as when a container maps 443 to it.
// It redirects only to names the certificate is for, the one it has now, and answers others
// with 421, so it never sends a browser to a name HTTPS cannot serve.
func TestPlainHTTPRedirectsToHTTPS(t *testing.T) {
	cfg, certPath, keyPath, _, _ := certConfig(t)
	s := newServer(cfg, Hooks{})
	s.handle("GET", "/hello", hello)
	srv := startHTTPS(t, s)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	redirect := func(method, host, path string) *http.Response {
		req, _ := http.NewRequest(method, "http://"+srv.plain+path, nil)
		req.Host = host
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		// HSTS over plain HTTP means nothing to browsers (RFC 6797, 8.1), so it is left out.
		if res.Header.Get("Strict-Transport-Security") != "" {
			t.Errorf("%s %s%s: HSTS over plain HTTP", method, host, path)
		}
		return res
	}
	for _, tc := range []struct{ method, host, path, want string }{
		{"GET", testDomain, "/hello?a=1&b=%20", "https://" + testDomain + "/hello?a=1&b=%20"},
		{"HEAD", "APP.example.test:8080", "/", "https://app.example.test/"},
		{"POST", testDomain, "/orders", "https://" + testDomain + "/orders"},
		{"GET", "[2001:db8::1]:80", "/x", "https://[2001:db8::1]/x"},
		{"GET", "[2001:db8::1]", "/x", "https://[2001:db8::1]/x"},
		{"GET", testDomain + ".", "/x", "https://" + testDomain + "./x"},
	} {
		res := redirect(tc.method, tc.host, tc.path)
		if res.StatusCode != http.StatusPermanentRedirect || res.Header.Get("Location") != tc.want {
			t.Errorf("%s %s%s: %d %q, want 308 %q", tc.method, tc.host, tc.path, res.StatusCode, res.Header.Get("Location"), tc.want)
		}
	}
	for _, host := range []string{"other.example.test", "203.0.113.7", "evil.example.test:80"} {
		if res := redirect("GET", host, "/"); res.StatusCode != http.StatusMisdirectedRequest || res.Header.Get("Location") != "" {
			t.Errorf("%s: %d %q, want 421", host, res.StatusCode, res.Header.Get("Location"))
		}
	}

	// A new certificate for another name moves the redirect along, once HTTPS loaded it.
	other := selfSignedFor(t, "shop.example.test")
	writeFile(t, certPath+".new", other.cert)
	writeFile(t, keyPath+".new", other.key)
	os.Rename(certPath+".new", certPath)
	os.Rename(keyPath+".new", keyPath)
	h2 := h2Client(pool(t, other.cert))
	h2.Transport.(*http.Transport).TLSClientConfig.ServerName = "shop.example.test"
	if res, err := h2.Get("https://" + srv.main + "/hello"); err != nil {
		t.Fatal(err)
	} else {
		res.Body.Close()
	}
	if res := redirect("GET", "shop.example.test", "/"); res.StatusCode != http.StatusPermanentRedirect {
		t.Errorf("new name: %d", res.StatusCode)
	}
	if res := redirect("GET", testDomain, "/"); res.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("old name: %d", res.StatusCode)
	}
}

type keyPair struct{ cert, key []byte }

// selfSignedFor is selfSigned for another name.
func selfSignedFor(t *testing.T, name string) keyPair {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, IsCA: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalPKCS8PrivateKey(key)
	return keyPair{pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})}
}

// Connections keep coming while a Kubernetes secret swaps its ..data link to a new folder.
// Every handshake gets a whole certificate, the old or the new one, and the new one wins once
// the swap is done. With -race this also proves certFiles guards what handshakes share.
func TestCertificateSwapUnderConcurrentHandshakes(t *testing.T) {
	dir := t.TempDir()
	first, firstKey, firstSerial := selfSigned(t)
	second, secondKey, secondSerial := selfSigned(t)
	publish := func(name string, cert, key []byte) {
		if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, name, "tls.crt"), cert)
		writeFile(t, filepath.Join(dir, name, "tls.key"), key)
		if err := os.Symlink(name, filepath.Join(dir, "..data_tmp")); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(dir, "..data_tmp"), filepath.Join(dir, "..data")); err != nil {
			t.Fatal(err)
		}
	}
	publish("..2026_10_20_01", first, firstKey)
	for _, f := range []string{"tls.crt", "tls.key"} {
		if err := os.Symlink(filepath.Join("..data", f), filepath.Join(dir, f)); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Default()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Server.TLSCert, cfg.Server.TLSKey = filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	srv := startHTTPS(t, newServer(cfg, Hooks{}))
	roots := pool(t, append(append([]byte{}, first...), second...))

	handshake := func() (*big.Int, error) {
		conn, err := tls.Dial("tcp", srv.main, &tls.Config{RootCAs: roots, ServerName: testDomain})
		if err != nil {
			return nil, err
		}
		defer conn.Close()
		return conn.ConnectionState().PeerCertificates[0].SerialNumber, nil
	}
	stop := make(chan struct{})
	errs := make(chan error, 8)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				serial, err := handshake()
				if err == nil && serial.Cmp(firstSerial) != 0 && serial.Cmp(secondSerial) != 0 {
					err = fmt.Errorf("serial %v is neither certificate", serial)
				}
				if err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	time.Sleep(50 * time.Millisecond)
	publish("..2026_10_20_02", second, secondKey)
	time.Sleep(50 * time.Millisecond)
	close(stop)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if serial, err := handshake(); err != nil || serial.Cmp(secondSerial) != 0 {
		t.Fatalf("after the swap: %v, %v, want %v", serial, err, secondSerial)
	}
}

// HTTPS on a loopback address set by hand starts, since it may be a test on this machine, but
// the log says nobody else reaches it.
func TestHTTPSOnTheLoopbackWarns(t *testing.T) {
	cfg, _, _, _, _ := certConfig(t)
	cfg.Server.Addr, cfg.Server.HTTPAddr = freeAddr(t), "off"
	var out strings.Builder
	var mu sync.Mutex
	log.SetOutput(writerFunc(func(b []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return out.Write(b) }))
	defer log.SetOutput(os.Stderr)
	ctx, cancel := context.WithCancel(context.Background())
	if err := newServer(cfg, Hooks{OnStart: func(context.Context) error { cancel(); return nil }}).run(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(out.String(), "loopback") || !strings.Contains(out.String(), "server.addr") {
		t.Fatalf("log:\n%s", out.String())
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

// A program that serves HTTPS adds Strict-Transport-Security to every answer of server.addr, the
// 404 of an unknown URL and the health check included, for a year and without includeSubDomains
// or preload. Serving plain HTTP, as behind a proxy, it adds none.
func TestHSTSWithHTTPS(t *testing.T) {
	cfg, _, _, certPEM, _ := certConfig(t)
	s := newServer(cfg, Hooks{})
	s.handle("GET", "/hello", hello)
	srv := startHTTPS(t, s)
	for _, path := range []string{"/hello", "/nowhere", "/healthz"} {
		res, _, _ := getTLS(t, h2Client(pool(t, certPEM)), "https://"+srv.main+path)
		if got := res.Header.Get("Strict-Transport-Security"); got != "max-age=31536000" {
			t.Errorf("%s: %q, want max-age=31536000", path, got)
		}
	}
	plain := newServer(config.Default(), Hooks{})
	plain.handle("GET", "/hello", hello)
	g := new(gate)
	rec := httptest.NewRecorder()
	plain.gated(g, plain).ServeHTTP(rec, httptest.NewRequest("GET", "/hello", nil))
	if got := rec.Header().Get("Strict-Transport-Security"); rec.Code != 200 || got != "" {
		t.Errorf("plain HTTP: %d, HSTS %q", rec.Code, got)
	}
}

// Over HTTP/2, pages are compressed as over HTTP/1.1, a stream that flushes before its body
// sends its header and first event at once, and a handler that hijacks gets an error, since an
// HTTP/2 connection carries other requests too.
func TestCompressionAndStreamsOverHTTP2(t *testing.T) {
	cfg, _, _, certPEM, _ := certConfig(t)
	s := newBigServer(t, cfg, frontApp())
	release := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	s.handle("GET", "/events", func(c *tifa.Ctx) error {
		c.SetHeader("Content-Type", "text/event-stream")
		if err := http.NewResponseController(c.Writer()).Flush(); err != nil {
			return err
		}
		io.WriteString(c.Writer(), "data: first\n\n")
		if err := http.NewResponseController(c.Writer()).Flush(); err != nil {
			return err
		}
		<-release
		return nil
	})
	hijack := make(chan error, 1)
	s.handle("GET", "/hijack", func(c *tifa.Ctx) error {
		_, _, err := http.NewResponseController(c.Writer()).Hijack()
		hijack <- err
		return err
	})
	srv := startHTTPS(t, s)
	client := h2Client(pool(t, certPEM))
	do := func(path string) *http.Response {
		req, _ := http.NewRequest("GET", "https://"+srv.main+path, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if res.ProtoMajor != 2 {
			t.Fatalf("%s over %s", path, res.Proto)
		}
		return res
	}

	page := do("/projects/p1")
	zr, err := gzip.NewReader(page.Body)
	if err != nil || page.Header.Get("Content-Encoding") != "gzip" || !strings.HasPrefix(page.Header.Get("ETag"), "W/") {
		t.Fatalf("page: %v %v", page.Header, err)
	}
	html, _ := io.ReadAll(zr)
	page.Body.Close()
	if !strings.Contains(string(html), "tifa renders this page") {
		t.Fatalf("page: %.100s", html)
	}

	events := do("/events")
	line, err := bufio.NewReader(events.Body).ReadString('\n')
	if err != nil || line != "data: first\n" || events.Header.Get("Content-Encoding") != "" {
		t.Fatalf("first event: %q %v %v", line, events.Header, err)
	}
	once.Do(func() { close(release) })
	events.Body.Close()

	res := do("/hijack")
	res.Body.Close()
	if err := <-hijack; !errors.Is(err, http.ErrNotSupported) || res.StatusCode != 500 {
		t.Fatalf("hijack over HTTP/2: %d, %v", res.StatusCode, err)
	}
}

// Stopping serves both addresses down: neither accepts connections afterwards, and requests in
// flight on server.addr finish first.
func TestShutdownStopsBothAddresses(t *testing.T) {
	cfg, _, _, certPEM, _ := certConfig(t)
	inFlight, finish := make(chan struct{}), make(chan struct{})
	s := newServer(cfg, Hooks{})
	s.handle("GET", "/slow", func(c *tifa.Ctx) error {
		close(inFlight)
		<-finish
		_, err := io.WriteString(c.Writer(), "done")
		return err
	})
	srv := startHTTPS(t, s)
	answer := make(chan string, 1)
	go func() {
		res, err := h2Client(pool(t, certPEM)).Get("https://" + srv.main + "/slow")
		if err != nil {
			answer <- err.Error()
			return
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		answer <- string(body)
	}()
	<-inFlight
	stopped := make(chan error, 1)
	go func() { stopped <- srv.stop() }()
	time.Sleep(100 * time.Millisecond)
	close(finish)
	if got := <-answer; got != "done" {
		t.Fatalf("request in flight: %q", got)
	}
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{srv.main, srv.plain} {
		if conn, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
			conn.Close()
			t.Errorf("%s still accepts connections", addr)
		}
	}
}

// With HTTPS off, the default, nothing of it is set up and server.http_addr is not used.
func TestHTTPSOffSetsUpNothing(t *testing.T) {
	tlsConfig, plain, ready, err := newServer(config.Default(), Hooks{}).https()
	if tlsConfig != nil || plain != nil || err != nil {
		t.Fatalf("%v %v %v", tlsConfig, plain, err)
	}
	ready()
}

// Run serves HTTPS on server.addr and the redirect on server.http_addr.
func TestRunServesBothAddresses(t *testing.T) {
	cfg, _, _, certPEM, _ := certConfig(t)
	cfg.Server.Addr, cfg.Server.HTTPAddr = freeAddr(t), freeAddr(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := newServer(cfg, Hooks{})
	s.handle("GET", "/hello", hello)
	done := make(chan error, 1)
	go func() { done <- s.run(ctx) }()
	client := h2Client(pool(t, certPEM))
	var res *http.Response
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var err error
		if res, err = client.Get("https://" + cfg.Server.Addr + "/hello"); err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	res.Body.Close()
	if res.ProtoMajor != 2 {
		t.Fatalf("over %s", res.Proto)
	}
	plain := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, _ := http.NewRequest("GET", "http://"+cfg.Server.HTTPAddr+"/hello", nil)
	req.Host = testDomain
	res, err := plain.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusPermanentRedirect {
		t.Fatalf("plain HTTP: %d", res.StatusCode)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// server.http_addr off leaves only server.addr.
func TestHTTPAddrOff(t *testing.T) {
	cfg, _, _, _, _ := certConfig(t)
	cfg.Server.Addr, cfg.Server.HTTPAddr = freeAddr(t), "off"
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- newServer(cfg, Hooks{OnStart: func(context.Context) error { close(started); return nil }}).run(ctx)
	}()
	<-started
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// A busy server.http_addr fails the start and names the setting.
func TestBusyHTTPAddrNamesTheSetting(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	cfg, _, _, _, _ := certConfig(t)
	cfg.Server.Addr, cfg.Server.HTTPAddr = freeAddr(t), busy.Addr().String()
	err = newServer(cfg, Hooks{}).run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "server.http_addr") {
		t.Fatalf("got %v", err)
	}
}

// tifa dev serves plain HTTP whatever the HTTPS settings say: its proxy talks to the app over
// plain HTTP, and certificates of the deployment do not belong on a laptop.
func TestDevServesPlainHTTP(t *testing.T) {
	app := App{Settings: map[string]string{
		"server.tls_cert": filepath.Join(t.TempDir(), "missing.pem"), "server.tls_key": filepath.Join(t.TempDir(), "missing.key")}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	app.Hooks.OnStart = func(context.Context) error { cancel(); return nil }
	if err := run(ctx, app, []string{"--server-addr", "127.0.0.1:0"}, nil, io.Discard, io.Discard, reloader); err != nil {
		t.Fatalf("dev: %v", err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	if err := run(ctx, app, []string{"--server-addr", "127.0.0.1:0"}, nil, io.Discard, io.Discard, nil); err == nil || !strings.Contains(err.Error(), "missing.pem") {
		t.Fatalf("a built program uses the settings: %v", err)
	}
}

// A port below 1024 that the program may not bind fails with what to do on Linux.
func TestListenErrorsNameTheSettingAndTheFix(t *testing.T) {
	denied := &net.OpError{Op: "listen", Net: "tcp", Err: os.NewSyscallError("bind", syscall.EACCES)}
	err := listenError("server.addr", denied)
	for _, want := range []string{"server.addr", "permission denied", "cap_net_bind_service"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}
	if !errors.Is(err, syscall.EACCES) {
		t.Error("the error no longer wraps EACCES")
	}
	busy := &net.OpError{Op: "listen", Net: "tcp", Err: os.NewSyscallError("bind", syscall.EADDRINUSE)}
	if err := listenError("server.http_addr", busy); strings.Contains(err.Error(), "cap_net_bind_service") || !strings.Contains(err.Error(), "server.http_addr") {
		t.Errorf("busy: %v", err)
	}
}

// The plain HTTP server of server.http_addr reads and writes under the same limits as the
// server of server.addr, server.read_timeout and server.write_timeout.
func TestPlainHTTPTakesTheTimeoutsOfTheSettings(t *testing.T) {
	cfg, _, _, _, _ := certConfig(t)
	cfg.Server.ReadTimeout, cfg.Server.WriteTimeout = 3*time.Second, 7*time.Second
	var mu sync.Mutex
	var servers []*http.Server
	testHookServer = func(srv *http.Server) {
		mu.Lock()
		defer mu.Unlock()
		servers = append(servers, srv)
	}
	t.Cleanup(func() { testHookServer = nil })
	s := newServer(cfg, Hooks{})
	if err := startHTTPS(t, s).stop(); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(servers) != 2 {
		t.Fatalf("%d servers, want the HTTPS one and the plain one", len(servers))
	}
	for _, srv := range servers {
		if srv.ReadTimeout != 3*time.Second || srv.WriteTimeout != 7*time.Second {
			t.Errorf("a server reads for %v and writes for %v, want 3s and 7s", srv.ReadTimeout, srv.WriteTimeout)
		}
	}
}
