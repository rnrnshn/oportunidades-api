package email

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"strings"
)

// DigestItem is one recommended job in the daily digest.
type DigestItem struct {
	Title        string
	Organization string
	Location     string
	Reason       string
	URL          string
}

// StoredEmail is rendered once when a digest is planned and stored, so every retry
// sends identical bytes (Resend rejects a reused Idempotency-Key with a different payload).
type StoredEmail struct {
	Subject string
	HTML    string
	Text    string
}

// RenderMatchDigest builds the Portuguese daily digest in the same plain layout as the account emails.
func RenderMatchDigest(recipientName string, items []DigestItem, listURL, unsubscribeURL string) StoredEmail {
	subject := "1 vaga nova para ti"
	if len(items) != 1 {
		subject = fmt.Sprintf("%d vagas novas para ti", len(items))
	}
	var htmlItems, textItems strings.Builder
	for _, item := range items {
		meta := strings.Join(nonEmpty(item.Organization, item.Location), " · ")
		fmt.Fprintf(&htmlItems, `<li style="margin-bottom: 16px;"><a href="%s"><strong>%s</strong></a><br>%s<br><span style="color: #4b5563;">%s</span></li>`,
			html.EscapeString(item.URL), html.EscapeString(item.Title), html.EscapeString(meta), html.EscapeString(item.Reason))
		fmt.Fprintf(&textItems, "- %s\n  %s\n  %s\n  %s\n\n", item.Title, meta, item.Reason, item.URL)
	}
	intro := "Encontrámos vagas que combinam com o teu perfil."
	return StoredEmail{
		Subject: subject,
		HTML: fmt.Sprintf(`<div style="font-family: Arial, sans-serif; line-height: 1.5; color: #111827;">
	<p>%s</p>
	<p>%s</p>
	<ul style="padding-left: 18px;">%s</ul>
	<p><a href="%s">Ver todas as recomendações</a></p>
	<p style="font-size: 13px; color: #6b7280;">Recebes este email porque activaste o resumo diário no teu perfil. <a href="%s">Deixar de receber</a></p>
	</div>`,
			html.EscapeString(greeting(recipientName)), html.EscapeString(intro), htmlItems.String(),
			html.EscapeString(listURL), html.EscapeString(unsubscribeURL)),
		Text: fmt.Sprintf("%s\n\n%s\n\n%sVer todas as recomendações: %s\n\nDeixar de receber: %s\n",
			greeting(recipientName), intro, textItems.String(), listURL, unsubscribeURL),
	}
}

// SendError describes a failed send. Retryable means the same request may be sent again
// with the same Idempotency-Key.
type SendError struct {
	Status    int
	Code      string
	Retryable bool
	Err       error
}

func (e *SendError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("email: resend %d %s", e.Status, e.Code)
	}
	if e.Err != nil {
		return "email: " + e.Err.Error()
	}
	return fmt.Sprintf("email: resend returned status %d", e.Status)
}

// SendStored sends a stored email with an Idempotency-Key and List-Unsubscribe headers.
// It returns the Resend email ID. Errors are *SendError.
func (s *ResendSender) SendStored(ctx context.Context, to string, message StoredEmail, idempotencyKey, unsubscribeURL string) (string, error) {
	if s == nil || s.apiKey == "" || s.from == "" {
		return "", &SendError{Err: errors.New("resend is not configured")}
	}
	body, err := json.Marshal(map[string]any{
		"from":    s.from,
		"to":      []string{strings.TrimSpace(to)},
		"subject": message.Subject,
		"html":    message.HTML,
		"text":    message.Text,
		"headers": map[string]string{
			"List-Unsubscribe":      "<" + unsubscribeURL + ">",
			"List-Unsubscribe-Post": "List-Unsubscribe=One-Click",
		},
	})
	if err != nil {
		return "", &SendError{Err: err}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint(), bytes.NewReader(body))
	if err != nil {
		return "", &SendError{Err: err}
	}
	req.Header.Set("Authorization", "Bearer "+s.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", idempotencyKey)

	resp, err := s.httpClient.Do(req)
	if err != nil {
		// Timeout or network error: Resend may have accepted the email; the same key makes a retry safe.
		return "", &SendError{Retryable: true, Err: err}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		var ok struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(raw, &ok)
		return ok.ID, nil
	}
	var failure struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(raw, &failure)
	retryable := resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests ||
		(resp.StatusCode == http.StatusConflict && failure.Name == "concurrent_idempotent_requests")
	return "", &SendError{Status: resp.StatusCode, Code: failure.Name, Retryable: retryable}
}

func (s *ResendSender) endpoint() string {
	if s.baseURL != "" {
		return s.baseURL
	}
	return resendSendURL
}

// UnsubscribeToken signs a user ID for the one-click unsubscribe link. It does not expire.
func UnsubscribeToken(secret, userID string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(userID)) + "." + base64.RawURLEncoding.EncodeToString(unsubscribeMAC(secret, userID))
}

// VerifyUnsubscribeToken returns the user ID when the signature matches.
func VerifyUnsubscribeToken(secret, token string) (string, bool) {
	encodedID, encodedMAC, ok := strings.Cut(token, ".")
	if !ok {
		return "", false
	}
	id, err := base64.RawURLEncoding.DecodeString(encodedID)
	if err != nil {
		return "", false
	}
	mac, err := base64.RawURLEncoding.DecodeString(encodedMAC)
	if err != nil || !hmac.Equal(mac, unsubscribeMAC(secret, string(id))) {
		return "", false
	}
	return string(id), true
}

func unsubscribeMAC(secret, userID string) []byte {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("unsubscribe:" + userID))
	return mac.Sum(nil)
}

func nonEmpty(values ...string) []string {
	var out []string
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			out = append(out, value)
		}
	}
	return out
}
