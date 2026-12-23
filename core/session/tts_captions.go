package session

import (
	"strings"
	"sync"

	"github.com/ai-poet/amadeus-system-new/core/transport"
)

// Preparation can run ahead of audio delivery. Keep the original display text
// paired with the (possibly translated) text sent to the synthesizer.
type ttsCaptions struct {
	mu      sync.Mutex
	output  transport.ServerTransport
	pending []omniTTSSegment
}

func (c *ttsCaptions) add(segment omniTTSSegment) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pending = append(c.pending, segment)
	if len(c.pending) == 1 {
		return c.startNext()
	}
	return nil
}

// Display-only segments have no audio boundary. Close them immediately once
// all preceding speech has finished.
func (c *ttsCaptions) startNext() error {
	for len(c.pending) > 0 {
		segment := c.pending[0]
		if err := c.output.SendSentenceStart(segment.display); err != nil {
			return err
		}
		if segment.text != "" {
			return nil
		}
		if err := c.output.SendSentenceEnd(segment.display); err != nil {
			return err
		}
		c.pending = c.pending[1:]
	}
	return nil
}

func (c *ttsCaptions) endCurrent() error {
	if err := c.output.SendSentenceEnd(c.pending[0].display); err != nil {
		return err
	}
	c.pending = c.pending[1:]
	return c.startNext()
}

// A provider may split or join continue-task inputs. Only retire text it
// actually acknowledged; unmatched captions wait for successful task drain.
func (c *ttsCaptions) sentenceEnd(spoken string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.pending) > 0 && spoken != "" {
		current := &c.pending[0]
		if !strings.HasPrefix(spoken, current.text) {
			current.text = strings.TrimSpace(strings.TrimPrefix(current.text, spoken))
			break
		}
		spoken = strings.TrimSpace(spoken[len(current.text):])
		if err := c.endCurrent(); err != nil {
			return err
		}
	}
	return nil
}

// Called only once the producer and synthesizer have both stopped.
func (c *ttsCaptions) finish() error {
	for len(c.pending) > 0 {
		if err := c.endCurrent(); err != nil {
			return err
		}
	}
	return nil
}
