package devserver

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/liustack/tifa/internal/deverrors"
)

// maxBrowserReport bounds the body of an error a page reports. The dev client cuts longer texts.
const maxBrowserReport = 128 << 10

// maxPageReport bounds the body a page sends once it loaded. The dev client cuts the address at
// 2,000 characters.
const maxPageReport = 8 << 10

// askAppWait bounds how long tifa dev waits for the app to answer for its errors or forget them.
const askAppWait = 5 * time.Second

// testHookCollectErrors lets tests act between the wait for a build and the reading of a report.
var testHookCollectErrors func()

// serveErrors answers `tifa errors` with the errors since the last build started: the failure the
// overlay shows, the request errors and render warnings of the app and the errors pages reported.
// A file saved just before is not in a build yet, as the files must go quiet first, so it waits
// until every change made before the request is in a build that began, as page requests do. During
// a build it waits for the build to end. Then it asks for each path of the visit parameters, as a
// browser's first request does, see visit. A build that starts while the report is read drops what
// it read, so the report waits for that build too and is visited and read again.
func (d *dev) serveErrors(w http.ResponseWriter, r *http.Request) {
	w.Header().Set(deverrors.PIDHeader, strconv.Itoa(os.Getpid()))
	if !plainHost(r.Host) {
		http.Error(w, "tifa dev answers only under localhost or an IP address", http.StatusForbidden)
		return
	}
	paths := r.URL.Query()["visit"]
	for _, p := range paths {
		if !localPath(p) {
			http.Error(w, fmt.Sprintf("a visit takes a path of this server that starts with /, such as /orders, not %q", p), http.StatusBadRequest)
			return
		}
	}
	select {
	case <-d.first:
	case <-r.Context().Done():
		return
	}
	if !d.waitChanges(r.Context()) {
		if r.Context().Err() == nil {
			http.Error(w, errStopping.Error(), http.StatusServiceUnavailable)
		}
		return
	}
	for {
		started, building := d.buildState()
		if building != nil {
			select {
			case <-building:
				continue
			case <-r.Context().Done():
				return
			}
		}
		visits := make([]deverrors.Visit, len(paths))
		for i, p := range paths {
			visits[i] = visit(r.Context(), r.Host, p)
		}
		if testHookCollectErrors != nil {
			testHookCollectErrors()
		}
		report, err := d.collectErrors(r.Context())
		report.Visits = visits
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		if again, _ := d.buildState(); again != started {
			continue
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		data, _ := json.Marshal(report.Normal())
		_, _ = w.Write(append(data, '\n'))
		return
	}
}

// localPath reports whether p is a path with an optional query, which names a page of this server
// whatever the host: it starts with a slash, and not with two or with a backslash, which a browser
// reads as another host.
func localPath(p string) bool {
	return strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") && !strings.HasPrefix(p, "/\\")
}

// visitTimeout bounds each visit: a page that never answers, such as a Load stuck on a lock,
// counts as a visit with no answer, and tifa errors answers with it.
var visitTimeout = 30 * time.Second

// visitClient makes the requests of visit. It follows no redirect, and keeps no connection open
// to tifa dev, which would hold up its shutdown.
var visitClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport:     &http.Transport{DisableKeepAlives: true},
}

// visit asks tifa dev at host for path as a browser's first request for a page does, and returns
// the status. The request goes through tifa dev, so it waits for a build as pages do, and the app
// keeps what it caused, such as an error of the render, for the report.
func visit(ctx context.Context, host, path string) deverrors.Visit {
	v := deverrors.Visit{Path: path}
	visitCtx, cancel := context.WithTimeout(ctx, visitTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(visitCtx, http.MethodGet, "http://"+host+path, nil)
	if err != nil {
		v.Error = err.Error()
		return v
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set("Sec-Fetch-Site", "none")
	resp, err := visitClient.Do(req)
	if err != nil {
		v.Error = visitError(ctx, visitCtx, err)
		return v
	}
	defer resp.Body.Close()
	// The whole page is read: the app has kept its errors once the answer ended.
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		v.Error = "reading the answer: " + visitError(ctx, visitCtx, err)
	}
	v.Status = resp.StatusCode
	return v
}

// visitError says why a visit failed: visitTimeout ran out, when it did rather than ctx, or err.
func visitError(ctx, visitCtx context.Context, err error) string {
	if ctx.Err() == nil && errors.Is(visitCtx.Err(), context.DeadlineExceeded) {
		return fmt.Sprintf("no answer within %v", visitTimeout)
	}
	return err.Error()
}

// waitChanges returns true once every change made before it was called is in a rebuild that
// began, false when ctx is done or tifa dev stops first, as no rebuild comes then.
func (d *dev) waitChanges(ctx context.Context) bool {
	d.sync(ctx)
	mark := d.changes.mark()
	for {
		ch := d.changes.outstanding(mark)
		if ch == nil {
			return true
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return false
		case <-d.done:
			return false
		}
	}
}

// collectErrors reads the errors of the browser, of the app and the failure the overlay shows.
func (d *dev) collectErrors(ctx context.Context) (deverrors.Report, error) {
	report := deverrors.Report{
		Browser:      d.browser.List(),
		HasPages:     d.o.Pipeline.HasPages(),
		BrowserPages: d.pages.List(),
		Warnings:     d.b.p.Warnings(),
	}
	if d.running() {
		app, err := d.askApp(ctx)
		switch {
		case err == nil:
			report.Requests, report.Renders = app.Requests, app.Renders
		case d.running():
			return report, fmt.Errorf("asking the app for its errors: %w", err)
		}
		// An app that stopped meanwhile has no errors to give, and its exit is the failure below.
	}
	if st := d.hub.current(); st.Error != "" {
		report.Failure = deverrors.FailureOf(st.Title, st.Error)
	}
	return report.WithDocs(), nil
}

// takeBrowserError keeps an error a page of tifa dev reports, see js/dev/client.js.
func (d *dev) takeBrowserError(w http.ResponseWriter, r *http.Request) {
	var e deverrors.BrowserReport
	if !readPageReport(w, r, maxBrowserReport, "an error report", &e) {
		return
	}
	switch e.Kind {
	case "recoverable", "uncaught", "rejection", "csp":
	default:
		http.Error(w, fmt.Sprintf("unknown kind %q", e.Kind), http.StatusBadRequest)
		return
	}
	d.browser.Add(e)
	w.WriteHeader(http.StatusNoContent)
}

// takePageLoad keeps the address of a page of tifa dev that loaded, see js/dev/client.js.
func (d *dev) takePageLoad(w http.ResponseWriter, r *http.Request) {
	var p deverrors.PageReport
	if !readPageReport(w, r, maxPageReport, "a page report", &p) {
		return
	}
	if p.URL == "" {
		http.Error(w, "the page report has no url", http.StatusBadRequest)
		return
	}
	d.pages.Add(p.URL)
	w.WriteHeader(http.StatusNoContent)
}

// readPageReport reads into v the JSON a page of tifa dev sent, of at most limit bytes, and answers
// the request and returns false when it cannot. Only a page of tifa dev itself can send one: the
// origin must be the one the request went to, under localhost or an IP address, which a site that
// points its own name at this machine cannot use. what names the report in the answers.
func readPageReport(w http.ResponseWriter, r *http.Request, limit int64, what string, v any) bool {
	if !plainHost(r.Host) || !sameOrigin(r) {
		http.Error(w, "tifa dev takes reports only from its own pages", http.StatusForbidden)
		return false
	}
	// The whole body is read, so that the limit and the check of the JSON cover all of it.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		http.Error(w, fmt.Sprintf("%s takes at most %d bytes", what, limit), http.StatusRequestEntityTooLarge)
		return false
	case err != nil:
		http.Error(w, "reading "+what+": "+err.Error(), http.StatusBadRequest)
		return false
	}
	// Unmarshal takes one value and white space around it, nothing after it. The text of the browser
	// may hold a lone surrogate, which becomes U+FFFD.
	if err := json.Unmarshal(body, v, jsontext.AllowInvalidUTF8(true)); err != nil {
		http.Error(w, what+" is not one JSON object: "+err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

// forgetErrors drops the errors from before a build: those of the browser, and those of the app,
// which keeps serving when the build fails. It forgets the pages that loaded too.
func (d *dev) forgetErrors(ctx context.Context) {
	d.browser.Clear()
	d.pages.Clear()
	if !d.running() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, askAppWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, "http://"+d.appAddr+deverrors.Path, nil)
	if err != nil {
		panic(err) // the URL is always valid
	}
	resp, err := http.DefaultClient.Do(req)
	if err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			err = errors.New(resp.Status)
		}
	}
	if err != nil && ctx.Err() == nil && d.running() {
		d.log.Printf("the app did not forget its errors of the last build: %v", err)
	}
}

// askApp gets the request errors and render warnings of the running app.
func (d *dev) askApp(ctx context.Context) (deverrors.App, error) {
	ctx, cancel := context.WithTimeout(ctx, askAppWait)
	defer cancel()
	var app deverrors.App
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+d.appAddr+deverrors.Path, nil)
	if err != nil {
		return app, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return app, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		return app, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	err = json.UnmarshalRead(resp.Body, &app)
	return app, err
}

// plainHost reports whether host, the Host of a request, is localhost or an IP address, with or
// without a port.
func plainHost(host string) bool {
	name := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		name = h
	}
	name = strings.TrimSuffix(strings.TrimPrefix(name, "["), "]")
	return name == "localhost" || net.ParseIP(name) != nil
}

// sameOrigin reports whether the request comes from a page of the origin it goes to.
func sameOrigin(r *http.Request) bool {
	origin, err := url.Parse(r.Header.Get("Origin"))
	return err == nil && origin.Scheme == "http" && origin.Host == r.Host
}

// serveStatus answers `tifa dev status` and `tifa dev --background` with the state of the builds,
// at once: unlike serveErrors it does not wait for a build to end.
func (d *dev) serveStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set(deverrors.PIDHeader, strconv.Itoa(os.Getpid()))
	if !plainHost(r.Host) {
		http.Error(w, "tifa dev answers only under localhost or an IP address", http.StatusForbidden)
		return
	}
	st := deverrors.Status{State: deverrors.OK, AppPID: d.appPID()}
	select {
	case <-d.first:
		if _, building := d.buildState(); building != nil {
			st.State = deverrors.Building
		} else if cur := d.hub.current(); cur.Error != "" {
			st.State, st.Failure = deverrors.Failed, deverrors.FailureOf(cur.Title, cur.Error)
		}
	default:
		st.State = deverrors.Starting
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	data, _ := json.Marshal(st)
	_, _ = w.Write(append(data, '\n'))
}
