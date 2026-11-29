package main

import (
	"context"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"github.com/AndrewK4758/aklapper/packages/go/kit/contracts"
	adminv1 "github.com/AndrewK4758/aklapper/packages/go/kit/gen/admin/v1"
)

func (s *adminInboxServiceServer) pollAndEmitInboxEvents(
	ctx context.Context,
	corrID string,
	cursor *inboxStreamCursor,
	stream *connect.ServerStream[adminv1.StreamInboxEventsResponse],
	closeReason *string,
) error {
	if s.deps.store == nil || s.deps.store.Pool() == nil {
		return nil
	}

	submissions, err := s.pollInboxSubmissions(ctx, *cursor)
	if err != nil {
		if ctx.Err() != nil {
			*closeReason = "client_cancelled"
			return nil
		}
		*closeReason = "db_error"
		return mapAdminStoreError(err, corrID)
	}
	for _, row := range submissions {
		cursor.subTime = row.createdAt
		cursor.subID = row.item.Id
		if sendErr := stream.Send(&adminv1.StreamInboxEventsResponse{
			Cursor: formatInboxStreamCursor(*cursor),
			Event: &adminv1.StreamInboxEventsResponse_SubmissionCreated{
				SubmissionCreated: row.item,
			},
		}); sendErr != nil {
			*closeReason = "send_error"
			return sendErr
		}
	}

	deliveries, err := s.pollInboxDeliveries(ctx, *cursor)
	if err != nil {
		if ctx.Err() != nil {
			*closeReason = "client_cancelled"
			return nil
		}
		*closeReason = "db_error"
		return mapAdminStoreError(err, corrID)
	}
	for _, row := range deliveries {
		cursor.delTime = row.updatedAt
		cursor.delID = row.submissionID
		if sendErr := stream.Send(&adminv1.StreamInboxEventsResponse{
			Cursor: formatInboxStreamCursor(*cursor),
			Event: &adminv1.StreamInboxEventsResponse_EmailDeliveryUpdated{
				EmailDeliveryUpdated: &adminv1.InboxEmailDeliveryUpdated{
					SubmissionId:  row.submissionID,
					EmailDelivery: row.summary,
				},
			},
		}); sendErr != nil {
			*closeReason = "send_error"
			return sendErr
		}
	}

	return nil
}

func (s *adminInboxServiceServer) StreamInboxEvents(
	ctx context.Context,
	req *connect.Request[adminv1.StreamInboxEventsRequest],
	stream *connect.ServerStream[adminv1.StreamInboxEventsResponse],
) error {
	corrID := resolveCorrID(ctx)
	if s.authCheck != nil {
		if err := s.authCheck(ctx, req.Header()); err != nil {
			return err
		}
	} else if _, err := s.deps.requireAdminAuth(ctx, req.Header(), ""); err != nil {
		return err
	}

	sem := s.streamSem
	if sem == nil {
		sem = make(chan struct{}, defaultMaxActiveInboxStreams)
	}
	select {
	case sem <- struct{}{}:
		logAdminSeam("RULE_DIVERGENCE", "admin_api.inbox.stream_capacity_decision", map[string]any{
			"correlation_id": corrID,
			"branch":         "admitted",
			"active_streams": len(sem),
			"max_streams":    cap(sem),
		})
	default:
		logAdminSeam("RULE_DIVERGENCE", "admin_api.inbox.stream_capacity_decision", map[string]any{
			"correlation_id": corrID,
			"branch":         "rejected_cap",
			"active_streams": len(sem),
			"max_streams":    cap(sem),
		})
		return newAdminError(
			connect.CodeResourceExhausted,
			contracts.ErrCodeRateLimited,
			http.StatusTooManyRequests,
			"Too many active inbox live streams.",
			"Close another inbox tab or retry shortly.",
			corrID,
			nil,
		)
	}

	closeReason := "client_cancelled"
	defer func() {
		<-sem
		logAdminSeam("DELTA_AUDIT_GAP", "admin_api.inbox.stream_closed", map[string]any{
			"correlation_id": corrID,
			"reason":         closeReason,
			"active_streams": len(sem),
		})
	}()

	var cursor inboxStreamCursor
	hasValidClientCursor := false
	if req.Msg.Cursor != nil && *req.Msg.Cursor != "" {
		if parsed, ok := parseInboxStreamCursor(*req.Msg.Cursor); ok {
			cursor = parsed
			hasValidClientCursor = true
		} else {
			logAdminSeam("UNSOUND_CONDITION", "admin_api.inbox.invalid_cursor_fallback", map[string]any{
				"correlation_id": corrID,
				"cursor_len":     len(*req.Msg.Cursor),
			})
		}
	}
	if !hasValidClientCursor {
		initial, err := s.resolveInitialInboxCursor(ctx)
		if err != nil {
			if ctx.Err() != nil {
				closeReason = "client_cancelled"
				return nil
			}
			closeReason = "db_error"
			return mapAdminStoreError(err, corrID)
		}
		cursor = initial
	}

	curStr := formatInboxStreamCursor(cursor)
	if err := stream.Send(&adminv1.StreamInboxEventsResponse{
		Cursor: curStr,
		Event: &adminv1.StreamInboxEventsResponse_Connected{
			Connected: &adminv1.InboxStreamConnected{
				Cursor:     curStr,
				ServerTime: time.Now().UTC().Format(time.RFC3339Nano),
			},
		},
	}); err != nil {
		closeReason = "send_error"
		return err
	}

	if hasValidClientCursor {
		if err := s.pollAndEmitInboxEvents(ctx, corrID, &cursor, stream, &closeReason); err != nil {
			return err
		}
	}

	pollInterval := s.streamPollInterval
	if pollInterval <= 0 {
		pollInterval = defaultInboxStreamPollInterval
	}
	maxLifetime := s.streamMaxLifetime
	if maxLifetime <= 0 {
		maxLifetime = defaultInboxStreamMaxLifetime
	}

	pollTicker := time.NewTicker(pollInterval)
	defer pollTicker.Stop()
	maxLifeTimer := time.NewTimer(maxLifetime)
	defer maxLifeTimer.Stop()

	for {
		select {
		case <-ctx.Done():
			closeReason = "client_cancelled"
			return nil
		case <-maxLifeTimer.C:
			rotCursor := formatInboxStreamCursor(cursor)
			if err := stream.Send(&adminv1.StreamInboxEventsResponse{
				Cursor: rotCursor,
				Event: &adminv1.StreamInboxEventsResponse_Rotate{
					Rotate: &adminv1.InboxStreamRotate{
						Cursor: rotCursor,
						Reason: "max_lifetime",
					},
				},
			}); err != nil {
				closeReason = "send_error"
				return err
			}
			closeReason = "max_lifetime_rotated"
			return nil
		case <-pollTicker.C:
			if err := s.pollAndEmitInboxEvents(ctx, corrID, &cursor, stream, &closeReason); err != nil {
				return err
			}
		}
	}
}
