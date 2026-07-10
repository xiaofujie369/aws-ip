package notifications

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/example/aws-auto-ip-recovery/backend/internal/security"
	"github.com/google/uuid"
)

type Service struct {
	DB        *sql.DB
	Vault     *security.Vault
	HTTP      *http.Client
	PublicURL string
}
type channelConfig struct {
	WebhookURL       string `json:"webhook_url"`
	Secret           string `json:"secret"`
	TelegramBotToken string `json:"telegram_bot_token"`
	TelegramChatID   string `json:"telegram_chat_id"`
}

func (s *Service) Emit(ctx context.Context, eventKey, eventType string, data map[string]any) {
	rows, e := s.DB.QueryContext(ctx, "SELECT id,type,config_encrypted,events_json FROM notification_channels WHERE enabled=TRUE")
	if e != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id, kind, enc string
		var events []byte
		if rows.Scan(&id, &kind, &enc, &events) != nil {
			continue
		}
		var allowed []string
		_ = json.Unmarshal(events, &allowed)
		if len(allowed) > 0 && !contains(allowed, eventType) {
			continue
		}
		result, _ := s.DB.ExecContext(ctx, "INSERT IGNORE INTO notification_deliveries(id,channel_id,event_key,event_type,status,created_at) VALUES(?,?,?,?,'queued',UTC_TIMESTAMP(6))", uuid.NewString(), id, eventKey, eventType)
		if n, _ := result.RowsAffected(); n == 0 {
			continue
		}
		plain, e := s.Vault.Decrypt(enc, "notification:"+id+":config")
		if e != nil {
			continue
		}
		var cfg channelConfig
		if json.Unmarshal([]byte(plain), &cfg) != nil {
			continue
		}
		if e = s.deliver(ctx, kind, cfg, eventType, data); e != nil {
			_, _ = s.DB.ExecContext(ctx, "UPDATE notification_deliveries SET status='failed',attempt=attempt+1,last_error=?,next_attempt_at=DATE_ADD(UTC_TIMESTAMP(6),INTERVAL 1 MINUTE) WHERE channel_id=? AND event_key=?", safe(e), id, eventKey)
		} else {
			_, _ = s.DB.ExecContext(ctx, "UPDATE notification_deliveries SET status='delivered',attempt=attempt+1,delivered_at=UTC_TIMESTAMP(6) WHERE channel_id=? AND event_key=?", id, eventKey)
		}
	}
}
func (s *Service) deliver(ctx context.Context, kind string, c channelConfig, event string, data map[string]any) error {
	payload := map[string]any{"event": event, "data": data, "dashboard_url": s.PublicURL, "timestamp": time.Now().UTC()}
	switch kind {
	case "webhook":
		b, _ := json.Marshal(payload)
		req, e := http.NewRequestWithContext(ctx, http.MethodPost, c.WebhookURL, bytes.NewReader(b))
		if e != nil {
			return e
		}
		req.Header.Set("Content-Type", "application/json")
		if c.Secret != "" {
			req.Header.Set("X-AWSAIR-Webhook-Secret", c.Secret)
		}
		return s.do(req)
	case "telegram":
		text := fmt.Sprintf("AWS Auto IP Recovery: %s\nInstance: %v\nOld IP: %v\nNew IP: %v\n%s", event, data["instance"], data["old_ip"], data["new_ip"], s.PublicURL)
		endpoint := "https://api.telegram.org/bot" + c.TelegramBotToken + "/sendMessage"
		form := url.Values{"chat_id": {c.TelegramChatID}, "text": {text}}
		req, e := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewBufferString(form.Encode()))
		if e != nil {
			return e
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return s.do(req)
	default:
		return fmt.Errorf("unsupported notification type %q", kind)
	}
}
func (s *Service) do(req *http.Request) error {
	c := s.HTTP
	if c == nil {
		c = &http.Client{Timeout: 15 * time.Second}
	}
	resp, e := c.Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("notification HTTP %d: %s", resp.StatusCode, string(b))
	}
	return nil
}
func contains(v []string, s string) bool {
	for _, x := range v {
		if x == s {
			return true
		}
	}
	return false
}
func safe(e error) string {
	s := e.Error()
	if len(s) > 500 {
		s = s[:500]
	}
	return s
}
