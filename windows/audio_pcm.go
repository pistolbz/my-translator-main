package main

import (
	"encoding/binary"
	"math"
)

const (
	waveFormatPCM        = 1
	waveFormatIEEEFloat  = 3
	waveFormatExtensible = 0xFFFE
)

// KSDATAFORMAT_SUBTYPE_IEEE_FLOAT phần đuôi 12 byte: {xxxxxxxx-0000-0010-8000-00AA00389B71}
var ksDataFormatSuffix = [12]byte{
	0x00, 0x00, 0x10, 0x00,
	0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71,
}

func isFloatFormat(formatTag uint16, bitsPerSample uint16, extBytes []byte) bool {
	if formatTag == waveFormatIEEEFloat {
		return bitsPerSample == 32
	}
	if formatTag == waveFormatExtensible && len(extBytes) >= 40 {
		subData1 := binary.LittleEndian.Uint32(extBytes[24:28])
		if subData1 == waveFormatIEEEFloat && [12]byte(extBytes[28:40]) == ksDataFormatSuffix {
			return bitsPerSample == 32
		}
	}
	return false
}

// convertToMonoPCM16 chuyển buffer WASAPI gốc (float32 hoặc PCM 16/24/32, mọi số kênh) về PCM s16le mono.
func convertToMonoPCM16(raw []byte, frames, channels, bitsPerSample int, isFloat bool) []byte {
	if frames <= 0 || channels <= 0 {
		return nil
	}
	bytesPerSample := bitsPerSample / 8
	frameStride := channels * bytesPerSample
	if bytesPerSample <= 0 || len(raw) < frames*frameStride {
		return nil
	}

	out := make([]byte, frames*2)
	invChannels := 1.0 / float64(channels)

	for f := 0; f < frames; f++ {
		frameOff := f * frameStride
		var sum float64
		for ch := 0; ch < channels; ch++ {
			off := frameOff + ch*bytesPerSample
			switch {
			case isFloat && bitsPerSample == 32:
				v := float64(math.Float32frombits(binary.LittleEndian.Uint32(raw[off : off+4])))
				sum += v
			case !isFloat && bitsPerSample == 16:
				v := int16(binary.LittleEndian.Uint16(raw[off : off+2]))
				sum += float64(v) / 32768.0
			case !isFloat && bitsPerSample == 24:
				// Đọc số nguyên có dấu 24-bit little-endian
				u := int32(raw[off]) | int32(raw[off+1])<<8 | int32(int8(raw[off+2]))<<16
				sum += float64(u) / 8388608.0
			case !isFloat && bitsPerSample == 32:
				v := int32(binary.LittleEndian.Uint32(raw[off : off+4]))
				sum += float64(v) / 2147483648.0
			}
		}
		sample := sum * invChannels
		if sample > 1.0 {
			sample = 1.0
		} else if sample < -1.0 {
			sample = -1.0
		}
		s16 := int16(math.Round(sample * 32767.0))
		binary.LittleEndian.PutUint16(out[f*2:f*2+2], uint16(s16))
	}
	return out
}

// PCM16Resampler chuyển luồng PCM s16le mono từ tần số thiết bị (vd 48000/44100 Hz) sang dstRate (vd 16000 Hz)
// giữ liên tục pha giữa các chunk để không bị tiếng lách tách.
type PCM16Resampler struct {
	ratio float64
	pos   float64
	prev  float64
	last  float64
	has   bool
}

func NewPCM16Resampler(srcRate, dstRate int) *PCM16Resampler {
	if srcRate <= 0 || dstRate <= 0 || srcRate == dstRate {
		return &PCM16Resampler{ratio: 1}
	}
	return &PCM16Resampler{ratio: float64(srcRate) / float64(dstRate)}
}

func (r *PCM16Resampler) Process(pcm []byte) []byte {
	n := len(pcm) / 2
	if n == 0 {
		return nil
	}
	if r.ratio == 1 {
		cp := make([]byte, n*2)
		copy(cp, pcm[:n*2])
		return cp
	}

	raw := make([]float64, n)
	for i := 0; i < n; i++ {
		raw[i] = float64(int16(binary.LittleEndian.Uint16(pcm[i*2 : i*2+2])))
	}

	// Lọc thông thấp 3 điểm đơn giản khi hạ tần số >= 2x để giảm răng cưa (aliasing).
	filtered := raw
	if r.ratio >= 2.0 {
		filtered = make([]float64, n)
		prevIn := raw[0]
		if r.has {
			prevIn = r.prev
		}
		for i := 0; i < n; i++ {
			a := prevIn
			if i > 0 {
				a = raw[i-1]
			}
			b := raw[i]
			c := raw[i]
			if i+1 < n {
				c = raw[i+1]
			}
			filtered[i] = (a + b + c) / 3.0
		}
	}

	est := int(float64(n)/r.ratio) + 2
	out := make([]byte, 0, est*2)
	pos := r.pos
	lastFiltered := filtered[0]
	if r.has {
		lastFiltered = r.last
	}

	for pos < float64(n-1) {
		k := int(math.Floor(pos))
		frac := pos - float64(k)
		var a, b float64
		if k < 0 {
			a = lastFiltered
			b = filtered[0]
		} else {
			a = filtered[k]
			b = filtered[k+1]
		}
		val := a + (b-a)*frac
		if val > 32767 {
			val = 32767
		} else if val < -32768 {
			val = -32768
		}
		s16 := int16(math.Round(val))
		var pair [2]byte
		binary.LittleEndian.PutUint16(pair[:], uint16(s16))
		out = append(out, pair[:]...)
		pos += r.ratio
	}

	r.pos = pos - float64(n)
	r.prev = raw[n-1]
	r.last = filtered[n-1]
	r.has = true
	return out
}

