package modkit

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

var ErrScheduledMailUnknown = errors.New("scheduled mail outcome unknown")

// SendScheduledMail can be retried with the identical request after an unknown outcome.
func (c *Client) SendScheduledMail(ctx context.Context, req modproto.ScheduledMailRequest) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return c.callback(ctx, "scheduler/mail", req, new(modproto.ScheduledMailResult), ErrScheduledMailUnknown)
}

// DisabledPeriods returns one page of completed intervals. Continue from the
// last ID until an empty page. Global and individual intervals may overlap.
func (c *Client) DisabledPeriods(ctx context.Context, after int64) ([]modproto.DisabledPeriod, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	var out modproto.DisabledPeriodsResult
	invalid := errors.New("invalid disabled periods")
	if err := c.callback(ctx, "scheduler/disabled-periods", modproto.DisabledPeriodsRequest{After: after}, &out, invalid); err != nil {
		return nil, err
	}
	if out.Periods == nil {
		return nil, invalid
	}
	for _, period := range out.Periods {
		_, startErr := time.Parse(timeLayout, period.DisabledAt)
		_, endErr := time.Parse(timeLayout, period.EnabledAt)
		if period.ID <= after || startErr != nil || endErr != nil || period.DisabledAt > period.EnabledAt {
			return nil, invalid
		}
		after = period.ID
	}
	return out.Periods, nil
}

var ErrAutomaticIterationUnknown = errors.New("automatic iteration outcome unknown")

// Shared across all clients of this provider process, including reconnects.
var automaticSequence atomic.Uint64

// AutomaticIteration returns armed while the timer is pending, started for
// a durable iteration and missed when no timer or receipt remains. Serialize
// updates per agent. Check status after an ambiguous response.
func (c *Client) AutomaticIteration(ctx context.Context, req modproto.AutomaticIterationRequest) (modproto.AutomaticIterationResult, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	req.Sequence = automaticSequence.Add(1)
	var out modproto.AutomaticIterationResult
	err := c.callback(ctx, "scheduler/iteration", req, &out, ErrAutomaticIterationUnknown)
	return out, err
}
