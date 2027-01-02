package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	sonioxURL         = "wss://stt-rt.soniox.com/transcribe-websocket"
	sonioxModel       = "stt-rt-v5"
	twoWayTarget      = "en-vi"
	keepaliveInterval = 10 * time.Second // Soniox ngắt sau 20s không có âm thanh hoặc keepalive
	openTimeout       = 8 * time.Second
	maxRetries        = 3
	stopTimeout       = 3 * time.Second
)

var retryableCodes = map[int]bool{
	408: true,
	429: true,
	500: true,
	503: true,
}

var sonioxErrorMessages = map[int]string{
	401: "API key không hợp lệ.",
	402: "Tài khoản Soniox hết credit hoặc hết ngân sách.",
	403: "API key không có quyền truy cập.",
}

// SonioxError biểu diễn lỗi trả về trong payload JSON của Soniox.
type SonioxError struct {
	Code    int
	Message string
}

func (e *SonioxError) Error() string {
	if msg, ok := sonioxErrorMessages[e.Code]; ok {
		return msg
	}
	return fmt.Sprintf("Lỗi Soniox %d: %s", e.Code, e.Message)
}

// Update là một bước cập nhật token cho đoạn hội thoại hiện tại.
type Update struct {
	Original        string
	Translation     string
	LiveOriginal    string
	LiveTranslation string
	StableLive      string // phần live đã ổn định (vd `open` của TinyASR) để dịch nửa câu sớm hơn
	SegmentEnd      bool
}

func (u Update) isEmpty() bool {
	return u.Original == "" && u.Translation == "" &&
		u.LiveOriginal == "" && u.LiveTranslation == "" && !u.SegmentEnd
}

type sonioxToken struct {
	Text              string `json:"text"`
	IsFinal           bool   `json:"is_final"`
	TranslationStatus string `json:"translation_status"`
}

type sonioxMessage struct {
	Tokens       []sonioxToken `json:"tokens"`
	Finished     bool          `json:"finished"`
	ErrorCode    int           `json:"error_code"`
	ErrorMessage string        `json:"error_message"`
}

// ParseTokens tách danh sách token thành một hoặc nhiều Update nếu gặp <end>/<fin> giữa batch.
func ParseTokens(tokens []sonioxToken) []Update {
	var updates []Update
	var cur Update
	for _, tok := range tokens {
		switch {
		case tok.Text == "<end>" || tok.Text == "<fin>":
			cur.SegmentEnd = true
			updates = append(updates, cur)
			cur = Update{}
		case tok.TranslationStatus == "translation":
			if tok.IsFinal {
				cur.Translation += tok.Text
			} else {
				cur.LiveTranslation += tok.Text
			}
		case tok.IsFinal:
			cur.Original += tok.Text
		default:
			cur.LiveOriginal += tok.Text
		}
	}
	if !cur.isEmpty() {
		updates = append(updates, cur)
	}
	return updates
}

// BuildSonioxConfig tạo payload cấu hình mở đầu cho phiên WebSocket Soniox.
func BuildSonioxConfig(sampleRate, channels int, sourceLang, targetLang string) map[string]any {
	cfg := map[string]any{
		"model":                          sonioxModel,
		"audio_format":                   "pcm_s16le",
		"sample_rate":                    sampleRate,
		"num_channels":                   channels,
		"enable_endpoint_detection":      true,
		"enable_language_identification": true,
	}
	if targetLang == twoWayTarget {
		cfg["language_hints"] = []string{"en", "vi"}
		cfg["translation"] = map[string]any{
			"type":       "two_way",
			"language_a": "en",
			"language_b": "vi",
		}
		return cfg
	}
	if sourceLang != "" {
		var hints []string
		for _, part := range strings.Split(sourceLang, ",") {
			if p := strings.TrimSpace(part); p != "" {
				hints = append(hints, p)
			}
		}
		if len(hints) > 0 {
			cfg["language_hints"] = hints
		}
	}
	if targetLang != "" {
		cfg["translation"] = map[string]any{
			"type":            "one_way",
			"target_language": targetLang,
		}
	}
	return cfg
}

// SonioxClient stream PCM lên Soniox, tự gửi keepalive và kết nối lại khi rớt mạng.
type SonioxClient struct {
	APIKey         string
	SampleRate     int
	Channels       int
	SourceLanguage string
	TargetLanguage string
	OnUpdate       func(Update)
	OnStatus       func(string)

	mu      sync.Mutex
	retries int
}

// Run chạy vòng lặp stream cho đến khi stopCh đóng (dừng êm), ctx bị huỷ, hoặc quá số lần thử lại.
func (c *SonioxClient) Run(ctx context.Context, audioCh <-chan []byte, stopCh <-chan struct{}) error {
	for {
		err := c.streamOnce(ctx, audioCh, stopCh)
		if err == nil {
			return nil
		}
		if isClosed(stopCh) || ctx.Err() != nil {
			return nil
		}
		var se *SonioxError
		if errors.As(err, &se) && !retryableCodes[se.Code] {
			return se
		}

		c.mu.Lock()
		c.retries++
		attempt := c.retries
		c.mu.Unlock()

		if attempt > maxRetries {
			return fmt.Errorf("Mất kết nối: %v", err)
		}
		c.OnStatus(fmt.Sprintf("Đang kết nối lại (%d/%d)...", attempt, maxRetries))

		timer := time.NewTimer(time.Duration(attempt*2) * time.Second)
		select {
		case <-timer.C:
		case <-stopCh:
			timer.Stop()
			return nil
		case <-ctx.Done():
			timer.Stop()
			return nil
		}
	}
}

func (c *SonioxClient) streamOnce(ctx context.Context, audioCh <-chan []byte, stopCh <-chan struct{}) error {
	dialer := websocket.Dialer{
		HandshakeTimeout: openTimeout,
		Proxy:            http.ProxyFromEnvironment,
	}
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+c.APIKey)

	dialCtx, cancelDial := context.WithTimeout(ctx, openTimeout)
	conn, _, err := dialer.DialContext(dialCtx, sonioxURL, headers)
	cancelDial()
	if err != nil {
		return err
	}
	defer conn.Close()

	cfgBytes, err := json.Marshal(BuildSonioxConfig(c.SampleRate, c.Channels, c.SourceLanguage, c.TargetLanguage))
	if err != nil {
		return err
	}
	if err := conn.WriteMessage(websocket.TextMessage, cfgBytes); err != nil {
		return err
	}

	c.OnStatus("Đang nghe...")

	streamDone := make(chan struct{})
	defer close(streamDone)

	sendErrCh := make(chan error, 1)
	go func() {
		sendErrCh <- c.sendLoop(ctx, conn, audioCh, stopCh, streamDone)
	}()

	// Khi ctx bị huỷ hoặc hết thời gian chờ sau stopCh, đóng kết nối để thoát ReadMessage.
	go func() {
		select {
		case <-streamDone:
			return
		case <-ctx.Done():
			_ = conn.Close()
		case <-stopCh:
			timer := time.NewTimer(stopTimeout)
			defer timer.Stop()
			select {
			case <-streamDone:
			case <-ctx.Done():
				_ = conn.Close()
			case <-timer.C:
				_ = conn.Close()
			}
		}
	}()

	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			if isClosed(stopCh) || ctx.Err() != nil {
				return nil
			}
			select {
			case sendErr := <-sendErrCh:
				if sendErr != nil {
					return sendErr
				}
			default:
			}
			return err
		}

		var msg sonioxMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		if msg.ErrorCode != 0 {
			// Dừng trước khi có âm thanh sẽ khiến Soniox trả về "No audio received"
			if isClosed(stopCh) {
				return nil
			}
			return &SonioxError{Code: msg.ErrorCode, Message: msg.ErrorMessage}
		}
		if len(msg.Tokens) > 0 {
			c.mu.Lock()
			c.retries = 0
			c.mu.Unlock()
			for _, u := range ParseTokens(msg.Tokens) {
				c.OnUpdate(u)
			}
		}
		if msg.Finished {
			return nil
		}
	}
}

func (c *SonioxClient) sendLoop(
	ctx context.Context,
	conn *websocket.Conn,
	audioCh <-chan []byte,
	stopCh <-chan struct{},
	streamDone <-chan struct{},
) error {
	keepalive := time.NewTimer(keepaliveInterval)
	defer keepalive.Stop()
	resetKeepalive := func() {
		if !keepalive.Stop() {
			select {
			case <-keepalive.C:
			default:
			}
		}
		keepalive.Reset(keepaliveInterval)
	}

	for {
		select {
		case <-streamDone:
			return nil
		case <-ctx.Done():
			return nil
		case <-stopCh:
			// Khung văn bản rỗng báo Soniox kết thúc stream và trả các từ cuối
			_ = conn.WriteMessage(websocket.TextMessage, []byte(""))
			return nil
		case chunk, ok := <-audioCh:
			if !ok {
				_ = conn.WriteMessage(websocket.TextMessage, []byte(""))
				return nil
			}
			if err := conn.WriteMessage(websocket.BinaryMessage, chunk); err != nil {
				return err
			}
			resetKeepalive()
		case <-keepalive.C:
			if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"keepalive"}`)); err != nil {
				return err
			}
			keepalive.Reset(keepaliveInterval)
		}
	}
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
