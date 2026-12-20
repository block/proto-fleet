// Package session retains driver resources for independent device handles.
package session

import (
	"container/list"
	"crypto/sha256"
	"encoding/json"
	"sync"
	"time"

	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

const (
	maxEntries = 4096
	lifetime   = 5 * time.Minute
)

// Key binds a Fleet scope to the exact route and credentials that the driver
// received. Model and firmware labels do not select a network endpoint.
func Key(scope []byte, info sdk.DeviceInfo, credentials sdk.UsernamePassword) ([sha256.Size]byte, error) {
	data, err := json.Marshal(struct {
		Scope              []byte
		Host, Scheme       string
		Port, RPCPort      int32
		TLS                bool
		Class              sdk.DeviceClass
		Endpoints          []sdk.DeviceEndpoint
		Serial, MAC        string
		Username, Password string
	}{scope, info.Host, info.URLScheme, info.Port, info.RPCPort, info.RPCTLS,
		info.DeviceClass, info.Endpoints, info.SerialNumber, info.MacAddress,
		credentials.Username, credentials.Password})
	return sha256.Sum256(data), err
}

// Cache retains idle resources for a bounded lifetime. An active resource
// stays registered so overlapping handles continue to share one session.
type Cache[T any] struct {
	mu      sync.Mutex
	entries map[[sha256.Size]byte]*list.Element
	order   list.List
}

type entry[T any] struct {
	key       [sha256.Size]byte
	value     T
	close     func() error
	timer     *time.Timer
	expiresAt time.Time
	leases    int
}

// Acquire calls open under the cache lock. open must not read from the miner.
// Every successful caller owns one release.
func (c *Cache[T]) Acquire(key [sha256.Size]byte, open func() (T, func() error, error)) (T, func() error, error) {
	c.mu.Lock()
	var closeDetached func() error
	defer func() {
		c.mu.Unlock()
		if closeDetached != nil {
			_ = closeDetached()
		}
	}()
	el := c.entries[key]
	if el != nil {
		e := listEntry[T](el)
		if e.leases == 0 && !time.Now().Before(e.expiresAt) {
			closeDetached = c.detach(el)
			el = nil
		}
	}
	if el == nil {
		value, closeResource, err := open()
		if err != nil {
			return value, nil, err
		}
		if c.entries == nil {
			c.entries = make(map[[sha256.Size]byte]*list.Element)
		}
		if len(c.entries) == maxEntries {
			closeDetached = c.evictIdle()
			if closeDetached == nil {
				return value, sync.OnceValue(closeResource), nil
			}
		}
		e := &entry[T]{key: key, value: value, close: closeResource, expiresAt: time.Now().Add(lifetime)}
		el = c.order.PushFront(e)
		c.entries[key] = el
		e.timer = time.AfterFunc(time.Until(e.expiresAt), func() {
			c.mu.Lock()
			if c.entries[key] != el || e.leases != 0 {
				c.mu.Unlock()
				return
			}
			closeResource := c.detach(el)
			c.mu.Unlock()
			_ = closeResource()
		})
	} else {
		c.order.MoveToFront(el)
	}
	e := listEntry[T](el)
	e.leases++
	return e.value, sync.OnceValue(func() error {
		c.mu.Lock()
		e.leases--
		if e.leases == 0 && !time.Now().Before(e.expiresAt) {
			closeResource := c.detach(el)
			c.mu.Unlock()
			return closeResource()
		}
		c.mu.Unlock()
		return nil
	}), nil
}

func (c *Cache[T]) evictIdle() func() error {
	for el := c.order.Back(); el != nil; el = el.Prev() {
		if listEntry[T](el).leases == 0 {
			return c.detach(el)
		}
	}
	return nil
}

func (c *Cache[T]) detach(el *list.Element) func() error {
	e := listEntry[T](el)
	e.timer.Stop()
	delete(c.entries, e.key)
	c.order.Remove(el)
	return e.close
}

func listEntry[T any](el *list.Element) *entry[T] {
	return el.Value.(*entry[T]) //nolint:forcetypeassert // Only Acquire inserts list values.
}
