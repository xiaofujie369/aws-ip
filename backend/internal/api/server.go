package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/example/aws-auto-ip-recovery/backend/internal/config"
	"github.com/example/aws-auto-ip-recovery/backend/internal/probes"
	"github.com/example/aws-auto-ip-recovery/backend/internal/providers"
	"github.com/example/aws-auto-ip-recovery/backend/internal/security"
	"github.com/example/aws-auto-ip-recovery/backend/internal/store"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type Server struct {
	Config     config.Config
	Store      *store.Store
	Vault      *security.Vault
	AWS        providers.AWSFactory
	Cloudflare providers.CloudflareFactory
	Probes     *probes.Runner
	Log        *slog.Logger
}
type principal struct {
	ID, Email, Role, AuthType string
	Scopes                    []string
	CSRFHash                  string
}
type contextKey string

const principalKey contextKey = "principal"

func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(s.recoverer, s.requestID, s.securityHeaders, s.accessLog)
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { jsonOut(w, 200, map[string]any{"status": "ok"}) })
	r.Get("/readyz", s.ready)
	r.Handle("/metrics", promhttp.Handler())
	r.Get("/api/v1/system/version", s.version)
	r.Post("/api/v1/auth/login", s.login)
	r.Route("/api/v1/agent", func(r chi.Router) {
		r.Use(s.agentAuth)
		r.Get("/tasks", s.agentTasks)
		r.Post("/tasks/{id}/result", s.agentResult)
		r.Get("/health", func(w http.ResponseWriter, _ *http.Request) { jsonOut(w, 200, map[string]any{"status": "ok"}) })
	})
	r.Route("/api/v1", func(r chi.Router) {
		r.Use(s.authenticate, s.tokenScope, s.csrf)
		r.Get("/auth/me", s.me)
		r.Post("/auth/logout", s.logout)
		r.Post("/auth/change-password", s.changePassword)
		r.Get("/auth/sessions", s.sessions)
		r.Delete("/auth/sessions/{id}", s.revokeSession)
		r.Get("/dashboard", s.dashboard)
		r.Get("/instances", s.listInstances)
		r.Post("/instances", s.ownerOperator(s.createInstance))
		r.Get("/instances/{id}", s.getInstance)
		r.Put("/instances/{id}", s.ownerOperator(s.updateInstance))
		r.Delete("/instances/{id}", s.owner(s.deleteInstance))
		r.Post("/instances/{id}/preflight", s.ownerOperator(s.preflight))
		r.Post("/instances/{id}/check", s.ownerOperator(s.checkNow))
		r.Post("/instances/{id}/recover", s.ownerOperator(s.recoverNow))
		r.Post("/instances/{id}/start", s.ownerOperator(s.startStop(true)))
		r.Post("/instances/{id}/stop", s.ownerOperator(s.startStop(false)))
		r.Post("/instances/{id}/sync-dns", s.ownerOperator(s.syncDNS))
		r.Get("/instances/{id}/checks", s.history("check_rounds", "instance_id"))
		r.Get("/instances/{id}/probe-results", s.history("probe_results", "instance_id"))
		r.Get("/instances/{id}/recoveries", s.history("recovery_jobs", "instance_id"))
		r.Get("/instances/{id}/probes", s.instanceChildren("probe_definitions"))
		r.Post("/instances/{id}/probes", s.ownerOperator(s.createProbe))
		r.Put("/probes/{id}", s.ownerOperator(s.updateProbe))
		r.Delete("/probes/{id}", s.ownerOperator(s.deleteProbe))
		r.Get("/instances/{id}/dns-bindings", s.instanceChildren("dns_bindings"))
		r.Post("/instances/{id}/dns-bindings", s.ownerOperator(s.createDNS))
		r.Put("/dns-bindings/{id}", s.ownerOperator(s.updateDNS))
		r.Delete("/dns-bindings/{id}", s.ownerOperator(s.deleteDNS))
		r.Get("/recoveries/{id}", s.getRecovery)
		r.Get("/recoveries/{id}/events", s.recoveryEvents)
		r.Get("/recoveries/{id}/stream", s.recoveryStream)
		r.Get("/aws-accounts", s.listAWSAccounts)
		r.Post("/aws-accounts", s.owner(s.createAWSAccount))
		r.Put("/aws-accounts/{id}", s.owner(s.updateAWSAccount))
		r.Delete("/aws-accounts/{id}", s.owner(s.deleteAWSAccount))
		r.Post("/aws-accounts/{id}/test", s.owner(s.testAWSAccount))
		r.Get("/aws-accounts/{id}/discover", s.ownerOperator(s.discoverAWS))
		r.Get("/cloudflare-accounts", s.listCFAccounts)
		r.Post("/cloudflare-accounts", s.owner(s.createCFAccount))
		r.Put("/cloudflare-accounts/{id}", s.owner(s.updateCFAccount))
		r.Delete("/cloudflare-accounts/{id}", s.owner(s.deleteCFAccount))
		r.Post("/cloudflare-accounts/{id}/test", s.owner(s.testCFAccount))
		r.Get("/probe-agents", s.listProbeAgents)
		r.Post("/probe-agents", s.owner(s.createProbeAgent))
		r.Delete("/probe-agents/{id}", s.owner(s.deleteProbeAgent))
		r.Get("/notification-channels", s.listNotifications)
		r.Post("/notification-channels", s.owner(s.createNotification))
		r.Delete("/notification-channels/{id}", s.owner(s.deleteNotification))
		r.Get("/users", s.owner(s.listUsers))
		r.Post("/users", s.owner(s.createUser))
		r.Put("/users/{id}", s.owner(s.updateUser))
		r.Post("/api-tokens", s.ownerOperator(s.createAPIToken))
		r.Get("/api-tokens", s.listAPITokens)
		r.Delete("/api-tokens/{id}", s.ownerOperator(s.deleteAPIToken))
		r.Get("/audit-logs", s.ownerOperator(s.auditLogs))
		r.Get("/configuration/export", s.owner(s.exportConfiguration))
		r.Post("/configuration/import/preview", s.owner(s.previewConfiguration))
		r.Post("/configuration/import", s.owner(s.importConfiguration))
		r.Get("/system/health", s.ready)
	})
	return http.MaxBytesHandler(r, 2<<20)
}

func (s *Server) requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-ID")
		if id == "" {
			id = uuid.NewString()
		}
		w.Header().Set("X-Request-ID", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), contextKey("request_id"), id)))
	})
}
func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		next.ServeHTTP(w, r)
	})
}
func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		s.Log.Info("http request", "request_id", r.Context().Value(contextKey("request_id")), "method", r.Method, "path", r.URL.Path, "remote_ip", clientIP(r), "duration_ms", time.Since(start).Milliseconds())
	})
}
func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				s.Log.Error("panic recovered", "panic", v)
				apiError(w, 500, "internal_error", "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p principal
		auth := r.Header.Get("Authorization")
		if strings.HasPrefix(auth, "Bearer ") {
			hash := security.HashToken(strings.TrimSpace(strings.TrimPrefix(auth, "Bearer ")))
			var scopes []byte
			var expires sql.NullTime
			e := s.Store.DB.QueryRowContext(r.Context(), `SELECT t.user_id,u.email,u.role,t.scopes,t.expires_at FROM api_tokens t JOIN users u ON u.id=t.user_id WHERE t.token_hash=? AND t.revoked_at IS NULL AND u.is_active=TRUE`, hash).Scan(&p.ID, &p.Email, &p.Role, &scopes, &expires)
			if e == nil && (!expires.Valid || expires.Time.After(time.Now())) {
				_ = json.Unmarshal(scopes, &p.Scopes)
				p.AuthType = "token"
				_, _ = s.Store.DB.ExecContext(r.Context(), "UPDATE api_tokens SET last_used_at=UTC_TIMESTAMP(6) WHERE token_hash=?", hash)
			}
		} else if c, e := r.Cookie("awsair_session"); e == nil {
			u, csrf, e := s.Store.SessionUser(r.Context(), security.HashToken(c.Value))
			if e == nil && u.Active {
				p = principal{ID: u.ID, Email: u.Email, Role: u.Role, AuthType: "session", CSRFHash: csrf}
			}
		}
		if p.ID == "" {
			apiError(w, 401, "unauthorized", "authentication required")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey, p)))
	})
}
func (s *Server) csrf(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := who(r)
		if p.AuthType == "session" && r.Method != "GET" && r.Method != "HEAD" && r.Method != "OPTIONS" {
			if security.HashToken(r.Header.Get("X-CSRF-Token")) != p.CSRFHash {
				apiError(w, 403, "csrf_failed", "invalid CSRF token")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
func (s *Server) tokenScope(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := who(r)
		if p.AuthType != "token" || r.URL.Path == "/api/v1/auth/me" || strings.HasPrefix(r.URL.Path, "/api/v1/system/") {
			next.ServeHTTP(w, r)
			return
		}
		required := "instances:read"
		switch {
		case strings.Contains(r.URL.Path, "/audit-logs"):
			required = "audit:read"
		case strings.Contains(r.URL.Path, "/aws-accounts") || strings.Contains(r.URL.Path, "/cloudflare-accounts") || strings.Contains(r.URL.Path, "/probe-agents") || strings.Contains(r.URL.Path, "/notification-channels"):
			required = "credentials:manage"
		case strings.HasSuffix(r.URL.Path, "/recover"):
			required = "recoveries:run"
		case strings.HasSuffix(r.URL.Path, "/check"):
			required = "checks:run"
		case strings.HasSuffix(r.URL.Path, "/sync-dns"):
			required = "dns:sync"
		case r.Method != http.MethodGet && r.Method != http.MethodHead:
			required = "instances:write"
		}
		for _, scope := range p.Scopes {
			if scope == required {
				next.ServeHTTP(w, r)
				return
			}
		}
		apiError(w, http.StatusForbidden, "missing_scope", "API token requires scope "+required)
	})
}
func (s *Server) owner(h http.HandlerFunc) http.HandlerFunc { return s.role([]string{"owner"}, h) }
func (s *Server) ownerOperator(h http.HandlerFunc) http.HandlerFunc {
	return s.role([]string{"owner", "operator"}, h)
}
func (s *Server) role(roles []string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		for _, x := range roles {
			if who(r).Role == x {
				h(w, r)
				return
			}
		}
		apiError(w, 403, "forbidden", "insufficient role")
	}
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	key := "awsair:login:" + ip
	n, e := s.Store.Redis.Incr(r.Context(), key).Result()
	if e == nil {
		if n == 1 {
			s.Store.Redis.Expire(r.Context(), key, 15*time.Minute)
		}
		if n > 10 {
			apiError(w, 429, "rate_limited", "too many login attempts")
			return
		}
	}
	var in struct{ Email, Password string }
	if decode(w, r, &in) != nil {
		return
	}
	u, e := s.Store.UserByEmail(r.Context(), strings.ToLower(strings.TrimSpace(in.Email)))
	if e != nil || !u.Active || !security.VerifyPassword(u.PasswordHash, in.Password) {
		s.Store.Audit(r.Context(), "anonymous", "", "auth.login", "user", "", ip, r.UserAgent(), "failed", nil)
		time.Sleep(250 * time.Millisecond)
		apiError(w, 401, "invalid_credentials", "invalid email or password")
		return
	}
	token, _ := security.RandomToken(32)
	csrf, _ := security.RandomToken(32)
	_, e = s.Store.CreateSession(r.Context(), u.ID, security.HashToken(token), security.HashToken(csrf), ip, r.UserAgent(), time.Now().Add(s.Config.SessionTTL))
	if e != nil {
		apiError(w, 500, "session_error", "could not create session")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "awsair_session", Value: token, Path: "/", HttpOnly: true, Secure: s.Config.CookieSecure, SameSite: http.SameSiteStrictMode, MaxAge: int(s.Config.SessionTTL.Seconds())})
	http.SetCookie(w, &http.Cookie{Name: "awsair_csrf", Value: csrf, Path: "/", HttpOnly: false, Secure: s.Config.CookieSecure, SameSite: http.SameSiteStrictMode, MaxAge: int(s.Config.SessionTTL.Seconds())})
	_, _ = s.Store.DB.ExecContext(r.Context(), "UPDATE users SET last_login_at=UTC_TIMESTAMP(6) WHERE id=?", u.ID)
	s.Store.Redis.Del(r.Context(), key)
	s.Store.Audit(r.Context(), "user", u.ID, "auth.login", "user", u.ID, ip, r.UserAgent(), "success", nil)
	jsonOut(w, 200, map[string]any{"user": publicUser(u), "csrf_token": csrf})
}
func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	p := who(r)
	u, e := s.Store.UserByID(r.Context(), p.ID)
	if e != nil {
		apiError(w, 404, "not_found", "user not found")
		return
	}
	jsonOut(w, 200, publicUser(u))
}
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, e := r.Cookie("awsair_session"); e == nil {
		_ = s.Store.RevokeSession(r.Context(), security.HashToken(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: "awsair_session", Path: "/", MaxAge: -1, HttpOnly: true, Secure: s.Config.CookieSecure, SameSite: http.SameSiteStrictMode})
	http.SetCookie(w, &http.Cookie{Name: "awsair_csrf", Path: "/", MaxAge: -1, HttpOnly: false, Secure: s.Config.CookieSecure, SameSite: http.SameSiteStrictMode})
	s.audit(r, "auth.logout", "user", who(r).ID, "success", nil)
	w.WriteHeader(204)
}
func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	u, e := s.Store.UserByID(r.Context(), who(r).ID)
	if e != nil || !security.VerifyPassword(u.PasswordHash, in.CurrentPassword) {
		apiError(w, 400, "invalid_password", "current password is incorrect")
		return
	}
	h, e := security.HashPassword(in.NewPassword)
	if e != nil {
		apiError(w, 400, "weak_password", e.Error())
		return
	}
	if e = s.Store.ChangePassword(r.Context(), u.ID, h); e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	s.audit(r, "auth.password_change", "user", u.ID, "success", nil)
	w.WriteHeader(204)
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if e := s.Store.Ready(ctx); e != nil {
		jsonOut(w, 503, map[string]any{"status": "not_ready", "error": e.Error()})
		return
	}
	jsonOut(w, 200, map[string]any{"status": "ready", "mysql": "ok", "redis": "ok"})
}
func (s *Server) version(w http.ResponseWriter, _ *http.Request) {
	jsonOut(w, 200, map[string]string{"version": s.Config.Version, "commit": s.Config.Commit, "build_time": s.Config.BuildTime})
}
func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	row := s.Store.DB.QueryRowContext(r.Context(), `SELECT COUNT(*),SUM(health_state='healthy'),SUM(health_state IN ('suspect','unhealthy')),SUM(health_state IN ('recovering','recovery_queued','verifying')),SUM(health_state='cooldown'),SUM(health_state='blocked_by_policy') FROM instances`)
	var total, healthy, unhealthy, recovering, cooldown, blocked sql.NullInt64
	if e := row.Scan(&total, &healthy, &unhealthy, &recovering, &cooldown, &blocked); e != nil {
		apiError(w, 500, "database_error", e.Error())
		return
	}
	var today, failed int64
	_ = s.Store.DB.QueryRowContext(r.Context(), "SELECT COUNT(*),COALESCE(SUM(status='failed'),0) FROM recovery_jobs WHERE started_at>=UTC_DATE()").Scan(&today, &failed)
	jsonOut(w, 200, map[string]any{"total": total.Int64, "healthy": healthy.Int64, "unhealthy": unhealthy.Int64, "recovering": recovering.Int64, "cooldown": cooldown.Int64, "blocked": blocked.Int64, "recoveries_today": today, "failed_today": failed})
}

func who(r *http.Request) principal { p, _ := r.Context().Value(principalKey).(principal); return p }
func publicUser(u store.User) map[string]any {
	return map[string]any{"id": u.ID, "email": u.Email, "role": u.Role, "must_change_password": u.MustChangePassword}
}
func (s *Server) audit(r *http.Request, action, typ, id, result string, meta any) {
	p := who(r)
	s.Store.Audit(r.Context(), p.AuthType, p.ID, action, typ, id, clientIP(r), r.UserAgent(), result, meta)
}
func clientIP(r *http.Request) string {
	host, _, e := net.SplitHostPort(r.RemoteAddr)
	if e == nil {
		return host
	}
	return r.RemoteAddr
}
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	d := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	d.DisallowUnknownFields()
	if e := d.Decode(v); e != nil {
		apiError(w, 400, "invalid_json", e.Error())
		return e
	}
	return nil
}
func jsonOut(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func apiError(w http.ResponseWriter, status int, code, message string) {
	jsonOut(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}
func pageLimit(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if n < 1 || n > 500 {
		return 100
	}
	return n
}
func validateUUID(v string) error {
	if _, e := uuid.Parse(v); e != nil {
		return errors.New("invalid identifier")
	}
	return nil
}
func null(v string) any {
	if v == "" {
		return nil
	}
	return v
}
func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
func inList(v string, allowed ...string) bool {
	for _, x := range allowed {
		if v == x {
			return true
		}
	}
	return false
}
func cleanName(v string) string { return strings.TrimSpace(v) }
func required(v, name string) error {
	if strings.TrimSpace(v) == "" {
		return fmt.Errorf("%s is required", name)
	}
	return nil
}
