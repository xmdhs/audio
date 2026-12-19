package main

import (
	"encoding/binary"
	"math"
	"sync"
)

const (
	OutputSampleRate = 48000 // Virtual USB microphone fixed sample rate (48kHz, 16-bit mono)
	TargetLatencyMs  = 80    // Target buffer fill level (ms)
	PrefillLatencyMs = 60    // Minimum fill before starting / recovering from underrun (ms)
	MaxBufferMs      = 300   // Maximum ring buffer capacity (ms)
	FadeDurationMs   = 4     // Smooth fade-out / crossfade duration (ms)
	FadeSamples      = OutputSampleRate * FadeDurationMs / 1000

	skewDeadbandMs  = 8.0 // Deadband around target latency with 0 pitch/rate adjustment
	skewGainPerMs   = 0.00012
	skewSlewPerMs   = 0.00001 // Limit rate changes to 100 ppm per 10 ms of output
	backlogMarginMs = 40
	backlogHoldMs   = 200
	maxSkewRatio    = 0.005 // Max ±0.5% adaptive resampling for clock drift compensation
)

// BufferStats contains a point-in-time snapshot of AudioBuffer telemetry.
type BufferStats struct {
	BufferedMs      float64
	TargetMs        float64
	InputSampleRate int
	SkewPPM         int
	RxBytes         uint64
	TxBytes         uint64
	Underruns       uint64
	Overflows       uint64
	Playing         bool
	Idle            bool
}

// AudioBuffer is a thread-safe sample-level adaptive jitter buffer with:
//   - Sample-rate conversion (client actual sampleRate -> 48kHz)
//   - Adaptive micro-resampling to absorb clock drift without dropping/duplicating frames
//   - Smooth fade-out on underrun and crossfade on recovery/trim to prevent pops/clicks
//   - Automatic re-buffering after underrun to avoid prolonged stuttering
type AudioBuffer struct {
	mu sync.Mutex

	inputRate int
	ring      []int16
	head      int
	tail      int
	count     int
	cap       int

	targetMs, prefillMs int
	backlogSamples      int // consecutive output samples above the high water mark
	targetSamples       int
	prefillSamples      int

	fracPos       float64
	emaFillMs     float64
	lastSkew      float64
	playing       bool
	idle          bool
	fadeRemaining int
	fadeStart     int16
	lastOutput    int16

	rxBytes   uint64
	txBytes   uint64
	underruns uint64
	overflows uint64
}

// NewAudioBuffer creates an adaptive jitter buffer configured for the given initial input sample rate.
func NewAudioBuffer(inputSampleRate int) *AudioBuffer {
	if inputSampleRate < 8000 || inputSampleRate > 192000 {
		inputSampleRate = OutputSampleRate
	}
	ab := &AudioBuffer{targetMs: TargetLatencyMs, prefillMs: PrefillLatencyMs}
	ab.resetLocked(inputSampleRate)
	return ab
}

func (ab *AudioBuffer) resetLocked(inputSampleRate int) {
	ab.inputRate = inputSampleRate
	ab.cap = inputSampleRate * MaxBufferMs / 1000
	if ab.cap < 1024 {
		ab.cap = 1024
	}
	ab.updateThresholdsLocked()
	ab.ring = make([]int16, ab.cap)
	ab.clearPlaybackLocked()
}

func (ab *AudioBuffer) clearPlaybackLocked() {
	ab.backlogSamples = 0
	ab.head = 0
	ab.tail = 0
	ab.count = 0
	ab.fracPos = 0
	ab.emaFillMs = float64(ab.targetMs)
	ab.lastSkew = 0
	ab.playing = false
	ab.startFadeLocked()
}

// SetLatency updates the fill target without interrupting playback. Prefill
// applies only to startup and recovery, and cannot exceed the target.
func (ab *AudioBuffer) SetLatency(targetMs, prefillMs int) {
	ab.mu.Lock()
	defer ab.mu.Unlock()
	ab.targetMs = min(MaxBufferMs, max(1, targetMs))
	ab.prefillMs = min(ab.targetMs, max(1, prefillMs))
	ab.updateThresholdsLocked()
	ab.maybeStartLocked()
}

func (ab *AudioBuffer) updateThresholdsLocked() {
	ab.targetSamples = ab.inputRate * ab.targetMs / 1000
	ab.prefillSamples = ab.inputRate * ab.prefillMs / 1000
}

func (ab *AudioBuffer) maybeStartLocked() {
	if !ab.playing && ab.count >= ab.prefillSamples {
		ab.playing = true
		ab.startFadeLocked()
		ab.emaFillMs = float64(ab.count) * 1000 / float64(ab.inputRate)
	}
}

// Keep the newest audio plus a small allowance for packetized writes.
func (ab *AudioBuffer) trimLocked(keep int) {
	ab.count = min(ab.count, keep)
	ab.head = (ab.tail + ab.cap - ab.count) % ab.cap
	ab.fracPos = 0
	ab.backlogSamples = 0
	ab.emaFillMs = float64(ab.count) * 1000 / float64(ab.inputRate)
	ab.startFadeLocked()
}

// SetInputSampleRate updates the client's actual capture sample rate.
// Resets buffered samples if the rate changed.
func (ab *AudioBuffer) SetInputSampleRate(sampleRate int) {
	if sampleRate < 8000 || sampleRate > 192000 {
		return
	}
	ab.mu.Lock()
	defer ab.mu.Unlock()

	if ab.inputRate == sampleRate {
		return
	}
	ab.resetLocked(sampleRate)
}

// Idle 表示 Windows 暂时不再请求音频。保留采样率、水位配置和累计统计，
// 但不保留暂停前的声音。下一次驱动读取自动退出空闲并等待新音频预填充。
func (ab *AudioBuffer) Idle() {
	ab.mu.Lock()
	defer ab.mu.Unlock()
	if ab.idle {
		return
	}
	ab.idle = true
	ab.lastOutput = 0
	ab.clearPlaybackLocked()
}

// UDP 重排队列在空闲期间直接丢包，仍需计入输入速率。
func (ab *AudioBuffer) countDiscardedPCM(n int) {
	ab.mu.Lock()
	ab.rxBytes += uint64(n)
	ab.mu.Unlock()
}

// WritePCM appends little-endian 16-bit mono PCM samples into the ring buffer.
func (ab *AudioBuffer) WritePCM(pcm []byte) {
	numSamples := len(pcm) / 2
	if numSamples == 0 {
		return
	}

	ab.mu.Lock()
	defer ab.mu.Unlock()

	ab.rxBytes += uint64(numSamples * 2)
	if ab.idle {
		return
	}

	// Writes can wrap over old samples; restore head and count after the copy.
	overflow := ab.count+numSamples > ab.cap || numSamples == ab.cap
	keep := min(ab.cap, ab.targetSamples+ab.inputRate*20/1000)
	if overflow && numSamples > keep {
		pcm = pcm[(numSamples-keep)*2:]
		numSamples = keep
	}

	for i := 0; i < numSamples; i++ {
		ab.ring[ab.tail] = int16(binary.LittleEndian.Uint16(pcm[i*2 : i*2+2]))
		ab.tail++
		if ab.tail == ab.cap {
			ab.tail = 0
		}
	}
	ab.count += numSamples

	if overflow {
		ab.trimLocked(keep)
		ab.overflows++
	}
	ab.maybeStartLocked()
}

// ReadPCM fills dst with 48kHz 16-bit little-endian mono PCM audio.
// It always writes a complete click-free frame into dst (never returns internal buffer references).
// Returns true if audio was actively playing, false if outputting silence/buffering.
func (ab *AudioBuffer) ReadPCM(dst []byte) bool {
	outSamples := len(dst) / 2
	if outSamples == 0 {
		return false
	}

	ab.mu.Lock()
	defer ab.mu.Unlock()

	ab.idle = false
	ab.txBytes += uint64(outSamples * 2)

	// Not prefilled yet: ramp any residual DC/lastOutput smoothly down to 0, then output silence.
	if !ab.playing {
		ab.writeFadeToSilence(dst, 0, outSamples)
		return false
	}

	// Update smoothed buffer fill level (ms) and compute gentle adaptive clock-drift skew.
	curMs := float64(ab.count) * 1000.0 / float64(ab.inputRate)
	// A short burst may be followed by several back-to-back URBs. Only
	// shed stale audio if the excess persists across 200 ms of playback.
	if curMs > float64(ab.targetMs+backlogMarginMs) {
		ab.backlogSamples += outSamples
		if ab.backlogSamples >= OutputSampleRate*backlogHoldMs/1000 {
			keep := ab.targetSamples + ab.inputRate*10/1000
			need := int(math.Ceil(float64(outSamples) * float64(ab.inputRate) / OutputSampleRate * (1 + maxSkewRatio)))
			if keep >= need {
				ab.trimLocked(keep)
				curMs = ab.emaFillMs
			}
		}
	} else {
		ab.backlogSamples = 0
	}
	// Preserve the original 3% smoothing per 10 ms, independent of URB size.
	durationMs := float64(outSamples) * 1000 / OutputSampleRate
	alpha := 1 - math.Pow(0.97, durationMs/10)
	ab.emaFillMs += alpha * (curMs - ab.emaFillMs)

	errMs := ab.emaFillMs - float64(ab.targetMs)
	skew := 0.0
	if errMs > skewDeadbandMs {
		skew = (errMs - skewDeadbandMs) * skewGainPerMs
	} else if errMs < -skewDeadbandMs {
		skew = (errMs + skewDeadbandMs) * skewGainPerMs
	}
	if skew > maxSkewRatio {
		skew = maxSkewRatio
	} else if skew < -maxSkewRatio {
		skew = -maxSkewRatio
	}
	limit := skewSlewPerMs * durationMs
	skew = min(ab.lastSkew+limit, max(ab.lastSkew-limit, skew))
	ab.lastSkew = skew

	baseRatio := float64(ab.inputRate) / float64(OutputSampleRate)
	step := baseRatio * (1.0 + skew)

	for i := 0; i < outSamples; i++ {
		if ab.count == 0 {
			// Underrun: smoothly fade from lastOutput to 0 and re-enter prefill state
			// so we rebuild a jitter cushion instead of stuttering repeatedly.
			ab.underruns++
			ab.lastSkew = 0
			ab.backlogSamples = 0
			ab.playing = false
			ab.startFadeLocked()
			ab.fracPos = 0
			ab.writeFadeToSilence(dst, i, outSamples)
			return false
		}

		s0 := float64(ab.ring[ab.head])
		var sample float64
		if ab.fracPos == 0 || ab.count == 1 {
			sample = s0
		} else {
			nextIdx := ab.head + 1
			if nextIdx == ab.cap {
				nextIdx = 0
			}
			s1 := float64(ab.ring[nextIdx])
			sample = s0 + (s1-s0)*ab.fracPos
		}

		v := ab.fadeSampleLocked(sample)
		binary.LittleEndian.PutUint16(dst[i*2:i*2+2], uint16(v))

		ab.fracPos += step
		adv := int(ab.fracPos)
		if adv > 0 {
			if adv >= ab.count {
				ab.head = ab.tail
				ab.count = 0
				ab.fracPos = 0
			} else {
				ab.head += adv
				if ab.head >= ab.cap {
					ab.head -= ab.cap
				}
				ab.count -= adv
				ab.fracPos -= float64(adv)
			}
		}
	}

	return true
}

// 淡入和淡出共用采样计数，不因 URB 边界缩短；中途切换从实际输出值重新开始。
func (ab *AudioBuffer) startFadeLocked() {
	ab.fadeStart = ab.lastOutput
	ab.fadeRemaining = FadeSamples
}

func (ab *AudioBuffer) fadeSampleLocked(sample float64) int16 {
	if ab.fadeRemaining > 0 {
		ab.fadeRemaining--
		weight := float64(ab.fadeRemaining) / float64(FadeSamples)
		sample += (float64(ab.fadeStart) - sample) * weight
	}
	ab.lastOutput = clampInt16(sample)
	return ab.lastOutput
}

func (ab *AudioBuffer) writeFadeToSilence(dst []byte, startIdx, totalSamples int) {
	for startIdx < totalSamples && ab.fadeRemaining > 0 {
		binary.LittleEndian.PutUint16(dst[startIdx*2:], uint16(ab.fadeSampleLocked(0)))
		startIdx++
	}
	clear(dst[startIdx*2 : totalSamples*2])
}

// Stats returns a thread-safe snapshot of current buffer state and counters.
func (ab *AudioBuffer) Stats() BufferStats {
	ab.mu.Lock()
	defer ab.mu.Unlock()

	return BufferStats{
		BufferedMs:      float64(ab.count) * 1000.0 / float64(ab.inputRate),
		TargetMs:        float64(ab.targetMs),
		InputSampleRate: ab.inputRate,
		SkewPPM:         int(math.Round(ab.lastSkew * 1_000_000)),
		RxBytes:         ab.rxBytes,
		TxBytes:         ab.txBytes,
		Underruns:       ab.underruns,
		Overflows:       ab.overflows,
		Playing:         ab.playing,
		Idle:            ab.idle,
	}
}

func clampInt16(v float64) int16 {
	r := math.Round(v)
	if r > 32767 {
		return 32767
	}
	if r < -32768 {
		return -32768
	}
	return int16(r)
}
