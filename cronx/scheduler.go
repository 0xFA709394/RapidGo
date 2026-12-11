package cronx

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

type cronEntry struct {
	id       int
	schedule cronSchedule
	next     time.Time
	running  bool
	fn       func()
}

type cronScheduler struct {
	loc     *time.Location
	log     *slog.Logger
	mu      sync.Mutex
	entries map[int]*cronEntry
	nextID  int
	started bool
	stop    chan struct{}
	done    chan struct{}
	wg      sync.WaitGroup
}

func newScheduler(loc *time.Location, log *slog.Logger) *cronScheduler {
	if loc == nil {
		loc = time.Local
	}
	if log == nil {
		log = slog.Default()
	}
	return &cronScheduler{loc: loc, log: log, entries: map[int]*cronEntry{}}
}

func (c *cronScheduler) add(schedule cronSchedule, fn func()) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextID++
	entry := &cronEntry{id: c.nextID, schedule: schedule, fn: fn}
	c.entries[entry.id] = entry
	return entry.id
}

func (c *cronScheduler) start() {
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return
	}
	c.started = true
	c.stop = make(chan struct{})
	c.done = make(chan struct{})
	now := time.Now().In(c.loc)
	for _, entry := range c.entries {
		entry.next = entry.schedule.next(now)
	}
	c.mu.Unlock()
	go c.loop(c.stop, c.done)
}

func (c *cronScheduler) loop(stop, done chan struct{}) {
	defer close(done)
	for {
		c.mu.Lock()
		var earliest time.Time
		for _, entry := range c.entries {
			if entry.next.IsZero() {
				continue
			}
			if earliest.IsZero() || entry.next.Before(earliest) {
				earliest = entry.next
			}
		}
		c.mu.Unlock()
		if earliest.IsZero() {
			select {
			case <-stop:
				return
			case <-time.After(time.Hour):
				continue
			}
		}
		delay := time.Until(earliest)
		if delay < 0 {
			delay = 0
		}
		timer := time.NewTimer(delay)
		select {
		case <-stop:
			timer.Stop()
			return
		case <-timer.C:
		}
		now := time.Now().In(c.loc)
		var due []*cronEntry
		c.mu.Lock()
		for _, entry := range c.entries {
			if !entry.next.IsZero() && !entry.next.After(now) {
				due = append(due, entry)
				entry.next = entry.schedule.next(now)
			}
		}
		c.mu.Unlock()
		for _, entry := range due {
			c.wg.Add(1)
			go func(entry *cronEntry) {
				defer c.wg.Done()
				entry.fn()
			}(entry)
		}
	}
}

func (c *cronScheduler) next(id int) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.entries[id]
	if entry == nil {
		return time.Time{}
	}
	return entry.next
}

// tryStart 实现 SkipIfStillRunning：同一任务上一次未结束时跳过。
func (c *cronScheduler) tryStart(id int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.entries[id]
	if entry == nil || entry.running {
		return false
	}
	entry.running = true
	return true
}

func (c *cronScheduler) finish(id int) {
	c.mu.Lock()
	if entry := c.entries[id]; entry != nil {
		entry.running = false
	}
	c.mu.Unlock()
}

func (c *cronScheduler) stopAndWait(ctx context.Context) error {
	c.mu.Lock()
	if !c.started {
		c.mu.Unlock()
		return nil
	}
	c.started = false
	stop, done := c.stop, c.done
	c.mu.Unlock()
	close(stop)
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}
	finished := make(chan struct{})
	go func() {
		c.wg.Wait()
		close(finished)
	}()
	select {
	case <-finished:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
