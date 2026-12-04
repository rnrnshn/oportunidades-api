// Package notifications serves the signed-in user's in-app notifications.
package notifications

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	appauth "github.com/rnrnshn/oportunidades-api/internal/auth"
	"github.com/rnrnshn/oportunidades-api/pkg/apierror"
	"github.com/rnrnshn/oportunidades-api/pkg/db/queries"
)

type Queries interface {
	ListNotifications(ctx context.Context, userID pgtype.UUID) ([]queries.ListNotificationsRow, error)
	CountUnreadNotifications(ctx context.Context, userID pgtype.UUID) (int64, error)
	MarkNotificationRead(ctx context.Context, arg queries.MarkNotificationReadParams) (int64, error)
	MarkAllNotificationsRead(ctx context.Context, userID pgtype.UUID) error
}

type Handler struct {
	queries Queries
}

func NewHandler(q Queries) *Handler {
	return &Handler{queries: q}
}

type notification struct {
	ID        string     `json:"id"`
	Kind      string     `json:"kind"`
	Title     string     `json:"title"`
	Body      string     `json:"body"`
	Link      string     `json:"link"`
	ReadAt    *time.Time `json:"read_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

func (h *Handler) List(c *fiber.Ctx) error {
	user, err := currentUser(c)
	if err != nil {
		return err
	}
	rows, err := h.queries.ListNotifications(c.UserContext(), user)
	if err != nil {
		return err
	}
	unread, err := h.queries.CountUnreadNotifications(c.UserContext(), user)
	if err != nil {
		return err
	}
	data := make([]notification, len(rows))
	for i, row := range rows {
		item := notification{ID: uuid.UUID(row.ID.Bytes).String(), Kind: row.Kind, Title: row.Title, Body: row.Body, Link: row.Link.String, UpdatedAt: row.UpdatedAt.Time}
		if row.ReadAt.Valid {
			t := row.ReadAt.Time
			item.ReadAt = &t
		}
		data[i] = item
	}
	return c.JSON(fiber.Map{"data": data, "meta": fiber.Map{"unread": unread}})
}

func (h *Handler) UnreadCount(c *fiber.Ctx) error {
	user, err := currentUser(c)
	if err != nil {
		return err
	}
	unread, err := h.queries.CountUnreadNotifications(c.UserContext(), user)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"data": fiber.Map{"unread": unread}})
}

func (h *Handler) MarkRead(c *fiber.Ctx) error {
	user, err := currentUser(c)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return apierror.NotFound("Notificação não encontrada.")
	}
	updated, err := h.queries.MarkNotificationRead(c.UserContext(), queries.MarkNotificationReadParams{ID: pgtype.UUID{Bytes: id, Valid: true}, UserID: user})
	if err != nil {
		return err
	}
	if updated == 0 {
		return apierror.NotFound("Notificação não encontrada.")
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (h *Handler) MarkAllRead(c *fiber.Ctx) error {
	user, err := currentUser(c)
	if err != nil {
		return err
	}
	if err := h.queries.MarkAllNotificationsRead(c.UserContext(), user); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func currentUser(c *fiber.Ctx) (pgtype.UUID, error) {
	user, ok := appauth.CurrentUser(c)
	if !ok {
		return pgtype.UUID{}, apierror.Unauthorized("Token inválido.")
	}
	id, err := uuid.Parse(user.ID)
	if err != nil {
		return pgtype.UUID{}, apierror.Unauthorized("Token inválido.")
	}
	return pgtype.UUID{Bytes: id, Valid: true}, nil
}
