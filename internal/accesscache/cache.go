// Package accesscache keeps the monolith's answers about a member's access for minutes, so
// that Meet does not ask the monolith on every request.
package accesscache

import (
	"context"
	"strconv"
	"sync"
	"time"
	"uuid"

	"golang.org/x/sync/singleflight"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

const (
	memberAccessIsKeptFor = 5 * time.Minute
	refusalIsKeptFor      = 30 * time.Second
)

// Cache is a meeting.Access in front of another one, the monolith's. An answer the monolith
// did not give is not kept.
type Cache struct {
	monolith meeting.Access
	now      func() time.Time
	calls    singleflight.Group

	mu      sync.Mutex
	answers map[member]keptAnswer
}

type member struct {
	workspaceID uuid.UUID
	userID      meeting.UserID
}

func (m member) String() string {
	return m.workspaceID.String() + "/" + strconv.FormatInt(int64(m.userID), 10)
}

type keptAnswer struct {
	access meeting.MemberAccess
	until  time.Time
}

func New(monolith meeting.Access, now func() time.Time) *Cache {
	return &Cache{monolith: monolith, now: now, answers: map[member]keptAnswer{}}
}

// OfMember answers from what is kept, or asks the monolith once for every request that
// misses the same member at the same time.
func (c *Cache) OfMember(ctx context.Context, workspaceID uuid.UUID, userID meeting.UserID) (meeting.MemberAccess, error) {
	asked := member{workspaceID: workspaceID, userID: userID}
	if access, isKept := c.findKept(asked); isKept {
		return access, nil
	}

	// The call answers every request waiting for it, so the one that started it leaving
	// does not end it; the monolith's adapter bounds how long it takes.
	callCtx := context.WithoutCancel(ctx)
	answer, err, _ := c.calls.Do(asked.String(), func() (any, error) {
		return c.askAndKeep(callCtx, asked)
	})
	if err != nil {
		return meeting.MemberAccess{}, err
	}
	return answer.(meeting.MemberAccess), nil
}

func (c *Cache) findKept(asked member) (meeting.MemberAccess, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	kept, isKept := c.answers[asked]
	if !isKept || !c.now().Before(kept.until) {
		return meeting.MemberAccess{}, false
	}
	return kept.access, true
}

func (c *Cache) askAndKeep(ctx context.Context, asked member) (meeting.MemberAccess, error) {
	access, err := c.monolith.OfMember(ctx, asked.workspaceID, asked.userID)
	if err != nil {
		return meeting.MemberAccess{}, err
	}

	lifetime := refusalIsKeptFor
	if access.IsOfAMember() {
		lifetime = memberAccessIsKeptFor
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.answers[asked] = keptAnswer{access: access, until: c.now().Add(lifetime)}
	return access, nil
}

// StartSweeping removes the expired answers at every tick, in a goroutine of its own, until
// stop is called; stop waits for it.
func (c *Cache) StartSweeping(ticks <-chan time.Time) (stop func()) {
	stopped := make(chan struct{})
	swept := make(chan struct{})
	go func() {
		defer close(swept)
		for {
			select {
			case <-stopped:
				return
			case <-ticks:
				c.sweep()
			}
		}
	}()
	return func() {
		close(stopped)
		<-swept
	}
}

func (c *Cache) sweep() {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	for kept, answer := range c.answers {
		if !now.Before(answer.until) {
			delete(c.answers, kept)
		}
	}
}
