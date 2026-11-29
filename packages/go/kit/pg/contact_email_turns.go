package pg

import (
	"context"
	"sort"
	"strings"
	"time"
)

// ListRecentCompletedSessionTurns returns up to limit recent completed ask_turns rows for
// sessionID within the given lookback window (ordered oldest-to-newest for prompt grounding).
func (s *Store) ListRecentCompletedSessionTurns(
	ctx context.Context,
	sessionID string,
	window time.Duration,
	limit int,
) ([]ConversationHistoryTurn, error) {
	if s == nil {
		return nil, nil
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil, nil
	}
	if window <= 0 {
		window = 24 * time.Hour
	}
	if limit <= 0 {
		limit = 3
	}
	cutoff := time.Now().UTC().Add(-window)

	if s.pool == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		var matched []ConversationHistoryTurn
		for _, rec := range s.turns {
			if rec == nil || rec.SessionID != sid || rec.Status != "completed" || rec.CreatedAt.Before(cutoff) {
				continue
			}
			answer := ""
			if rec.Result != nil {
				answer = rec.Result.Answer
			}
			matched = append(matched, ConversationHistoryTurn{
				AttemptID:      rec.AttemptID,
				ConversationID: rec.ConversationID,
				TurnIndex:      rec.TurnIndex,
				PromptText:     rec.PromptText,
				AnswerText:     answer,
				Status:         rec.Status,
				CreatedAt:      rec.CreatedAt,
			})
		}
		sort.Slice(matched, func(i, j int) bool {
			return matched[i].CreatedAt.After(matched[j].CreatedAt)
		})
		if len(matched) > limit {
			matched = matched[:limit]
		}
		for i, j := 0, len(matched)-1; i < j; i, j = i+1, j-1 {
			matched[i], matched[j] = matched[j], matched[i]
		}
		return matched, nil
	}

	rows, err := s.pool.Query(ctx,
		`SELECT attempt_id::text, COALESCE(conversation_id, ''), COALESCE(turn_index, 0),
		        COALESCE(prompt_text, ''), COALESCE(result_json->>'answer', ''), status, created_at
		 FROM ask_turns
		 WHERE session_id = $1
		   AND status = 'completed'
		   AND created_at >= $2
		 ORDER BY created_at DESC
		 LIMIT $3`,
		sid, cutoff, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var turns []ConversationHistoryTurn
	for rows.Next() {
		var t ConversationHistoryTurn
		if err := rows.Scan(
			&t.AttemptID,
			&t.ConversationID,
			&t.TurnIndex,
			&t.PromptText,
			&t.AnswerText,
			&t.Status,
			&t.CreatedAt,
		); err != nil {
			return nil, err
		}
		turns = append(turns, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, j := 0, len(turns)-1; i < j; i, j = i+1, j-1 {
		turns[i], turns[j] = turns[j], turns[i]
	}
	return turns, nil
}
