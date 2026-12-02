package observations

import (
	"container/list"
	"strconv"
	"sync"
	"time"

	"github.com/jooservices/xflickr/internal/catalog/app"
	"github.com/jooservices/xflickr/internal/catalog/domain"
)

type cacheKey struct {
	userID, accountID int64
	kind, id          string
}

type cacheValue struct {
	key       cacheKey
	expiresAt time.Time
}

// Cache stores only observation IDs from successfully committed pages.
// Its bounded LRU is shared by the crawl engine's concurrent workers.
type Cache struct {
	mu      sync.Mutex
	entries map[cacheKey]*list.Element
	order   list.List
	size    int
	ttl     time.Duration
	now     func() time.Time
}

func NewCache() *Cache {
	return &Cache{entries: make(map[cacheKey]*list.Element), now: time.Now}
}

func (c *Cache) Configure(size int, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.size, c.ttl = size, ttl
	if size <= 0 || ttl <= 0 {
		c.entries = make(map[cacheKey]*list.Element)
		c.order.Init()
		return
	}
	for len(c.entries) > size {
		c.evictOldest()
	}
}

func (c *Cache) Has(fact app.Observation) bool {
	if c == nil {
		return false
	}
	key := cacheKey{fact.UserID, fact.FlickrAccountID, fact.RecordKind, fact.RecordID}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.size <= 0 {
		return false
	}
	entry, ok := c.entries[key]
	if !ok {
		return false
	}
	if !c.now().Before(entry.Value.(cacheValue).expiresAt) {
		c.order.Remove(entry)
		delete(c.entries, key)
		return false
	}
	c.order.MoveToFront(entry)
	return true
}

// Remember records facts after the enclosing page transaction has committed.
func (c *Cache) Remember(userID, accountID int64, people []domain.Person, photos []domain.Photo) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.size <= 0 || c.ttl <= 0 {
		return
	}
	expiresAt := c.now().Add(c.ttl)
	add := func(kind, id string) {
		if id == "" {
			return
		}
		key := cacheKey{userID, accountID, kind, id}
		if entry, ok := c.entries[key]; ok {
			entry.Value = cacheValue{key, expiresAt}
			c.order.MoveToFront(entry)
		} else {
			c.entries[key] = c.order.PushFront(cacheValue{key, expiresAt})
		}
		for len(c.entries) > c.size {
			c.evictOldest()
		}
	}
	for _, person := range people {
		add("person", person.NSID)
	}
	for _, photo := range photos {
		add("photo", strconv.FormatInt(photo.ID, 10))
	}
}

func (c *Cache) evictOldest() {
	entry := c.order.Back()
	if entry == nil {
		return
	}
	delete(c.entries, entry.Value.(cacheValue).key)
	c.order.Remove(entry)
}
