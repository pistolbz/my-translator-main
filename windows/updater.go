package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

var appVersion = "1.1.2"

const (
	githubRepo       = "pistolbz/my-translator-main"
	latestReleaseURL = "https://api.github.com/repos/" + githubRepo + "/releases/latest"
)

// ReleaseInfo chứa thông tin bản phát hành mới trên GitHub Releases.
type ReleaseInfo struct {
	Version     string `json:"version"`
	AssetName   string `json:"assetName"`
	DownloadURL string `json:"downloadUrl"`
	Notes       string `json:"notes"`
	HTMLURL     string `json:"htmlUrl"`
}

type ghAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type ghRelease struct {
	TagName    string    `json:"tag_name"`
	HTMLURL    string    `json:"html_url"`
	Body       string    `json:"body"`
	Draft      bool      `json:"draft"`
	Prerelease bool      `json:"prerelease"`
	Assets     []ghAsset `json:"assets"`
}

// ParseVersion tách chuỗi phiên bản như "v1.2.3", "1.0", "0.1.0-beta" thành danh sách số.
func ParseVersion(raw string) ([]int, bool) {
	cleaned := strings.TrimSpace(raw)
	cleaned = strings.TrimPrefix(cleaned, "v")
	cleaned = strings.TrimPrefix(cleaned, "V")
	if idx := strings.IndexAny(cleaned, "-+"); idx >= 0 {
		cleaned = cleaned[:idx]
	}
	if cleaned == "" {
		return nil, false
	}
	parts := strings.Split(cleaned, ".")
	nums := make([]int, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			return nil, false
		}
		for i := 0; i < len(p); i++ {
			if p[i] < '0' || p[i] > '9' {
				return nil, false
			}
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, false
		}
		nums = append(nums, n)
	}
	return nums, true
}

func IsNewerVersion(latest, current string) bool {
	a, okA := ParseVersion(latest)
	b, okB := ParseVersion(current)
	if !okA || !okB {
		return false
	}
	n := len(a)
	if len(b) > n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		var va, vb int
		if i < len(a) {
			va = a[i]
		}
		if i < len(b) {
			vb = b[i]
		}
		if va != vb {
			return va > vb
		}
	}
	return false
}

func ParseLatestWindowsRelease(data []byte, currentVersion string) (*ReleaseInfo, error) {
	var rel ghRelease
	if err := json.Unmarshal(data, &rel); err != nil {
		return nil, fmt.Errorf("dữ liệu release từ GitHub không hợp lệ")
	}
	if rel.Draft || rel.Prerelease {
		return nil, nil
	}
	tag := strings.TrimSpace(rel.TagName)
	if !IsNewerVersion(tag, currentVersion) {
		return nil, nil
	}

	var picked *ghAsset
	for i := range rel.Assets {
		name := strings.ToLower(rel.Assets[i].Name)
		if strings.HasSuffix(name, ".exe") {
			picked = &rel.Assets[i]
			break
		}
	}

	htmlURL := strings.TrimSpace(rel.HTMLURL)
	if !strings.HasPrefix(htmlURL, "https://") {
		htmlURL = ""
	}
	downloadURL := ""
	assetName := ""
	if picked != nil && strings.HasPrefix(strings.TrimSpace(picked.BrowserDownloadURL), "https://") {
		downloadURL = strings.TrimSpace(picked.BrowserDownloadURL)
		assetName = picked.Name
	}
	if downloadURL == "" && htmlURL == "" {
		return nil, nil
	}

	return &ReleaseInfo{
		Version:     tag,
		AssetName:   assetName,
		DownloadURL: downloadURL,
		Notes:       strings.TrimSpace(rel.Body),
		HTMLURL:     htmlURL,
	}, nil
}

func checkLatestRelease(ctx context.Context, currentVersion string) (*ReleaseInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latestReleaseURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "MyTranslator-Windows")

	client := &http.Client{Timeout: 12 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("không kết nối được GitHub: %w", err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusNotFound:
		return nil, nil
	case http.StatusForbidden, http.StatusTooManyRequests:
		return nil, fmt.Errorf("GitHub tạm giới hạn lượt kiểm tra, thử lại sau")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("không kiểm tra được cập nhật (HTTP %d)", resp.StatusCode)
	}

	const maxResponseBytes = 2 * 1024 * 1024
	buf, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("lỗi đọc phản hồi từ GitHub: %w", err)
	}
	if len(buf) > maxResponseBytes {
		return nil, fmt.Errorf("phản hồi từ GitHub quá lớn")
	}
	return ParseLatestWindowsRelease(buf, currentVersion)
}
