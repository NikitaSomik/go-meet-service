// Package accesscache keeps the monolith's answers about a member's access for minutes, so
// that Meet does not ask the monolith on every request.
package accesscache

import (
	"context"
	"slices"
	"sync"
	"time"
	"uuid"

	"golang.org/x/sync/singleflight"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
	"github.com/nikitasomik/go-meet-service/internal/monolith"
)

const (
	memberAccessIsKeptFor = 5 * time.Minute
	refusalIsKeptFor      = 30 * time.Second
)

// Cache is a meeting.Access in front of another one, the monolith's. It keeps an answer per
// access token and workspace, never past the token's expiry. An answer the monolith did not
// give, or a token it refused, is not kept.
type Cache struct {
	monolith meeting.Access
	now      func() time.Time
	calls    singleflight.Group

	mu      sync.Mutex
	answers map[tokenIn]keptAnswer
}

// tokenIn is what an answer is kept for: a member's token, as the browser sent it, in a
// workspace. A second device of the member has a token of its own, so its answer is asked
// for on its own and a logged-out token never reuses another's.
type tokenIn struct {
	workspaceID uuid.UUID
	token       string
}

func (k tokenIn) String() string {
	return k.workspaceID.String() + "/" + k.token
}

type keptAnswer struct {
	access meeting.MemberAccess
	until  time.Time
}

func New(monolith meeting.Access, now func() time.Time) *Cache {
	return &Cache{monolith: monolith, now: now, answers: map[tokenIn]keptAnswer{}}
}

// OfMember answers from what is kept, or asks the monolith once for every request that
// misses the same token in the workspace at the same time.
func (c *Cache) OfMember(ctx context.Context, workspaceID uuid.UUID, token meeting.AccessToken) (meeting.MemberAccess, error) {
	asked := tokenIn{workspaceID: workspaceID, token: token.Raw}
	if access, isKept := c.findKept(asked); isKept {
		return access, nil
	}

	// The call answers every request waiting for it, so the one that started it leaving
	// does not end it; the monolith's adapter bounds how long it takes.
	callCtx := context.WithoutCancel(ctx)
	answer, err, _ := c.calls.Do(asked.String(), func() (any, error) {
		// A call for this token may have stored its answer and left the group between
		// this request's miss and its Do. The window is too narrow for a test to hold open
		// without a hook in this code; looking again costs a lock.
		if access, isKept := c.findKept(asked); isKept {
			return access, nil
		}
		return c.askAndKeep(callCtx, asked, token)
	})
	if err != nil {
		return meeting.MemberAccess{}, err
	}
	return copyOf(answer.(meeting.MemberAccess)), nil
}

func (c *Cache) findKept(asked tokenIn) (meeting.MemberAccess, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	kept, isKept := c.answers[asked]
	if !isKept || !c.now().Before(kept.until) {
		return meeting.MemberAccess{}, false
	}
	return copyOf(kept.access), true
}

func (c *Cache) askAndKeep(ctx context.Context, asked tokenIn, token meeting.AccessToken) (meeting.MemberAccess, error) {
	access, err := c.monolith.OfMember(ctx, asked.workspaceID, token)
	if err != nil {
		return meeting.MemberAccess{}, err
	}

	// An id the monolith cannot have is refused without a call, so keeping its refusal
	// saves nothing and would let random ids fill the map.
	if !access.IsOfAMember() && !monolith.CanBeAWorkspace(asked.workspaceID) {
		return access, nil
	}
	lifetime := refusalIsKeptFor
	if access.IsOfAMember() {
		lifetime = memberAccessIsKeptFor
	}
	until := c.now().Add(lifetime)
	if token.ExpiresAt.Before(until) {
		until = token.ExpiresAt
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.answers[asked] = keptAnswer{access: copyOf(access), until: until}
	return access, nil
}

// copyOf gives each request an answer of its own, so that none changes what another reads.
func copyOf(access meeting.MemberAccess) meeting.MemberAccess {
	copied := meeting.MemberAccess{Permissions: slices.Clone(access.Permissions)}
	if access.Limits != nil {
		limits := *access.Limits
		copied.Limits = &limits
	}
	return copied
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
