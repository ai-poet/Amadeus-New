// Command amadeus-cli streams a WAV into a Qwen Realtime session and writes
// the synthesized replies as raw 24 kHz mono signed LE PCM.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/session"
	"github.com/ai-poet/amadeus-system-new/core/transport"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "amadeus-cli:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	// `amadeus-cli voice …` manages cloned Qwen-Audio voices directly (BYOK).
	if len(args) > 0 && args[0] == "voice" {
		return runVoice(ctx, args[1:], stdout, stderr)
	}
	flags := flag.NewFlagSet("amadeus-cli", flag.ContinueOnError)
	flags.SetOutput(stderr)
	configPath := flags.String("config", "", "local JSON config (default ~/.amadeus/config.json)")
	audioPath := flags.String("audio", "", "WAV file: PCM16, mono, 16 kHz")
	turns := flags.Int("turns", 1, "number of times to send the WAV in one session")
	outPath := flags.String("out", "out.pcm", "output file: raw PCM16, mono, 24 kHz")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *turns < 1 || *audioPath == "" || flags.NArg() != 0 {
		return errors.New("use -audio <wav> and -turns N (N >= 1)")
	}
	wav, err := os.Open(*audioPath)
	if err != nil {
		return err
	}
	defer wav.Close()
	if _, err := wavPCM(wav); err != nil {
		return err
	}
	provider := config.LocalConfigProvider{Path: *configPath}
	path, err := provider.ResolvedPath()
	if err != nil {
		return err
	}
	if err := checkOutput(*outPath, *audioPath, path); err != nil {
		return err
	}
	// Publish only a complete recording. In particular, a bad config or
	// provider failure must not destroy a previous successful run.
	out, err := os.CreateTemp(filepath.Dir(*outPath), ".amadeus-pcm-*")
	if err != nil {
		return err
	}
	defer func() {
		_ = out.Close()
		_ = os.Remove(out.Name())
	}()

	record := &turnRecord{stdout: stdout, out: out, signal: make(chan struct{}, 1)}
	local := transport.LocalTransport{OnEvent: record.onEvent}
	start := time.Now()
	s, err := session.Start(ctx, provider, local, session.Options{})
	if err != nil {
		return err
	}
	defer s.Close()
	if err := checkOutput(*outPath, s.HistoryPath()); err != nil {
		return err
	}
	for turn := 1; turn <= *turns; turn++ {
		pcm, err := wavPCM(wav)
		if err != nil {
			return err
		}
		record.reset()
		t0 := time.Now()
		turnCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
		err = playInput(turnCtx, s, pcm)
		if err == nil {
			err = record.await(turnCtx, s)
		}
		cancel()
		if err != nil {
			return fmt.Errorf("turn %d: %w", turn, err)
		}
		if _, err := fmt.Fprintf(stdout, "[TURN %d] %s, %d PCM bytes\n", turn, time.Since(t0).Round(time.Millisecond), record.bytes()); err != nil {
			return err
		}
	}
	if err := s.Close(); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := os.Rename(out.Name(), *outPath); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "[DONE] %d turn(s) in %s; PCM written to %s\n", *turns, time.Since(start).Round(time.Millisecond), *outPath)
	return err
}

func checkOutput(path string, inputs ...string) error {
	out, err := os.Stat(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if out != nil && !out.Mode().IsRegular() {
		return errors.New("PCM output must be a regular file")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	for _, input := range inputs {
		if input == "" {
			continue
		}
		inputPath, err := filepath.Abs(input)
		if err != nil {
			return err
		}
		info, err := os.Stat(input)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if abs == inputPath || (out != nil && info != nil && os.SameFile(out, info)) {
			return errors.New("PCM output must be different from the WAV, config and history files")
		}
	}
	return nil
}

func playInput(ctx context.Context, s *session.ChatSession, pcm io.Reader) error {
	// A file can end at the last voiced sample. Clock 1.8 s of silence so
	// server VAD can emit speech_stopped without a local commit heuristic.
	const padFrames = 30
	frame := make([]byte, session.InputFrameBytes)
	ticker := time.NewTicker(session.InputFrameMS * time.Millisecond)
	defer ticker.Stop()
	padding := padFrames
	for padding > 0 {
		if pcm != nil {
			n, err := io.ReadFull(pcm, frame)
			if err != nil {
				if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
					return err
				}
				clear(frame[n:])
				pcm = nil
				if n == 0 {
					continue
				}
			}
		} else {
			clear(frame)
			padding--
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.Done():
			return s.Err()
		case <-ticker.C:
		}
		if err := s.AppendAudio(frame); err != nil {
			return err
		}
	}
	return nil
}

type turnRecord struct {
	mu                    sync.Mutex
	stdout, out           io.Writer
	signal                chan struct{}
	user, assistant, done bool
	pcmBytes              int
	err                   error
}

func (t *turnRecord) reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.user, t.assistant, t.done = false, false, false
	t.pcmBytes, t.err = 0, nil
}

func (t *turnRecord) onEvent(e transport.Event) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	var err error
	switch e.Kind {
	case transport.UserTranscript:
		t.user = true
		_, err = fmt.Fprintf(t.stdout, "[USER] %s\n", oneLine(e.Text))
	case transport.AssistantTranscript:
		t.assistant = true
		_, err = fmt.Fprintf(t.stdout, "[AI] %s\n", oneLine(e.Text))
	case transport.Audio:
		var n int
		n, err = t.out.Write(e.PCM)
		t.pcmBytes += n
		if err == nil && n != len(e.PCM) {
			err = io.ErrShortWrite
		}
	case transport.ResponseDone:
		t.done = true
	case transport.ServerError:
		t.err = e.Err
		if t.err == nil {
			t.err = errors.New(e.Text)
		}
	}
	if err != nil {
		t.err = err
	}
	select {
	case t.signal <- struct{}{}:
	default:
	}
	return err
}

func oneLine(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(text), "\r", ""), "\n", " ")
}

func (t *turnRecord) bytes() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.pcmBytes
}

func (t *turnRecord) await(ctx context.Context, s *session.ChatSession) error {
	for {
		t.mu.Lock()
		err, done, user, ai, audio := t.err, t.done, t.user, t.assistant, t.pcmBytes
		t.mu.Unlock()
		if err != nil {
			return err
		}
		if done {
			if !ai || audio == 0 {
				return errors.New("response finished without assistant text or PCM")
			}
			// ASR can complete after response.done.
			if user {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for transcript/reply (user=%t assistant=%t pcm=%d): %w", user, ai, audio, ctx.Err())
		case <-s.Done():
			return s.Err()
		case <-t.signal:
		}
	}
}
