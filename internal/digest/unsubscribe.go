package digest

import (
	"context"
	"fmt"
	"html"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rnrnshn/oportunidades-api/pkg/db/queries"
	"github.com/rnrnshn/oportunidades-api/pkg/email"
)

// Unsubscriber turns the daily digest off for the user a signed token names.
type Unsubscriber interface {
	Unsubscribe(ctx context.Context, userID uuid.UUID) error
}

type PostgresUnsubscriber struct {
	pool    *pgxpool.Pool
	queries *queries.Queries
}

func NewPostgresUnsubscriber(pool *pgxpool.Pool) *PostgresUnsubscriber {
	return &PostgresUnsubscriber{pool: pool, queries: queries.New(pool)}
}

// Unsubscribe sets notify_email=false and cancels pending digests in one transaction.
func (u *PostgresUnsubscriber) Unsubscribe(ctx context.Context, userID uuid.UUID) error {
	tx, err := u.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := u.queries.WithTx(tx)
	id := pgtype.UUID{Bytes: userID, Valid: true}
	if _, err := q.UnsubscribeFromDigest(ctx, id); err != nil {
		return err
	}
	if err := q.CancelPendingDigests(ctx, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type UnsubscribeHandler struct {
	unsubscriber Unsubscriber
	secret       string
	appURL       string
}

func NewUnsubscribeHandler(unsubscriber Unsubscriber, secret, appURL string) *UnsubscribeHandler {
	return &UnsubscribeHandler{unsubscriber: unsubscriber, secret: secret, appURL: appURL}
}

// Page handles the link in the email (GET) and shows a confirmation in Portuguese.
func (h *UnsubscribeHandler) Page(c *fiber.Ctx) error {
	if err := h.unsubscribe(c); err != nil {
		c.Status(fiber.StatusBadRequest)
		return h.render(c, "Ligação inválida", "Esta ligação para deixar de receber emails não é válida. Podes desligar o resumo diário no teu perfil.")
	}
	return h.render(c, "Deixaste de receber o resumo diário", "Não vais receber mais emails com vagas recomendadas. As recomendações continuam disponíveis no site.")
}

// OneClick handles List-Unsubscribe-Post from mail clients (RFC 8058).
func (h *UnsubscribeHandler) OneClick(c *fiber.Ctx) error {
	if err := h.unsubscribe(c); err != nil {
		return c.SendStatus(fiber.StatusBadRequest)
	}
	return c.SendStatus(fiber.StatusOK)
}

func (h *UnsubscribeHandler) unsubscribe(c *fiber.Ctx) error {
	userID, ok := email.VerifyUnsubscribeToken(h.secret, c.Query("token"))
	if !ok {
		return fmt.Errorf("digest: invalid unsubscribe token")
	}
	id, err := uuid.Parse(userID)
	if err != nil {
		return err
	}
	return h.unsubscriber.Unsubscribe(c.UserContext(), id)
}

func (h *UnsubscribeHandler) render(c *fiber.Ctx, title, message string) error {
	c.Set(fiber.HeaderContentType, fiber.MIMETextHTMLCharsetUTF8)
	return c.SendString(fmt.Sprintf(`<!doctype html><html lang="pt"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="robots" content="noindex"><title>%s | Oportunidades</title></head>
<body style="font-family: Arial, sans-serif; line-height: 1.5; color: #1f2a42; max-width: 560px; margin: 48px auto; padding: 0 16px;">
<h1 style="font-size: 24px;">%s</h1><p>%s</p><p><a href="%s/perfil" style="color: #0049af;">Ir para o meu perfil</a></p></body></html>`,
		html.EscapeString(title), html.EscapeString(title), html.EscapeString(message), html.EscapeString(h.appURL)))
}
