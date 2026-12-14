package telegramplugin

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

type AgentInfo struct {
	Name  string `json:"name"`
	Alias string `json:"alias"`
}

// InboundLetter is one topic message the plugin sends to the topic's agent.
type InboundLetter struct {
	Agent      string
	Text       string
	UpdateID   int64
	ExternalID string
	Forward    map[string]any
}

type DaemonAPI interface {
	ListAgents(context.Context) ([]AgentInfo, error)
	Send(context.Context, InboundLetter) error
	Call(context.Context, string, map[string]any, any) error
}

// DaemonError is an error answer of the daemon with its code.
type DaemonError struct {
	Code    string
	Message string
}

func (e *DaemonError) Error() string { return "daemon " + e.Code + ": " + e.Message }

// IsInboxFull reports whether err is the daemon refusing a letter because the
// recipient's inbox is full.
func IsInboxFull(err error) bool {
	var de *DaemonError
	return errors.As(err, &de) && de.Code == "inbox_full"
}

type DaemonClient struct {
	core *modkit.Client
}

func NewDaemonClient(core *modkit.Client) *DaemonClient {
	return &DaemonClient{core: core}
}

func (c *DaemonClient) ListAgents(ctx context.Context) ([]AgentInfo, error) {
	var result struct {
		Agents []AgentInfo `json:"agents"`
	}
	if err := c.Call(ctx, "agent.ps", nil, &result); err != nil {
		return nil, err
	}
	return result.Agents, nil
}

// Send sends a topic message to agent:<Agent> as a request from
// plugin:telegram: the customer wrote and expects an answer.
func (c *DaemonClient) Send(ctx context.Context, letter InboundLetter) error {
	data := map[string]any{"telegram_update_id": letter.UpdateID}
	if len(letter.Forward) > 0 {
		data["telegram_forward"] = letter.Forward
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	_, err := c.core.SendMail(ctx, modproto.MailSendRequest{
		To: "agent:" + letter.Agent, Subject: letterSubject(letter.Text), Text: letter.Text,
		Kind: "message", IdempotencyKey: letter.ExternalID, Data: data,
	})
	var failure *modkit.CoreError
	if errors.As(err, &failure) {
		return &DaemonError{Code: failure.Code, Message: failure.Msg}
	}
	return err
}

// letterSubject is the first line of text, cut to 60 characters.
func letterSubject(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	if runes := []rune(line); len(runes) > 60 {
		line = string(runes[:60]) + "…"
	}
	return "Telegram: " + line
}

func (c *DaemonClient) Call(ctx context.Context, command string, params map[string]any, result any) error {
	if params == nil {
		params = map[string]any{}
	}
	err := c.core.TelegramCommand(ctx, modproto.TelegramCommand{Command: command, Params: params}, result)
	var failure *modproto.ServiceError
	if errors.As(err, &failure) {
		return &DaemonError{Code: failure.Code, Message: failure.Msg}
	}
	return err
}
