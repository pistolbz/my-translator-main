//go:build windows

package main

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/go-ole/go-ole"
	"github.com/moutend/go-wca/pkg/wca"
)

const (
	sourceMic    = "mic"
	sourceSystem = "system"
)

// AudioCapture thu âm qua WASAPI (micro mặc định hoặc loopback loa mặc định) và xuất PCM s16le mono.
type AudioCapture struct {
	SampleRate int
	Channels   int

	stopOnce sync.Once
	stopCh   chan struct{}
	doneCh   chan struct{}
}

type captureInitResult struct {
	sampleRate int
	err        error
}

func StartAudioCapture(source string, onChunk func([]byte), onError func(error)) (*AudioCapture, error) {
	if source != sourceMic && source != sourceSystem {
		return nil, fmt.Errorf("nguồn âm thanh không hợp lệ: %s", source)
	}

	c := &AudioCapture{
		Channels: 1,
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
	initCh := make(chan captureInitResult, 1)

	go c.run(source, onChunk, onError, initCh)

	res := <-initCh
	if res.err != nil {
		return nil, res.err
	}
	c.SampleRate = res.sampleRate
	return c, nil
}

func (c *AudioCapture) Stop() {
	c.stopOnce.Do(func() {
		close(c.stopCh)
	})
	<-c.doneCh
}

func (c *AudioCapture) run(source string, onChunk func([]byte), onError func(error), initCh chan<- captureInitResult) {
	defer close(c.doneCh)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	initSent := false
	failInit := func(err error) {
		if !initSent {
			initSent = true
			initCh <- captureInitResult{err: err}
		}
	}

	comErr := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED)
	needUninit := true
	if comErr != nil {
		var oleErr *ole.OleError
		if errors.As(comErr, &oleErr) {
			code := oleErr.Code()
			switch code {
			case 1: // S_FALSE: COM đã được init trên thread này
				needUninit = true
			case 0x80010106: // RPC_E_CHANGED_MODE: đã init với apartment model khác
				needUninit = false
			default:
				failInit(fmt.Errorf("không khởi tạo được COM: %w", comErr))
				return
			}
		} else {
			failInit(fmt.Errorf("không khởi tạo được COM: %w", comErr))
			return
		}
	}
	if needUninit {
		defer ole.CoUninitialize()
	}

	var enumerator *wca.IMMDeviceEnumerator
	if err := wca.CoCreateInstance(
		wca.CLSID_MMDeviceEnumerator,
		0,
		wca.CLSCTX_ALL,
		wca.IID_IMMDeviceEnumerator,
		&enumerator,
	); err != nil {
		failInit(fmt.Errorf("không mở được dịch vụ âm thanh Windows: %w", err))
		return
	}
	defer enumerator.Release()

	var dataFlow uint32 = wca.ECapture
	var streamFlags uint32 = 0
	if source == sourceSystem {
		dataFlow = wca.ERender
		streamFlags = wca.AUDCLNT_STREAMFLAGS_LOOPBACK
	}

	var device *wca.IMMDevice
	if err := enumerator.GetDefaultAudioEndpoint(dataFlow, wca.EConsole, &device); err != nil {
		if source == sourceMic {
			failInit(errors.New("không tìm thấy micro mặc định"))
		} else {
			failInit(errors.New("không tìm thấy loa mặc định để thu âm thanh máy"))
		}
		return
	}
	defer device.Release()

	var audioClient *wca.IAudioClient
	if err := device.Activate(wca.IID_IAudioClient, wca.CLSCTX_ALL, nil, &audioClient); err != nil {
		failInit(fmt.Errorf("không kích hoạt được thiết bị âm thanh: %w", err))
		return
	}
	defer audioClient.Release()

	var wfx *wca.WAVEFORMATEX
	if err := audioClient.GetMixFormat(&wfx); err != nil {
		failInit(fmt.Errorf("không đọc được định dạng âm thanh: %w", err))
		return
	}
	defer ole.CoTaskMemFree(uintptr(unsafe.Pointer(wfx)))

	sampleRate := int(wfx.NSamplesPerSec)
	channels := int(wfx.NChannels)
	bitsPerSample := int(wfx.WBitsPerSample)
	blockAlign := int(wfx.NBlockAlign)

	var extBytes []byte
	if wfx.WFormatTag == waveFormatExtensible && wfx.CbSize >= 22 {
		extBytes = unsafe.Slice((*byte)(unsafe.Pointer(wfx)), 40)
	}
	isFloat := isFloatFormat(wfx.WFormatTag, wfx.WBitsPerSample, extBytes)
	if !isFloat && bitsPerSample != 16 && bitsPerSample != 24 && bitsPerSample != 32 {
		failInit(fmt.Errorf("định dạng âm thanh không được hỗ trợ (%d-bit)", bitsPerSample))
		return
	}

	const bufferDuration = wca.REFERENCE_TIME(10_000_000) // 1 giây (đơn vị 100ns)
	if err := audioClient.Initialize(
		wca.AUDCLNT_SHAREMODE_SHARED,
		streamFlags,
		bufferDuration,
		0,
		wfx,
		nil,
	); err != nil {
		failInit(fmt.Errorf("không khởi tạo được luồng thu âm: %w", err))
		return
	}

	var captureClient *wca.IAudioCaptureClient
	if err := audioClient.GetService(wca.IID_IAudioCaptureClient, &captureClient); err != nil {
		failInit(fmt.Errorf("không mở được bộ thu WASAPI: %w", err))
		return
	}
	defer captureClient.Release()

	if err := audioClient.Start(); err != nil {
		failInit(fmt.Errorf("không bắt đầu được thu âm: %w", err))
		return
	}
	defer audioClient.Stop()

	initSent = true
	initCh <- captureInitResult{sampleRate: sampleRate}

	// Gom gói ~50ms PCM s16le mono để phản hồi nhanh cho cả Soniox lẫn TinyASR (~20 khung/giây).
	chunkTargetBytes := (sampleRate / 20) * 2
	if chunkTargetBytes < 640 {
		chunkTargetBytes = 640
	}
	pending := make([]byte, 0, chunkTargetBytes*2)
	flushPending := func() {
		if len(pending) == 0 {
			return
		}
		chunk := make([]byte, len(pending))
		copy(chunk, pending)
		pending = pending[:0]
		onChunk(chunk)
	}

	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-c.stopCh:
			flushPending()
			return
		case <-ticker.C:
			var packetFrames uint32
			if err := captureClient.GetNextPacketSize(&packetFrames); err != nil {
				if onError != nil {
					onError(fmt.Errorf("thiết bị âm thanh bị ngắt: %w", err))
				}
				return
			}
			for packetFrames > 0 {
				var dataPtr *byte
				var frames uint32
				var flags uint32
				var devPos uint64
				var qpcPos uint64

				if err := captureClient.GetBuffer(&dataPtr, &frames, &flags, &devPos, &qpcPos); err != nil {
					if onError != nil {
						onError(fmt.Errorf("lỗi đọc dữ liệu âm thanh: %w", err))
					}
					return
				}

				if frames > 0 {
					if flags&wca.AUDCLNT_BUFFERFLAGS_SILENT != 0 {
						// Loopback im lặng khi không có tiếng phát -> bỏ qua, Soniox tự giữ kết nối bằng keepalive.
						if source == sourceMic {
							pending = append(pending, make([]byte, int(frames)*2)...)
						}
					} else if dataPtr != nil {
						raw := unsafe.Slice(dataPtr, int(frames)*blockAlign)
						pcm := convertToMonoPCM16(raw, int(frames), channels, bitsPerSample, isFloat)
						pending = append(pending, pcm...)
					}
					for len(pending) >= chunkTargetBytes {
						chunk := make([]byte, chunkTargetBytes)
						copy(chunk, pending[:chunkTargetBytes])
						pending = append(pending[:0], pending[chunkTargetBytes:]...)
						onChunk(chunk)
					}
				}

				_ = captureClient.ReleaseBuffer(frames)

				if err := captureClient.GetNextPacketSize(&packetFrames); err != nil {
					if onError != nil {
						onError(fmt.Errorf("thiết bị âm thanh bị ngắt: %w", err))
					}
					return
				}
			}
		}
	}
}
