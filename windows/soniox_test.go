package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseTokensSplitsMidBatchEnd(t *testing.T) {
	tokens := []sonioxToken{
		{Text: "Hello", IsFinal: true, TranslationStatus: "original"},
		{Text: "Xin chào", IsFinal: true, TranslationStatus: "translation"},
		{Text: "<end>", IsFinal: true, TranslationStatus: "none"},
		{Text: "Next", IsFinal: false, TranslationStatus: "original"},
		{Text: "Tiếp", IsFinal: false, TranslationStatus: "translation"},
	}

	updates := ParseTokens(tokens)
	if len(updates) != 2 {
		t.Fatalf("expected 2 updates, got %d: %+v", len(updates), updates)
	}
	if updates[0].Original != "Hello" || updates[0].Translation != "Xin chào" || !updates[0].SegmentEnd {
		t.Fatalf("unexpected first update: %+v", updates[0])
	}
	if updates[1].LiveOriginal != "Next" || updates[1].LiveTranslation != "Tiếp" || updates[1].SegmentEnd {
		t.Fatalf("unexpected second update: %+v", updates[1])
	}
}

func TestBuildSonioxConfig(t *testing.T) {
	twoWay := BuildSonioxConfig(48000, 1, "fr", twoWayTarget)
	tr := twoWay["translation"].(map[string]any)
	if tr["type"] != "two_way" || tr["language_a"] != "en" || tr["language_b"] != "vi" {
		t.Fatalf("unexpected two_way config: %+v", twoWay)
	}
	hints := twoWay["language_hints"].([]string)
	if len(hints) != 2 || hints[0] != "en" || hints[1] != "vi" {
		t.Fatalf("unexpected hints: %+v", hints)
	}

	oneWay := BuildSonioxConfig(16000, 1, "", "ja")
	if _, hasHints := oneWay["language_hints"]; hasHints {
		t.Fatalf("expected no language_hints when source is empty")
	}
	if oneWay["translation"].(map[string]any)["target_language"] != "ja" {
		t.Fatalf("unexpected one_way config: %+v", oneWay)
	}

	noTrans := BuildSonioxConfig(16000, 1, "vi", "")
	if _, hasTrans := noTrans["translation"]; hasTrans {
		t.Fatalf("expected no translation config")
	}
}

func TestConvertToMonoPCM16FloatStereoAndClamp(t *testing.T) {
	// 2 frames stereo float32: frame 0 = (0.5, 0.5) -> ~16384; frame 1 = (1.5, 1.5) -> clamped 32767
	raw := make([]byte, 2*2*4)
	vals := []float32{0.5, 0.5, 1.5, 1.5}
	for i, v := range vals {
		binary.LittleEndian.PutUint32(raw[i*4:i*4+4], math.Float32bits(v))
	}

	out := convertToMonoPCM16(raw, 2, 2, 32, true)
	if len(out) != 4 {
		t.Fatalf("expected 4 bytes, got %d", len(out))
	}
	s0 := int16(binary.LittleEndian.Uint16(out[0:2]))
	s1 := int16(binary.LittleEndian.Uint16(out[2:4]))
	if s0 != 16384 {
		t.Fatalf("expected 16384, got %d", s0)
	}
	if s1 != 32767 {
		t.Fatalf("expected 32767, got %d", s1)
	}
}

func TestIsFloatFormatExtensible(t *testing.T) {
	ext := make([]byte, 40)
	binary.LittleEndian.PutUint32(ext[24:28], waveFormatIEEEFloat)
	copy(ext[28:40], ksDataFormatSuffix[:])
	if !isFloatFormat(waveFormatExtensible, 32, ext) {
		t.Fatal("expected extensible float32 to be detected as float")
	}
	binary.LittleEndian.PutUint32(ext[24:28], waveFormatPCM)
	if isFloatFormat(waveFormatExtensible, 32, ext) {
		t.Fatal("expected extensible PCM to not be detected as float")
	}
}

func TestSessionLogLazyAndUniqueFiles(t *testing.T) {
	dir := t.TempDir()
	log1 := NewSessionLog(dir, "Micro - Anh ⇄ Việt")
	log2 := NewSessionLog(dir, "Micro - Anh ⇄ Việt")
	log2.started = log1.started // giả lập 2 phiên mở trong cùng một giây

	seg := Segment{Original: "Hello", Translation: "Xin chào"}
	if err := log1.Write(seg); err != nil {
		t.Fatalf("log1.Write failed: %v", err)
	}
	if err := log2.Write(seg); err != nil {
		t.Fatalf("log2.Write failed: %v", err)
	}
	if log1.path == log2.path {
		t.Fatalf("expected distinct session files, both got %s", log1.path)
	}

	content, err := os.ReadFile(log1.path)
	if err != nil {
		t.Fatalf("read log1: %v", err)
	}
	if !strings.Contains(string(content), "Hello\nXin chào\n") {
		t.Fatalf("unexpected log content:\n%s", string(content))
	}
	if filepath.Ext(log2.path) != ".txt" {
		t.Fatalf("expected .txt extension, got %s", log2.path)
	}
}

func TestVersionAndWindowsReleaseParsing(t *testing.T) {
	if !IsNewerVersion("v1.0.1", "1.0") || !IsNewerVersion("1.10", "1.2") {
		t.Fatal("expected newer versions to compare true")
	}
	if IsNewerVersion("1.0.0", "1.0") || IsNewerVersion("invalid", "1.0") || IsNewerVersion("1.-2", "1.0") {
		t.Fatal("expected equal/invalid versions to compare false")
	}

	payload := []byte(`{
		"tag_name": "v1.1.0",
		"html_url": "https://github.com/pistolbz/my-translator-main/releases/tag/v1.1.0",
		"body": "Chuyển bản Windows sang Go",
		"draft": false,
		"prerelease": false,
		"assets": [
			{"name": "MyTranslator.apk", "browser_download_url": "https://github.com/a/MyTranslator.apk"},
			{"name": "MyTranslator.exe", "browser_download_url": "https://github.com/a/MyTranslator.exe"}
		]
	}`)
	rel, err := ParseLatestWindowsRelease(payload, "0.1.0")
	if err != nil || rel == nil {
		t.Fatalf("expected release, got rel=%+v err=%v", rel, err)
	}
	if rel.AssetName != "MyTranslator.exe" || rel.Version != "v1.1.0" {
		t.Fatalf("unexpected parsed release: %+v", rel)
	}
}

func TestPCM16ResamplerDownsample48kTo16k(t *testing.T) {
	// 4800 mẫu ở 48 kHz (= 100ms) -> ~1600 mẫu ở 16 kHz (= 3200 bytes)
	src := make([]byte, 4800*2)
	for i := 0; i < 4800; i++ {
		val := int16(math.Sin(2*math.Pi*440*float64(i)/48000.0) * 16000)
		binary.LittleEndian.PutUint16(src[i*2:i*2+2], uint16(val))
	}
	r := NewPCM16Resampler(48000, 16000)
	// Gửi 2 chunk nối tiếp để kiểm tra tính liên tục pha
	out1 := r.Process(src[:2400*2])
	out2 := r.Process(src[2400*2:])
	totalSamples := (len(out1) + len(out2)) / 2
	if totalSamples < 1598 || totalSamples > 1602 {
		t.Fatalf("expected ~1600 samples at 16 kHz, got %d", totalSamples)
	}

	// Pass-through 16 kHz -> 16 kHz giữ nguyên số lượng mẫu
	same := NewPCM16Resampler(16000, 16000)
	outSame := same.Process(src[:320])
	if len(outSame) != 320 {
		t.Fatalf("expected 320 bytes pass-through, got %d", len(outSame))
	}
}

func TestParseTinyASREventsAndAllowlist(t *testing.T) {
	raw := `[
		{"type":"commit","words":[{"text":"Xin","start":0.1,"end":0.3},{"text":"chào","start":0.3,"end":0.6}]},
		{"type":"partial","open":[{"text":"các"}],"tail":[{"text":"bạn"}]},
		{"type":"eou","p":0.92}
	]`
	updates, replaced, err := parseTinyASREvents(raw, false)
	if err != nil {
		t.Fatalf("parseTinyASREvents failed: %v", err)
	}
	if replaced {
		t.Fatal("expected replaced=false")
	}
	if len(updates) != 3 {
		t.Fatalf("expected 3 updates, got %d: %+v", len(updates), updates)
	}
	if updates[0].Original != "Xin chào" {
		t.Fatalf("unexpected committed text: %q", updates[0].Original)
	}
	if updates[1].LiveOriginal != " các bạn" {
		t.Fatalf("expected full open+tail in LiveOriginal, got %q", updates[1].LiveOriginal)
	}
	if updates[1].StableLive != " các" {
		t.Fatalf("expected only open in StableLive, got %q", updates[1].StableLive)
	}
	if !updates[2].SegmentEnd {
		t.Fatalf("expected SegmentEnd=true on eou p=0.92")
	}

	// Kiểm tra allowlist chống path traversal cho /local-models/
	if !isAllowedModelFile("vi.tzf") || !isAllowedModelFile("silero_vad.onnx") || !isAllowedModelFile("tinyasr-relaxed.wasm") {
		t.Fatal("expected known model files to be allowed")
	}
	if isAllowedModelFile("../.env") || isAllowedModelFile("C:\\Windows\\win.ini") || isAllowedModelFile("unknown.bin") {
		t.Fatal("expected unsafe/unknown filenames to be rejected")
	}
}

func TestGeminiClientTranslateAndSonioxMultiHints(t *testing.T) {
	// Kiểm tra Soniox STT-only với multi language hints "en,vi" (dùng khi dịch bằng Gemini 2 chiều)
	cfg := BuildSonioxConfig(48000, 1, "en,vi", "")
	if _, hasTrans := cfg["translation"]; hasTrans {
		t.Fatal("expected no Soniox translation block when Gemini translates")
	}
	hints := cfg["language_hints"].([]string)
	if len(hints) != 2 || hints[0] != "en" || hints[1] != "vi" {
		t.Fatalf("unexpected hints: %+v", hints)
	}

	var gotKey string
	var gotReq geminiRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("x-goog-api-key")
		_ = json.NewDecoder(r.Body).Decode(&gotReq)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"Xin chào thế giới"}]}}]}`))
	}))
	defer srv.Close()

	client := &GeminiClient{APIKey: "test-gemini-key", Endpoint: srv.URL, HTTP: srv.Client()}
	out, err := client.Translate(context.Background(), "Hello world", twoWayTarget)
	if err != nil {
		t.Fatalf("Translate failed: %v", err)
	}
	if out != "Xin chào thế giới" {
		t.Fatalf("unexpected translation: %q", out)
	}
	if gotKey != "test-gemini-key" {
		t.Fatalf("expected x-goog-api-key header, got %q", gotKey)
	}
	if gotReq.GenerationConfig.ThinkingConfig == nil || gotReq.GenerationConfig.ThinkingConfig.ThinkingLevel != "minimal" {
		t.Fatalf("expected thinkingLevel=minimal for default gemini-3.5-flash-lite, got %+v", gotReq.GenerationConfig.ThinkingConfig)
	}
	if gotReq.SystemInstruction == nil || !strings.Contains(gotReq.SystemInstruction.Parts[0].Text, "Vietnamese") {
		t.Fatalf("unexpected system instruction: %+v", gotReq.SystemInstruction)
	}
}

func TestAppendErrorLogWritesTimestampedLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "error.log")
	if err := appendErrorLog(path, "gemini", "Lỗi Gemini 403"); err != nil {
		t.Fatalf("appendErrorLog failed: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read error.log: %v", err)
	}
	got := string(data)
	if !strings.Contains(got, "[gemini] Lỗi Gemini 403\n") {
		t.Fatalf("unexpected error.log content: %q", got)
	}
}

func TestClauseTriggerAndTinyASRSentenceSplit(t *testing.T) {
	// Quá ngắn hoặc chưa hết vế -> không gọi dịch sớm
	if shouldTranslateClause("Xin chào", "") {
		t.Fatal("should not translate tiny fragment")
	}
	if shouldTranslateClause("Hôm nay trời rất đẹp nhé", "") {
		t.Fatal("should wait for clause punctuation before force threshold")
	}
	// Hoàn thiện một vế ngắn có dấu phẩy (>= 14 ký tự) -> gọi dịch
	clause := "Hôm nay trời đẹp,"
	if !shouldTranslateClause(clause, "") {
		t.Fatal("expected clause ending with comma to trigger translation")
	}
	// Đã dịch vế đó rồi -> không gọi lại
	if shouldTranslateClause(clause, clause) {
		t.Fatal("should not re-translate unchanged clause")
	}
	// Khoảng nửa câu (>= 36 ký tự) chưa có dấu câu -> dịch ngay
	halfSentence := "Hôm nay thời tiết ngoài trời khá mát mẻ"
	if !shouldTranslateClause(halfSentence, "") {
		t.Fatal("expected half sentence without punctuation to trigger translation")
	}

	// TinyASR ngắt câu khi gặp dấu chấm/hỏi/chấm than, nhưng bỏ qua viết tắt Dr., Mr., ...
	if !endsWithSentencePunctuation("Xin chào các bạn.") || !endsWithSentencePunctuation("Bạn khỏe không?") {
		t.Fatal("expected sentence punctuation to split segment")
	}
	if endsWithSentencePunctuation("Xin chào Dr.") || endsWithSentencePunctuation("Đợi chút...") {
		t.Fatal("should not split on abbreviation or ellipsis")
	}
}

