// Package digest plans and sends the daily match email and cleans up matching data
// (docs/plans/student-matching.md, "Email delivery" and loop D).
package digest

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"

	"github.com/rnrnshn/oportunidades-api/internal/worker"
	"github.com/rnrnshn/oportunidades-api/pkg/email"
)

const sendsPerTick = 100

// Sender is the Resend client; nil means email is not configured and nothing is sent.
type Sender interface {
	SendStored(ctx context.Context, to string, message email.StoredEmail, idempotencyKey, unsubscribeURL string) (string, error)
}

type Config struct {
	MinScore          int
	Location          *time.Location
	AppPublicURL      string
	APIPublicURL      string
	UnsubscribeSecret string
	Log               zerolog.Logger
}

type Service struct {
	store  Store
	sender Sender
	cfg    Config
	now    func() time.Time
}

func NewService(store Store, sender Sender, cfg Config) *Service {
	if cfg.Location == nil {
		cfg.Location = time.UTC
	}
	cfg.AppPublicURL = strings.TrimRight(cfg.AppPublicURL, "/")
	cfg.APIPublicURL = strings.TrimRight(cfg.APIPublicURL, "/")
	return &Service{store: store, sender: sender, cfg: cfg, now: time.Now}
}

// Ready lets plan_digests start before its fallback once no eligible student is still queued.
func (s *Service) Ready(ctx context.Context) (bool, error) {
	due, err := s.store.CountDue(ctx)
	return due == 0, err
}

// Plan is the daily plan_digests step: render each student's digest once, store it and
// mark its matches with the digest date.
func (s *Service) Plan(ctx context.Context, runDate time.Time) error {
	recipients, err := s.store.Recipients(ctx, runDate, s.cfg.MinScore)
	if err != nil {
		return err
	}
	planned := 0
	for _, recipient := range recipients {
		rows, err := s.store.DigestMatches(ctx, recipient.UserID, s.cfg.MinScore)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			continue
		}
		items := make([]email.DigestItem, len(rows))
		ids := make([]uuid.UUID, len(rows))
		for i, row := range rows {
			link := row.ExternalUrl.String
			if row.OpportunitySlug.Valid {
				link = s.cfg.AppPublicURL + "/oportunidades/" + url.PathEscape(row.OpportunitySlug.String)
			}
			items[i] = email.DigestItem{Title: row.Title, Organization: row.Organization, Location: row.Location, Reason: row.Reason, URL: link}
			ids[i] = uuid.UUID(row.ID.Bytes)
		}
		message := email.RenderMatchDigest(firstName(recipient.Name), items, s.cfg.AppPublicURL+"/recomendacoes", s.unsubscribeURL(recipient.UserID))
		if worker.IsDryRun(ctx) {
			planned++
			continue
		}
		ok, err := s.store.Plan(ctx, PlannedDigest{
			UserID: recipient.UserID, Date: runDate, MatchIDs: ids, Message: message,
			IdempotencyKey: fmt.Sprintf("match-digest/%s/%s", recipient.UserID, runDate.Format(time.DateOnly)),
		})
		if err != nil {
			return err
		}
		if ok {
			planned++
		}
	}
	s.cfg.Log.Info().Int("digests", planned).Msg("digests planned")
	return nil
}

// SendLoop runs on every tick: stop retries after 20 h, then send what may be sent.
func (s *Service) SendLoop(ctx context.Context) error {
	if s.sender == nil || worker.IsDryRun(ctx) {
		return nil
	}
	if _, err := s.store.ExpireStale(ctx); err != nil {
		return err
	}
	for i := 0; i < sendsPerTick && ctx.Err() == nil; i++ {
		found, err := s.store.ProcessNext(ctx, func(c Claimed) Result { return s.send(ctx, c) })
		if err != nil || !found {
			return err
		}
	}
	return nil
}

func (s *Service) send(ctx context.Context, c Claimed) Result {
	if !c.CanSend {
		return Result{Status: "cancelled", Error: "email turned off, consent withdrawn or account inactive"}
	}
	id, err := s.sender.SendStored(ctx, c.Email, c.Message, c.IdempotencyKey, s.unsubscribeURL(c.UserID))
	if err == nil {
		return Result{Status: "sent", ResendID: id}
	}
	var sendErr *email.SendError
	if errors.As(err, &sendErr) && sendErr.Retryable {
		return Result{Status: "retry", Error: err.Error()}
	}
	s.cfg.Log.Error().Err(err).Str("user_id", c.UserID.String()).Msg("digest send failed without retry")
	return Result{Status: "failed", Error: err.Error()}
}

// Cleanup is part of the daily cleanup step.
func (s *Service) Cleanup(ctx context.Context, _ time.Time) error {
	if worker.IsDryRun(ctx) {
		return nil
	}
	return s.store.Cleanup(ctx)
}

func (s *Service) unsubscribeURL(userID uuid.UUID) string {
	return s.cfg.APIPublicURL + "/v1/email/unsubscribe?token=" + url.QueryEscape(email.UnsubscribeToken(s.cfg.UnsubscribeSecret, userID.String()))
}

func firstName(name string) string {
	if fields := strings.Fields(name); len(fields) > 0 {
		return fields[0]
	}
	return ""
}
