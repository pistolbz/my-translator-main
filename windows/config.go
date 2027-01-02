package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	keyName            = "SONIOX_API_KEY"
	geminiKeyName      = "GEMINI_API_KEY"
	geminiModelKey     = "GEMINI_MODEL"
	defaultGeminiModel = "gemini-3.5-flash-lite"
	maxErrorLogBytes   = 2 * 1024 * 1024
)

var errorLogMu sync.Mutex

func appDir() string {
	exe, err := os.Executable()
	if err != nil {
		if wd, wdErr := os.Getwd(); wdErr == nil {
			return wd
		}
		return "."
	}
	dir := filepath.Dir(exe)
	// Khi chạy bằng `go run`, binary nằm trong thư mục tạm -> ưu tiên thư mục làm việc hiện tại.
	tempDir := filepath.Clean(os.TempDir())
	if strings.HasPrefix(strings.ToLower(filepath.Clean(dir)), strings.ToLower(tempDir)) {
		if wd, wdErr := os.Getwd(); wdErr == nil {
			return wd
		}
	}
	return dir
}

func configDir() string {
	if appData := os.Getenv("APPDATA"); appData != "" {
		return filepath.Join(appData, "MyTranslator")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(appDir(), ".config")
	}
	return filepath.Join(home, "MyTranslator")
}

func envFilePath() string {
	return filepath.Join(configDir(), ".env")
}

func legacyEnvFilePath() string {
	return filepath.Join(appDir(), ".env")
}

func migrateLegacyEnv() {
	dst := envFilePath()
	src := legacyEnvFilePath()
	if _, err := os.Stat(dst); err == nil {
		return
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return
	}
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		return
	}
	_ = os.Remove(src)
}

func loadEnvValue(name string) string {
	migrateLegacyEnv()
	prefix := name + "="
	for _, path := range []string{envFilePath(), legacyEnvFilePath()} {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, prefix) {
				return strings.TrimSpace(strings.TrimPrefix(line, prefix))
			}
		}
	}
	return strings.TrimSpace(os.Getenv(name))
}

func saveEnvValue(name, value string) error {
	value = strings.TrimSpace(value)
	if value == loadEnvValue(name) {
		return nil
	}
	path := envFilePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	prefix := name + "="
	var lines []string
	replaced := false
	if existing, err := os.ReadFile(path); err == nil {
		for _, raw := range strings.Split(strings.ReplaceAll(string(existing), "\r\n", "\n"), "\n") {
			trimmed := strings.TrimSpace(raw)
			if strings.HasPrefix(trimmed, prefix) {
				if !replaced {
					lines = append(lines, prefix+value)
					replaced = true
				}
				continue
			}
			if trimmed != "" || len(lines) > 0 {
				lines = append(lines, raw)
			}
		}
	}
	if !replaced {
		lines = append(lines, prefix+value)
	}
	content := strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n"
	return os.WriteFile(path, []byte(content), 0o600)
}

func loadKey() string {
	return loadEnvValue(keyName)
}

func saveKey(key string) error {
	return saveEnvValue(keyName, key)
}

func loadGeminiKey() string {
	return loadEnvValue(geminiKeyName)
}

func saveGeminiKey(key string) error {
	return saveEnvValue(geminiKeyName, key)
}

func loadGeminiModel() string {
	if m := loadEnvValue(geminiModelKey); m != "" {
		return m
	}
	return defaultGeminiModel
}

// sessionsDir luôn lưu vào %APPDATA%\MyTranslator\sessions để không làm bẩn thư mục chứa file .exe.
func sessionsDir() string {
	dir := filepath.Join(configDir(), "sessions")
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

func errorLogPath() string {
	return filepath.Join(configDir(), "error.log")
}

func logError(scope string, err error) {
	if err == nil {
		return
	}
	logErrorMsg(scope, err.Error())
}

func logErrorMsg(scope, msg string) {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return
	}
	_ = appendErrorLog(errorLogPath(), scope, msg)
}

func appendErrorLog(path, scope, msg string) error {
	errorLogMu.Lock()
	defer errorLogMu.Unlock()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if info, err := os.Stat(path); err == nil && info.Size() >= maxErrorLogBytes {
		backup := path + ".old"
		_ = os.Remove(backup)
		_ = os.Rename(path, backup)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	line := fmt.Sprintf("[%s] [%s] %s\n", time.Now().Format("2006-01-02 15:04:05"), scope, msg)
	_, writeErr := f.WriteString(line)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}
