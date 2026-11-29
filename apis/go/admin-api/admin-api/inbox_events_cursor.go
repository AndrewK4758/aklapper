package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/AndrewK4758/aklapper/packages/go/kit/contracts"
	adminv1 "github.com/AndrewK4758/aklapper/packages/go/kit/gen/admin/v1"
	"github.com/jackc/pgx/v5"
)

const (
	defaultMaxActiveInboxStreams   = 8
	defaultInboxStreamPollInterval = 2 * time.Second
	defaultInboxStreamMaxLifetime  = 240 * time.Second
	inboxStreamQueryTimeout        = 5 * time.Second
	maxInboxCursorLen              = 256
	inboxCursorBatchLimit          = 50
	zeroInboxCursorUUID            = "00000000-0000-0000-0000-000000000000"
)

const inboxStreamSubmissionsPollSQL = `
SELECT id::text, name, email, phone, message, attachment_name, attachment_mime_type, attachment_size_bytes, attachment_sha256, created_at
FROM contact_submissions
WHERE (created_at, id) > ($1::timestamptz, $2::uuid)
ORDER BY created_at ASC, id ASC
LIMIT $3
`

const inboxStreamDeliveriesPollSQL = `
SELECT submission_id::text, status, delivery_mode, attempt_count, provider_message_id, last_error_code, sent_at, updated_at
FROM contact_email_deliveries
WHERE (updated_at, submission_id) > ($1::timestamptz, $2::uuid)
ORDER BY updated_at ASC, submission_id ASC
LIMIT $3
`

type inboxStreamCursor struct {
	subTime time.Time
	subID   string
	delTime time.Time
	delID   string
}

func formatInboxStreamCursor(c inboxStreamCursor) string {
	return fmt.Sprintf(
		"v1|%s|%s|%s|%s",
		c.subTime.UTC().Format(time.RFC3339Nano),
		c.subID,
		c.delTime.UTC().Format(time.RFC3339Nano),
		c.delID,
	)
}

func parseInboxStreamCursor(raw string) (inboxStreamCursor, bool) {
	if len(raw) == 0 || len(raw) > maxInboxCursorLen {
		return inboxStreamCursor{}, false
	}
	if strings.ContainsAny(raw, "\r\n\x00") {
		return inboxStreamCursor{}, false
	}
	parts := strings.Split(raw, "|")
	if len(parts) != 5 || parts[0] != "v1" {
		return inboxStreamCursor{}, false
	}
	subTime, err := time.Parse(time.RFC3339Nano, parts[1])
	if err != nil || !contracts.ValidateUUID(parts[2]) {
		return inboxStreamCursor{}, false
	}
	delTime, err := time.Parse(time.RFC3339Nano, parts[3])
	if err != nil || !contracts.ValidateUUID(parts[4]) {
		return inboxStreamCursor{}, false
	}
	return inboxStreamCursor{
		subTime: subTime.UTC(),
		subID:   strings.ToLower(parts[2]),
		delTime: delTime.UTC(),
		delID:   strings.ToLower(parts[4]),
	}, true
}

func (s *adminInboxServiceServer) resolveInitialInboxCursor(ctx context.Context) (inboxStreamCursor, error) {
	epoch := time.Unix(0, 0).UTC()
	cursor := inboxStreamCursor{
		subTime: epoch,
		subID:   zeroInboxCursorUUID,
		delTime: epoch,
		delID:   zeroInboxCursorUUID,
	}
	if s.deps.store == nil || s.deps.store.Pool() == nil {
		return cursor, nil
	}
	pool := s.deps.store.Pool()

	qCtx, cancel := context.WithTimeout(ctx, inboxStreamQueryTimeout)
	defer cancel()

	var subTime time.Time
	var subID string
	err := pool.QueryRow(
		qCtx,
		`SELECT created_at, id::text FROM contact_submissions ORDER BY created_at DESC, id DESC LIMIT 1`,
	).Scan(&subTime, &subID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return inboxStreamCursor{}, err
	}
	if err == nil {
		cursor.subTime = subTime.UTC()
		cursor.subID = subID
	}

	var delTime time.Time
	var delID string
	err = pool.QueryRow(
		qCtx,
		`SELECT updated_at, submission_id::text FROM contact_email_deliveries ORDER BY updated_at DESC, submission_id DESC LIMIT 1`,
	).Scan(&delTime, &delID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return inboxStreamCursor{}, err
	}
	if err == nil {
		cursor.delTime = delTime.UTC()
		cursor.delID = delID
	}

	return cursor, nil
}

type polledSubmissionRow struct {
	item      *adminv1.AdminInboxItem
	createdAt time.Time
}

type polledDeliveryRow struct {
	submissionID string
	summary      *adminv1.ContactEmailDeliverySummary
	updatedAt    time.Time
}

func (s *adminInboxServiceServer) pollInboxSubmissions(
	ctx context.Context,
	cursor inboxStreamCursor,
) ([]polledSubmissionRow, error) {
	pool := s.deps.store.Pool()
	qCtx, cancel := context.WithTimeout(ctx, inboxStreamQueryTimeout)
	rows, err := pool.Query(qCtx, inboxStreamSubmissionsPollSQL, cursor.subTime, cursor.subID, inboxCursorBatchLimit)
	if err != nil {
		cancel()
		return nil, err
	}

	out := make([]polledSubmissionRow, 0)
	ids := make([]string, 0)
	for rows.Next() {
		var item adminv1.AdminInboxItem
		var createdAt time.Time
		if scanErr := rows.Scan(
			&item.Id, &item.Name, &item.Email, &item.Phone, &item.Message,
			&item.AttachmentName, &item.AttachmentMimeType, &item.AttachmentSizeBytes, &item.AttachmentSha256,
			&createdAt,
		); scanErr != nil {
			rows.Close()
			cancel()
			return nil, scanErr
		}
		item.CreatedAt = createdAt.UTC().Format(time.RFC3339Nano)
		out = append(out, polledSubmissionRow{item: &item, createdAt: createdAt.UTC()})
		ids = append(ids, item.Id)
	}
	rowsErr := rows.Err()
	rows.Close()
	cancel()
	if rowsErr != nil {
		return nil, rowsErr
	}
	if len(ids) == 0 {
		return out, nil
	}

	enrichCtx, enrichCancel := context.WithTimeout(ctx, inboxStreamQueryTimeout)
	defer enrichCancel()

	visitorMap, err := s.loadVisitorContextMap(enrichCtx, ids)
	if err != nil {
		return nil, err
	}
	deliveryMap, err := s.loadEmailDeliveryMap(enrichCtx, ids)
	if err != nil {
		return nil, err
	}
	for _, row := range out {
		if vc, ok := visitorMap[row.item.Id]; ok {
			row.item.VisitorContext = vc
		}
		if del, ok := deliveryMap[row.item.Id]; ok {
			row.item.EmailDelivery = del
		}
	}
	return out, nil
}

func (s *adminInboxServiceServer) pollInboxDeliveries(
	ctx context.Context,
	cursor inboxStreamCursor,
) ([]polledDeliveryRow, error) {
	pool := s.deps.store.Pool()
	qCtx, cancel := context.WithTimeout(ctx, inboxStreamQueryTimeout)
	defer cancel()

	rows, err := pool.Query(qCtx, inboxStreamDeliveriesPollSQL, cursor.delTime, cursor.delID, inboxCursorBatchLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]polledDeliveryRow, 0)
	for rows.Next() {
		var (
			submissionID      string
			status            string
			deliveryMode      string
			attemptCount      int32
			providerMessageID *string
			lastErrorCode     *string
			sentAt            *time.Time
			updatedAt         time.Time
		)
		if scanErr := rows.Scan(
			&submissionID,
			&status,
			&deliveryMode,
			&attemptCount,
			&providerMessageID,
			&lastErrorCode,
			&sentAt,
			&updatedAt,
		); scanErr != nil {
			return nil, scanErr
		}
		var sentAtISO *string
		if sentAt != nil {
			formatted := sentAt.UTC().Format(time.RFC3339Nano)
			sentAtISO = &formatted
		}
		out = append(out, polledDeliveryRow{
			submissionID: submissionID,
			updatedAt:    updatedAt.UTC(),
			summary: &adminv1.ContactEmailDeliverySummary{
				Status:            status,
				DeliveryMode:      deliveryMode,
				AttemptCount:      attemptCount,
				ProviderMessageId: providerMessageID,
				LastErrorCode:     lastErrorCode,
				SentAt:            sentAtISO,
				UpdatedAt:         updatedAt.UTC().Format(time.RFC3339Nano),
			},
		})
	}
	return out, rows.Err()
}
