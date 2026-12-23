package omni

import (
	"errors"
	"sync"
	"sync/atomic"
)

var (
	ErrQueueClosed = errors.New("omni: 队列已关闭")
	ErrQueueFull   = errors.New("omni: 控制帧队列已满")
)

// QueueItem 中 Audio 与 Control 必须且只能设置一个。
type QueueItem struct {
	Audio      []byte
	Control    any
	ResponseID string
}

// FrameQueue 是有界 FIFO。音频满时丢最旧音频帧，控制帧永不因音频挤压而丢弃。
type FrameQueue struct {
	mu       sync.Mutex
	notEmpty *sync.Cond
	items    []QueueItem
	capacity int
	closed   bool
	dropped  atomic.Uint64
}

func NewFrameQueue(capacity int) *FrameQueue {
	if capacity <= 0 {
		panic("omni: 队列容量必须大于零")
	}
	queue := &FrameQueue{capacity: capacity}
	queue.notEmpty = sync.NewCond(&queue.mu)
	return queue
}

func (q *FrameQueue) PushAudio(item QueueItem) error {
	if item.Audio == nil || item.Control != nil {
		return errors.New("omni: 非法音频队列项")
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return ErrQueueClosed
	}
	if len(q.items) >= q.capacity && !q.evictAudioLocked() {
		q.dropped.Add(1)
		return nil
	}
	q.items = append(q.items, item)
	q.notEmpty.Signal()
	return nil
}

func (q *FrameQueue) evictAudioLocked() bool {
	for i, item := range q.items {
		if item.Audio != nil {
			copy(q.items[i:], q.items[i+1:])
			q.items[len(q.items)-1] = QueueItem{}
			q.items = q.items[:len(q.items)-1]
			q.dropped.Add(1)
			return true
		}
	}
	return false
}

func (q *FrameQueue) PushControl(item QueueItem) error {
	return q.pushControl(item, 0)
}

// A done event may emit usage, emotion and the playback fence together.
func (q *FrameQueue) PushTerminal(item QueueItem) error { return q.pushControl(item, 3) }

func (q *FrameQueue) pushControl(item QueueItem, reserve int) error {
	if item.Control == nil || item.Audio != nil {
		return errors.New("omni: 非法控制队列项")
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return ErrQueueClosed
	}
	if len(q.items) >= q.capacity && !q.evictAudioLocked() && len(q.items) >= q.capacity+reserve {
		last, ok := q.items[len(q.items)-1].Control.(Message)
		next, okNext := item.Control.(Message)
		if ok && okNext && last.Kind == MessageTextDelta && next.Kind == MessageTextDelta &&
			last.Text != nil && next.Text != nil && last.Text.ResponseID == next.Text.ResponseID && last.Text.ItemID == next.Text.ItemID && len(last.Text.Delta)+len(next.Text.Delta) <= 65536 {
			merged := *last.Text
			merged.Delta += next.Text.Delta
			last.Text = &merged
			q.items[len(q.items)-1].Control = last
			return nil
		}

		return ErrQueueFull
	}
	q.items = append(q.items, item)
	q.notEmpty.Signal()
	return nil
}

func (q *FrameQueue) Pop() (QueueItem, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.items) == 0 && !q.closed {
		q.notEmpty.Wait()
	}
	if len(q.items) == 0 && q.closed {
		return QueueItem{}, ErrQueueClosed
	}
	item := q.items[0]
	copy(q.items, q.items[1:])
	q.items[len(q.items)-1] = QueueItem{}
	q.items = q.items[:len(q.items)-1]
	return item, nil
}

// ClearAudio 用于服务端打断，保留文本、表情和 usage 等控制消息。
func (q *FrameQueue) ClearAudio() {
	q.mu.Lock()
	defer q.mu.Unlock()
	kept := q.items[:0]
	for _, item := range q.items {
		if item.Audio == nil {
			kept = append(kept, item)
		}
	}
	for index := len(kept); index < len(q.items); index++ {
		q.items[index] = QueueItem{}
	}
	q.items = kept
}

func (q *FrameQueue) Close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
	q.notEmpty.Broadcast()
}

func (q *FrameQueue) DroppedAudioFrames() uint64 {
	return q.dropped.Load()
}

func (q *FrameQueue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items)
}
