package omni

import (
	"errors"
	"testing"
)

func TestFrameQueueCloseDrainsBufferedItems(t *testing.T) {
	queue := NewFrameQueue(2)
	if err := queue.PushAudio(QueueItem{Audio: []byte{1}}); err != nil {
		t.Fatal(err)
	}
	if err := queue.PushControl(QueueItem{Control: "tail"}); err != nil {
		t.Fatal(err)
	}
	queue.Close()
	first, err := queue.Pop()
	if err != nil || len(first.Audio) != 1 || first.Audio[0] != 1 {
		t.Fatalf("关闭后首项 = %+v, err=%v", first, err)
	}
	second, err := queue.Pop()
	if err != nil || second.Control != "tail" {
		t.Fatalf("关闭后尾项 = %+v, err=%v", second, err)
	}
	if _, err := queue.Pop(); !errors.Is(err, ErrQueueClosed) {
		t.Fatalf("排空后 Pop 错误 = %v", err)
	}
}
