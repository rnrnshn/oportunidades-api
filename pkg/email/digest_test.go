package email

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRenderMatchDigestEscapesAndLinks(t *testing.T) {
	message := RenderMatchDigest("Ana", []DigestItem{
		{Title: "Analista <script>", Organization: "BCI", Location: "Maputo", Reason: "Encaixa.", URL: "https://njobs.co.mz/vaga/a/"},
		{Title: "Contabilista", URL: "https://oportunidades.social/oportunidades/c"},
	}, "https://oportunidades.social/recomendacoes", "https://api.oportunidades.social/v1/email/unsubscribe?token=t")

	if message.Subject != "2 vagas novas para ti" {
		t.Fatalf("subject = %q", message.Subject)
	}
	if strings.Contains(message.HTML, "<script>") || !strings.Contains(message.HTML, "Analista &lt;script&gt;") {
		t.Fatal("title not escaped")
	}
	for _, want := range []string{"Olá Ana,", "BCI · Maputo", "Deixar de receber", "unsubscribe?token=t"} {
		if !strings.Contains(message.HTML, want) || !strings.Contains(message.Text, strings.ReplaceAll(want, "&lt;", "<")) {
			t.Errorf("missing %q", want)
		}
	}
	if one := RenderMatchDigest("", []DigestItem{{Title: "X"}}, "u", "v"); one.Subject != "1 vaga nova para ti" {
		t.Fatalf("singular subject = %q", one.Subject)
	}
}

func TestSendStoredUsesIdempotencyKeyAndClassifiesErrors(t *testing.T) {
	var gotKey, gotBody string
	status, responseBody := http.StatusOK, `{"id":"email_123"}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("Idempotency-Key")
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(responseBody))
	}))
	defer server.Close()
	sender := NewResendSender("key", "noreply@updates.oportunidades.social")
	sender.baseURL = server.URL
	message := StoredEmail{Subject: "s", HTML: "h", Text: "t"}

	id, err := sender.SendStored(context.Background(), "ana@t.local", message, "match-digest/u/2026-12-04", "https://api/unsub")
	if err != nil || id != "email_123" || gotKey != "match-digest/u/2026-12-04" {
		t.Fatalf("send: id %q err %v key %q", id, err, gotKey)
	}
	if !strings.Contains(gotBody, `"List-Unsubscribe":"\u003chttps://api/unsub\u003e"`) || !strings.Contains(gotBody, "List-Unsubscribe=One-Click") {
		t.Fatalf("headers missing in body: %s", gotBody)
	}

	cases := []struct {
		status    int
		body      string
		retryable bool
	}{
		{http.StatusInternalServerError, `{}`, true},
		{http.StatusTooManyRequests, `{"name":"rate_limit_exceeded"}`, true},
		{http.StatusConflict, `{"name":"concurrent_idempotent_requests"}`, true},
		{http.StatusConflict, `{"name":"invalid_idempotent_request"}`, false},
		{http.StatusUnprocessableEntity, `{"name":"validation_error"}`, false},
	}
	for _, tc := range cases {
		status, responseBody = tc.status, tc.body
		_, err := sender.SendStored(context.Background(), "ana@t.local", message, "k", "u")
		var sendErr *SendError
		if !errors.As(err, &sendErr) || sendErr.Retryable != tc.retryable || sendErr.Status != tc.status {
			t.Errorf("%d %s: err %v", tc.status, tc.body, err)
		}
	}

	server.Close()
	_, err = sender.SendStored(context.Background(), "ana@t.local", message, "k", "u")
	var sendErr *SendError
	if !errors.As(err, &sendErr) || !sendErr.Retryable {
		t.Fatalf("network error must be retryable: %v", err)
	}
}

func TestUnsubscribeToken(t *testing.T) {
	token := UnsubscribeToken("secret", "user-1")
	if id, ok := VerifyUnsubscribeToken("secret", token); !ok || id != "user-1" {
		t.Fatalf("verify = %q %v", id, ok)
	}
	if _, ok := VerifyUnsubscribeToken("other", token); ok {
		t.Fatal("token verified with another secret")
	}
	forged := UnsubscribeToken("secret", "user-1")[:len(token)-2] + "xx"
	if _, ok := VerifyUnsubscribeToken("secret", forged); ok {
		t.Fatal("forged token verified")
	}
	if _, ok := VerifyUnsubscribeToken("secret", "nodot"); ok {
		t.Fatal("malformed token verified")
	}
}
