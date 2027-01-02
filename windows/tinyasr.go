package main

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	engineSoniox  = "soniox"
	engineTinyASR = "tinyasr"

	tinyASRSampleRate = 16000
	tinyASRWasmBase   = "https://raw.githubusercontent.com/dkaraush/tinyasr/main/web/"
	tinyASRHFBase     = "https://huggingface.co/TelegramMessenger/TinyASR/resolve/main/models/"
)

type tinyASRModelSpec struct {
	File     string // tên file .tzf đã giải nén lưu trong %APPDATA%\MyTranslator\models
	URL      string // link tải .tzf.gz trên Hugging Face
	LangCode string // mã ngôn ngữ truyền cho tinyasr_session_new
	Label    string // tên tiếng Việt hiển thị khi tải
}

var tinyASRSpecs = map[string]tinyASRModelSpec{
	"vi": {File: "vi.tzf", URL: tinyASRHFBase + "vi.tzf.gz", LangCode: "vi", Label: "Tiếng Việt"},
	"en": {File: "en-ru-uk.tzf", URL: tinyASRHFBase + "en-ru-uk.tzf.gz", LangCode: "en", Label: "Tiếng Anh"},
	"zh": {File: "zh.tzf", URL: tinyASRHFBase + "zh.tzf.gz", LangCode: "zh-Hans", Label: "Tiếng Trung"},
	"ja": {File: "ja.tzf", URL: tinyASRHFBase + "ja.tzf.gz", LangCode: "ja", Label: "Tiếng Nhật"},
	"ko": {File: "ko.tzf", URL: tinyASRHFBase + "ko.tzf.gz", LangCode: "ko", Label: "Tiếng Hàn"},
	"fr": {File: "fr-de.tzf", URL: tinyASRHFBase + "fr-de.tzf.gz", LangCode: "fr", Label: "Tiếng Pháp"},
	"de": {File: "fr-de.tzf", URL: tinyASRHFBase + "fr-de.tzf.gz", LangCode: "de", Label: "Tiếng Đức"},
	"es": {File: "en-es-it-pt.tzf", URL: tinyASRHFBase + "en-es-it-pt.tzf.gz", LangCode: "es", Label: "Tiếng Tây Ban Nha"},
	"th": {File: "th-lo.tzf", URL: tinyASRHFBase + "th-lo.tzf.gz", LangCode: "th", Label: "Tiếng Thái"},
}

// TinyASRReadyInfo trả về danh sách file đã có sẵn trong cache để Web Worker nạp trực tiếp.
type TinyASRReadyInfo struct {
	WasmFile  string `json:"wasmFile"`
	VadFile   string `json:"vadFile"`
	ModelFile string `json:"modelFile"`
	LangCode  string `json:"langCode"`
}

func modelsDir() string {
	return filepath.Join(configDir(), "models")
}

func tinyASRSpecForLang(lang string) (tinyASRModelSpec, bool) {
	if lang == "" {
		lang = "vi"
	}
	spec, ok := tinyASRSpecs[lang]
	return spec, ok
}

func isAllowedModelFile(name string) bool {
	if name == "" || strings.ContainsAny(name, `/\`) || name != filepath.Base(name) {
		return false
	}
	switch name {
	case "tinyasr-relaxed.wasm", "tinyasr.wasm", "silero_vad.onnx":
		return true
	}
	for _, spec := range tinyASRSpecs {
		if spec.File == name {
			return true
		}
	}
	return false
}

// newModelFileHandler phục vụ các file model đã tải tại /local-models/<name> cho WebView2 Worker.
func newModelFileHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, "/local-models/") {
			http.NotFound(w, r)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/local-models/")
		if !isAllowedModelFile(name) {
			http.NotFound(w, r)
			return
		}
		fullPath := filepath.Join(modelsDir(), name)
		if _, err := os.Stat(fullPath); err != nil {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(name, ".wasm") {
			w.Header().Set("Content-Type", "application/wasm")
		} else {
			w.Header().Set("Content-Type", "application/octet-stream")
		}
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFile(w, r, fullPath)
	})
}

// ensureTinyASRFiles tải (nếu chưa có trong cache) runtime WASM, Silero VAD và model ngôn ngữ.
func ensureTinyASRFiles(
	ctx context.Context,
	lang string,
	relaxedSimd bool,
	onStatus func(string),
) (*TinyASRReadyInfo, error) {
	spec, ok := tinyASRSpecForLang(lang)
	if !ok {
		return nil, fmt.Errorf("TinyASR chưa hỗ trợ ngôn ngữ: %s", lang)
	}
	dir := modelsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("không tạo được thư mục models: %w", err)
	}

	wasmFile := "tinyasr.wasm"
	if relaxedSimd {
		wasmFile = "tinyasr-relaxed.wasm"
	}
	vadFile := "silero_vad.onnx"

	downloads := []struct {
		file  string
		url   string
		label string
		gzip  bool
	}{
		{file: wasmFile, url: tinyASRWasmBase + wasmFile, label: "engine TinyASR", gzip: false},
		{file: vadFile, url: tinyASRHFBase + "silero_vad.onnx.gz", label: "Silero VAD", gzip: true},
		{file: spec.File, url: spec.URL, label: "model " + spec.Label, gzip: true},
	}

	for _, item := range downloads {
		dst := filepath.Join(dir, item.file)
		if info, err := os.Stat(dst); err == nil && info.Size() > 0 {
			continue
		}
		if err := downloadModelFile(ctx, item.url, dst, item.gzip, item.label, onStatus); err != nil {
			return nil, err
		}
	}

	return &TinyASRReadyInfo{
		WasmFile:  wasmFile,
		VadFile:   vadFile,
		ModelFile: spec.File,
		LangCode:  spec.LangCode,
	}, nil
}

type progressReader struct {
	r          io.Reader
	total      int64
	read       int64
	lastReport time.Time
	onProgress func(read, total int64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.read += int64(n)
		now := time.Now()
		if p.onProgress != nil && (now.Sub(p.lastReport) >= 150*time.Millisecond || err == io.EOF) {
			p.lastReport = now
			p.onProgress(p.read, p.total)
		}
	}
	return n, err
}

func downloadModelFile(
	ctx context.Context,
	url string,
	dstPath string,
	isGzip bool,
	label string,
	onStatus func(string),
) error {
	if onStatus != nil {
		onStatus(fmt.Sprintf("Đang tải %s...", label))
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "MyTranslator-Windows")

	client := &http.Client{Timeout: 0} // không giới hạn tổng thời gian tải file lớn; huỷ qua ctx
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("không tải được %s: %w", label, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("không tải được %s (HTTP %d)", label, resp.StatusCode)
	}

	tmpPath := dstPath + ".tmp"
	out, err := os.Create(tmpPath)
	if err != nil {
		return fmt.Errorf("không tạo được file tạm cho %s: %w", label, err)
	}
	cleanup := func() {
		_ = out.Close()
		_ = os.Remove(tmpPath)
	}

	pr := &progressReader{
		r:     resp.Body,
		total: resp.ContentLength,
		onProgress: func(got, total int64) {
			if onStatus == nil {
				return
			}
			if total > 0 {
				pct := int(got * 100 / total)
				if pct > 100 {
					pct = 100
				}
				onStatus(fmt.Sprintf("Đang tải %s... %d%% (%.1f/%.1f MB)", label, pct, float64(got)/1e6, float64(total)/1e6))
			} else {
				onStatus(fmt.Sprintf("Đang tải %s... %.1f MB", label, float64(got)/1e6))
			}
		},
	}

	var src io.Reader = pr
	var gz *gzip.Reader
	if isGzip {
		gz, err = gzip.NewReader(pr)
		if err != nil {
			cleanup()
			return fmt.Errorf("lỗi giải nén %s: %w", label, err)
		}
		src = gz
	}

	if _, err := io.Copy(out, src); err != nil {
		if gz != nil {
			_ = gz.Close()
		}
		cleanup()
		return fmt.Errorf("tải %s thất bại: %w", label, err)
	}
	if gz != nil {
		if err := gz.Close(); err != nil {
			cleanup()
			return fmt.Errorf("file %s bị lỗi nén: %w", label, err)
		}
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("lỗi ghi %s: %w", label, err)
	}
	_ = os.Remove(dstPath)
	if err := os.Rename(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("không lưu được %s: %w", label, err)
	}
	return nil
}

type tinyASRWord struct {
	Text string  `json:"text"`
	Join bool    `json:"join"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
}

type tinyASREvent struct {
	Type  string        `json:"type"`
	Words []tinyASRWord `json:"words"`
	Open  []tinyASRWord `json:"open"`
	Tail  []tinyASRWord `json:"tail"`
	P     float64       `json:"p"`
}

func formatTinyASRWords(words []tinyASRWord, needLeadingSpace bool) string {
	var b strings.Builder
	for i, w := range words {
		if w.Text == "" {
			continue
		}
		if w.Text == "\n" || w.Text == "\n\n" {
			b.WriteString(w.Text)
			continue
		}
		if i == 0 {
			if needLeadingSpace && !w.Join {
				b.WriteByte(' ')
			}
		} else if !w.Join {
			prev := words[i-1].Text
			if prev != "\n" && prev != "\n\n" {
				b.WriteByte(' ')
			}
		}
		b.WriteString(w.Text)
	}
	return b.String()
}

func endsWithSentencePunctuation(s string) bool {
	s = strings.TrimSpace(s)
	s = strings.TrimRight(s, "\"'”’)]}»」』")
	if s == "" || strings.HasSuffix(s, "...") {
		return false
	}
	runes := []rune(s)
	last := runes[len(runes)-1]
	switch last {
	case '?', '!', '。', '？', '！':
		return true
	case '.':
		lower := strings.ToLower(s)
		for _, abbr := range []string{"mr.", "mrs.", "ms.", "dr.", "prof.", "st.", "jr.", "sr.", "e.g.", "i.e.", "vs.", "etc.", "v.v."} {
			if strings.HasSuffix(lower, abbr) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// parseTinyASREvents chuyển JSON sự kiện của tinyasr_session_push/finish thành danh sách Update chuẩn.
func parseTinyASREvents(rawJSON string, hasCommittedPrefix bool) ([]Update, bool, error) {
	if strings.TrimSpace(rawJSON) == "" {
		return nil, false, nil
	}
	var events []tinyASREvent
	if err := json.Unmarshal([]byte(rawJSON), &events); err != nil {
		return nil, false, err
	}

	var updates []Update
	replaced := false
	hasPrefix := hasCommittedPrefix

	for _, ev := range events {
		switch ev.Type {
		case "commit":
			text := formatTinyASRWords(ev.Words, hasPrefix)
			if text != "" {
				ended := endsWithSentencePunctuation(text)
				updates = append(updates, Update{Original: text, SegmentEnd: ended})
				hasPrefix = !ended
			}
		case "replace":
			text := formatTinyASRWords(ev.Words, false)
			updates = append(updates, Update{Original: text})
			replaced = true
			hasPrefix = strings.TrimSpace(text) != ""
		case "partial":
			// Hiển thị cả `open` + `tail` để chữ lên tức thì; giữ riêng `open` vào StableLive để Gemini dịch nửa câu sớm.
			openText := formatTinyASRWords(ev.Open, hasPrefix)
			combined := make([]tinyASRWord, 0, len(ev.Open)+len(ev.Tail))
			combined = append(combined, ev.Open...)
			combined = append(combined, ev.Tail...)
			live := formatTinyASRWords(combined, hasPrefix)
			updates = append(updates, Update{LiveOriginal: live, StableLive: openText})
		case "eou":
			if ev.P > 0.5 && hasPrefix {
				updates = append(updates, Update{SegmentEnd: true})
				hasPrefix = false
			}
		}
	}
	return updates, replaced, nil
}
