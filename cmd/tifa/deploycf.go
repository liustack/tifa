package main

// tifa deploy setup puts the app behind a Cloudflare Tunnel with the user's own Cloudflare CLI,
// cf, and its login. Tifa never holds a Cloudflare token: cf does every call, and the token of the
// tunnel goes from cf straight to the server over ssh. One tunnel serves every app of a server.
// Each app adds its route to it, a proxied DNS record, and rules scoped to its host name: the
// cache follows the Cache-Control of the app, /__tifa/ and the navigation data skip the cache, and
// the features that write into the HTML are off. Nothing that holds for the whole zone changes.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
)

// runCF runs the user's cf with args and returns what it printed. The error holds what cf printed
// on stderr, never its output, which can be a secret. Tests replace it.
var runCF = func(ctx context.Context, args ...string) ([]byte, error) {
	c := exec.CommandContext(ctx, cfProgram, args...)
	var stderr bytes.Buffer
	c.Stderr = &stderr
	out, err := c.Output()
	if err != nil {
		return nil, &cfError{args: args, stderr: strings.TrimSpace(stderr.String()), err: err}
	}
	return out, nil
}

// haveCF reports whether cf is there: on the PATH, or where setup just installed it. Tests replace it.
var haveCF = func() bool {
	_, err := lookProgram(cfProgram)
	return err == nil
}

// cfError is a failed cf call.
type cfError struct {
	args   []string
	stderr string
	err    error
}

func (e *cfError) Error() string {
	// The command without its flags: a --body can be long.
	var words []string
	for _, a := range e.args {
		if strings.HasPrefix(a, "-") {
			break
		}
		words = append(words, a)
	}
	msg := oneLine(e.stderr)
	if msg == "" {
		msg = e.err.Error()
	}
	return fmt.Sprintf("cf %s: %s", strings.Join(words, " "), msg)
}

// oneLine joins the lines cf prints for an error, without the box it draws around an API error
// ("┌ APIError", "│ " in front of each line, "└").
func oneLine(stderr string) string {
	var lines []string
	for _, l := range strings.Split(stderr, "\n") {
		l = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "│"))
		if l == "" || l == "└" || strings.HasPrefix(l, "┌") {
			continue
		}
		lines = append(lines, l)
	}
	return strings.Join(lines, ", ")
}

func (e *cfError) Unwrap() error { return e.err }

// cfNotFound reports whether err is cf saying that what it was asked for does not exist.
//
// cf gives no way to tell this apart other than its text: it exits 1 for every error, a missing
// tunnel as much as a bad flag, and prints the error as a box of text on stderr, not as JSON.
// This matches the status line cf 1.0.0-beta.18 prints, "404 Not Found · HTTP <path>", and may
// need to change with cf. TestCFError holds a sample of it.
func cfNotFound(err error) bool {
	var e *cfError
	return errors.As(err, &e) && strings.Contains(e.stderr, "404 Not Found")
}

// cfJSON runs cf and decodes its output into v.
func cfJSON(ctx context.Context, v any, args ...string) error {
	out, err := readCF(ctx, args...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("cf %s printed what tifa cannot read: %w", strings.Join(args[:min(3, len(args))], " "), err)
	}
	return nil
}

// cfInstallHow is how to get cf, from the page of Cloudflare: https://developers.cloudflare.com/cf/get-started/
const cfInstallHow = "pnpm add --global cf"

// cfNeed says what the user needs to do for cf to be usable: install it when it is not on the
// PATH, log in when it is installed.
func cfNeed() string {
	if !haveCF() {
		return "cf is not installed: " + cfInstallHow + ", then cf auth login"
	}
	return "needs cf logged in: cf auth login"
}

// cfLoggedIn reports whether cf is installed and logged in.
func cfLoggedIn(ctx context.Context) bool {
	if !haveCF() {
		return false
	}
	var who struct {
		Authenticated bool `json:"authenticated"`
	}
	return cfJSON(ctx, &who, "auth", "whoami") == nil && who.Authenticated
}

// cfWrite runs a cf call that changes the account, and does nothing when apply is false: setup
// runs every step once without writing, to plan, and again to apply.
func cfWrite(ctx context.Context, apply bool, args ...string) error {
	if !apply {
		return nil
	}
	_, err := runCF(ctx, args...)
	return err
}

// zoneCandidates lists the names the zone of domain can have, longest first, down to two labels.
func zoneCandidates(domain string) []string {
	var out []string
	labels := strings.Split(domain, ".")
	for i := 0; i+2 <= len(labels); i++ {
		out = append(out, strings.Join(labels[i:], "."))
	}
	return out
}

// cfZone is a zone of the account.
type cfZone struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// findZone returns the zone of the account that holds domain.
func findZone(ctx context.Context, domain string) (cfZone, error) {
	for _, name := range zoneCandidates(domain) {
		var zones []cfZone
		if err := cfJSON(ctx, &zones, "zones", "list", "--name", name); err != nil {
			return cfZone{}, err
		}
		if len(zones) == 1 && zones[0].Name == name {
			return zones[0], nil
		}
	}
	return cfZone{}, &noZoneError{domain}
}

// noZoneError says no zone of the account cf is logged in to holds the domain.
type noZoneError struct{ domain string }

func (e *noZoneError) Error() string {
	return fmt.Sprintf("no zone of the Cloudflare account cf is logged in to holds %s. Either add the domain to that account (https://dash.cloudflare.com/, Add a domain, then change the name servers of the domain at your registrar to the two Cloudflare gives you), or log cf in to the account that has it (cf auth login)", e.domain)
}

type cfTunnel struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	DeletedAt *string `json:"deleted_at"`
}

// ensureTunnel returns the tunnel the server runs, the tunnel called name when the server has
// none (a setup that stopped before the server knew it), or a new remotely managed one. Without
// apply it makes none, and gives an empty id with how "added".
func ensureTunnel(ctx context.Context, known, name string, apply bool) (id, how string, err error) {
	if known != "" {
		var t cfTunnel
		err := cfJSON(ctx, &t, "tunnels", "get", known)
		switch {
		case err == nil && t.DeletedAt == nil:
			return known, "already there", nil
		case err != nil && !cfNotFound(err):
			return "", "", err
		}
	}
	var list []cfTunnel
	if err := cfJSON(ctx, &list, "tunnels", "list", "--name", name, "--is-deleted", "false"); err != nil {
		return "", "", err
	}
	if len(list) == 1 {
		return list[0].ID, "already there", nil
	}
	if len(list) > 1 {
		return "", "", fmt.Errorf("your Cloudflare account has %d tunnels called %s: delete the ones no server runs", len(list), name)
	}
	if !apply {
		return "", "added", nil
	}
	var t cfTunnel
	if err := cfJSON(ctx, &t, "tunnels", "create", "--name", name, "--config-source", "cloudflare"); err != nil {
		return "", "", err
	}
	if t.ID == "" {
		return "", "", errors.New("cf tunnels create gave no tunnel ID")
	}
	return t.ID, "created", nil
}

// deleteTunnel deletes the tunnel. Cloudflare deletes no tunnel that has connections, so the ones
// a stopped cloudflared left behind are cleaned up first.
func deleteTunnel(ctx context.Context, id string) error {
	if _, err := runCF(ctx, "tunnels", "connections", "cleanup", id, "--force"); err != nil {
		return err
	}
	_, err := runCF(ctx, "tunnels", "delete", id, "--force")
	return err
}

// tunnelToken returns the token cloudflared runs the tunnel with. It is a secret: it goes only
// to the server.
func tunnelToken(ctx context.Context, id string) (string, error) {
	out, err := runCF(ctx, "tunnels", "token", "get", id)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(out))
	var s string
	if json.Unmarshal(out, &s) == nil {
		token = s
	}
	if token == "" || strings.ContainsAny(token, " \n\"{") {
		return "", errors.New("cf tunnels token get gave no token tifa can read")
	}
	return token, nil
}

// withRoute returns the ingress rules of a tunnel with hostname going to service: the rule of
// hostname changed or added before the last rule, which matches everything else. ok is false
// when the rules are already so.
func withRoute(ingress []map[string]any, hostname, service string) (out []map[string]any, changed bool) {
	var last map[string]any
	for _, r := range ingress {
		if r["hostname"] == nil && r["path"] == nil {
			last = r // the catch-all
			continue
		}
		if r["hostname"] == hostname && r["path"] == nil {
			if r["service"] != service {
				r = cloneMap(r)
				r["service"] = service
				changed = true
			}
			hostname = "" // found
		}
		out = append(out, r)
	}
	if hostname != "" {
		out = append(out, map[string]any{"hostname": hostname, "service": service})
		changed = true
	}
	if last == nil {
		last = map[string]any{"service": "http_status:404"}
		changed = true
	}
	return append(out, last), changed
}

func cloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// ensureRoute adds the route of hostname to the configuration of the tunnel, keeping its other
// routes and settings.
func ensureRoute(ctx context.Context, id, hostname, service string, apply bool) (string, error) {
	config, ingress, err := tunnelIngress(ctx, id)
	if err != nil {
		return "", err
	}
	ingress, changed := withRoute(ingress, hostname, service)
	if !changed {
		return "already there", nil
	}
	config["ingress"] = ingress
	body, err := json.Marshal(map[string]any{"config": config})
	if err != nil {
		return "", err
	}
	if err := cfWrite(ctx, apply, "tunnels", "config", "update", id, "--body", string(body)); err != nil {
		return "", err
	}
	return "added", nil
}

// withoutRoute returns the ingress rules without the rule of hostname.
func withoutRoute(ingress []map[string]any, hostname string) (out []map[string]any, changed bool) {
	for _, r := range ingress {
		if r["hostname"] == hostname && r["path"] == nil {
			changed = true
			continue
		}
		out = append(out, r)
	}
	return out, changed
}

// tunnelIngress reads the ingress rules of the tunnel and the whole configuration they sit in.
func tunnelIngress(ctx context.Context, id string) (config map[string]any, ingress []map[string]any, err error) {
	var got struct {
		Config map[string]any `json:"config"`
	}
	if err := cfJSON(ctx, &got, "tunnels", "config", "get", id); err != nil && !cfNotFound(err) {
		return nil, nil, err
	}
	config = got.Config
	if config == nil {
		config = map[string]any{}
	}
	if raw, ok := config["ingress"]; ok && raw != nil {
		data, _ := json.Marshal(raw)
		if err := json.Unmarshal(data, &ingress); err != nil {
			return nil, nil, fmt.Errorf("the tunnel has ingress rules tifa cannot read: %w", err)
		}
	}
	return config, ingress, nil
}

// removeRoute takes the route of hostname out of the tunnel, keeping the other routes.
func removeRoute(ctx context.Context, id, hostname string) error {
	config, ingress, err := tunnelIngress(ctx, id)
	if err != nil {
		return err
	}
	ingress, changed := withoutRoute(ingress, hostname)
	if !changed {
		return nil
	}
	config["ingress"] = ingress
	body, err := json.Marshal(map[string]any{"config": config})
	if err != nil {
		return err
	}
	_, err = runCF(ctx, "tunnels", "config", "update", id, "--body", string(body))
	return err
}

// dnsComment starts the comment of the DNS records tifa makes, so it deletes no other.
const dnsComment = "tifa deploy setup: "

// removeDNS deletes the CNAME records of hostname that tifa made for the tunnel, and says how many
// it deleted. With apply false it only counts them.
func removeDNS(ctx context.Context, zone, hostname, target string, apply bool) (int, error) {
	var records []struct {
		ID      string `json:"id"`
		Type    string `json:"type"`
		Content string `json:"content"`
		Comment string `json:"comment"`
	}
	if err := cfJSON(ctx, &records, "dns", "records", "list", "-z", zone, "--name", hostname); err != nil {
		return 0, err
	}
	n := 0
	for _, r := range records {
		if r.Type == "CNAME" && strings.EqualFold(r.Content, target) && strings.HasPrefix(r.Comment, dnsComment) {
			n++
			if err := cfWrite(ctx, apply, "dns", "records", "delete", r.ID, "-z", zone, "--force"); err != nil {
				return n, err
			}
		}
	}
	return n, nil
}

// removeDomain takes away what setup made for host: its rules, and with the tunnel id known its
// DNS record and its route in the tunnel. The route goes last, so a run that stopped halfway finds
// the domain again.
func removeDomain(ctx context.Context, id, host string) error {
	zone, err := findZone(ctx, host)
	if err != nil {
		return err
	}
	if _, err := removeRules(ctx, zone.Name, host, true); err != nil {
		return err
	}
	if id == "" {
		return nil
	}
	if _, err := removeDNS(ctx, zone.Name, host, id+".cfargotunnel.com", true); err != nil {
		return err
	}
	return removeRoute(ctx, id, host)
}

// cfRecord is a DNS record as cf lists it.
type cfRecord struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Content string `json:"content"`
	Proxied bool   `json:"proxied"`
	Meta    struct {
		// OriginWorkerID is the Worker whose custom domain made the record.
		OriginWorkerID string `json:"origin_worker_id"`
		// ReadOnly marks a record that another product of Cloudflare made and manages.
		ReadOnly bool `json:"read_only"`
	} `json:"meta"`
}

// decidesWhere reports whether r decides where hostname points, so that a CNAME cannot be added
// next to it. Cloudflare refuses a CNAME on a name that has an A, AAAA or CNAME record
// (https://developers.cloudflare.com/dns/manage-dns-records/troubleshooting/records-with-same-name/),
// and an NS record below the apex hands the name to other name servers. The other types, such as
// TXT, MX and CAA, share the name with a proxied CNAME, also at the apex, where Cloudflare
// flattens the CNAME (https://developers.cloudflare.com/dns/cname-flattening/).
func decidesWhere(r cfRecord, zone, hostname string) bool {
	switch r.Type {
	case "A", "AAAA", "CNAME":
		return true
	case "NS":
		return !strings.EqualFold(hostname, zone)
	}
	return false
}

// dnsConflict is what keeps ensureDNS from making hostname a proxied CNAME to the tunnel: records
// that decide where it points, or the CNAME to the tunnel without the proxy. Setup leaves them
// alone, and the plan lists the conflict among what the developer has to do.
type dnsConflict struct {
	zone, host string
	records    []cfRecord
	// unproxied says the CNAME to the tunnel is there, with the proxy off.
	unproxied bool
	// worker is the name of the Worker whose custom domain the host is, when cf could tell it.
	worker string
}

func (c *dnsConflict) Error() string {
	var says []string
	if c.unproxied {
		says = append(says, fmt.Sprintf("The DNS record of %s points at the tunnel but is not proxied. Setup does not change the proxy of a record that is there. Turn its proxy on in Cloudflare (DNS, Records), then run setup again", c.host))
	}
	var workerID string
	var mine, managed, other []cfRecord
	for _, r := range c.records {
		switch {
		case r.Meta.OriginWorkerID != "":
			workerID = r.Meta.OriginWorkerID
			mine = append(mine, r)
		case r.Meta.ReadOnly:
			managed = append(managed, r)
		default:
			other = append(other, r)
		}
	}
	if len(mine) > 0 {
		worker, where := "the Worker "+c.worker, c.worker
		if c.worker == "" {
			worker = fmt.Sprintf("the Worker with the ID %s (cf workers scripts search --id %[1]s prints its name)", workerID)
			where = "the Worker"
		}
		says = append(says, fmt.Sprintf("%s is a custom domain of %s, and Cloudflare made its %s, which a CNAME cannot share the name with. Setup never removes a domain from a Worker. Remove the domain from the Worker in the Cloudflare dashboard (Workers & Pages, %s, Settings, Domains & Routes), then run setup again",
			c.host, worker, recordsText(mine), where))
	}
	if len(managed) > 0 {
		says = append(says, fmt.Sprintf("%s has the read-only %s, which another product of Cloudflare made for the name. Remove the domain from that product in the Cloudflare dashboard, then run setup again",
			c.host, recordsText(managed)))
	}
	if len(other) > 0 {
		var cmds []string
		for _, r := range other {
			cmds = append(cmds, fmt.Sprintf("cf dns records delete %s -z %s", r.ID, c.zone))
		}
		says = append(says, fmt.Sprintf("%s has the %s in Cloudflare, which decides where the name points, so the CNAME of the tunnel cannot be added. Setup leaves records it did not make alone. Delete %s (%s), then run setup again",
			c.host, recordsText(other), pick(len(other) == 1, "it", "them"), strings.Join(cmds, ", ")))
	}
	return strings.Join(says, ". ")
}

// recordsText names records by type and content: "record A 192.0.2.1", "records A 192.0.2.1 and
// AAAA 2001:db8::1".
func recordsText(records []cfRecord) string {
	parts := make([]string, len(records))
	for i, r := range records {
		parts[i] = r.Type + " " + r.Content
	}
	if len(parts) == 1 {
		return "record " + parts[0]
	}
	return "records " + strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}

// workerName reads the name of a Worker from its ID, for the item of a conflict. Empty when cf
// cannot tell it: the item then gives the ID, and the plan does not fail for a name.
func workerName(ctx context.Context, id string) string {
	var found []struct {
		ID         string `json:"id"`
		ScriptName string `json:"script_name"`
	}
	if err := cfJSON(ctx, &found, "workers", "scripts", "search", "--id", id); err != nil {
		return ""
	}
	for _, w := range found {
		if w.ID == id {
			return w.ScriptName
		}
	}
	return ""
}

// ensureDNS makes hostname a proxied CNAME to target. Records of hostname that decide where it
// points are left alone, and it returns a *dnsConflict. Without target, while the tunnel is not
// made yet, it only reports that conflict.
func ensureDNS(ctx context.Context, zone, hostname, target, app string, apply bool) (string, error) {
	var records []cfRecord
	if err := cfJSON(ctx, &records, "dns", "records", "list", "-z", zone, "--name", hostname); err != nil {
		return "", err
	}
	// Every record is looked at before deciding: a record in the way stays one next to the CNAME of
	// the tunnel too.
	conflict := &dnsConflict{zone: zone, host: hostname}
	there := false
	for _, r := range records {
		switch {
		case target != "" && r.Type == "CNAME" && strings.EqualFold(r.Content, target):
			there = true
			conflict.unproxied = !r.Proxied
		case decidesWhere(r, zone, hostname):
			conflict.records = append(conflict.records, r)
		}
	}
	if conflict.unproxied || len(conflict.records) > 0 {
		for _, r := range conflict.records {
			if r.Meta.OriginWorkerID != "" {
				conflict.worker = workerName(ctx, r.Meta.OriginWorkerID)
				break
			}
		}
		return "", conflict
	}
	if there {
		return "already there", nil
	}
	if target == "" {
		if apply {
			return "", errors.New("the DNS record of " + hostname + " needs the tunnel, which is not made yet")
		}
		return "added", nil
	}
	body, _ := json.Marshal(map[string]any{"type": "CNAME", "name": hostname, "content": target, "proxied": true, "ttl": 1,
		"comment": dnsComment + app})
	if err := cfWrite(ctx, apply, "dns", "records", "create", "-z", zone, "--body", string(body)); err != nil {
		return "", err
	}
	return "added", nil
}

// cfRule is a rule of a ruleset as setup writes it, and as cf reads it back.
type cfRule struct {
	ID               string         `json:"id,omitempty"`
	Description      string         `json:"description"`
	Expression       string         `json:"expression"`
	Action           string         `json:"action"`
	ActionParameters map[string]any `json:"action_parameters"`
	Enabled          bool           `json:"enabled"`
}

// sameRule reports whether a rule read back from cf does what want does.
func sameRule(have, want cfRule) bool {
	norm := func(m map[string]any) any {
		data, _ := json.Marshal(m)
		var v any
		_ = json.Unmarshal(data, &v)
		return v
	}
	return have.Expression == want.Expression && have.Action == want.Action && have.Enabled == want.Enabled &&
		reflect.DeepEqual(norm(have.ActionParameters), norm(want.ActionParameters))
}

// ruleSet is the rules setup keeps in one phase of the zone for a host name.
type ruleSet struct {
	what  string // what the rules do, for the output
	phase string
	rules []cfRule
}

// hostRules are the rules for hostname, from docs/build-and-deploy/deploy-proxy.md: cache what the Cache-Control of the
// app allows and nothing without one, never cache /__tifa/ or the navigation data (?_tifa=), and
// turn off the features that write into the HTML. Each rule names the host, so the other sites of
// the zone keep their settings.
func hostRules(hostname string) []ruleSet {
	host := strconv.Quote(hostname)
	skip := `(starts_with(http.request.uri.path, "/__tifa/") or http.request.uri.query contains "_tifa=")`
	prefix := rulePrefix(hostname)
	return []ruleSet{
		{what: "cache rules", phase: "http_request_cache_settings", rules: []cfRule{
			{
				Description: prefix + "cache what Cache-Control allows",
				Expression:  "(http.host eq " + host + " and not " + skip + ")",
				Action:      "set_cache_settings",
				ActionParameters: map[string]any{
					"cache":    true,
					"edge_ttl": map[string]any{"mode": "bypass_by_default"},
					// Without it the Browser Cache TTL of the zone, 4 hours by default, replaces the
					// max-age=0 and no-cache of what the edge keeps, and browsers hold a page with
					// Cache or a public file that long, where no purge reaches.
					"browser_ttl": map[string]any{"mode": "respect_origin"},
				},
				Enabled: true,
			},
			{
				Description:      prefix + "never cache /__tifa/ and navigation data",
				Expression:       "(http.host eq " + host + " and " + skip + ")",
				Action:           "set_cache_settings",
				ActionParameters: map[string]any{"cache": false},
				Enabled:          true,
			},
		}},
		{what: "HTML rewriting off", phase: "http_config_settings", rules: []cfRule{
			{
				Description: prefix + "leave the HTML alone",
				Expression:  "(http.host eq " + host + ")",
				Action:      "set_config",
				ActionParameters: map[string]any{
					"rocket_loader":     false,
					"email_obfuscation": false,
					"fonts":             false,
					"disable_zaraz":     true,
					"disable_rum":       true,
				},
				Enabled: true,
			},
		}},
	}
}

// ensureRules puts the rules of rs into the entry point ruleset of its phase, matched by their
// descriptions: missing ones are added at the end, changed ones are updated, and the other rules
// of the ruleset stay as they are.
func ensureRules(ctx context.Context, zone string, rs ruleSet, apply bool) (string, error) {
	var entry struct {
		ID    string   `json:"id"`
		Rules []cfRule `json:"rules"`
	}
	err := cfJSON(ctx, &entry, "rulesets", "entrypoint", "get", rs.phase, "-z", zone)
	if cfNotFound(err) {
		body, _ := json.Marshal(map[string]any{"rules": rs.rules})
		if err := cfWrite(ctx, apply, "rulesets", "entrypoint", "replace", rs.phase, "-z", zone, "--body", string(body)); err != nil {
			return "", err
		}
		return "added", nil
	}
	if err != nil {
		return "", err
	}
	how := "already there"
	for _, want := range rs.rules {
		body, _ := json.Marshal(want)
		i := -1
		for j, have := range entry.Rules {
			if have.Description == want.Description {
				i = j
			}
		}
		switch {
		case i < 0:
			if err := cfWrite(ctx, apply, "rulesets", "rules", "create", entry.ID, "-z", zone, "--body", string(body)); err != nil {
				return "", err
			}
			how = "added"
		case !sameRule(entry.Rules[i], want):
			if err := cfWrite(ctx, apply, "rulesets", "rules", "update", entry.Rules[i].ID, "--ruleset-id", entry.ID, "-z", zone, "--body", string(body)); err != nil {
				return "", err
			}
			if how == "already there" {
				how = "updated"
			}
		}
	}
	return how, nil
}

// rulePrefix starts the description of every rule tifa makes for a host name.
func rulePrefix(hostname string) string { return "tifa deploy: " + hostname + ": " }

// removeRules deletes the rules of hostname that tifa made, in the phases it uses, and says how
// many it deleted. With apply false it only counts them.
func removeRules(ctx context.Context, zone, hostname string, apply bool) (int, error) {
	n := 0
	for _, rs := range hostRules(hostname) {
		var entry struct {
			ID    string   `json:"id"`
			Rules []cfRule `json:"rules"`
		}
		err := cfJSON(ctx, &entry, "rulesets", "entrypoint", "get", rs.phase, "-z", zone)
		if cfNotFound(err) {
			continue
		}
		if err != nil {
			return n, err
		}
		for _, r := range entry.Rules {
			if strings.HasPrefix(r.Description, rulePrefix(hostname)) {
				n++
				if err := cfWrite(ctx, apply, "rulesets", "rules", "delete", r.ID, "--ruleset-id", entry.ID, "-z", zone, "--force"); err != nil {
					return n, err
				}
			}
		}
	}
	return n, nil
}
