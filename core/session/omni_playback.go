package session

import (
	"sync"

	"github.com/ai-poet/amadeus-system-new/core/transport"
)

// Native PCM uses the same local audio and playback-control callbacks.
type omniTransportOutput struct {
	transport transport.ServerTransport
	mu        sync.Mutex
	started   bool
}

func (o *omniTransportOutput) Audio(frame []byte) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.started {
		if err := o.transport.SendTtsStart(); err != nil {
			return err
		}
		o.started = true
	}
	return o.transport.SendAudio(frame)
}

func (o *omniTransportOutput) finish() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.started {
		return nil
	}
	o.started = false
	return o.transport.SendTtsStop()
}

func (o *omniTransportOutput) pending() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.started
}
