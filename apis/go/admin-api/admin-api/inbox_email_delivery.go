package main

import (
	"context"
	"time"

	adminv1 "github.com/AndrewK4758/aklapper/packages/go/kit/gen/admin/v1"
)

const contactEmailDeliverySelectSQL = `
SELECT submission_id::text, status, delivery_mode, attempt_count, provider_message_id, last_error_code, sent_at, updated_at
FROM contact_email_deliveries
WHERE submission_id = ANY($1::uuid[])
`

func (s *adminInboxServiceServer) loadEmailDeliveryMap(
	ctx context.Context,
	ids []string,
) (map[string]*adminv1.ContactEmailDeliverySummary, error) {
	out := make(map[string]*adminv1.ContactEmailDeliverySummary, len(ids))
	if len(ids) == 0 || s.deps.store == nil || s.deps.store.Pool() == nil {
		return out, nil
	}

	rows, err := s.deps.store.Pool().Query(ctx, contactEmailDeliverySelectSQL, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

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

		out[submissionID] = &adminv1.ContactEmailDeliverySummary{
			Status:            status,
			DeliveryMode:      deliveryMode,
			AttemptCount:      attemptCount,
			ProviderMessageId: providerMessageID,
			LastErrorCode:     lastErrorCode,
			SentAt:            sentAtISO,
			UpdatedAt:         updatedAt.UTC().Format(time.RFC3339Nano),
		}
	}
	return out, rows.Err()
}
