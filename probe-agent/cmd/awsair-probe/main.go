package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var version = "dev"

type task struct {
	ID, Target, Type string
	Config           map[string]any
}
type result struct {
	Success       bool      `json:"success"`
	Available     bool      `json:"available"`
	LatencyMS     int64     `json:"latency_ms"`
	ResolvedIP    string    `json:"resolved_ip,omitempty"`
	HTTPStatus    int       `json:"http_status,omitempty"`
	ErrorCategory string    `json:"error_category,omitempty"`
	ErrorMessage  string    `json:"error_message,omitempty"`
	CheckedAt     time.Time `json:"checked_at"`
}
type agent struct {
	controller, token string
	allowed           map[int]bool
	client            *http.Client
	allowPrivate      bool
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	a, e := load()
	if e != nil {
		slog.Error("invalid configuration", "error", e)
		os.Exit(1)
	}
	go health(ctx)
	if e = a.run(ctx); e != nil && ctx.Err() == nil {
		slog.Error("agent stopped", "error", e)
		os.Exit(1)
	}
}
func load() (*agent, error) {
	controller := strings.TrimRight(os.Getenv("CONTROLLER_URL"), "/")
	token := os.Getenv("PROBE_TOKEN")
	if controller == "" || token == "" {
		return nil, errors.New("CONTROLLER_URL and PROBE_TOKEN are required")
	}
	ports := map[int]bool{}
	for _, p := range strings.Split(env("ALLOWED_PORTS", "80,443,8443"), ",") {
		n, e := strconv.Atoi(strings.TrimSpace(p))
		if e != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("invalid allowed port %q", p)
		}
		ports[n] = true
	}
	return &agent{controller: controller, token: token, allowed: ports, allowPrivate: env("ALLOW_PRIVATE_TARGETS", "false") == "true", client: &http.Client{Timeout: 35 * time.Second}}, nil
}
func (a *agent) run(ctx context.Context) error {
	ticker := time.NewTicker(durationEnv("POLL_INTERVAL", 5*time.Second))
	defer ticker.Stop()
	for {
		if e := a.poll(ctx); e != nil {
			slog.Warn("poll failed", "error", e)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
func (a *agent) poll(ctx context.Context) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, a.controller+"/api/v1/agent/tasks", nil)
	a.headers(req)
	resp, e := a.client.Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("controller HTTP %d", resp.StatusCode)
	}
	var tasks []task
	if e = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&tasks); e != nil {
		return e
	}
	for _, t := range tasks {
		r := a.execute(ctx, t)
		if e = a.submit(ctx, t.ID, r); e != nil {
			slog.Warn("result submit failed", "task_id", t.ID, "error", e)
		}
	}
	return nil
}
func (a *agent) execute(parent context.Context, t task) result {
	timeout := time.Duration(intValue(t.Config, "timeout_seconds", 8)) * time.Second
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	r := result{Available: true, CheckedAt: time.Now().UTC()}
	start := time.Now()
	var e error
	switch t.Type {
	case "tcp":
		e = a.tcp(ctx, t.Target, intValue(t.Config, "port", 443))
	case "tls":
		e = a.tls(ctx, t.Target, intValue(t.Config, "port", 443), stringValue(t.Config, "server_name"), boolValue(t.Config, "verify_certificate", true))
	case "http", "https":
		if t.Type == "https" {
			t.Config["https"] = true
		}
		r.HTTPStatus, e = a.http(ctx, t.Target, t.Config)
	case "dns":
		r.ResolvedIP, e = a.dns(ctx, t.Target, stringValue(t.Config, "expected_ip"))
	default:
		e = fmt.Errorf("unsupported task type %q", t.Type)
	}
	r.LatencyMS = time.Since(start).Milliseconds()
	r.Success = e == nil
	if e != nil {
		r.ErrorMessage = safe(e)
		r.ErrorCategory = classify(e)
	}
	return r
}
func (a *agent) tcp(ctx context.Context, host string, port int) error {
	if !a.allowed[port] {
		return errors.New("port is not allowed")
	}
	if e := a.safe(ctx, host); e != nil {
		return e
	}
	c, e := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if e == nil {
		c.Close()
	}
	return e
}
func (a *agent) tls(ctx context.Context, host string, port int, sni string, verify bool) error {
	if !a.allowed[port] {
		return errors.New("port is not allowed")
	}
	if e := a.safe(ctx, host); e != nil {
		return e
	}
	if sni == "" {
		sni = host
	}
	c, e := tls.DialWithDialer(&net.Dialer{}, "tcp", net.JoinHostPort(host, strconv.Itoa(port)), &tls.Config{ServerName: sni, InsecureSkipVerify: !verify, MinVersion: tls.VersionTLS12})
	if e == nil {
		c.Close()
	}
	return e
}
func (a *agent) http(ctx context.Context, target string, cfg map[string]any) (int, error) {
	raw := stringValue(cfg, "url")
	if raw == "" {
		scheme := "http"
		defaultPort := 80
		if boolValue(cfg, "https", false) {
			scheme = "https"
			defaultPort = 443
		}
		raw = scheme + "://" + net.JoinHostPort(target, strconv.Itoa(intValue(cfg, "port", defaultPort))) + stringValue(cfg, "path")
	}
	u, e := url.Parse(raw)
	if e != nil {
		return 0, e
	}
	port := intValue(cfg, "port", 80)
	if u.Port() != "" {
		port, _ = strconv.Atoi(u.Port())
	} else if u.Scheme == "https" {
		port = 443
	}
	if !a.allowed[port] {
		return 0, errors.New("port is not allowed")
	}
	if e = a.safe(ctx, u.Hostname()); e != nil {
		return 0, e
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	resp, e := a.client.Do(req)
	if e != nil {
		return 0, e
	}
	defer resp.Body.Close()
	expected := intValue(cfg, "expected_status", 200)
	if resp.StatusCode != expected {
		return resp.StatusCode, fmt.Errorf("http status mismatch: %d", resp.StatusCode)
	}
	return resp.StatusCode, nil
}
func (a *agent) dns(ctx context.Context, host, want string) (string, error) {
	ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if e != nil {
		return "", e
	}
	if len(ips) == 0 {
		return "", errors.New("dns returned no addresses")
	}
	for _, ip := range ips {
		if want == "" || ip.String() == want {
			return ip.String(), nil
		}
	}
	return ips[0].String(), errors.New("dns mismatch")
}
func (a *agent) safe(ctx context.Context, host string) error {
	ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if e != nil {
		return e
	}
	for _, ip := range ips {
		x, _ := netip.ParseAddr(ip.String())
		if !a.allowPrivate && (x.IsPrivate() || x.IsLoopback() || x.IsLinkLocalUnicast() || x.IsUnspecified() || x.IsMulticast() || x.String() == "169.254.169.254") {
			return errors.New("target blocked by safety policy")
		}
	}
	return nil
}
func (a *agent) submit(ctx context.Context, id string, r result) error {
	b, _ := json.Marshal(r)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, a.controller+"/api/v1/agent/tasks/"+id+"/result", bytes.NewReader(b))
	a.headers(req)
	req.Header.Set("Content-Type", "application/json")
	resp, e := a.client.Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	if resp.StatusCode != 204 {
		return fmt.Errorf("controller HTTP %d", resp.StatusCode)
	}
	return nil
}
func (a *agent) headers(r *http.Request) {
	r.Header.Set("Authorization", "Bearer "+a.token)
	r.Header.Set("X-Probe-Version", version)
}
func health(ctx context.Context) {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"ok"}`)
	})
	srv := http.Server{Addr: env("HEALTH_BIND", "0.0.0.0:8090"), Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(c)
	}()
	_ = srv.ListenAndServe()
}
func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
func durationEnv(k string, d time.Duration) time.Duration {
	v, e := time.ParseDuration(os.Getenv(k))
	if e != nil {
		return d
	}
	return v
}
func intValue(m map[string]any, k string, d int) int {
	v, ok := m[k].(float64)
	if !ok {
		return d
	}
	return int(v)
}
func stringValue(m map[string]any, k string) string { v, _ := m[k].(string); return v }
func boolValue(m map[string]any, k string, d bool) bool {
	v, ok := m[k].(bool)
	if !ok {
		return d
	}
	return v
}
func safe(e error) string {
	s := e.Error()
	if len(s) > 500 {
		s = s[:500]
	}
	return s
}
func classify(e error) string {
	s := strings.ToLower(e.Error())
	if strings.Contains(s, "timeout") || strings.Contains(s, "deadline") {
		return "timeout"
	}
	if strings.Contains(s, "refused") {
		return "connection_refused"
	}
	if strings.Contains(s, "dns") || strings.Contains(s, "no such host") {
		return "dns_failure"
	}
	if strings.Contains(s, "tls") || strings.Contains(s, "certificate") {
		return "tls_failure"
	}
	if strings.Contains(s, "status mismatch") {
		return "http_status_mismatch"
	}
	return "internal_error"
}
