package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

const maxBacklogChunks = 300 // giữ tối đa ~30 giây âm thanh khi đang kết nối lại

// Option biểu diễn một lựa chọn trong giao diện.
type Option struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// InitState là dữ liệu khởi tạo gửi cho frontend khi mở app.
type InitState struct {
	Version         string   `json:"version"`
	APIKey          string   `json:"apiKey"`
	GeminiAPIKey    string   `json:"geminiApiKey"`
	GeminiModel     string   `json:"geminiModel"`
	Engines         []Option `json:"engines"`
	Translators     []Option `json:"translators"`
	Sources         []Option `json:"sources"`
	SourceLanguages []Option `json:"sourceLanguages"`
	TargetLanguages []Option `json:"targetLanguages"`
	TwoWayValue     string   `json:"twoWayValue"`
}

// StatusEvent cập nhật trạng thái và chấm màu ở thanh tiêu đề.
type StatusEvent struct {
	Text  string `json:"text"`
	Color string `json:"color"` // faint | amber | green | red
}

// SessionStateEvent báo cho giao diện trạng thái chạy/dừng của phiên.
type SessionStateEvent struct {
	Running  bool `json:"running"`
	Stopping bool `json:"stopping"`
}

var languageOptions = []Option{
	{Label: "Tiếng Anh", Value: "en"},
	{Label: "Tiếng Việt", Value: "vi"},
	{Label: "Tiếng Trung", Value: "zh"},
	{Label: "Tiếng Nhật", Value: "ja"},
	{Label: "Tiếng Hàn", Value: "ko"},
	{Label: "Tiếng Pháp", Value: "fr"},
	{Label: "Tiếng Đức", Value: "de"},
	{Label: "Tiếng Tây Ban Nha", Value: "es"},
	{Label: "Tiếng Thái", Value: "th"},
}

type runningSession struct {
	engine   string
	capture  *AudioCapture
	cancel   context.CancelFunc
	stopCh   chan struct{}
	stopOnce sync.Once
	doneCh   chan struct{}
	doneOnce sync.Once
}

func (s *runningSession) markDone() {
	s.doneOnce.Do(func() {
		close(s.doneCh)
	})
}

func (s *runningSession) stopGracefully() {
	s.stopOnce.Do(func() {
		if s.capture != nil {
			go s.capture.Stop()
		}
		close(s.stopCh)
	})
}

// App quản lý vòng đời phiên dịch và các hàm gắn với giao diện Wails.
type App struct {
	ctx context.Context

	mu            sync.Mutex
	session       *runningSession
	prepareCancel context.CancelFunc
	log           *SessionLog
	translator    *geminiTranslator
	segment       Segment
	nextSegID     int
	translating   bool
}

func NewApp() *App {
	return &App{
		nextSegID:   1,
		translating: true,
	}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
}

func (a *App) shutdown(ctx context.Context) {
	a.mu.Lock()
	sess := a.session
	prepCancel := a.prepareCancel
	a.mu.Unlock()

	if prepCancel != nil {
		prepCancel()
	}
	if sess != nil {
		sess.stopGracefully()
		if sess.engine == engineTinyASR {
			if a.ctx != nil {
				runtime.EventsEmit(a.ctx, "tinyasr:stop")
			}
			select {
			case <-sess.doneCh:
			case <-time.After(1500 * time.Millisecond):
				a.finishSession(sess, nil)
			}
			return
		}
		select {
		case <-sess.doneCh:
		case <-time.After(1500 * time.Millisecond):
			sess.cancel()
			<-sess.doneCh
		}
	}
}

func (a *App) GetInitState() InitState {
	engines := []Option{
		{Label: "Soniox (Cloud)", Value: engineSoniox},
		{Label: "TinyASR (Offline)", Value: engineTinyASR},
	}
	translators := []Option{
		{Label: "Soniox", Value: translatorSoniox},
		{Label: "Gemini", Value: translatorGemini},
	}
	sources := []Option{
		{Label: "Micro", Value: sourceMic},
		{Label: "Âm thanh máy tính", Value: sourceSystem},
	}
	srcLangs := make([]Option, 0, len(languageOptions)+1)
	srcLangs = append(srcLangs, Option{Label: "Tự động", Value: ""})
	srcLangs = append(srcLangs, languageOptions...)

	tgtLangs := make([]Option, 0, len(languageOptions)+2)
	tgtLangs = append(tgtLangs,
		Option{Label: "Anh ⇄ Việt (hai chiều)", Value: twoWayTarget},
		Option{Label: "Không dịch", Value: ""},
	)
	tgtLangs = append(tgtLangs, languageOptions...)

	return InitState{
		Version:         appVersion,
		APIKey:          loadKey(),
		GeminiAPIKey:    loadGeminiKey(),
		GeminiModel:     loadGeminiModel(),
		Engines:         engines,
		Translators:     translators,
		Sources:         sources,
		SourceLanguages: srcLangs,
		TargetLanguages: tgtLangs,
		TwoWayValue:     twoWayTarget,
	}
}

func (a *App) makeGeminiTranslator(geminiKey, targetLang string, sessionLog *SessionLog) *geminiTranslator {
	return newGeminiTranslator(
		geminiKey,
		loadGeminiModel(),
		targetLang,
		func(segID int, translated string) {
			a.mu.Lock()
			if a.segment.ID != segID {
				a.mu.Unlock()
				return
			}
			a.segment.LiveTranslation = translated
			copySeg := a.segment
			a.mu.Unlock()
			a.emitSegment(copySeg)
		},
		func(trErr error) {
			a.emitStatus(trErr.Error(), "amber")
		},
		func(seg Segment, trErr error) {
			a.emitSegment(seg)
			if sessionLog != nil {
				if logErr := sessionLog.Write(seg); logErr != nil {
					logError("session-log", logErr)
					a.emitStatus(fmt.Sprintf("Không lưu được file: %v", logErr), "red")
				}
			}
			if trErr != nil {
				logErrorMsg("gemini", formatGeminiLogError(trErr))
				a.emitStatus(trErr.Error(), "amber")
			}
		},
	)
}

func (a *App) Start(apiKey, geminiKey, source, sourceLang, targetLang, translatorMode string) error {
	apiKey = strings.TrimSpace(apiKey)
	geminiKey = strings.TrimSpace(geminiKey)
	if apiKey == "" {
		a.emitStatus("Hãy nhập Soniox API key", "red")
		return fmt.Errorf("chưa nhập Soniox API key")
	}
	useGemini := targetLang != "" && translatorMode == translatorGemini
	if useGemini && geminiKey == "" {
		a.emitStatus("Hãy nhập Gemini API key để dịch bằng Gemini", "red")
		return fmt.Errorf("chưa nhập Gemini API key")
	}

	a.mu.Lock()
	if a.session != nil {
		a.mu.Unlock()
		return nil
	}
	a.mu.Unlock()

	if err := saveKey(apiKey); err != nil {
		logError("config", err)
		a.emitStatus(fmt.Sprintf("Không lưu được Soniox API key: %v", err), "amber")
	}
	if useGemini {
		if err := saveGeminiKey(geminiKey); err != nil {
			logError("config", err)
			a.emitStatus(fmt.Sprintf("Không lưu được Gemini API key: %v", err), "amber")
		}
	}

	audioCh := make(chan []byte, maxBacklogChunks)
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	sessCtx, cancel := context.WithCancel(context.Background())

	enqueueAudio := func(chunk []byte) {
		select {
		case audioCh <- chunk:
		default:
			// Khi backlog đầy lúc đang kết nối lại, bỏ gói cũ nhất để giữ gói mới.
			select {
			case <-audioCh:
			default:
			}
			select {
			case audioCh <- chunk:
			default:
			}
		}
	}

	var audioErrOnce sync.Once
	var audioErr error
	capture, err := StartAudioCapture(source, enqueueAudio, func(capErr error) {
		audioErrOnce.Do(func() {
			audioErr = capErr
			cancel()
		})
	})
	if err != nil {
		cancel()
		logError("audio", err)
		msg := fmt.Sprintf("Không mở được nguồn âm thanh: %v", err)
		a.emitStatus(msg, "red")
		return fmt.Errorf("%s", msg)
	}

	translating := targetLang != ""
	sessionLabel := buildSessionLabel(source, sourceLang, targetLang, useGemini)
	sessionLog := NewSessionLog(sessionsDir(), sessionLabel)

	var gt *geminiTranslator
	if useGemini {
		gt = a.makeGeminiTranslator(geminiKey, targetLang, sessionLog)
	}

	sess := &runningSession{
		engine:  engineSoniox,
		capture: capture,
		cancel:  cancel,
		stopCh:  stopCh,
		doneCh:  doneCh,
	}

	a.mu.Lock()
	if a.session != nil {
		a.mu.Unlock()
		if gt != nil {
			gt.Close(0)
		}
		cancel()
		capture.Stop()
		return nil
	}
	a.session = sess
	a.log = sessionLog
	a.translator = gt
	a.translating = translating
	a.segment = Segment{ID: a.nextSegID, Translating: translating}
	a.mu.Unlock()

	a.emitSessionState(true, false)
	a.emitStatus("Đang kết nối...", "amber")

	sonioxSource := sourceLang
	sonioxTarget := targetLang
	if useGemini {
		// Chỉ dùng Soniox để chép lời (rẻ hơn), phần dịch giao cho Gemini.
		sonioxTarget = ""
		if targetLang == twoWayTarget && sonioxSource == "" {
			sonioxSource = "en,vi"
		}
	} else if targetLang == twoWayTarget {
		sonioxSource = ""
	}
	client := &SonioxClient{
		APIKey:         apiKey,
		SampleRate:     capture.SampleRate,
		Channels:       capture.Channels,
		SourceLanguage: sonioxSource,
		TargetLanguage: sonioxTarget,
		OnUpdate:       a.onUpdate,
		OnStatus: func(status string) {
			color := "amber"
			if status == "Đang nghe..." {
				color = "green"
			}
			a.emitStatus(status, color)
		},
	}

	go func() {
		defer sess.markDone()
		runErr := client.Run(sessCtx, audioCh, stopCh)
		capture.Stop()
		cancel()

		finalErr := runErr
		if audioErr != nil && !isClosed(stopCh) {
			finalErr = audioErr
		}
		a.finishSession(sess, finalErr)
	}()

	return nil
}

// PrepareTinyASR kiểm tra/tải (lần đầu) WASM, Silero VAD và model ngôn ngữ vào %APPDATA%\MyTranslator\models.
func (a *App) PrepareTinyASR(lang string, relaxedSimd bool) (*TinyASRReadyInfo, error) {
	a.mu.Lock()
	if a.session != nil || a.prepareCancel != nil {
		a.mu.Unlock()
		return nil, fmt.Errorf("phiên khác đang chạy")
	}
	prepCtx, cancel := context.WithCancel(context.Background())
	a.prepareCancel = cancel
	a.mu.Unlock()

	defer func() {
		a.mu.Lock()
		a.prepareCancel = nil
		a.mu.Unlock()
		cancel()
	}()

	a.emitSessionState(true, false)
	info, err := ensureTinyASRFiles(prepCtx, lang, relaxedSimd, func(status string) {
		a.emitStatus(status, "amber")
	})
	if err != nil {
		a.emitSessionState(false, false)
		if errors.Is(err, context.Canceled) {
			a.emitStatus("Đã dừng", "faint")
		} else {
			logError("tinyasr-prepare", err)
			a.emitStatus(err.Error(), "red")
		}
		return nil, err
	}
	a.emitStatus("Đang nạp model offline...", "amber")
	return info, nil
}

// StartTinyASR mở WASAPI capture, resample xuống 16 kHz mono PCM16 và đẩy về TinyASR Web Worker.
// Nếu targetLang != "" thì tự động dịch live + chốt bằng Gemini API.
func (a *App) StartTinyASR(source, lang, targetLang, geminiKey string) error {
	geminiKey = strings.TrimSpace(geminiKey)
	useGemini := targetLang != ""
	if useGemini && geminiKey == "" {
		a.emitSessionState(false, false)
		a.emitStatus("Hãy nhập Gemini API key để dịch bằng Gemini", "red")
		return fmt.Errorf("chưa nhập Gemini API key")
	}

	a.mu.Lock()
	if a.session != nil {
		a.mu.Unlock()
		return nil
	}
	a.mu.Unlock()

	spec, ok := tinyASRSpecForLang(lang)
	if !ok {
		err := fmt.Errorf("TinyASR chưa hỗ trợ ngôn ngữ: %s", lang)
		a.emitSessionState(false, false)
		a.emitStatus(err.Error(), "red")
		return err
	}

	if useGemini {
		if err := saveGeminiKey(geminiKey); err != nil {
			logError("config", err)
			a.emitStatus(fmt.Sprintf("Không lưu được Gemini API key: %v", err), "amber")
		}
	}

	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	sessCtx, cancel := context.WithCancel(context.Background())

	var resamplerMu sync.Mutex
	var resampler *PCM16Resampler
	var sessRef *runningSession

	var captureErrOnce sync.Once
	capture, err := StartAudioCapture(source, func(chunk []byte) {
		if isClosed(stopCh) || sessCtx.Err() != nil {
			return
		}
		resamplerMu.Lock()
		r := resampler
		resamplerMu.Unlock()
		if r == nil {
			return
		}
		pcm16k := r.Process(chunk)
		if len(pcm16k) == 0 || a.ctx == nil {
			return
		}
		runtime.EventsEmit(a.ctx, "tinyasr:audio", base64.StdEncoding.EncodeToString(pcm16k))
	}, func(capErr error) {
		captureErrOnce.Do(func() {
			if isClosed(stopCh) {
				return
			}
			a.mu.Lock()
			s := sessRef
			a.mu.Unlock()
			if s != nil {
				s.stopGracefully()
				if a.ctx != nil {
					runtime.EventsEmit(a.ctx, "tinyasr:abort")
				}
				a.finishSession(s, capErr)
			}
		})
	})
	if err != nil {
		cancel()
		logError("audio", err)
		a.emitSessionState(false, false)
		msg := fmt.Sprintf("Không mở được nguồn âm thanh: %v", err)
		a.emitStatus(msg, "red")
		return fmt.Errorf("%s", msg)
	}

	resamplerMu.Lock()
	resampler = NewPCM16Resampler(capture.SampleRate, tinyASRSampleRate)
	resamplerMu.Unlock()

	sessionLabel := buildSessionLabel(source, lang, targetLang, useGemini) + " [TinyASR]"
	sessionLog := NewSessionLog(sessionsDir(), sessionLabel)

	var gt *geminiTranslator
	if useGemini {
		gt = a.makeGeminiTranslator(geminiKey, targetLang, sessionLog)
	}

	sess := &runningSession{
		engine:  engineTinyASR,
		capture: capture,
		cancel:  cancel,
		stopCh:  stopCh,
		doneCh:  doneCh,
	}

	a.mu.Lock()
	if a.session != nil {
		a.mu.Unlock()
		if gt != nil {
			gt.Close(0)
		}
		cancel()
		capture.Stop()
		return nil
	}
	sessRef = sess
	a.session = sess
	a.log = sessionLog
	a.translator = gt
	a.translating = useGemini
	a.segment = Segment{ID: a.nextSegID, Translating: useGemini}
	a.mu.Unlock()

	a.emitSessionState(true, false)
	if useGemini {
		a.emitStatus(fmt.Sprintf("Đang nghe offline (%s) + dịch Gemini...", spec.Label), "green")
	} else {
		a.emitStatus(fmt.Sprintf("Đang nghe offline (%s)...", spec.Label), "green")
	}
	return nil
}

// OnTinyASREvents nhận chuỗi JSON sự kiện từ TinyASR Worker và cập nhật transcript/log.
func (a *App) OnTinyASREvents(rawJSON string) {
	a.mu.Lock()
	if a.session == nil || a.session.engine != engineTinyASR {
		a.mu.Unlock()
		return
	}
	hasPrefix := strings.TrimSpace(a.segment.Original) != ""
	a.mu.Unlock()

	updates, replaced, err := parseTinyASREvents(rawJSON, hasPrefix)
	if err != nil || len(updates) == 0 {
		return
	}
	if replaced {
		a.mu.Lock()
		a.segment.Original = ""
		a.segment.ClearLive()
		a.mu.Unlock()
	}
	for _, u := range updates {
		a.onUpdate(u)
	}
}

// FinishTinyASR kết thúc phiên TinyASR sau khi Worker đã chạy xong tinyasr_session_finish (hoặc khi lỗi).
func (a *App) FinishTinyASR(errMsg string) {
	a.mu.Lock()
	sess := a.session
	a.mu.Unlock()
	if sess == nil || sess.engine != engineTinyASR {
		a.emitSessionState(false, false)
		if strings.TrimSpace(errMsg) != "" {
			logErrorMsg("tinyasr", errMsg)
			a.emitStatus(errMsg, "red")
		} else {
			a.emitStatus("Đã dừng", "faint")
		}
		return
	}
	sess.stopGracefully()
	var err error
	if strings.TrimSpace(errMsg) != "" {
		err = errors.New(errMsg)
	}
	a.finishSession(sess, err)
}

func (a *App) Stop() {
	a.mu.Lock()
	sess := a.session
	prepCancel := a.prepareCancel
	a.mu.Unlock()

	if prepCancel != nil {
		a.emitSessionState(true, true)
		a.emitStatus("Đang huỷ tải model...", "amber")
		prepCancel()
		return
	}
	if sess == nil {
		return
	}
	a.emitSessionState(true, true)
	a.emitStatus("Đang dừng...", "amber")
	sess.stopGracefully()

	if sess.engine == engineTinyASR {
		if a.ctx != nil {
			runtime.EventsEmit(a.ctx, "tinyasr:stop")
		}
		go func(target *runningSession) {
			timer := time.NewTimer(stopTimeout)
			defer timer.Stop()
			select {
			case <-target.doneCh:
			case <-timer.C:
				a.finishSession(target, nil)
			}
		}(sess)
	}
}

func (a *App) Clear() {
	a.mu.Lock()
	a.nextSegID++
	a.segment = Segment{ID: a.nextSegID, Translating: a.translating}
	a.mu.Unlock()
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "transcript:clear")
	}
}

func (a *App) SetAlwaysOnTop(enabled bool) {
	if a.ctx != nil {
		runtime.WindowSetAlwaysOnTop(a.ctx, enabled)
	}
}

func (a *App) OpenSessions() error {
	dir := sessionsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		logError("sessions", err)
		return err
	}
	return exec.Command("explorer", dir).Start()
}

func (a *App) OpenErrorLog() error {
	path := errorLogPath()
	if _, err := os.Stat(path); err == nil {
		return exec.Command("explorer", path).Start()
	}
	dir := configDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return exec.Command("explorer", dir).Start()
}

func (a *App) LogClientError(scope, message string) {
	if strings.TrimSpace(scope) == "" {
		scope = "ui"
	}
	logErrorMsg(scope, message)
}

func (a *App) CheckUpdate() (*ReleaseInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	rel, err := checkLatestRelease(ctx, appVersion)
	if err != nil {
		logError("updater", err)
	}
	return rel, err
}

func (a *App) OpenURL(url string) {
	url = strings.TrimSpace(url)
	if a.ctx != nil && strings.HasPrefix(url, "https://") {
		runtime.BrowserOpenURL(a.ctx, url)
	}
}

func (a *App) onUpdate(u Update) {
	a.mu.Lock()
	gt := a.translator
	a.segment.Add(u)
	var finished *Segment
	var logErr error
	var submitToGemini *Segment

	if u.SegmentEnd && a.segment.HasFinalText() {
		if gt != nil {
			// Giữ tạm bản dịch live hiển thị trên UI trong lúc Gemini dịch chốt đoạn này.
			a.segment.LiveOriginal = ""
			segCopy := a.segment
			finished = &segCopy
			submitToGemini = &segCopy
		} else {
			a.segment.ClearLive()
			a.segment.Final = true
			segCopy := a.segment
			finished = &segCopy
			if a.log != nil {
				logErr = a.log.Write(segCopy)
			}
		}
		a.nextSegID++
		a.segment = Segment{ID: a.nextSegID, Translating: a.translating}
	}

	if gt != nil {
		// Giữ nguyên LiveTranslation đã có từ Gemini trong khi cập nhật LiveOriginal mới.
		a.segment.LiveOriginal = u.LiveOriginal
		a.segment.MarkStarted()
	} else {
		a.segment.SetLive(u)
	}
	liveCopy := a.segment
	a.mu.Unlock()

	if finished != nil {
		a.emitSegment(*finished)
	}
	if submitToGemini != nil {
		gt.SubmitFinal(*submitToGemini)
	}
	if logErr != nil {
		logError("session-log", logErr)
		a.emitStatus(fmt.Sprintf("Không lưu được file: %v", logErr), "red")
	}
	if !liveCopy.IsEmpty() {
		a.emitSegment(liveCopy)
		if gt != nil {
			// Dùng phần đã chốt + StableLive (`open` của TinyASR) để dịch sớm khi đủ nửa câu mà không bị `tail` làm nhiễu.
			stable := strings.TrimSpace(liveCopy.Original + u.StableLive)
			if stable != "" {
				gt.MaybeTranslateClause(liveCopy.ID, stable)
			}
		}
	}
}

func (a *App) finishSession(sess *runningSession, err error) {
	a.mu.Lock()
	if a.session != sess {
		a.mu.Unlock()
		return
	}
	gt := a.translator
	a.translator = nil

	var flushed *Segment
	var logErr error
	var submitToGemini *Segment
	if a.segment.HasFinalText() {
		if gt != nil {
			a.segment.LiveOriginal = ""
			segCopy := a.segment
			flushed = &segCopy
			submitToGemini = &segCopy
		} else {
			a.segment.ClearLive()
			a.segment.Final = true
			segCopy := a.segment
			flushed = &segCopy
			if a.log != nil {
				logErr = a.log.Write(segCopy)
			}
		}
		a.nextSegID++
		a.segment = Segment{ID: a.nextSegID, Translating: a.translating}
	} else {
		a.segment.ClearLive()
		emptyID := a.segment.ID
		a.nextSegID++
		a.segment = Segment{ID: a.nextSegID, Translating: a.translating}
		if emptyID > 0 && a.ctx != nil {
			runtime.EventsEmit(a.ctx, "transcript:drop", emptyID)
		}
	}
	a.session = nil
	a.log = nil
	a.mu.Unlock()

	if flushed != nil {
		a.emitSegment(*flushed)
	}
	if gt != nil {
		if submitToGemini != nil {
			gt.SubmitFinal(*submitToGemini)
		}
		gt.Close(4 * time.Second)
	}

	sess.markDone()
	a.emitSessionState(false, false)
	switch {
	case err != nil:
		logError(sess.engine, err)
		a.emitStatus(err.Error(), "red")
	case logErr != nil:
		logError("session-log", logErr)
		a.emitStatus(fmt.Sprintf("Không lưu được file: %v", logErr), "red")
	default:
		a.emitStatus("Đã dừng", "faint")
	}
}

func (a *App) emitSegment(seg Segment) {
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "transcript:segment", seg)
	}
}

func (a *App) emitStatus(text, color string) {
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "status", StatusEvent{Text: text, Color: color})
	}
}

func (a *App) emitSessionState(running, stopping bool) {
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "session:state", SessionStateEvent{Running: running, Stopping: stopping})
	}
}

func buildSessionLabel(source, sourceLang, targetLang string, useGemini bool) string {
	srcName := "Micro"
	if source == sourceSystem {
		srcName = "Âm thanh máy tính"
	}
	via := ""
	if useGemini && targetLang != "" {
		via = " (Gemini)"
	}
	if targetLang == twoWayTarget {
		return srcName + " - Anh ⇄ Việt (hai chiều)" + via
	}
	srcLangLabel := "Tự động"
	for _, opt := range languageOptions {
		if opt.Value == sourceLang {
			srcLangLabel = opt.Label
			break
		}
	}
	if targetLang == "" {
		return fmt.Sprintf("%s - %s, không dịch", srcName, srcLangLabel)
	}
	tgtLangLabel := targetLang
	for _, opt := range languageOptions {
		if opt.Value == targetLang {
			tgtLangLabel = strings.ToLower(opt.Label)
			break
		}
	}
	return fmt.Sprintf("%s - %s → %s%s", srcName, srcLangLabel, tgtLangLabel, via)
}
