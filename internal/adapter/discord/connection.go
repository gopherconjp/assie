package discord

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
)

const (
	quietFor    = 90 * time.Second
	closeWithin = 3 * time.Second
)

type connection struct {
	s        *discordgo.Session
	log      *slog.Logger
	open     func() error
	close    func() error
	ready    context.Context
	sawReady context.CancelFunc
	sending  channelLocks
}

type channelLocks struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func (c *channelLocks) lock(channelID string) (unlock func()) {
	c.mu.Lock()
	if c.locks == nil {
		c.locks = map[string]*sync.Mutex{}
	}
	l := c.locks[channelID]
	if l == nil {
		l = &sync.Mutex{}
		c.locks[channelID] = l
	}
	c.mu.Unlock()
	l.Lock()
	return l.Unlock
}

func newConnection(s *discordgo.Session, log *slog.Logger) *connection {
	ready, sawReady := context.WithCancel(context.Background())
	return &connection{s: s, log: log, open: s.Open, close: s.Close, ready: ready, sawReady: sawReady}
}

func (c *connection) quiet() bool {
	c.s.RLock()
	defer c.s.RUnlock()
	return time.Now().Round(0).Sub(c.s.LastHeartbeatAck.Round(0)) > quietFor
}

func (c *connection) refresh() {
	if c.ready.Err() == nil || !c.quiet() {
		return
	}
	c.log.Warn("discord has been quiet, connecting again")
	if err := c.s.CloseWithCode(resumableClose); err != nil {
		c.log.Warn("discord close", "err", err)
	}
}

func (c *connection) connect(ctx context.Context) error {
	if err := c.open(); err != nil && !errors.Is(err, discordgo.ErrWSAlreadyOpen) {
		return fmt.Errorf("discord open: %w", err)
	}
	select {
	case <-c.ready.Done():
	case <-ctx.Done():
	}
	return nil
}

func (c *connection) closeInTime() error {
	closed := make(chan error, 1)
	go func() { closed <- c.close() }()
	select {
	case err := <-closed:
		return err
	case <-time.After(closeWithin):
		return errors.New("the connection did not close in time")
	}
}
