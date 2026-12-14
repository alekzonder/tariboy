package telegramplugin

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

func (s *Server) Run(ctx context.Context) {
	// Finish topic writes before the SDK releases the workdir lock.
	var wg sync.WaitGroup
	wg.Go(func() { s.reconcileLoop(ctx) })
	defer wg.Wait()
	backoff := time.Second
	for ctx.Err() == nil {
		state := s.state.Snapshot()
		if state.Token == "" || s.bot == nil {
			if !waitContext(ctx, time.Second) {
				return
			}
			continue
		}
		updates, err := s.bot.GetUpdates(ctx, state.Token, state.Offset)
		if err != nil {
			var botErr *BotError
			if errors.As(err, &botErr) && botErr.Code == http.StatusTooManyRequests && botErr.RetryAfter > 0 {
				if !waitContext(ctx, time.Duration(botErr.RetryAfter)*time.Second) {
					return
				}
				continue
			}
			if !waitContext(ctx, backoff) {
				return
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
		for _, update := range updates {
			if err := s.ProcessUpdate(ctx, update); err != nil {
				break
			}
		}
	}
}

func (s *Server) reconcileLoop(ctx context.Context) {
	reconcile := func() {
		if err := s.ReconcileTopics(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("telegram topic reconcile failed", "err", err)
		}
	}
	reconcile()
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			reconcile()
		}
	}
}

func waitContext(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

type Update struct {
	UpdateID int64            `json:"update_id"`
	Message  *TelegramMessage `json:"message,omitempty"`
}

type TelegramMessage struct {
	MessageID       int64          `json:"message_id"`
	MessageThreadID int64          `json:"message_thread_id,omitempty"`
	From            *TelegramUser  `json:"from,omitempty"`
	Chat            TelegramChat   `json:"chat"`
	Text            string         `json:"text,omitempty"`
	Caption         string         `json:"caption,omitempty"`
	ForwardOrigin   *MessageOrigin `json:"forward_origin,omitempty"`
}

type TelegramUser struct {
	ID        int64  `json:"id"`
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
	Username  string `json:"username,omitempty"`
}

type TelegramChat struct {
	ID       int64  `json:"id"`
	Type     string `json:"type"`
	Title    string `json:"title,omitempty"`
	Username string `json:"username,omitempty"`
}

// MessageOrigin is the Bot API forward_origin of a forwarded message.
type MessageOrigin struct {
	Type            string        `json:"type"`
	Date            int64         `json:"date"`
	SenderUser      *TelegramUser `json:"sender_user,omitempty"`
	SenderUserName  string        `json:"sender_user_name,omitempty"`
	SenderChat      *TelegramChat `json:"sender_chat,omitempty"`
	Chat            *TelegramChat `json:"chat,omitempty"`
	MessageID       int64         `json:"message_id,omitempty"`
	AuthorSignature string        `json:"author_signature,omitempty"`
}

// describe returns the header line shown to the agent and the
// telegram_forward data describing where a forwarded message came from.
func (o *MessageOrigin) describe() (string, map[string]any) {
	data := map[string]any{"type": o.Type, "date": o.Date}
	name, username, label := "", "", strings.ReplaceAll(o.Type, "_", " ")
	switch {
	case o.SenderUser != nil:
		name = strings.TrimSpace(o.SenderUser.FirstName + " " + o.SenderUser.LastName)
		username = o.SenderUser.Username
		data["user_id"] = o.SenderUser.ID
	case o.SenderUserName != "":
		name = o.SenderUserName
	default:
		chat := o.SenderChat
		if chat == nil {
			chat = o.Chat
		}
		if chat != nil {
			name, username = chat.Title, chat.Username
			data["chat_id"] = chat.ID
		}
	}
	header := "Forwarded from " + label
	if name != "" {
		data["name"] = name
		header += " " + strconv.Quote(name)
	}
	if username != "" {
		data["username"] = username
		header += " (@" + username + ")"
	}
	if o.MessageID != 0 {
		data["message_id"] = o.MessageID
		if o.Type == "channel" && username != "" {
			link := "https://t.me/" + username + "/" + strconv.FormatInt(o.MessageID, 10)
			data["link"] = link
			header += " " + link
		}
	}
	if o.AuthorSignature != "" {
		data["author_signature"] = o.AuthorSignature
	}
	return header + ":", data
}

func (s *Server) ProcessUpdate(ctx context.Context, update Update) error {
	state := s.state.Snapshot()
	if update.UpdateID < state.Offset {
		return nil
	}
	discard := func() error { return s.state.SetOffset(update.UpdateID + 1) }
	message := update.Message
	if !authorizedMessage(state, message) {
		return discard()
	}
	if message.MessageThreadID == state.ManagementTopicID {
		if message.ForwardOrigin == nil {
			if _, err := s.handleCommand(ctx, message, "", update.UpdateID); err != nil {
				return err
			}
		}
		return discard()
	}
	agent := topicAgent(state, message.MessageThreadID)
	text := message.Text
	if text == "" {
		text = message.Caption
	}
	if agent == "" || text == "" || s.daemon == nil {
		return discard()
	}
	live, err := s.agentIsLive(ctx, agent)
	if err != nil {
		return err
	}
	if !live {
		return discard()
	}
	var forward map[string]any
	if message.ForwardOrigin != nil {
		// Forwarded text was written by someone else and never runs as a command.
		var header string
		header, forward = message.ForwardOrigin.describe()
		text = header + "\n" + text
	} else if handled, err := s.handleCommand(ctx, message, agent, update.UpdateID); err != nil {
		return err
	} else if handled {
		return discard()
	}
	err = s.daemon.Send(ctx, InboundLetter{
		Agent: agent, Text: text, Forward: forward,
		UpdateID: update.UpdateID, ExternalID: "telegram:" + strconv.FormatInt(update.UpdateID, 10),
	})
	if IsInboxFull(err) {
		// The letter is stored dead and a retry would get the same answer:
		// tell the sender and move on.
		err = s.notifyInboxFull(ctx, state, message.MessageThreadID, agent)
	}
	if err != nil {
		return err
	}
	return discard()
}

// authorizedMessage reports whether message came from an allowlisted user in
// the bound chat. AllowedUIDs is sorted.
func authorizedMessage(state State, message *TelegramMessage) bool {
	if len(state.AllowedUIDs) == 0 || message == nil || message.From == nil {
		return false
	}
	index := sort.Search(len(state.AllowedUIDs), func(i int) bool { return state.AllowedUIDs[i] >= message.From.ID })
	return index != len(state.AllowedUIDs) && state.AllowedUIDs[index] == message.From.ID && message.Chat.ID == state.ChatID
}

// topicAgent returns the name of the agent bound to a thread, or "" when the
// thread is not an agent topic.
func topicAgent(state State, threadID int64) string {
	for _, topic := range state.AgentTopics {
		if topic.ThreadID == threadID {
			return topic.Name
		}
	}
	return ""
}

func (s *Server) agentIsLive(ctx context.Context, agent string) (bool, error) {
	agents, err := s.daemon.ListAgents(ctx)
	if err != nil {
		return false, err
	}
	for _, candidate := range agents {
		if candidate.Name == agent {
			return true, nil
		}
	}
	return false, nil
}

func (s *Server) notifyInboxFull(ctx context.Context, state State, threadID int64, agent string) error {
	if s.bot == nil {
		return nil
	}
	_, err := s.bot.SendMessage(ctx, state.Token, state.ChatID, threadID,
		"The inbox of "+agent+" is full; this message was not delivered. Try again later.")
	return err
}
