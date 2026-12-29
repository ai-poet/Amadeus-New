package session

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	stddraw "image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"math"
	"net/http"
	"strings"
	"time"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	log "github.com/ai-poet/amadeus-system-new/core/internal/diag"
	"github.com/ai-poet/amadeus-system-new/core/omni"
)

const (
	// omniInputImageMaxBytes 单张输入图片原始字节上限：上游 Realtime WebSocket 单帧上限 256KiB，
	// base64 后约 4/3 倍，190KiB 可保证整条事件远小于 262144 字节。
	omniInputImageMaxBytes = 190 * 1024
	// omniInputImageMaxDimension 压缩前先限制最大边，降低 token 与编码耗时。
	omniInputImageMaxDimension = 1536
	// omniInputImageMaxPixels 在完整解码前按图片头限制总像素，避免高压缩比超大图 OOM。
	omniInputImageMaxPixels = 16_000_000
	// omniInputImageMaxSide 限制单边尺寸，避免极端长宽比绕过总像素限制或缩放中间缓冲过大。
	omniInputImageMaxSide = 8192
	// omniQwenImageAudioPrerollBytes 是 Qwen 纯文字附图前发送的一小段 PCM16 静音（16k/20ms，单声道）。
	// 上游协议要求通过 WebSocket 发送图片/视频帧前至少有一次音频输入事件。
	omniQwenImageAudioPrerollBytes = 640
)

// decodeOmniImageInput 解析 data URL 或纯 base64 图片，返回原始字节与 MIME。
func decodeOmniImageInput(input string) ([]byte, string, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return nil, "", fmt.Errorf("图片数据为空")
	}
	lower := strings.ToLower(input)
	if strings.HasPrefix(lower, "data:") {
		comma := strings.Index(input, ",")
		if comma < 0 {
			return nil, "", fmt.Errorf("图片 data URL 格式错误")
		}
		header := input[len("data:"):comma]
		if !strings.Contains(strings.ToLower(header), "base64") {
			return nil, "", fmt.Errorf("仅支持 base64 编码的 data URL 图片")
		}
		mime := strings.TrimSpace(strings.SplitN(header, ";", 2)[0])
		raw, err := decodeOmniBase64(strings.TrimSpace(input[comma+1:]))
		if err != nil {
			return nil, "", fmt.Errorf("图片 base64 解码失败: %w", err)
		}
		if len(raw) == 0 {
			return nil, "", fmt.Errorf("图片数据为空")
		}
		if mime == "" {
			mime = http.DetectContentType(raw)
		}
		return raw, mime, nil
	}
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return nil, "", fmt.Errorf("暂不支持直接发送远程图片 URL")
	}
	raw, err := decodeOmniBase64(input)
	if err != nil {
		return nil, "", fmt.Errorf("图片 base64 解码失败: %w", err)
	}
	if len(raw) == 0 {
		return nil, "", fmt.Errorf("图片数据为空")
	}
	return raw, http.DetectContentType(raw), nil
}

func decodeOmniBase64(s string) ([]byte, error) {
	s = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\n', '\r', '\t':
			return -1
		}
		return r
	}, s)
	if raw, err := base64.StdEncoding.DecodeString(s); err == nil {
		return raw, nil
	}
	if raw, err := base64.RawStdEncoding.DecodeString(s); err == nil {
		return raw, nil
	}
	return base64.RawURLEncoding.DecodeString(s)
}

// compressOmniImage 把任意可解码图片统一压成不超过 maxBytes 的 JPEG（alpha 合成到白底）。
func compressOmniImage(raw []byte, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = omniInputImageMaxBytes
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("解码图片失败: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, fmt.Errorf("图片尺寸无效: %dx%d", cfg.Width, cfg.Height)
	}
	if cfg.Width > omniInputImageMaxSide || cfg.Height > omniInputImageMaxSide {
		return nil, fmt.Errorf("图片边长过大: %dx%d（单边超过 %d）", cfg.Width, cfg.Height, omniInputImageMaxSide)
	}
	if int64(cfg.Width)*int64(cfg.Height) > omniInputImageMaxPixels {
		return nil, fmt.Errorf("图片尺寸过大: %dx%d（超过 %d 像素）", cfg.Width, cfg.Height, omniInputImageMaxPixels)
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("解码图片失败: %w", err)
	}
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("图片尺寸无效: %dx%d", w, h)
	}

	maxScale := 1.0
	if maxDim := max(w, h); maxDim > omniInputImageMaxDimension {
		maxScale = float64(omniInputImageMaxDimension) / float64(maxDim)
	}
	scale := maxScale
	for attempt := 0; attempt < 12; attempt++ {
		dw := int(math.Round(float64(w) * scale))
		dh := int(math.Round(float64(h) * scale))
		if dw < 1 {
			dw = 1
		}
		if dh < 1 {
			dh = 1
		}
		dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
		stddraw.Draw(dst, dst.Bounds(), image.NewUniform(image.White.C), image.Point{}, stddraw.Src)
		if dw == w && dh == h {
			stddraw.Draw(dst, dst.Bounds(), img, bounds.Min, stddraw.Over)
		} else {
			xdraw.BiLinear.Scale(dst, dst.Bounds(), img, bounds, xdraw.Over, nil)
		}
		for _, quality := range []int{85, 75, 65, 55, 45, 35} {
			var buf bytes.Buffer
			if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err != nil {
				return nil, fmt.Errorf("JPEG 编码失败: %w", err)
			}
			if buf.Len() <= maxBytes {
				return buf.Bytes(), nil
			}
		}
		if dw <= 64 && dh <= 64 {
			break
		}
		scale *= 0.75
	}
	return nil, fmt.Errorf("图片压缩后仍超过 %d 字节", maxBytes)
}

// prepareOmniContentForDialect 把用户消息里的 input_image 适配为上游可接受形态：
//   - Qwen 方言：取出图片压缩成 ≤190KB JPEG，走 input_image_buffer.append（AppendImage），
//     文本消息只保留 input_text；这与视频帧链路一致，避免 conversation.item.create 帧超限。
//   - OpenAI 方言：保留 input_image，但超限/非安全格式统一压缩为 JPEG data URL。
func prepareOmniContentForDialect(dialect omni.Dialect, content []omni.ConversationContent) ([]omni.ConversationContent, [][]byte, error) {
	if !hasOmniInputImage(content) {
		return content, nil, nil
	}
	updated := make([]omni.ConversationContent, 0, len(content))
	var appendImages [][]byte
	for _, item := range content {
		if item.Type != "input_image" {
			updated = append(updated, item)
			continue
		}
		raw, mime, err := decodeOmniImageInput(item.ImageURL)
		if err != nil {
			return nil, nil, fmt.Errorf("解析输入图片失败: %w", err)
		}
		if dialect == omni.DialectQwen {
			jpegBytes, err := compressOmniImage(raw, omniInputImageMaxBytes)
			if err != nil {
				return nil, nil, fmt.Errorf("压缩输入图片失败: %w", err)
			}
			log.Infof("omni 输入图片适配: dialect=qwen raw_bytes=%d raw_mime=%s jpeg_bytes=%d", len(raw), mime, len(jpegBytes))
			appendImages = append(appendImages, jpegBytes)
			continue
		}
		// OpenAI 方言：已足够小且是标准位图 data URL 时保留原图，避免无谓重编码。
		if len(raw) <= omniInputImageMaxBytes &&
			(mime == "image/jpeg" || mime == "image/png") &&
			strings.HasPrefix(strings.ToLower(strings.TrimSpace(item.ImageURL)), "data:") {
			log.Infof("omni 输入图片适配: dialect=openai raw_bytes=%d raw_mime=%s kept=true", len(raw), mime)
			updated = append(updated, item)
			continue
		}
		jpegBytes, err := compressOmniImage(raw, omniInputImageMaxBytes)
		if err != nil {
			return nil, nil, fmt.Errorf("压缩输入图片失败: %w", err)
		}
		item.ImageURL = "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jpegBytes)
		log.Infof("omni 输入图片适配: dialect=openai raw_bytes=%d raw_mime=%s jpeg_bytes=%d", len(raw), mime, len(jpegBytes))
		updated = append(updated, item)
	}
	if dialect == omni.DialectQwen && len(updated) == 0 {
		updated = append(updated, omni.ConversationContent{Type: "input_text", Text: "请描述这张图片"})
	}
	return updated, appendImages, nil
}

// AppendImage caches a camera frame. The realtime state machine selects only
// the newest eligible frame when audio arrives, enforcing its per-turn limit.
func (s *ChatSession) AppendImage(jpeg []byte) error {
	if len(jpeg) == 0 || len(jpeg) > omniVideoMaxFrameBytes {
		return fmt.Errorf("omni: JPEG frame must be between 1 and %d bytes", omniVideoMaxFrameBytes)
	}
	if s.ctx != nil {
		if err := s.ctx.Err(); err != nil {
			return err
		}
	}
	s.cacheVideoFrame(base64.StdEncoding.EncodeToString(jpeg))
	return nil
}

// attachToolImage attaches an image content block produced by an MCP tool
// (e.g. self.screen.capture) to the session's frame buffer (compressed to
// <=190 KiB JPEG), so the continuation turn (Omni Realtime or Chat
// Completions) can see it without persisting screenshots into chat history.
func (s *ChatSession) attachToolImage(mimeType, base64Data string) error {
	raw, detectedMIME, err := decodeOmniImageInput(base64Data)
	if err != nil {
		return err
	}
	mime := strings.ToLower(strings.TrimSpace(mimeType))
	if mime == "" {
		mime = strings.ToLower(strings.TrimSpace(detectedMIME))
	}
	jpegBytes := raw
	if mime != "image/jpeg" || len(raw) > omniInputImageMaxBytes {
		jpegBytes, err = compressOmniImage(raw, omniInputImageMaxBytes)
		if err != nil {
			return err
		}
	}
	return s.AppendImage(jpegBytes)
}

func (s *ChatSession) cacheVideoFrame(frame string) {
	s.videoFrameMu.Lock()
	defer s.videoFrameMu.Unlock()
	entry := VideoFrame{Image: frame, Source: videoFrameSourceLive, At: time.Now()}
	if len(s.videoFrameBuffer) == 2 {
		s.videoFrameBuffer[0], s.videoFrameBuffer[1] = s.videoFrameBuffer[1], entry
		return
	}
	s.videoFrameBuffer = append(s.videoFrameBuffer, entry)
}

func (s *ChatSession) takeCachedVideoFrames() []VideoFrame {
	s.videoFrameMu.Lock()
	defer s.videoFrameMu.Unlock()
	frames := s.videoFrameBuffer
	s.videoFrameBuffer = nil
	return frames
}

// HandleVideoControl starts or stops upstream's live video turn policy.
func (s *ChatSession) HandleVideoControl(action string) {
	// Lock ordering: Omni may take the cache while holding its internal
	// videoMu. Do not hold videoFrameMu while calling into Omni.
	s.takeCachedVideoFrames()
	if s.omniSession != nil {
		s.omniSession.HandleVideoControl(action)
	}
}
