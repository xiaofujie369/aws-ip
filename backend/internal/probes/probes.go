package probes

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/example/aws-auto-ip-recovery/backend/internal/domain"
	"github.com/google/uuid"
)

type Runner struct {
	DB                        *sql.DB
	AllowPrivate, ICMPEnabled bool
}

func Aggregate(results []domain.ProbeResult, p domain.Policy) domain.Decision {
	d := domain.Decision{}
	sources := map[string]bool{}
	for _, r := range results {
		if !r.Available {
			d.UnavailableWeight += r.Weight
			continue
		}
		if r.Success {
			d.SuccessWeight += r.Weight
		} else {
			d.FailureWeight += r.Weight
			sources[r.Source] = true
			if r.Required {
				d.RequiredFailed = true
			}
		}
	}
	available := d.SuccessWeight + d.FailureWeight
	if available == 0 {
		d.Reason = "no probe sources available"
		return d
	}
	d.FailureRatio = d.FailureWeight / available
	d.FailedSources = len(sources)
	d.Failed = d.FailureRatio > p.MinimumFailureRatio && d.FailedSources >= p.MinimumFailedProbeSources
	if d.RequiredFailed {
		d.Failed = true
	}
	d.Healthy = !d.Failed && d.SuccessWeight > 0
	if d.Failed {
		d.Reason = "weighted probe quorum failed"
	} else if d.Healthy {
		d.Reason = "probe quorum healthy"
	}
	return d
}

func (r *Runner) RunAll(ctx context.Context, i domain.Instance, defs []domain.ProbeDefinition) ([]domain.ProbeResult, domain.Decision) {
	results := make([]domain.ProbeResult, len(defs))
	var wg sync.WaitGroup
	for n, d := range defs {
		wg.Add(1)
		go func(n int, d domain.ProbeDefinition) { defer wg.Done(); results[n] = r.Run(ctx, i, d) }(n, d)
	}
	wg.Wait()
	return results, Aggregate(results, i.Policy)
}
func (r *Runner) Run(ctx context.Context, i domain.Instance, d domain.ProbeDefinition) domain.ProbeResult {
	res := domain.ProbeResult{ProbeID: d.ID, Source: d.SourceType + ":" + d.SourceRef, Required: d.Required, Weight: d.Weight, Available: true, CheckedAt: time.Now().UTC()}
	if d.SourceType == "agent" {
		return r.remote(ctx, i, d, res)
	}
	timeout := seconds(d.Config, "timeout_seconds", 8)
	cctx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	start := time.Now()
	var e error
	switch strings.ToLower(d.Type) {
	case "tcp":
		e = r.tcp(cctx, targetHost(i, d.Config), intValue(d.Config, "port", 443))
	case "tls":
		e = r.tls(cctx, targetHost(i, d.Config), intValue(d.Config, "port", 443), stringValue(d.Config, "server_name"), boolValue(d.Config, "verify_certificate", true))
	case "http", "https":
		if strings.EqualFold(d.Type, "https") {
			d.Config["https"] = true
		}
		res.HTTPStatus, e = r.http(cctx, i, d.Config)
	case "dns":
		res.ResolvedIP, e = r.dns(cctx, targetHost(i, d.Config), stringValue(d.Config, "expected_ip"))
	case "icmp":
		e = r.icmp(cctx, targetHost(i, d.Config))
	default:
		e = fmt.Errorf("unsupported probe type %q", d.Type)
	}
	res.LatencyMS = time.Since(start).Milliseconds()
	if e != nil {
		res.Success = false
		res.ErrorCategory = classify(e)
		res.ErrorMessage = safeError(e)
		if res.ErrorCategory == "probe_unavailable" {
			res.Available = false
		}
	} else {
		res.Success = true
	}
	return res
}
func (r *Runner) tcp(ctx context.Context, host string, port int) error {
	if e := r.safe(ctx, host); e != nil {
		return e
	}
	d := net.Dialer{}
	c, e := d.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if e == nil {
		c.Close()
	}
	return e
}
func (r *Runner) tls(ctx context.Context, host string, port int, sni string, verify bool) error {
	if e := r.safe(ctx, host); e != nil {
		return e
	}
	if sni == "" {
		sni = host
	}
	d := net.Dialer{}
	c, e := tls.DialWithDialer(&d, "tcp", net.JoinHostPort(host, strconv.Itoa(port)), &tls.Config{ServerName: sni, InsecureSkipVerify: !verify, MinVersion: tls.VersionTLS12})
	if e == nil {
		c.Close()
	}
	return e
}
func (r *Runner) http(ctx context.Context, i domain.Instance, cfg map[string]any) (int, error) {
	raw := stringValue(cfg, "url")
	if raw == "" {
		scheme := "http"
		defaultPort := 80
		if boolValue(cfg, "https", false) {
			scheme = "https"
			defaultPort = 443
		}
		raw = fmt.Sprintf("%s://%s:%d%s", scheme, targetHost(i, cfg), intValue(cfg, "port", defaultPort), stringValue(cfg, "path"))
	}
	u, e := url.Parse(raw)
	if e != nil {
		return 0, e
	}
	if e = r.safe(ctx, u.Hostname()); e != nil {
		return 0, e
	}
	req, e := http.NewRequestWithContext(ctx, stringDefault(cfg, "method", "GET"), u.String(), nil)
	if e != nil {
		return 0, e
	}
	client := http.Client{CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		if boolValue(cfg, "follow_redirects", true) {
			return nil
		}
		return http.ErrUseLastResponse
	}}
	resp, e := client.Do(req)
	if e != nil {
		return 0, e
	}
	defer resp.Body.Close()
	expected := intSlice(cfg, "expected_status_codes")
	if len(expected) == 0 {
		expected = []int{200, 204}
	}
	ok := false
	for _, v := range expected {
		if resp.StatusCode == v {
			ok = true
		}
	}
	if !ok {
		return resp.StatusCode, fmt.Errorf("http status mismatch: %d", resp.StatusCode)
	}
	body, e := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if e != nil {
		return resp.StatusCode, e
	}
	if want := stringValue(cfg, "expected_body_contains"); want != "" && !strings.Contains(string(body), want) {
		return resp.StatusCode, errors.New("body mismatch")
	}
	if pattern := stringValue(cfg, "expected_body_regex"); pattern != "" {
		re, e := regexp.Compile(pattern)
		if e != nil {
			return resp.StatusCode, e
		}
		if !re.Match(body) {
			return resp.StatusCode, errors.New("body mismatch")
		}
	}
	return resp.StatusCode, nil
}
func (r *Runner) dns(ctx context.Context, host, want string) (string, error) {
	ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if e != nil {
		return "", e
	}
	if len(ips) == 0 {
		return "", errors.New("dns returned no addresses")
	}
	got := ips[0].String()
	if want != "" {
		for _, ip := range ips {
			if ip.String() == want {
				return want, nil
			}
		}
		return got, fmt.Errorf("dns mismatch: expected %s", want)
	}
	return got, nil
}
func (r *Runner) icmp(ctx context.Context, host string) error {
	if !r.ICMPEnabled {
		return errors.New("probe unavailable: ICMP is disabled")
	}
	if e := r.safe(ctx, host); e != nil {
		return e
	}
	args := []string{"-c", "1", "-W", "3", host}
	if runtime.GOOS == "windows" {
		args = []string{"-n", "1", "-w", "3000", host}
	}
	return exec.CommandContext(ctx, "ping", args...).Run()
}
func (r *Runner) safe(ctx context.Context, host string) error {
	ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if e != nil {
		return e
	}
	for _, ip := range ips {
		a, e := netip.ParseAddr(ip.String())
		if e != nil {
			return e
		}
		if !r.AllowPrivate && (a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsUnspecified() || a.IsMulticast() || a.String() == "169.254.169.254") {
			return errors.New("target blocked by SSRF policy")
		}
	}
	return nil
}
func (r *Runner) remote(ctx context.Context, i domain.Instance, d domain.ProbeDefinition, res domain.ProbeResult) domain.ProbeResult {
	if r.DB == nil {
		res.Available = false
		res.ErrorCategory = "probe_unavailable"
		res.ErrorMessage = "remote agent database is unavailable"
		return res
	}
	task := uuid.NewString()
	payload, _ := json.Marshal(map[string]any{"target": targetHost(i, d.Config), "type": d.Type, "config": d.Config})
	_, e := r.DB.ExecContext(ctx, "INSERT INTO probe_tasks(id,agent_id,probe_definition_id,payload_json,status,created_at) VALUES(?,?,?,?,'queued',UTC_TIMESTAMP(6))", task, d.SourceRef, d.ID, string(payload))
	if e != nil {
		res.Available = false
		res.ErrorCategory = "probe_unavailable"
		res.ErrorMessage = safeError(e)
		return res
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		var status string
		var raw sql.NullString
		e = r.DB.QueryRowContext(ctx, "SELECT status,result_json FROM probe_tasks WHERE id=?", task).Scan(&status, &raw)
		if e == nil && status == "completed" && raw.Valid {
			var agent struct {
				Success, Available                      bool
				LatencyMS                               int64 `json:"latency_ms"`
				ResolvedIP, ErrorCategory, ErrorMessage string
				HTTPStatus                              int
			}
			if json.Unmarshal([]byte(raw.String), &agent) == nil {
				res.Success = agent.Success
				res.Available = agent.Available
				res.LatencyMS = agent.LatencyMS
				res.ResolvedIP = agent.ResolvedIP
				res.HTTPStatus = agent.HTTPStatus
				res.ErrorCategory = agent.ErrorCategory
				res.ErrorMessage = agent.ErrorMessage
			}
			return res
		}
		select {
		case <-ctx.Done():
			res.Available = false
			res.ErrorCategory = "probe_unavailable"
			res.ErrorMessage = "remote probe timed out"
			return res
		case <-ticker.C:
		}
	}
}

func targetHost(i domain.Instance, c map[string]any) string {
	mode := stringValue(c, "target_mode")
	if mode == "current_ip" || stringValue(c, "host") == "" {
		return i.CurrentIP
	}
	return stringValue(c, "host")
}
func classify(e error) string {
	s := strings.ToLower(e.Error())
	switch {
	case strings.Contains(s, "probe unavailable"):
		return "probe_unavailable"
	case strings.Contains(s, "deadline"), strings.Contains(s, "timeout"):
		return "timeout"
	case strings.Contains(s, "refused"):
		return "connection_refused"
	case strings.Contains(s, "no such host"), strings.Contains(s, "dns"):
		return "dns_failure"
	case strings.Contains(s, "tls"), strings.Contains(s, "certificate"):
		return "tls_failure"
	case strings.Contains(s, "status mismatch"):
		return "http_status_mismatch"
	case strings.Contains(s, "body mismatch"):
		return "body_mismatch"
	case strings.Contains(s, "unreachable"):
		return "network_unreachable"
	default:
		return "internal_error"
	}
}
func safeError(e error) string {
	s := e.Error()
	if len(s) > 500 {
		s = s[:500]
	}
	return s
}
func stringValue(m map[string]any, k string) string { v, _ := m[k].(string); return v }
func stringDefault(m map[string]any, k, d string) string {
	if v := stringValue(m, k); v != "" {
		return v
	}
	return d
}
func boolValue(m map[string]any, k string, d bool) bool {
	v, ok := m[k].(bool)
	if !ok {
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
func seconds(m map[string]any, k string, d int) int { return intValue(m, k, d) }
func intSlice(m map[string]any, k string) []int {
	raw, ok := m[k].([]any)
	if !ok {
		return nil
	}
	out := make([]int, 0, len(raw))
	for _, x := range raw {
		if v, ok := x.(float64); ok {
			out = append(out, int(v))
		}
	}
	return out
}
