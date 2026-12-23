package session

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

func makeLargeTestPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	rng := rand.New(rand.NewSource(42))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(rng.Intn(256)),
				G: uint8((x*3 + y*5) % 256),
				B: uint8(rng.Intn(256)),
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode failed: %v", err)
	}
	return buf.Bytes()
}

func TestCompressOmniImageLargePNGFitsFrameLimit(t *testing.T) {
	raw := makeLargeTestPNG(t, 1280, 713)
	if len(raw) <= omniInputImageMaxBytes {
		t.Fatalf("test fixture must exceed limit: %d", len(raw))
	}
	out, err := compressOmniImage(raw, omniInputImageMaxBytes)
	if err != nil {
		t.Fatalf("compressOmniImage failed: %v", err)
	}
	if len(out) > omniInputImageMaxBytes {
		t.Fatalf("compressed size = %d, want <= %d", len(out), omniInputImageMaxBytes)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("compressed output is not a valid JPEG: %v", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 1280 || cfg.Height > 713 {
		t.Fatalf("unexpected compressed dimensions: %dx%d", cfg.Width, cfg.Height)
	}
}

func TestCompressOmniImageRejectsOversizedPixelsBeforeFullDecode(t *testing.T) {
	// 极小的 PNG 文件头声明 5000x5000（2500 万像素，超过像素上限且单边合法），必须在完整解码前被拒绝，避免 OOM。
	sig := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}
	var ihdr bytes.Buffer
	_ = binary.Write(&ihdr, binary.BigEndian, uint32(5000))
	_ = binary.Write(&ihdr, binary.BigEndian, uint32(5000))
	ihdr.Write([]byte{8, 2, 0, 0, 0})
	chunkType := []byte("IHDR")
	crc := crc32.NewIEEE()
	_, _ = crc.Write(chunkType)
	_, _ = crc.Write(ihdr.Bytes())
	var raw bytes.Buffer
	raw.Write(sig)
	_ = binary.Write(&raw, binary.BigEndian, uint32(13))
	raw.Write(chunkType)
	raw.Write(ihdr.Bytes())
	_ = binary.Write(&raw, binary.BigEndian, crc.Sum32())

	if _, err := compressOmniImage(raw.Bytes(), omniInputImageMaxBytes); err == nil || !strings.Contains(err.Error(), "像素") {
		t.Fatalf("oversized pixel image err = %v, want pixel limit error", err)
	}

	// 极端长宽比：总像素不高但单边超过限制，也必须拒绝。
	var wide bytes.Buffer
	wide.Write(sig)
	ihdr.Reset()
	_ = binary.Write(&ihdr, binary.BigEndian, uint32(omniInputImageMaxSide+1))
	_ = binary.Write(&ihdr, binary.BigEndian, uint32(10))
	ihdr.Write([]byte{8, 2, 0, 0, 0})
	crc.Reset()
	_, _ = crc.Write(chunkType)
	_, _ = crc.Write(ihdr.Bytes())
	_ = binary.Write(&wide, binary.BigEndian, uint32(13))
	wide.Write(chunkType)
	wide.Write(ihdr.Bytes())
	_ = binary.Write(&wide, binary.BigEndian, crc.Sum32())
	if _, err := compressOmniImage(wide.Bytes(), omniInputImageMaxBytes); err == nil || !strings.Contains(err.Error(), "边长") {
		t.Fatalf("oversized side image err = %v, want side limit error", err)
	}
}

func TestDecodeOmniImageInputSupportsDataURLAndRejectsInvalid(t *testing.T) {
	raw := makeLargeTestPNG(t, 16, 16)
	if _, mime, err := decodeOmniImageInput("data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)); err != nil || !strings.HasPrefix(mime, "image/") {
		t.Fatalf("data URL decode err=%v mime=%q", err, mime)
	}
	if _, _, err := decodeOmniImageInput("data:image/png;base64,@@@"); err == nil {
		t.Fatal("invalid base64 should return error")
	}
	if _, _, err := decodeOmniImageInput(""); err == nil {
		t.Fatal("empty input should return error")
	}
}

func TestPrepareOmniContentForDialectQwenUsesAppendImage(t *testing.T) {
	raw := makeLargeTestPNG(t, 640, 480)
	content := []omni.ConversationContent{
		{Type: "input_text", Text: "请描述这张图片"},
		{Type: "input_image", ImageURL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)},
	}
	updated, images, err := prepareOmniContentForDialect(omni.DialectQwen, content)
	if err != nil {
		t.Fatalf("prepareOmniContentForDialect failed: %v", err)
	}
	if len(images) != 1 || len(images[0]) > omniInputImageMaxBytes {
		t.Fatalf("qwen images = %d, max bytes check failed", len(images))
	}
	if _, err := jpeg.Decode(bytes.NewReader(images[0])); err != nil {
		t.Fatalf("qwen append image is not JPEG: %v", err)
	}
	if len(updated) != 1 || updated[0].Type != "input_text" {
		t.Fatalf("qwen updated content = %+v, want only input_text", updated)
	}
	for _, item := range updated {
		if item.Type == "input_image" {
			t.Fatalf("qwen content must not keep input_image: %+v", updated)
		}
	}
}

func TestPrepareOmniContentForDialectOpenAICompressesLargeImage(t *testing.T) {
	raw := makeLargeTestPNG(t, 800, 600)
	content := []omni.ConversationContent{
		{Type: "input_text", Text: "看图"},
		{Type: "input_image", ImageURL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)},
	}
	updated, images, err := prepareOmniContentForDialect(omni.DialectOpenAI, content)
	if err != nil {
		t.Fatalf("prepareOmniContentForDialect failed: %v", err)
	}
	if len(images) != 0 {
		t.Fatalf("openai should not use AppendImage, got %d", len(images))
	}
	if len(updated) != 2 || updated[1].Type != "input_image" {
		t.Fatalf("openai updated content = %+v", updated)
	}
	dataURL := updated[1].ImageURL
	if !strings.HasPrefix(dataURL, "data:image/jpeg;base64,") {
		t.Fatalf("compressed image URL prefix = %q", dataURL[:min(len(dataURL), 40)])
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(dataURL, "data:image/jpeg;base64,"))
	if err != nil {
		t.Fatalf("decode compressed data URL: %v", err)
	}
	if len(decoded) > omniInputImageMaxBytes {
		t.Fatalf("compressed openai image = %d bytes, want <= %d", len(decoded), omniInputImageMaxBytes)
	}
	if _, err := jpeg.Decode(bytes.NewReader(decoded)); err != nil {
		t.Fatalf("openai compressed image is not JPEG: %v", err)
	}
}

func startFakeQwenOmniSession(t *testing.T, cfg omni.SessionConfig) (*OmniSession, chan map[string]json.RawMessage, *websocket.Conn) {
	t.Helper()
	return startFakeQwenOmniSessionWithConfig(t, OmniSessionConfig{
		Session: cfg, TurnTimeout: 15 * time.Second,
	})
}

func startFakeQwenOmniSessionWithConfig(t *testing.T, cfg OmniSessionConfig) (*OmniSession, chan map[string]json.RawMessage, *websocket.Conn) {
	t.Helper()
	up := newFakeRealtimeUpstream(t)
	cfg.Upstream = omni.ClientConfig{
		URL:     up.url() + "/api-ws/v1/realtime",
		Model:   "qwen3.8-omni-flash-realtime",
		Dialect: omni.DialectQwen,
	}
	cfg.TTSMode = OmniTTSModeAudio
	cfg.HandshakeTimeout = 2 * time.Second
	session, err := NewOmniSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })

	started := make(chan error, 1)
	go func() { started <- session.Start(context.Background()) }()

	var conn *websocket.Conn
	select {
	case conn = <-up.connCh:
	case <-time.After(2 * time.Second):
		t.Fatal("等待假上游连接超时")
	}
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionCreated})
	readRealtimeEvent(t, up.events, omni.EventSessionUpdate)
	writeRealtimeEvent(t, conn, map[string]any{"type": omni.EventSessionUpdated, "session": map[string]any{"id": "sess_qwen_img"}})
	if err := <-started; err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	return session, up.events, conn
}

func assertSessionUpdateTurnDetectionNull(t *testing.T, ev map[string]json.RawMessage) {
	t.Helper()
	var sess map[string]json.RawMessage
	if err := json.Unmarshal(ev["session"], &sess); err != nil {
		t.Fatalf("unmarshal session.update session: %v", err)
	}
	rawTD, ok := sess["turn_detection"]
	if !ok {
		t.Fatalf("session.update missing turn_detection: %s", string(ev["session"]))
	}
	if strings.TrimSpace(string(rawTD)) != "null" {
		t.Fatalf("session.update turn_detection = %s, want null", string(rawTD))
	}
}

func assertSessionUpdateTurnDetectionServerVAD(t *testing.T, ev map[string]json.RawMessage, wantCreateResponse *bool) {
	t.Helper()
	var sess map[string]json.RawMessage
	if err := json.Unmarshal(ev["session"], &sess); err != nil {
		t.Fatalf("unmarshal session.update session: %v", err)
	}
	rawTD, ok := sess["turn_detection"]
	if !ok {
		t.Fatalf("session.update missing turn_detection: %s", string(ev["session"]))
	}
	var td omni.TurnDetection
	if err := json.Unmarshal(rawTD, &td); err != nil {
		t.Fatalf("unmarshal turn_detection %s: %v", string(rawTD), err)
	}
	if td.Type != "server_vad" {
		t.Fatalf("restored turn_detection.type = %q, want server_vad", td.Type)
	}
	if wantCreateResponse != nil {
		if td.CreateResponse == nil || *td.CreateResponse != *wantCreateResponse {
			t.Fatalf("restored turn_detection.create_response = %v, want %v", td.CreateResponse, *wantCreateResponse)
		}
	}
}

func assertQwenPrerollSilenceEvent(t *testing.T, audioEv map[string]json.RawMessage) {
	t.Helper()
	var gotAudio string
	if err := json.Unmarshal(audioEv["audio"], &gotAudio); err != nil {
		t.Fatal(err)
	}
	audioBytes, err := base64.StdEncoding.DecodeString(gotAudio)
	if err != nil {
		t.Fatalf("decode preroll audio: %v", err)
	}
	if len(audioBytes) != omniQwenImageAudioPrerollBytes {
		t.Fatalf("preroll audio bytes = %d, want %d", len(audioBytes), omniQwenImageAudioPrerollBytes)
	}
	for _, b := range audioBytes {
		if b != 0 {
			t.Fatalf("preroll audio must be PCM silence, got non-zero byte %d", b)
		}
	}
}

func assertQwenAppendJPEGEvent(t *testing.T, imgEv map[string]json.RawMessage) {
	t.Helper()
	var gotImage string
	if err := json.Unmarshal(imgEv["image"], &gotImage); err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.StdEncoding.DecodeString(gotImage)
	if err != nil {
		t.Fatalf("decode input_image_buffer.append image: %v", err)
	}
	if len(decoded) > omniInputImageMaxBytes {
		t.Fatalf("append image = %d bytes, want <= %d", len(decoded), omniInputImageMaxBytes)
	}
	if _, err := jpeg.Decode(bytes.NewReader(decoded)); err != nil {
		t.Fatalf("append image is not JPEG: %v", err)
	}
}

func assertQwenTextOnlyUserItemEvent(t *testing.T, itemEv map[string]json.RawMessage) {
	t.Helper()
	var item omni.ConversationItem
	if err := json.Unmarshal(itemEv["item"], &item); err != nil {
		t.Fatal(err)
	}
	if item.Role != "user" || len(item.Content) != 1 || item.Content[0].Type != "input_text" {
		t.Fatalf("qwen user item = %+v, want only input_text", item)
	}
	if item.Content[0].Text != "请描述这张图片" {
		t.Fatalf("附图文本改变: %q", item.Content[0].Text)
	}
}

func sendQwenTestImage(t *testing.T, session *OmniSession) <-chan error {
	t.Helper()
	raw := makeLargeTestPNG(t, 64, 48)
	content := []omni.ConversationContent{
		{Type: "input_text", Text: "请描述这张图片"},
		{Type: "input_image", ImageURL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)},
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- session.CreateUserMessage(content)
	}()

	return errCh
}

func waitQwenImageResult(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("等待附图请求返回超时")
		return nil
	}
}

func assertNoQwenEvent(t *testing.T, events <-chan map[string]json.RawMessage) {
	t.Helper()
	select {
	case ev := <-events:
		t.Fatalf("收到非预期事件 %s", ev["type"])
	case <-time.After(50 * time.Millisecond):
	}
}

func TestOmniSessionCreateUserMessageQwenSendsAppendImageBeforeTextAndResponse(t *testing.T) {
	cfg := omni.DefaultQwenSessionConfig(false, "longanlingxin", "")
	createResp := false
	cfg.TurnDetection.CreateResponse = &createResp
	session, events, conn := startFakeQwenOmniSession(t, cfg)

	// 工具更新的同名 ACK 可以在临时切换请求之后才到。
	if err := session.UpdateTools(nil); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, events, omni.EventSessionUpdate)
	errCh := sendQwenTestImage(t, session)

	// 1. 临时切换为 manual（turn_detection: null）并等待 session.updated。
	switchEv := readRealtimeEvent(t, events, omni.EventSessionUpdate)
	assertSessionUpdateTurnDetectionNull(t, switchEv)
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated})
	assertNoQwenEvent(t, events)
	writeRealtimeEvent(t, conn, map[string]any{"type": omni.EventSessionUpdated, "session": map[string]any{"id": "sess_qwen_img"}})

	// 2. 发送 640B 静音、JPEG 图片并提交缓冲区。
	audioEv := readRealtimeEvent(t, events, omni.EventInputAudioBufferAppend)
	assertQwenPrerollSilenceEvent(t, audioEv)
	imgEv := readRealtimeEvent(t, events, omni.EventInputImageBufferAppend)
	assertQwenAppendJPEGEvent(t, imgEv)
	readRealtimeEvent(t, events, omni.EventInputAudioBufferCommit)
	// 晚到的 speech_stopped 不能堵塞唯一消费 committed 的 eventLoop。
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped})
	assertNoQwenEvent(t, events)
	writeRealtimeEvent(t, conn, map[string]any{"type": omni.EventInputAudioBufferCommitted, "item_id": "item_img_1"})

	// 3. 恢复原 server_vad 并等待 session.updated。
	restoreEv := readRealtimeEvent(t, events, omni.EventSessionUpdate)
	assertSessionUpdateTurnDetectionServerVAD(t, restoreEv, &createResp)
	assertNoQwenEvent(t, events)
	writeRealtimeEvent(t, conn, map[string]any{"type": omni.EventSessionUpdated, "session": map[string]any{"id": "sess_qwen_img"}})

	// 4. 发送仅含 input_text 的用户消息与 response.create。
	itemEv := readRealtimeEvent(t, events, omni.EventConversationItemCreate)
	assertQwenTextOnlyUserItemEvent(t, itemEv)
	readRealtimeEvent(t, events, omni.EventResponseCreate)

	if err := waitQwenImageResult(t, errCh); err != nil {
		t.Fatal(err)
	}
}

func TestOmniSessionCreateUserMessageQwenManualModeSkipsTurnDetectionToggle(t *testing.T) {
	cfg := omni.DefaultQwenSessionConfig(false, "longanlingxin", "")
	session, events, conn := startFakeQwenOmniSession(t, cfg)

	if err := session.startInput("manual"); err != nil {
		t.Fatalf("startInput(manual) failed: %v", err)
	}
	manualEv := readRealtimeEvent(t, events, omni.EventSessionUpdate)
	assertSessionUpdateTurnDetectionNull(t, manualEv)
	writeRealtimeEvent(t, conn, map[string]any{"type": omni.EventSessionUpdated, "session": map[string]any{"id": "sess_qwen_img"}})

	// 模拟前一轮按键语音已提交，但 committed 尚未到达。
	if err := session.Commit(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, events, omni.EventInputAudioBufferCommit)
	errCh := sendQwenTestImage(t, session)

	// manual 模式下不再发送切换或恢复的 session.update，直接 append audio -> image -> commit -> item -> response.create。
	audioEv := readRealtimeEvent(t, events, omni.EventInputAudioBufferAppend)
	assertQwenPrerollSilenceEvent(t, audioEv)
	imgEv := readRealtimeEvent(t, events, omni.EventInputImageBufferAppend)
	assertQwenAppendJPEGEvent(t, imgEv)
	readRealtimeEvent(t, events, omni.EventInputAudioBufferCommit)
	writeRealtimeEvent(t, conn, omni.InputAudioBufferCommittedEvent{Type: omni.EventInputAudioBufferCommitted, ItemID: "previous"})
	assertNoQwenEvent(t, events)
	writeRealtimeEvent(t, conn, map[string]any{"type": omni.EventInputAudioBufferCommitted, "item_id": "item_img_manual"})

	itemEv := readRealtimeEvent(t, events, omni.EventConversationItemCreate)
	assertQwenTextOnlyUserItemEvent(t, itemEv)
	readRealtimeEvent(t, events, omni.EventResponseCreate)

	if err := waitQwenImageResult(t, errCh); err != nil {
		t.Fatal(err)
	}
	assertNoQwenEvent(t, events)
}

func TestQwenImageInterruptedByVADDoesNotBlockNextVoiceTurn(t *testing.T) {
	cfg := omni.DefaultQwenSessionConfig(false, "longanlingxin", "")
	createResp := false
	cfg.TurnDetection.CreateResponse = &createResp
	session, events, conn := startFakeQwenOmniSession(t, cfg)
	result := sendQwenTestImage(t, session)
	assertSessionUpdateTurnDetectionNull(t, readRealtimeEvent(t, events, omni.EventSessionUpdate))
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted})
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped})
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated})
	assertSessionUpdateTurnDetectionServerVAD(t, readRealtimeEvent(t, events, omni.EventSessionUpdate), &createResp)
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated, Session: cfg})
	if err := waitQwenImageResult(t, result); err == nil {
		t.Fatal("被打断的附图不应成功")
	}
	readRealtimeEvent(t, events, omni.EventResponseCreate)
	assertNoQwenEvent(t, events)
}

func TestQwenImageSwitchTimeoutRestoresAndCloses(t *testing.T) {
	cfg := omni.DefaultQwenSessionConfig(false, "longanlingxin", "")
	session, events, conn := startFakeQwenOmniSession(t, cfg)
	result := sendQwenTestImage(t, session)
	assertSessionUpdateTurnDetectionNull(t, readRealtimeEvent(t, events, omni.EventSessionUpdate))
	// 不回切换 ACK：上游可能已执行，仍要恢复，但不能发图或继续使用该连接。
	select {
	case ev := <-events:
		if string(ev["type"]) != `"session.update"` {
			t.Fatalf("等待恢复时收到 %s", ev["type"])
		}
		assertSessionUpdateTurnDetectionServerVAD(t, ev, nil)
	case <-time.After(omniImageCommitAckTimeout + 2*time.Second):
		t.Fatal("切换超时后未恢复")
	}
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated, Session: cfg})
	if err := waitQwenImageResult(t, result); !errors.Is(err, context.DeadlineExceeded) || session.State() != OmniStateClosed {
		t.Fatalf("err=%v state=%s", err, session.State())
	}
}

func TestQwenTextTurnCommitsCachedFrameOnce(t *testing.T) {
	session, up, conn := startOmniVideoSession(t)
	frame := cacheVideoTestFrame(t, session, 1)
	result := make(chan error, 1)
	go func() {
		result <- session.omniSession.CreateUserMessage([]omni.ConversationContent{{Type: "input_text", Text: "请描述这张图片"}})
	}()
	assertSessionUpdateTurnDetectionNull(t, readRealtimeEvent(t, up.events, omni.EventSessionUpdate))
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated})
	assertQwenPrerollSilenceEvent(t, readRealtimeEvent(t, up.events, omni.EventInputAudioBufferAppend))
	expectOmniVideoFrame(t, up, frame)
	readRealtimeEvent(t, up.events, omni.EventInputAudioBufferCommit)
	writeRealtimeEvent(t, conn, omni.InputAudioBufferCommittedEvent{Type: omni.EventInputAudioBufferCommitted})
	assertSessionUpdateTurnDetectionServerVAD(t, readRealtimeEvent(t, up.events, omni.EventSessionUpdate), nil)
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated})
	assertQwenTextOnlyUserItemEvent(t, readRealtimeEvent(t, up.events, omni.EventConversationItemCreate))
	readRealtimeEvent(t, up.events, omni.EventResponseCreate)
	if err := waitQwenImageResult(t, result); err != nil {
		t.Fatal(err)
	}
}

func TestOmniSessionCreateUserMessageOpenAICompressesInputImage(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	session, _ := startFakeOmniSession(t, upstream, OmniCallbacks{})

	raw := makeLargeTestPNG(t, 640, 480)
	content := []omni.ConversationContent{
		{Type: "input_text", Text: "看图"},
		{Type: "input_image", ImageURL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)},
	}
	if err := session.CreateUserMessage(content); err != nil {
		t.Fatalf("CreateUserMessage failed: %v", err)
	}
	itemEv := readRealtimeEvent(t, upstream.events, omni.EventConversationItemCreate)
	var item omni.ConversationItem
	if err := json.Unmarshal(itemEv["item"], &item); err != nil {
		t.Fatal(err)
	}
	if len(item.Content) != 2 || item.Content[1].Type != "input_image" {
		t.Fatalf("openai item content = %+v", item.Content)
	}
	dataURL := item.Content[1].ImageURL
	if !strings.HasPrefix(dataURL, "data:image/jpeg;base64,") {
		t.Fatalf("openai image URL prefix = %q", dataURL[:min(len(dataURL), 40)])
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(dataURL, "data:image/jpeg;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded) > omniInputImageMaxBytes {
		t.Fatalf("openai compressed image = %d bytes, want <= %d", len(decoded), omniInputImageMaxBytes)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
}

func TestOmniSessionCreateUserMessageQwenFailure(t *testing.T) {
	for _, stage := range []string{"switch", "commit", "restore", "interrupt", "fatal", "close"} {
		t.Run(stage, func(t *testing.T) {
			cfg := omni.DefaultQwenSessionConfig(false, "longanlingxin", "")
			session, events, conn := startFakeQwenOmniSession(t, cfg)
			reject := omni.ErrorEvent{Type: omni.EventError, Error: omni.ErrorDetail{Type: "invalid_request_error", Code: stage + "_rejected"}}
			result := sendQwenTestImage(t, session)
			assertSessionUpdateTurnDetectionNull(t, readRealtimeEvent(t, events, omni.EventSessionUpdate))
			switch stage {
			case "close":
				_ = session.Close()
			case "fatal":
				reject.Error.Type = "server_error"
				writeRealtimeEvent(t, conn, reject)
			case "interrupt":
				if err := session.Interrupt(); err != nil {
					t.Fatal(err)
				}
				writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated})
			case "switch":
				writeRealtimeEvent(t, conn, reject)
			default:
				writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated})
				readRealtimeEvent(t, events, omni.EventInputAudioBufferAppend)
				readRealtimeEvent(t, events, omni.EventInputImageBufferAppend)
				readRealtimeEvent(t, events, omni.EventInputAudioBufferCommit)
				if stage == "commit" {
					writeRealtimeEvent(t, conn, reject)
				} else {
					writeRealtimeEvent(t, conn, omni.InputAudioBufferCommittedEvent{Type: omni.EventInputAudioBufferCommitted})
				}
			}
			if stage != "close" && stage != "fatal" {
				assertSessionUpdateTurnDetectionServerVAD(t, readRealtimeEvent(t, events, omni.EventSessionUpdate), nil)
				if stage == "restore" {
					writeRealtimeEvent(t, conn, reject)
				} else {
					writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated, Session: cfg})
				}
			}
			err := waitQwenImageResult(t, result)
			if err == nil {
				t.Fatal("expected image turn to fail")
			}
			if stage == "interrupt" {
				if session.State() != OmniStateInterrupted {
					t.Fatalf("打断后会话状态 = %s", session.State())
				}
			} else {
				waitOmniState(t, session, OmniStateClosed)
				if stage != "close" && !strings.Contains(err.Error(), reject.Error.Code) {
					t.Fatalf("未返回上游错误码: %v", err)
				}
			}
			assertNoQwenEvent(t, events)
		})
	}
}
