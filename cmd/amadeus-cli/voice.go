package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/providers/tts/qwenaudio"
)

// voiceCommand manages cloned Qwen-Audio voices straight against DashScope
// with a user API key (BYOK). It exists so a clone can be listed or deleted
// from a terminal without going through the app's X-Amadeus-Token-protected
// /api/system/voice-clone bridge (the token is random per launch and only
// injected into the WebView).
//
//	amadeus-cli voice -api-key sk-… -action list   -prefix r3voice
//	amadeus-cli voice -api-key sk-… -action query  -voice-id r3voice-fd09…
//	amadeus-cli voice -api-key sk-… -action delete -voice-id r3voice-fd09…
//
// A short voice id ("r3voice-fd09…") is accepted everywhere: it is completed
// to the full "{target_model}-{prefix}-{唯一标识}" id, and for delete the
// account's list_voice is consulted first so the real id is removed.
func runVoice(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("amadeus-cli voice", flag.ContinueOnError)
	flags.SetOutput(stderr)
	apiKey := flags.String("api-key", "", "Qwen (DashScope) API key of the account that owns the voice (default $DASHSCOPE_API_KEY)")
	region := flags.String("region", "beijing", "beijing (default) or singapore — must match the region the voice was created in")
	baseURL := flags.String("base-url", "", "override the customization endpoint (advanced)")
	workspace := flags.String("workspace", "", "X-DashScope-WorkSpace header (rarely needed)")
	action := flags.String("action", "list", "list | query | delete")
	voiceID := flags.String("voice-id", "", "voice id (short tail like r3voice-fd09… or the full id)")
	prefix := flags.String("prefix", "", "voice-name prefix filter for -action list")
	targetModel := flags.String("target-model", qwenaudio.DefaultCloneTargetModel, "target model recorded with the clone")
	if err := flags.Parse(args); err != nil {
		return err
	}
	key := strings.TrimSpace(*apiKey)
	if key == "" {
		key = strings.TrimSpace(os.Getenv("DASHSCOPE_API_KEY"))
	}
	if key == "" {
		return errors.New("missing API key: pass -api-key or set DASHSCOPE_API_KEY")
	}
	client := &qwenaudio.CloneClient{APIKey: key, BaseURL: strings.TrimSpace(*baseURL), Region: strings.TrimSpace(*region), Workspace: strings.TrimSpace(*workspace), Model: strings.TrimSpace(*targetModel)}
	reqCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	switch strings.ToLower(strings.TrimSpace(*action)) {
	case "list":
		entries, err := client.ListVoices(reqCtx, *prefix)
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			fmt.Fprintln(stdout, "(no voices)")
			return nil
		}
		for _, e := range entries {
			fmt.Fprintf(stdout, "%s\t%s\t%s\n", e.VoiceID, e.Status, e.TargetModel)
		}
		return nil
	case "query":
		id := qwenaudio.NormalizeVoiceID(*voiceID, client.TargetModel())
		if strings.TrimSpace(*voiceID) == "" {
			return errors.New("-voice-id is required for query")
		}
		status, err := client.QueryVoice(reqCtx, id)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "%s\t%s\n", id, status)
		return nil
	case "delete":
		short := strings.TrimSpace(*voiceID)
		if short == "" {
			return errors.New("-voice-id is required for delete")
		}
		full := qwenaudio.NormalizeVoiceID(short, client.TargetModel())
		// Resolve the account's real id first when only the tail is known.
		if prefix := shortTailPrefix(short); prefix != "" {
			if entries, err := client.ListVoices(reqCtx, prefix); err == nil {
				for _, e := range entries {
					if strings.EqualFold(e.VoiceID, full) || strings.HasSuffix(strings.ToLower(e.VoiceID), "-"+strings.ToLower(short)) {
						full = e.VoiceID
						break
					}
				}
			}
		}
		if err := client.DeleteVoice(reqCtx, full); err != nil {
			var ce *qwenaudio.CloneError
			if errors.As(err, &ce) && ce.IsResourceNotExist() {
				fmt.Fprintf(stdout, "already gone (ResourceNotExist): %s\n", full)
				return nil
			}
			return err
		}
		status, qerr := client.QueryVoice(reqCtx, full)
		if qerr == nil {
			return fmt.Errorf("delete_voice returned OK but the voice is still queryable (status %q): %s", strings.TrimSpace(status), full)
		}
		fmt.Fprintf(stdout, "deleted: %s\n", full)
		return nil
	default:
		return fmt.Errorf("unknown -action %q (want list, query or delete)", *action)
	}
}

// shortTailPrefix returns the voice-name prefix of a short voice id
// ("r3voice-fd09…" → "r3voice"); "" for a full id or a bare prefix.
func shortTailPrefix(voiceID string) string {
	low := strings.ToLower(strings.TrimSpace(voiceID))
	if low == "" || strings.HasPrefix(low, "qwen-audio") || strings.HasPrefix(low, "cosyvoice") {
		return ""
	}
	i := strings.IndexByte(low, '-')
	if i <= 0 || i == len(low)-1 {
		return ""
	}
	return voiceID[:i]
}
