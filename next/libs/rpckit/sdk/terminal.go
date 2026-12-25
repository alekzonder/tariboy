package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/coder/websocket"
)

type Terminal struct {
	conn   *websocket.Conn
	unlink func() bool
}

func validSize(cols, rows int) bool { return cols > 0 && cols <= 65535 && rows > 0 && rows <= 65535 }

// Terminal opens an independent binary terminal for this account.
func (c *Connection) Terminal(ctx context.Context, id string, cols, rows int) (*Terminal, error) {
	return c.openTerminal(ctx, id, "", cols, rows)
}

// ThreadTerminal attaches only to the specified live run.
func (c *Connection) ThreadTerminal(ctx context.Context, id, runID string, cols, rows int) (*Terminal, error) {
	if runID == "" {
		return nil, errors.New("missing terminal run ID")
	}
	return c.openTerminal(ctx, id, runID, cols, rows)
}

func (c *Connection) openTerminal(ctx context.Context, id, runID string, cols, rows int) (*Terminal, error) {
	if id == "" || !validSize(cols, rows) {
		return nil, errors.New("invalid terminal id or size")
	}
	s, err := c.current()
	if err != nil {
		return nil, err
	}
	ctx, cancel := s.deadline(ctx)
	defer cancel()
	params := url.Values{"id": {id}, "cols": {strconv.Itoa(cols)}, "rows": {strconv.Itoa(rows)}}
	if runID != "" {
		params.Set("run_id", runID)
	}
	conn, _, err := websocket.Dial(ctx, c.base+"/terminal?"+params.Encode(), &websocket.DialOptions{HTTPClient: &c.client, HTTPHeader: s.rpc.Header})
	if err != nil {
		return nil, s.checkError(err)
	}
	conn.SetReadLimit(rpckit.MaxMessageSize)
	return &Terminal{conn, context.AfterFunc(s.ctx, func() { conn.CloseNow() })}, nil
}

func (t *Terminal) Close() error { t.unlink(); return t.conn.CloseNow() }

func (t *Terminal) Write(ctx context.Context, data []byte) error {
	if len(data) > 64<<10 {
		return rpckit.ErrTooLarge
	}
	return t.conn.Write(ctx, websocket.MessageBinary, data)
}

func (t *Terminal) Resize(ctx context.Context, cols, rows int) error {
	if !validSize(cols, rows) {
		return errors.New("invalid terminal size")
	}
	data, err := json.Marshal(map[string]int{"cols": cols, "rows": rows})
	if err != nil {
		return err
	}
	return t.conn.Write(ctx, websocket.MessageText, data)
}

func (t *Terminal) Read(ctx context.Context) ([]byte, error) {
	typ, data, err := t.conn.Read(ctx)
	if err == nil && typ != websocket.MessageBinary {
		return nil, errors.New("expected terminal bytes")
	}
	return data, err
}
