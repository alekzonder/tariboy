package aiproxy

import "io"

// Observer starts after lease validation, once per HTTP request or
// accepted WebSocket turn. Its callbacks must return promptly.
type Observer func(thread, iteration string, socket bool) func(Progress)

// Progress reports the first nonempty upstream payload, if any, then
// the final status and total payload bytes read, excluding framing.
type Progress struct {
	First      bool
	Bytes      int64
	HTTPStatus int
	Status     string
}

type observation struct {
	io.ReadCloser
	notify   func(Progress)
	size     int64
	canceled bool
}

func (p *Proxy) observe(o Owner, socket bool) *observation {
	if p.cfg.Observe != nil {
		if f := p.cfg.Observe(o.Thread, o.Iteration, socket); f != nil {
			return &observation{notify: f}
		}
	}
	return nil
}

func (o *observation) Read(b []byte) (int, error) {
	n, err := o.ReadCloser.Read(b)
	o.received(n)
	return n, err
}

func (o *observation) received(n int) {
	if o == nil || n == 0 {
		return
	}
	if o.size == 0 {
		o.notify(Progress{First: true})
	}
	o.size += int64(n)
}

func (o *observation) finish(c *Call) {
	if o != nil {
		status := c.Status
		if o.canceled && status == "incomplete" {
			status = "client_closed"
		}
		o.notify(Progress{Bytes: o.size, HTTPStatus: c.HTTPStatus, Status: status})
	}
}
