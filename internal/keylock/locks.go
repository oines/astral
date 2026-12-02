// Package keylock provides cancellable mutual exclusion for independent keys.
package keylock

import (
	"context"
	"sync"
)

type Locks struct {
	mu      sync.Mutex
	entries map[string]*entry
}

type entry struct {
	token chan struct{}
	users int
}

func (l *Locks) retain(key string) *entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.entries == nil {
		l.entries = make(map[string]*entry)
	}
	e := l.entries[key]
	if e == nil {
		e = &entry{token: make(chan struct{}, 1)}
		l.entries[key] = e
	}
	e.users++
	return e
}

func (l *Locks) release(key string, e *entry) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e.users--
	if e.users == 0 {
		delete(l.entries, key)
	}
}

func (l *Locks) unlock(key string, e *entry) {
	<-e.token
	l.release(key, e)
}

func (l *Locks) Lock(ctx context.Context, key string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e := l.retain(key)
	select {
	case e.token <- struct{}{}:
		if err := ctx.Err(); err != nil {
			l.unlock(key, e)
			return nil, err
		}
		return func() { l.unlock(key, e) }, nil
	case <-ctx.Done():
		l.release(key, e)
		return nil, ctx.Err()
	}
}

func (l *Locks) TryLock(key string) (func(), bool) {
	e := l.retain(key)
	select {
	case e.token <- struct{}{}:
		return func() { l.unlock(key, e) }, true
	default:
		l.release(key, e)
		return nil, false
	}
}
