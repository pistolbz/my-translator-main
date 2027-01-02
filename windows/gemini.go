package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	translatorSoniox = "soniox"
	translatorGemini = "gemini"

	geminiEndpointFmt     = "https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent"
	clauseMinDeltaRunes   = 14               // ~3-4 từ mới kết thúc bằng dấu ngắt vế (, ; : . ? !)
	clauseForceDeltaRunes = 36               // ~7-8 từ mới (khoảng nửa câu) chưa có dấu câu -> dịch ngay
	geminiClauseMinGap    = 1500 * time.Millisecond
	gemini429Cooldown     = 15 * time.Second // tạm nghỉ dịch nửa câu 15s khi bị 429
	geminiRequestTimeout  = 12 * time.Second
)

func endsWithClauseBoundary(s string) bool {
	s = strings.TrimSpace(s)
	s = strings.TrimRight(s, "\"'”’)]}»」』")
	if s == "" {
		return false
	}
	runes := []rune(s)
	last := runes[len(runes)-1]
	switch last {
	case ',', ';', ':', '.', '?', '!', '…', '—', '，', '、', '。', '？', '！':
		return true
	default:
		return false
	}
}

// shouldTranslateClause chỉ kích hoạt dịch giữa câu khi phần chữ đã chốt hoàn thiện ít nhất một vế/nửa câu.
func shouldTranslateClause(committed, lastSent string) bool {
	committed = strings.TrimSpace(committed)
	lastSent = strings.TrimSpace(lastSent)
	if committed == "" || committed == lastSent {
		return false
	}
	curLen := len([]rune(committed))
	prevLen := len([]rune(lastSent))
	delta := curLen - prevLen
	if !strings.HasPrefix(committed, lastSent) {
		delta = curLen
	}
	if delta >= clauseForceDeltaRunes {
		return true
	}
	return delta >= clauseMinDeltaRunes && endsWithClauseBoundary(committed)
}

// GeminiAPIError giữ cả mã HTTP, thông báo thân thiện cho UI và chi tiết gốc từ Google để ghi vào error.log.
type GeminiAPIError struct {
	StatusCode int
	UserMsg    string
	RawDetail  string
	RetryAfter time.Duration
}

func (e *GeminiAPIError) Error() string {
	return e.UserMsg
}

func (e *GeminiAPIError) LogMessage() string {
	if e.RawDetail != "" {
		return fmt.Sprintf("%s | detail: %s", e.UserMsg, e.RawDetail)
	}
	return e.UserMsg
}

func (e *GeminiAPIError) IsFatal() bool {
	return e.StatusCode == http.StatusUnauthorized ||
		e.StatusCode == http.StatusForbidden ||
		e.StatusCode == http.StatusNotFound
}

func (e *GeminiAPIError) IsZeroQuota() bool {
	return e.StatusCode == http.StatusTooManyRequests &&
		strings.Contains(strings.ToLower(e.RawDetail), "limit: 0")
}

var geminiTargetNames = map[string]string{
	"en": "English",
	"vi": "Vietnamese",
	"zh": "Simplified Chinese",
	"ja": "Japanese",
	"ko": "Korean",
	"fr": "French",
	"de": "German",
	"es": "Spanish",
	"th": "Thai",
}

func buildGeminiSystemPrompt(targetLang string) string {
	if targetLang == twoWayTarget {
		return "You are a real-time speech translator. If the input text is primarily in Vietnamese, translate it naturally into English. If the input text is in English or another language, translate it naturally into Vietnamese. Output ONLY the translation without quotes, notes, or explanations."
	}
	name := geminiTargetNames[targetLang]
	if name == "" {
		name = targetLang
	}
	return fmt.Sprintf(
		"You are a real-time speech translator. Translate the spoken input naturally into %s. If the input is already in %s, return it cleanly without extra commentary. Output ONLY the translation without quotes, notes, or explanations.",
		name, name,
	)
}

type geminiPart struct {
	Text string `json:"text"`
}

type geminiContent struct {
	Parts []geminiPart `json:"parts"`
}

type geminiThinkingConfig struct {
	ThinkingBudget *int   `json:"thinkingBudget,omitempty"`
	ThinkingLevel  string `json:"thinkingLevel,omitempty"`
}

type geminiGenerationConfig struct {
	Temperature    float64               `json:"temperature,omitempty"`
	ThinkingConfig *geminiThinkingConfig `json:"thinkingConfig,omitempty"`
}

type geminiRequest struct {
	SystemInstruction *geminiContent         `json:"systemInstruction,omitempty"`
	Contents          []geminiContent        `json:"contents"`
	GenerationConfig  geminiGenerationConfig `json:"generationConfig"`
}

type geminiResponse struct {
	Candidates []struct {
		Content geminiContent `json:"content"`
	} `json:"candidates"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// GeminiClient gọi Gemini REST API (generateContent).
type GeminiClient struct {
	APIKey   string
	Model    string
	Endpoint string // để trống sẽ dùng endpoint mặc định theo Model (tiện override trong unit test)
	HTTP     *http.Client
}

func (c *GeminiClient) Translate(ctx context.Context, text, targetLang string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" || targetLang == "" {
		return "", nil
	}
	model := c.Model
	if model == "" {
		model = defaultGeminiModel
	}
	endpoint := c.Endpoint
	if endpoint == "" {
		endpoint = fmt.Sprintf(geminiEndpointFmt, model)
	}

	var thinkingCfg *geminiThinkingConfig
	if strings.HasPrefix(model, "gemini-2.5") {
		zero := 0
		thinkingCfg = &geminiThinkingConfig{ThinkingBudget: &zero}
	} else if strings.HasPrefix(model, "gemini-3") {
		thinkingCfg = &geminiThinkingConfig{ThinkingLevel: "minimal"}
	}

	payload := geminiRequest{
		SystemInstruction: &geminiContent{
			Parts: []geminiPart{{Text: buildGeminiSystemPrompt(targetLang)}},
		},
		Contents: []geminiContent{
			{Parts: []geminiPart{{Text: text}}},
		},
		GenerationConfig: geminiGenerationConfig{
			Temperature:    0.1,
			ThinkingConfig: thinkingCfg,
		},
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	reqCtx, cancel := context.WithTimeout(ctx, geminiRequestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", c.APIKey)

	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("không kết nối được Gemini: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("lỗi đọc phản hồi Gemini: %w", err)
	}

	var parsed geminiResponse
	_ = json.Unmarshal(respBytes, &parsed)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		rawDetail := ""
		if parsed.Error != nil && parsed.Error.Message != "" {
			rawDetail = parsed.Error.Message
		}
		var retryAfter time.Duration
		if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
			if sec, convErr := strconv.Atoi(ra); convErr == nil && sec > 0 {
				retryAfter = time.Duration(sec) * time.Second
			}
		}
		var userMsg string
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			userMsg = "Gemini API key không hợp lệ hoặc không có quyền truy cập."
		case http.StatusTooManyRequests:
			if strings.Contains(strings.ToLower(rawDetail), "limit: 0") {
				userMsg = "Tài khoản Gemini chưa có hạn mức miễn phí cho model này (429)."
			} else {
				userMsg = "Gemini tạm giới hạn tốc độ (429), đang tự giảm nhịp dịch..."
			}
		default:
			if rawDetail != "" {
				userMsg = fmt.Sprintf("Lỗi Gemini %d: %s", resp.StatusCode, rawDetail)
			} else {
				userMsg = fmt.Sprintf("Lỗi Gemini HTTP %d", resp.StatusCode)
			}
		}
		return "", &GeminiAPIError{
			StatusCode: resp.StatusCode,
			UserMsg:    userMsg,
			RawDetail:  rawDetail,
			RetryAfter: retryAfter,
		}
	}

	if len(parsed.Candidates) == 0 {
		return "", nil
	}
	var out strings.Builder
	for _, p := range parsed.Candidates[0].Content.Parts {
		out.WriteString(p.Text)
	}
	return strings.TrimSpace(out.String()), nil
}

func formatGeminiLogError(err error) string {
	var apiErr *GeminiAPIError
	if errors.As(err, &apiErr) {
		return apiErr.LogMessage()
	}
	return err.Error()
}

// geminiTranslator điều phối dịch theo nửa câu đã chốt (clause) và dịch tuần tự các câu hoàn chỉnh.
type geminiTranslator struct {
	client     *GeminiClient
	targetLang string
	onLive     func(segID int, translated string)
	onLiveErr  func(err error)
	onFinal    func(seg Segment, err error)

	finalCh chan Segment
	doneCh  chan struct{}
	ctx     context.Context
	cancel  context.CancelFunc

	mu             sync.Mutex
	closed         bool
	fatalDisabled  bool // tắt dịch tự động trong phiên nếu gặp lỗi 401/403/404 hoặc quota limit=0
	cooldownUntil  time.Time
	lastClauseAt   time.Time
	clauseCancel   context.CancelFunc
	clauseSegID    int
	clauseSentText string
	cacheSegID     int
	cacheSrc       string
	cacheOut       string
}

func newGeminiTranslator(
	apiKey, model, targetLang string,
	onLive func(segID int, translated string),
	onLiveErr func(err error),
	onFinal func(seg Segment, err error),
) *geminiTranslator {
	ctx, cancel := context.WithCancel(context.Background())
	t := &geminiTranslator{
		client: &GeminiClient{
			APIKey: apiKey,
			Model:  model,
			HTTP:   &http.Client{},
		},
		targetLang: targetLang,
		onLive:     onLive,
		onLiveErr:  onLiveErr,
		onFinal:    onFinal,
		finalCh:    make(chan Segment, 64),
		doneCh:     make(chan struct{}),
		ctx:        ctx,
		cancel:     cancel,
	}
	go t.runFinalWorker()
	return t
}

// MaybeTranslateClause chỉ gửi dịch khi phần chữ đã chốt hoàn thiện nửa câu (dấu ngắt vế hoặc đủ dài),
// không dịch từng chữ live dở dang.
func (t *geminiTranslator) MaybeTranslateClause(segID int, committed string) {
	committed = strings.TrimSpace(committed)
	if committed == "" {
		return
	}
	t.mu.Lock()
	if t.closed || t.fatalDisabled {
		t.mu.Unlock()
		return
	}
	if time.Now().Before(t.cooldownUntil) || time.Since(t.lastClauseAt) < geminiClauseMinGap {
		t.mu.Unlock()
		return
	}
	if t.clauseSegID != segID {
		t.clauseSegID = segID
		t.clauseSentText = ""
	}
	if !shouldTranslateClause(committed, t.clauseSentText) {
		t.mu.Unlock()
		return
	}
	if t.cacheSegID == segID && t.cacheSrc == committed && t.cacheOut != "" {
		t.mu.Unlock()
		return
	}
	if t.clauseCancel != nil {
		t.clauseCancel()
	}
	reqCtx, cancel := context.WithCancel(t.ctx)
	t.clauseCancel = cancel
	t.clauseSentText = committed
	t.lastClauseAt = time.Now()
	t.mu.Unlock()

	go t.runClause(reqCtx, cancel, segID, committed)
}

func (t *geminiTranslator) handleErrorLocked(err error) {
	var apiErr *GeminiAPIError
	if !errors.As(err, &apiErr) {
		return
	}
	if apiErr.IsFatal() || apiErr.IsZeroQuota() {
		t.fatalDisabled = true
		return
	}
	if apiErr.StatusCode == http.StatusTooManyRequests {
		cd := apiErr.RetryAfter
		if cd < gemini429Cooldown {
			cd = gemini429Cooldown
		}
		t.cooldownUntil = time.Now().Add(cd)
	}
}

func (t *geminiTranslator) runClause(reqCtx context.Context, cancel context.CancelFunc, segID int, text string) {
	defer cancel()

	translated, err := t.client.Translate(reqCtx, text, t.targetLang)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			t.mu.Lock()
			t.handleErrorLocked(err)
			t.mu.Unlock()
			logErrorMsg("gemini-clause", formatGeminiLogError(err))
			if t.onLiveErr != nil {
				t.onLiveErr(err)
			}
		}
		return
	}
	if translated == "" {
		return
	}

	t.mu.Lock()
	t.cacheSegID = segID
	t.cacheSrc = text
	t.cacheOut = translated
	stillSame := !t.closed && t.clauseSegID == segID
	t.mu.Unlock()

	if stillSame && t.onLive != nil {
		t.onLive(segID, translated)
	}
}

// SubmitFinal đưa đoạn đã chốt vào hàng đợi dịch theo đúng thứ tự thời gian để cập nhật UI và ghi log.
func (t *geminiTranslator) SubmitFinal(seg Segment) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	if t.clauseSegID == seg.ID && t.clauseCancel != nil {
		t.clauseCancel()
		t.clauseCancel = nil
	}
	t.mu.Unlock()

	t.finalCh <- seg
}

func (t *geminiTranslator) runFinalWorker() {
	defer close(t.doneCh)
	for seg := range t.finalCh {
		src := strings.TrimSpace(seg.Original)
		if src == "" {
			if t.onFinal != nil {
				t.onFinal(seg, nil)
			}
			continue
		}

		// Tận dụng kết quả vừa dịch live nếu văn bản gốc trùng khớp hoàn toàn -> 0ms, không tốn thêm request.
		t.mu.Lock()
		cached := ""
		if t.cacheSegID == seg.ID && t.cacheSrc == src {
			cached = t.cacheOut
		}
		disabled := t.fatalDisabled
		t.mu.Unlock()

		var translated string
		var err error
		if cached != "" {
			translated = cached
		} else if !disabled {
			translated, err = t.client.Translate(t.ctx, src, t.targetLang)
			var apiErr *GeminiAPIError
			if err != nil && errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusTooManyRequests && !apiErr.IsZeroQuota() {
				// Thử lại 1 lần sau 3 giây cho câu đã chốt nếu dính giới hạn RPM tạm thời.
				timer := time.NewTimer(3 * time.Second)
				select {
				case <-timer.C:
					translated, err = t.client.Translate(t.ctx, src, t.targetLang)
				case <-t.ctx.Done():
					timer.Stop()
				}
			}
			if err != nil {
				t.mu.Lock()
				t.handleErrorLocked(err)
				t.mu.Unlock()
			}
		}

		if err == nil && translated != "" {
			seg.Translation = translated
		}
		seg.ClearLive()
		seg.Final = true
		if t.onFinal != nil {
			t.onFinal(seg, err)
		}
	}
}

// Close ngừng nhận việc mới và đợi tối đa waitTimeout để hoàn tất dịch đoạn cuối cùng trước khi dừng hẳn.
func (t *geminiTranslator) Close(waitTimeout time.Duration) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	if t.clauseCancel != nil {
		t.clauseCancel()
		t.clauseCancel = nil
	}
	close(t.finalCh)
	t.mu.Unlock()

	if waitTimeout > 0 {
		timer := time.NewTimer(waitTimeout)
		defer timer.Stop()
		select {
		case <-t.doneCh:
		case <-timer.C:
			t.cancel()
			<-t.doneCh
		}
	} else {
		t.cancel()
		<-t.doneCh
	}
}
