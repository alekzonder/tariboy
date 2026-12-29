package service

import (
	"sync"
	"time"
)

// BatchLimit bounds diagnostic uploads per private launch.
type BatchLimit struct {
	mu    sync.Mutex
	until time.Time
	count int
}

func (l *BatchLimit) Allow() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if !now.Before(l.until) {
		l.until = now.Add(time.Minute)
		l.count = 0
	}
	if l.count >= 600 {
		return false
	}
	l.count++
	return true
}
