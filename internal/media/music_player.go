package media

import (
	"context"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/audio"
	"github.com/nsgo-dev/nsgo/audio/stream"
	"github.com/nsgo-dev/nsgo/core"
)

// MusicState captures the single-channel playlist preview player state.
type MusicState struct {
	TrackID   string
	Playing   bool
	Buffering bool
	Position  time.Duration
	Duration  time.Duration
	Error     string
}

// MusicPlayer streams authenticated remote agent playlist tracks via NSGo
// audio/stream.Open + audio.NewPlayer.
type MusicPlayer struct {
	mu       sync.Mutex
	cx       *core.Scope
	input    *stream.Input
	player   *audio.Player
	state    MusicState
	onChange func(MusicState)
	seq      uint64
}

func NewMusicPlayer(cx *core.Scope, onChange func(MusicState)) *MusicPlayer {
	return &MusicPlayer{cx: cx, onChange: onChange}
}

func (m *MusicPlayer) State() MusicState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

// PlayStream opens and plays an authenticated remote HTTP audio track.
func (m *MusicPlayer) PlayStream(trackID, streamURL, bearerToken, fileExtName string) {
	m.Stop()

	m.mu.Lock()
	m.seq++
	mySeq := m.seq
	m.state = MusicState{TrackID: trackID, Buffering: true}
	cx := m.cx
	m.mu.Unlock()
	m.emit()

	if cx == nil || cx.Disposed() {
		return
	}

	headers := map[string]string{}
	if bearerToken != "" {
		headers["Authorization"] = "Bearer " + bearerToken
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		var src audio.Source
		var input *stream.Input
		if in, err := stream.Open(ctx, stream.Source{
			URI:     streamURL,
			Headers: headers,
			Name:    fileExtName,
		}); err == nil {
			input = in
			src = in.Source
		} else {
			// Fallback to direct URI (query token is already embedded in streamURL).
			src = audio.Source{URI: streamURL}
		}

		cx.Post(func() {
			m.mu.Lock()
			if mySeq != m.seq {
				m.mu.Unlock()
				if input != nil {
					input.Close()
				}
				return
			}
			m.input = input
			player := audio.NewPlayer(cx, src, audio.PlayerOptions{
				AudioSession: core.AudioSessionPlayback,
				OnLoad: func(dur time.Duration) {
					m.mu.Lock()
					if mySeq == m.seq {
						m.state.Duration = dur
					}
					m.mu.Unlock()
					m.emit()
				},
				OnProgress: func(pos, dur time.Duration) {
					m.mu.Lock()
					if mySeq == m.seq {
						m.state.Position = pos
						if dur > 0 {
							m.state.Duration = dur
						}
					}
					m.mu.Unlock()
					m.emit()
				},
				OnBuffer: func(buf bool) {
					m.mu.Lock()
					if mySeq == m.seq {
						m.state.Buffering = buf
					}
					m.mu.Unlock()
					m.emit()
				},
				OnPause: func(_ audio.PauseReason) {
					m.mu.Lock()
					if mySeq == m.seq {
						m.state.Playing = false
					}
					m.mu.Unlock()
					m.emit()
				},
				OnEnd: func() {
					m.mu.Lock()
					if mySeq == m.seq {
						m.state.Playing = false
						m.state.Position = 0
					}
					m.mu.Unlock()
					m.emit()
				},
				OnError: func(err error) {
					m.mu.Lock()
					if mySeq == m.seq {
						m.state.Playing = false
						m.state.Buffering = false
						if err != nil {
							m.state.Error = err.Error()
						}
					}
					m.mu.Unlock()
					m.emit()
				},
			})
			m.player = player
			m.mu.Unlock()

			player.Play(func(err error) {
				m.mu.Lock()
				if mySeq == m.seq {
					m.state.Buffering = false
					if err != nil {
						m.state.Error = err.Error()
						m.state.Playing = false
					} else {
						m.state.Playing = true
					}
				}
				m.mu.Unlock()
				m.emit()
			})
		})
	}()
}

// TogglePause toggles pause/resume on the active track.
func (m *MusicPlayer) TogglePause() {
	m.mu.Lock()
	p := m.player
	playing := m.state.Playing
	cx := m.cx
	m.mu.Unlock()
	if p == nil || cx == nil || cx.Disposed() {
		return
	}
	cx.Post(func() {
		if playing {
			p.Pause()
		} else {
			p.Play(func(err error) {
				m.mu.Lock()
				m.state.Playing = err == nil
				m.mu.Unlock()
				m.emit()
			})
		}
	})
}

// Stop stops playback and releases player and stream input.
func (m *MusicPlayer) Stop() {
	m.mu.Lock()
	m.seq++
	p := m.player
	in := m.input
	m.player = nil
	m.input = nil
	m.state = MusicState{}
	cx := m.cx
	m.mu.Unlock()

	if p != nil && cx != nil && !cx.Disposed() {
		cx.Post(func() {
			p.Close()
		})
	}
	if in != nil {
		in.Close()
	}
	m.emit()
}

func (m *MusicPlayer) emit() {
	m.mu.Lock()
	st := m.state
	fn := m.onChange
	m.mu.Unlock()
	if fn != nil {
		fn(st)
	}
}
