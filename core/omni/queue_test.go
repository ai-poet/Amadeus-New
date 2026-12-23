package omni

import (
	"errors"
	"testing"
	"time"
)

func TestFrameQueueFullDropsOldestWithoutBlocking(t *testing.T) {
	queue := NewFrameQueue(3)
	if err := queue.PushControl(QueueItem{Control: "control"}); err != nil {
		t.Fatal(err)
	}
	for _, value := range []byte{1, 2} {
		if err := queue.PushAudio(QueueItem{Audio: []byte{value}}); err != nil {
			t.Fatal(err)
		}
	}

	done := make(chan error, 1)
	go func() { done <- queue.PushAudio(QueueItem{Audio: []byte{3}}) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("音频队列满时阻塞等待，未执行丢旧策略")
	}

	if got := queue.DroppedAudioFrames(); got != 1 {
		t.Fatalf("丢弃帧数 = %d，期望 1", got)
	}
	assertPoppedAudio := func(want byte) {
		t.Helper()
		item, err := queue.Pop()
		if err != nil {
			t.Fatal(err)
		}
		if len(item.Audio) != 1 || item.Audio[0] != want {
			t.Fatalf("音频帧 = %v，期望 [%d]", item.Audio, want)
		}
	}
	item, err := queue.Pop()
	if err != nil {
		t.Fatal(err)
	}
	if item.Control != "control" {
		t.Fatalf("控制帧被丢弃或改写：%v", item.Control)
	}
	assertPoppedAudio(2)
	assertPoppedAudio(3)
}

func TestFrameQueueDoesNotDropControlFrames(t *testing.T) {
	queue := NewFrameQueue(1)
	if err := queue.PushControl(QueueItem{Control: "keep"}); err != nil {
		t.Fatal(err)
	}
	if err := queue.PushAudio(QueueItem{Audio: []byte{1}}); err != nil {
		t.Fatalf("纯控制帧满队列应丢新音频而非报错: %v", err)
	}
	if err := queue.PushControl(QueueItem{Control: "new"}); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("控制帧入队错误 = %v，期望 ErrQueueFull", err)
	}
	item, err := queue.Pop()
	if err != nil {
		t.Fatal(err)
	}
	if item.Control != "keep" {
		t.Fatalf("保留的控制帧 = %v", item.Control)
	}
}

func TestFrameQueueDoneSurvivesAudioBurst(t *testing.T) {
	q := NewFrameQueue(2)
	for range 128 {
		if err := q.PushAudio(QueueItem{Audio: []byte{1}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.PushControl(QueueItem{Control: "text"}); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"usage", "emotion", "done"} {
		if err := q.PushTerminal(QueueItem{Control: kind}); err != nil {
			t.Fatal(err)
		}
	}
	if q.DroppedAudioFrames() != 128 {
		t.Fatal(q.DroppedAudioFrames())
	}
	for _, want := range []string{"text", "usage", "emotion", "done"} {
		got, _ := q.Pop()
		if got.Control != want {
			t.Fatal(got)
		}
	}
}
