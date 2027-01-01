package main

import (
	"bytes"
	"container/list"
	"image"
	"io/fs"
	"sync"

	"github.com/nsgo-dev/nsgo/core"
	"golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

// Encoded WebP, decoded RGBA and driver copies have different lifetimes.
// Charge compressed sources a conservative decoded estimate as well.
type petTexture struct {
	key              string
	src              core.ImageSource
	encoded, decoded int
	peak             int
}
type petLRU struct {
	order                   list.List
	items                   map[string]*list.Element
	limit, encoded, decoded int
	epoch                   uint64
}

func (c *petLRU) reset() {
	c.epoch++
	c.order.Init()
	clear(c.items)
	c.encoded, c.decoded = 0, 0
}
func (c *petLRU) get(key string) (core.ImageSource, bool) {
	if e := c.items[key]; e != nil {
		c.order.MoveToFront(e)
		return e.Value.(petTexture).src, true
	}
	return core.ImageSource{}, false
}
func (c *petLRU) put(t petTexture) bool {
	if _, ok := c.get(t.key); ok {
		return true
	}
	if t.encoded+t.decoded > c.limit {
		return false
	}
	if c.items == nil {
		c.items = map[string]*list.Element{}
	}
	c.items[t.key] = c.order.PushFront(t)
	c.encoded += t.encoded
	c.decoded += t.decoded
	for c.encoded+c.decoded > c.limit || c.order.Len() > 128 {
		e := c.order.Back()
		old := c.order.Remove(e).(petTexture)
		delete(c.items, old.key)
		c.encoded -= old.encoded
		c.decoded -= old.decoded
	}
	return true
}

// A cache owns one worker. No goroutine remains parked after the queue drains.
type petDecodeQueue struct {
	sync.Mutex
	peakBytes int
	epoch     uint64
	pending   map[string]bool
	jobs      []func()
}

func (q *petDecodeQueue) submit(epoch uint64, key string, job func()) {
	q.Lock()
	defer q.Unlock()
	if epoch < q.epoch {
		return
	}
	if epoch != q.epoch {
		// Keep the running job as the single worker's queue head. Its result
		// is guarded by the cache epoch. Queued jobs are no longer needed.
		q.epoch = epoch
		clear(q.pending)
		if len(q.jobs) > 1 {
			clear(q.jobs[1:])
			q.jobs = q.jobs[:1]
		}
	}
	if q.pending[key] || len(q.pending) >= 12 {
		return
	}
	if q.pending == nil {
		q.pending = map[string]bool{}
	}
	q.pending[key] = true
	q.jobs = append(q.jobs, func() {
		job()
		q.Lock()
		if q.epoch == epoch {
			delete(q.pending, key)
		}
		q.Unlock()
	})
	if len(q.jobs) > 1 {
		return
	}
	go func() {
		for {
			q.Lock()
			run := q.jobs[0]
			q.Unlock()
			run()
			q.Lock()
			q.jobs[0] = nil
			q.jobs = q.jobs[1:]
			empty := len(q.jobs) == 0
			q.Unlock()
			if empty {
				return
			}
		}
	}()
}

func (l *petSpriteLibrary) enableWorkers(small bool) {
	l.target = 1024
	if small {
		l.target = 512
		l.cache.limit = 14 << 20
		l.clipCache.limit = 5 << 20
	}
}

func readPetTexture(files fs.FS, key, rel string, target int) petTexture {
	t := petTexture{key: key}
	data, err := fs.ReadFile(files, rel)
	if err != nil || len(data) == 0 {
		return t
	}
	cfg, err := webp.DecodeConfig(bytes.NewReader(data))
	if target == 0 { // encoded consumers (Widget and synchronous library queries)
		t.src.Data = data
		t.encoded = len(data)
		t.decoded = cfg.Width * cfg.Height * 4
		return t
	}
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width*cfg.Height > 4096*2160 {
		return t
	}
	im, err := webp.Decode(bytes.NewReader(data))
	if err != nil {
		return t
	}
	w := min(target, cfg.Width)
	h := max(1, cfg.Height*w/cfg.Width)
	pixels := image.NewRGBA(image.Rect(0, 0, w, h))
	if w == cfg.Width {
		draw.Draw(pixels, pixels.Bounds(), im, image.Point{}, draw.Src)
	} else {
		draw.ApproxBiLinear.Scale(pixels, pixels.Bounds(), im, im.Bounds(), draw.Src, nil)
	}
	t.src = core.ImageSource{Pixels: pixels, Frozen: true}
	t.decoded = len(pixels.Pix)
	t.peak = len(data) + cfg.Width*cfg.Height*4 + t.decoded
	return t
}

func (l *petSpriteLibrary) texture(files fs.FS, c *petLRU, q *petDecodeQueue, key, rel string) (core.ImageSource, bool) {
	if rel == "" || files == nil {
		return core.ImageSource{}, true
	}
	l.mu.Lock()
	if src, ok := c.get(key); ok {
		l.mu.Unlock()
		return src, true
	}
	epoch := c.epoch
	target := l.target
	l.mu.Unlock()
	var result core.ImageSource
	load := func() {
		l.mu.RLock()
		stale := epoch != c.epoch
		l.mu.RUnlock()
		if stale {
			return
		}
		t := readPetTexture(files, key, rel, target)
		q.Lock()
		q.peakBytes = max(q.peakBytes, t.peak)
		q.Unlock()
		l.mu.Lock()
		defer l.mu.Unlock()
		if epoch != c.epoch {
			return
		}
		if !c.put(t) {
			l.overBudget = true
			return
		}
		result = t.src
		if c == &l.cache {
			l.revision++
		}
	}
	if target == 0 {
		load()
		return result, true
	}
	q.submit(epoch, key, load)
	return core.ImageSource{}, false
}

func (l *petSpriteLibrary) clearTextures() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cache.reset()
	l.clipCache.reset()
	l.clipCacheKey = ""
	l.overBudget = false
	clear(l.selected)
	if l.variants != nil {
		for _, sel := range l.variants.selectors {
			*sel = petTierSelector{}
		}
	}
	l.revision++
}
