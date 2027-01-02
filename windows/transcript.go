package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Segment đại diện cho một đoạn hội thoại (đã chốt hoặc đang nói dở).
type Segment struct {
	ID              int       `json:"id"`
	Time            string    `json:"time"`
	Original        string    `json:"original"`
	Translation     string    `json:"translation"`
	LiveOriginal    string    `json:"liveOriginal"`
	LiveTranslation string    `json:"liveTranslation"`
	Translating     bool      `json:"translating"`
	Final           bool      `json:"final"`
	started         time.Time // dùng nội bộ để ghi giờ chính xác
}

func (s *Segment) HasFinalText() bool {
	return strings.TrimSpace(s.Original) != "" || strings.TrimSpace(s.Translation) != ""
}

func (s *Segment) IsEmpty() bool {
	return !s.HasFinalText() &&
		strings.TrimSpace(s.LiveOriginal) == "" &&
		strings.TrimSpace(s.LiveTranslation) == ""
}

func (s *Segment) Add(u Update) {
	s.Original += u.Original
	s.Translation += u.Translation
	s.MarkStarted()
}

func (s *Segment) SetLive(u Update) {
	s.LiveOriginal = u.LiveOriginal
	s.LiveTranslation = u.LiveTranslation
	s.MarkStarted()
}

func (s *Segment) ClearLive() {
	s.LiveOriginal = ""
	s.LiveTranslation = ""
}

func (s *Segment) MarkStarted() {
	if s.started.IsZero() && !s.IsEmpty() {
		s.started = time.Now()
		s.Time = s.started.Format("15:04:05")
	}
}

// SessionLog ghi nối từng đoạn ngay khi hoàn tất; chỉ tạo file khi phiên thực sự có chữ.
type SessionLog struct {
	folder      string
	sourceLabel string
	started     time.Time
	path        string
	created     bool
}

func NewSessionLog(folder, sourceLabel string) *SessionLog {
	return &SessionLog{
		folder:      folder,
		sourceLabel: sourceLabel,
		started:     time.Now(),
	}
}

func (l *SessionLog) Write(seg Segment) error {
	if err := os.MkdirAll(l.folder, 0o755); err != nil {
		return err
	}
	var b strings.Builder
	if !l.created {
		l.path = l.uniquePath()
		fmt.Fprintf(&b, "My Translator - %s - %s\n\n", l.started.Format("02/01/2006 15:04"), l.sourceLabel)
	}
	stamp := seg.started
	if stamp.IsZero() {
		stamp = time.Now()
	}
	fmt.Fprintf(&b, "[%s]\n", stamp.Format("15:04:05"))
	if orig := strings.TrimSpace(seg.Original); orig != "" {
		b.WriteString(orig)
		b.WriteByte('\n')
	}
	if trans := strings.TrimSpace(seg.Translation); trans != "" {
		b.WriteString(trans)
		b.WriteByte('\n')
	}
	b.WriteByte('\n')

	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	_, writeErr := f.WriteString(b.String())
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	l.created = true
	return nil
}

func (l *SessionLog) uniquePath() string {
	base := l.started.Format("2006-01-02_15-04-05")
	candidate := filepath.Join(l.folder, base+".txt")
	if _, err := os.Stat(candidate); os.IsNotExist(err) {
		return candidate
	}
	for i := 2; ; i++ {
		candidate = filepath.Join(l.folder, fmt.Sprintf("%s-%d.txt", base, i))
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
	}
}
