package harnesskit

import "context"

func (s *Session) codexPage(ctx context.Context, cursor string) (HistoryPage, error) {
	source := "codex:" + digest([]byte(s.id))
	pos, err := position(cursor, source)
	if err != nil || pos.Offset != 0 {
		return HistoryPage{}, ErrInvalid
	}
	if pos.Before == 0 && pos.Native != "" && pos.Digest != digest([]byte(pos.Native)) {
		return HistoryPage{}, ErrInvalid
	}
	params := object{"threadId": s.id, "sortDirection": "desc", "itemsView": "full", "limit": 10}
	var b historyBuilder
	for {
		if pos.Native != "" {
			params["cursor"] = pos.Native
		}
		result, err := s.call(ctx, "thread/turns/list", params)
		if err == ErrUnsupported && pos.Native == "" {
			events, err := s.codexHistory(ctx)
			if err != nil {
				return HistoryPage{}, err
			}
			return replayPage(events, cursor, source, nil)
		}
		if err != nil {
			return HistoryPage{}, err
		}
		if _, ok := result["data"].([]any); !ok {
			return HistoryPage{}, ErrUnsupported
		}
		if err := s.addTurns(&b, &pos, list(result, "data")); err != nil {
			return HistoryPage{}, err
		}
		if pos.Before > 0 && len(b.events) > 0 {
			return b.finish(pos)
		}
		next := str(result, "nextCursor")
		if next == "" {
			if pos.Before > 0 {
				return HistoryPage{}, ErrInvalid
			}
			return b.finish(historyPosition{})
		}
		if next == pos.Native || len(next) > maxHistoryCursor {
			return HistoryPage{}, ErrInvalid
		}
		pos.Native = next
		if len(b.events) > 0 {
			pos.Digest = digest([]byte(next))
			return b.finish(pos)
		}
	}
}

func (s *Session) codexTurnEvents(turn object) []Event {
	id := str(turn, "id")
	var events []Event
	for _, item := range list(turn, "items") {
		if e := codexItem(item); e.Kind != "" {
			events = append(events, e)
		}
	}
	if str(turn, "status") == "failed" {
		events = append(events, codexTurnError(id, codexErrorCode(child(turn, "error"))))
	}
	for i := range events {
		events[i].SessionID = s.id
		events[i].RequestID = id
	}
	return events
}

func (s *Session) addTurns(b *historyBuilder, pos *historyPosition, turns []object) error {
	for _, turn := range turns {
		id := str(turn, "id")
		if _, ok := turn["items"].([]any); !ok || id == "" {
			return ErrUnsupported
		}
		events := s.codexTurnEvents(turn)
		if pos.Before > 0 {
			// The head may have moved. Resume only at the saved turn prefix.
			if len(events) < pos.Before || eventDigest(events[:pos.Before]) != pos.Digest {
				continue
			}
			events = events[:pos.Before]
			pos.Before = 0
		}
		n, err := b.add(events)
		if err != nil {
			return err
		}
		if n > 0 {
			pos.Before = n
			pos.Digest = eventDigest(events[:n])
			return nil
		}
	}

	return nil
}
