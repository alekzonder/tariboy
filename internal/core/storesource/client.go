// Package storesource consumes held build sources on the private Stores socket.
package storesource

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/internal/storeproto"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// Pin binds the open stream and its control calls to one Stores
// activation. Use Context for the requests, DialContext for their transport,
// and check Alive again before accepting a reply. Release ends the pin.
type Pin interface {
	Context() context.Context
	DialContext(context.Context, string, string) (net.Conn, error)
	Alive() bool
	Release()
}

type Host interface {
	PinStoreSource(context.Context) (Pin, bool)
}

type Provider struct{ host Host }

func New(host Host) *Provider { return &Provider{host: host} }

// Source holds the catalog lock until Close. Path is the preflight directory
// for images and the ready directory for workflows. Check before publication.
type Source struct {
	Name, Path, SourcePath, Commit, LockDigest string

	kind                  string
	id                    storeproto.SourceID
	pin                   Pin
	reader                *bufio.Reader
	body                  io.ReadCloser
	once                  sync.Once
	preflightEnded, ready atomic.Bool
	readerFree            chan struct{}
}

func (p *Provider) OpenImage(ctx context.Context, selector string) (*Source, error) {
	return p.open(ctx, storeproto.OpenRequest{Kind: storeproto.KindImage, Selector: selector})
}

func (p *Provider) OpenAuto(ctx context.Context, selector string) (*Source, error) {
	return p.open(ctx, storeproto.OpenRequest{Kind: storeproto.KindAuto, Selector: selector})
}

func (p *Provider) OpenWorkflow(ctx context.Context, selector string) (*Source, error) {
	return p.open(ctx, storeproto.OpenRequest{Kind: storeproto.KindWorkflow, Selector: selector})
}

func (p *Provider) open(ctx context.Context, req storeproto.OpenRequest) (*Source, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !utf8.ValidString(req.Selector) || len(req.Selector) > modproto.MaxServiceRequestBody {
		return nil, errors.New("invalid Store selector")
	}
	pin, ok := p.host.PinStoreSource(ctx)
	if !ok {
		return nil, modproto.ModuleUnavailable("stores")
	}
	s := &Source{pin: pin, kind: req.Kind}
	if err := s.start(ctx, req); err != nil {
		s.Close()
		return nil, err
	}
	context.AfterFunc(pin.Context(), func() { s.Close() })
	return s, nil
}

func (s *Source) start(ctx context.Context, req storeproto.OpenRequest) error {
	for {
		resp, err := s.post(s.pin.Context(), storeproto.OpenPath, req)
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusOK {
			s.body = resp.Body
			if !hasMedia(resp, storeproto.StreamContentType) || resp.ContentLength >= 0 {
				return errors.New("invalid Store source stream")
			}
			s.reader = bufio.NewReaderSize(resp.Body, storeproto.MaxLineBytes)
			return s.first(ctx, req.Selector)
		}
		err = decodeReply(resp, nil)
		if lost := s.live(ctx); lost != nil {
			return lost
		}
		// Tasks already owns the retry policy for workflow opens.
		se, ok := errors.AsType[*modproto.ServiceError](err)
		if req.Kind == storeproto.KindWorkflow || !ok || se.Status != http.StatusConflict || se.Code != "store_busy" {
			return err
		}
	}
}

func (s *Source) first(ctx context.Context, selector string) error {
	e, err := s.read(ctx)
	if err != nil {
		return err
	}
	store, name, ok := strings.Cut(selector, "/")
	if !ok || store == "" || name == "" || strings.Contains(name, "/") {
		return errors.New("unexpected Store source selector")
	}
	s.id.ID = e.ID
	s.Path = e.Path
	if s.kind == storeproto.KindWorkflow {
		if e.Event != storeproto.EventReady || filepath.Base(e.Path) != name {
			return errors.New("unexpected workflow source")
		}
		return s.watch(ctx)
	}
	if e.Event != storeproto.EventPreflight || e.Name != name || s.reader.Buffered() != 0 {
		return errors.New("unexpected Store image preflight")
	}
	s.Name, s.SourcePath, s.Commit, s.LockDigest = e.Name, e.SourcePath, e.Commit, e.LockDigest
	s.readerFree = make(chan struct{})
	go s.watchPreflight()
	return s.live(ctx)
}

// While the caller validates refs, any data or EOF invalidates preflight.
// Once Prepare starts, logs may arrive before the confirm reply. Leave the
// first byte in the same reader and hand it back to Prepare.
func (s *Source) watchPreflight() {
	defer close(s.readerFree)
	_, err := s.reader.Peek(1)
	if s.preflightEnded.CompareAndSwap(false, true) || err != nil {
		s.Close()
	}
}

func (s *Source) read(ctx context.Context) (storeproto.SourceEvent, error) {
	line, err := s.reader.ReadSlice('\n')
	if err != nil {
		return storeproto.SourceEvent{}, err
	}
	e, err := storeproto.DecodeEvent(s.kind, line)
	if err != nil {
		return storeproto.SourceEvent{}, err
	}
	if s.id.ID != "" && e.ID != s.id.ID {
		return storeproto.SourceEvent{}, errors.New("changed Store source ID")
	}
	return e, s.live(ctx)
}

// Prepare confirms the validated image once and forwards installer output
// as it arrives. Only a ready event supplies a path suitable for capture.
func (s *Source) Prepare(ctx context.Context, out io.Writer) (string, error) {
	path, err := s.prepare(ctx, out)
	if err != nil {
		s.Close()
		return "", err
	}
	return path, nil
}

func (s *Source) prepare(ctx context.Context, out io.Writer) (string, error) {
	if s.kind == storeproto.KindWorkflow || !s.preflightEnded.CompareAndSwap(false, true) {
		return "", errors.New("unexpected Store preparation")
	}
	if err := s.control(ctx, storeproto.ConfirmPath); err != nil {
		return "", err
	}
	if out == nil {
		out = io.Discard
	}
	// Cancel an outstanding stream read if this shorter wait ends early.
	stop := context.AfterFunc(ctx, func() { s.Close() })
	defer stop()
	<-s.readerFree
	for {
		e, err := s.read(ctx)
		if err != nil {
			return "", err
		}
		switch e.Event {
		case storeproto.EventLog:
			n, err := out.Write(e.Data)
			if err != nil {
				return "", err
			}
			if n != len(e.Data) {
				return "", io.ErrShortWrite
			}
		case storeproto.EventError:
			return "", &modproto.ServiceError{Status: e.Status, Code: e.Code, Msg: e.Message}
		case storeproto.EventReady:
			if !stop() {
				return "", ctx.Err()
			}
			return e.Path, s.watch(ctx)
		default:
			return "", errors.New("unexpected Store source event")
		}
	}
}

// After ready even one byte or EOF invalidates the source. Keep using the
// reader that consumed ready so read-ahead cannot hide a trailing byte.
func (s *Source) watch(ctx context.Context) error {
	if s.reader.Buffered() != 0 {
		return errors.New("extra bytes after Store source ready")
	}
	go func() {
		_, _ = s.reader.ReadByte()
		s.Close()
	}()
	s.ready.Store(true)
	return s.live(ctx)
}

func (s *Source) Check(ctx context.Context) error {
	if !s.ready.Load() {
		s.Close()
		return errors.New("store source not ready")
	}
	err := s.control(ctx, storeproto.CheckPath)
	if err != nil {
		s.Close()
	}
	return err
}

// Alive checks the pinned lifetime locally, including process withdrawal
// before cancellation reaches Done. Use Check to verify the remote source.
func (s *Source) Alive() bool { return s.pin.Alive() }

func (s *Source) Done() <-chan struct{} { return s.pin.Context().Done() }

func (s *Source) Close() error {
	s.once.Do(func() {
		s.pin.Release()
		if s.body != nil {
			s.body.Close()
		}
	})
	return nil
}
