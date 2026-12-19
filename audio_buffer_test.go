package main

import (
	"bytes"
	"encoding/binary"
	"math"
	"sync"
	"testing"
)

func makeSinePCM(sampleRate int, freqHz float64, numSamples int, amp float64) []byte {
	buf := make([]byte, numSamples*2)
	for i := 0; i < numSamples; i++ {
		v := amp * math.Sin(2*math.Pi*freqHz*float64(i)/float64(sampleRate))
		binary.LittleEndian.PutUint16(buf[i*2:i*2+2], uint16(clampInt16(v)))
	}
	return buf
}

func makeConstPCM(numSamples int, val int16) []byte {
	buf := make([]byte, numSamples*2)
	for i := 0; i < numSamples; i++ {
		binary.LittleEndian.PutUint16(buf[i*2:i*2+2], uint16(val))
	}
	return buf
}

func TestFadeAcrossURBs(t *testing.T) {
	ab := NewAudioBuffer(OutputSampleRate)
	const level = 19200
	const packet = OutputSampleRate / 1000
	ab.WritePCM(makeConstPCM(ab.targetSamples, level))
	out := make([]byte, packet*2)
	check := func(buf []byte, first, step int) {
		t.Helper()
		for i := 0; i < len(buf)/2; i++ {
			got := int(int16(binary.LittleEndian.Uint16(buf[2*i:])))
			if want := first + i*step; got != want {
				t.Fatalf("采样点 %d: 得到 %d，期望 %d", i, got, want)
			}
		}
	}
	const delta = level / FadeSamples
	for i := 0; i < FadeSamples; i += packet {
		ab.ReadPCM(out)
		check(out, (i+1)*delta, delta)
	}

	// 欠载发生在最后一个采样点，余下的淡出应延续到后续请求。
	last := make([]byte, 2*(ab.targetSamples-FadeSamples+1))
	if ab.ReadPCM(last) {
		t.Fatal("预期欠载")
	}
	check(last[len(last)-2:], level-delta, 0)
	for i := 1; i < FadeSamples; i += packet {
		buf := out[:2*min(packet, FadeSamples-i)]
		ab.ReadPCM(buf)
		check(buf, level-(i+1)*delta, -delta)
	}
	ab.ReadPCM(out)
	check(out, 0, 0)
}

func TestAudioBufferPrefillAndUnderrunSmoothFade(t *testing.T) {
	ab := NewAudioBuffer(48000)
	out := make([]byte, 960) // 10ms @ 48kHz

	// Below prefill threshold (60ms): should output silence and not play yet.
	ab.WritePCM(makeConstPCM(480*3, 12000)) // 30ms
	if ab.ReadPCM(out) {
		t.Fatal("expected not playing before prefill threshold")
	}

	// Cross prefill threshold (add 40ms -> total 70ms).
	ab.WritePCM(makeConstPCM(480*4, 12000))
	if !ab.ReadPCM(out) {
		t.Fatal("expected playing after prefill threshold")
	}

	// First frame should fade in smoothly from 0 -> 12000 (no huge jump on sample 0).
	first := int16(binary.LittleEndian.Uint16(out[0:2]))
	last := int16(binary.LittleEndian.Uint16(out[len(out)-2:]))
	if first > 500 || last < 11500 {
		t.Fatalf("expected smooth fade-in: first=%d last=%d", first, last)
	}

	// Drain until underrun occurs; verify no step discontinuity > 200 per sample during fade-out.
	prev := last
	underran := false
	for i := 0; i < 20; i++ {
		playing := ab.ReadPCM(out)
		for s := 0; s < len(out)/2; s++ {
			cur := int16(binary.LittleEndian.Uint16(out[s*2 : s*2+2]))
			diff := int(cur) - int(prev)
			if diff < 0 {
				diff = -diff
			}
			if diff > 250 {
				t.Fatalf("detected step click at iter=%d sample=%d: prev=%d cur=%d (diff=%d)", i, s, prev, cur, diff)
			}
			prev = cur
		}
		if !playing {
			underran = true
			break
		}
	}
	if !underran {
		t.Fatal("expected underrun after draining buffer")
	}
	if prev != 0 {
		t.Fatalf("expected output to settle smoothly at 0 after underrun fade-out, got %d", prev)
	}

	// After underrun, 10ms alone should NOT resume immediately (must re-buffer to prevent repeated stuttering).
	ab.WritePCM(makeConstPCM(480, 12000))
	if ab.ReadPCM(out) {
		t.Fatal("expected re-buffering after underrun instead of immediate resume")
	}
}

func TestAudioBufferSampleRateConversion44100To48000(t *testing.T) {
	ab := NewAudioBuffer(48000)
	ab.SetInputSampleRate(44100)

	// Feed 1 second of 440Hz sine wave at 44100Hz in 20ms chunks, consuming 10ms @ 48kHz.
	// Over 1 second with matching wall rate, there should be 0 underruns and 0 overflows after prefill.
	const chunkIn = 882  // 20ms @ 44100Hz
	const chunkOut = 480 // 10ms @ 48000Hz
	inPCM := makeSinePCM(44100, 440, 44100, 16000)
	out := make([]byte, chunkOut*2)

	// Prefill 80ms (4 chunks)
	for i := 0; i < 4; i++ {
		ab.WritePCM(inPCM[i*chunkIn*2 : (i+1)*chunkIn*2])
	}

	for i := 4; i < 50; i++ {
		ab.WritePCM(inPCM[i*chunkIn*2 : (i+1)*chunkIn*2])
		if !ab.ReadPCM(out) {
			t.Fatalf("unexpected underrun at step %d", i)
		}
		if !ab.ReadPCM(out) {
			t.Fatalf("unexpected underrun at step %d (2nd half)", i)
		}
	}

	st := ab.Stats()
	if st.Underruns != 0 || st.Overflows != 0 {
		t.Fatalf("expected 0 underruns and 0 overflows, got underruns=%d overflows=%d", st.Underruns, st.Overflows)
	}
	if st.BufferedMs < 40 || st.BufferedMs > 120 {
		t.Fatalf("expected stable buffer level near 80ms, got %.1fms", st.BufferedMs)
	}
}

func TestAudioBufferClockDriftCompensation(t *testing.T) {
	// Simulate sender 0.25% faster than nominal 48kHz (48120Hz) for 10 seconds -> +25ms drift.
	// Adaptive skew should hold buffer stably near target with zero overflows.
	ab := NewAudioBuffer(48000)
	out := make([]byte, 960) // 10ms

	// Prefill 80ms
	ab.WritePCM(makeSinePCM(48000, 440, 480*8, 10000))

	inChunk := makeSinePCM(48000, 440, 962, 10000) // ~20.04ms every 20ms (~+2083ppm)
	for i := 0; i < 500; i++ {
		ab.WritePCM(inChunk)
		ab.ReadPCM(out)
		ab.ReadPCM(out)
	}

	st := ab.Stats()
	if st.Overflows != 0 || st.Underruns != 0 {
		t.Fatalf("expected drift absorbed without overflow/underrun: over=%d under=%d buf=%.1fms", st.Overflows, st.Underruns, st.BufferedMs)
	}
	if st.BufferedMs > 140 || st.BufferedMs < 40 {
		t.Fatalf("expected buffer held near target, got %.1fms (skew=%dppm)", st.BufferedMs, st.SkewPPM)
	}
}

func TestAudioBufferConcurrentRace(t *testing.T) {
	ab := NewAudioBuffer(48000)
	in := makeSinePCM(48000, 1000, 960, 15000)
	var wg sync.WaitGroup

	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			ab.SetLatency(60+i%60, 50)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			ab.WritePCM(in)
		}
	}()
	go func() {
		defer wg.Done()
		out := make([]byte, 960)
		for i := 0; i < 2000; i++ {
			ab.ReadPCM(out)
			_ = ab.Stats()
		}
	}()
	wg.Wait()
}

func TestLatencyUpdateAndRateChange(t *testing.T) {
	ab := NewAudioBuffer(48000)
	ab.SetLatency(120, 100)
	ab.WritePCM(makeConstPCM(80*48, 12000))
	if ab.Stats().Playing {
		t.Fatal("ignored initial prefill")
	}
	ab.SetLatency(90, 70)
	if !ab.ReadPCM(make([]byte, 960)) {
		t.Fatal("lowering prefill did not start playback")
	}
	before := ab.Stats()
	ab.SetLatency(140, 110)
	if st := ab.Stats(); !st.Playing || st.BufferedMs != before.BufferedMs || st.TargetMs != 140 {
		t.Fatalf("disrupted playback: %+v", st)
	}
	ab.SetInputSampleRate(44100)
	if st := ab.Stats(); st.Playing || st.BufferedMs != 0 || st.TargetMs != 140 || ab.prefillSamples != 4851 || st.SkewPPM != 0 {
		t.Fatalf("wrong state after rate change: %+v", st)
	}
	out := make([]byte, FadeSamples*2)
	ab.ReadPCM(out)
	if first := binary.LittleEndian.Uint16(out); first < 11900 || binary.LittleEndian.Uint16(out[len(out)-2:]) != 0 {
		t.Fatal("rate change did not fade to silence")
	}
}

func TestEMAAndSlewScaleWithURBTime(t *testing.T) {
	for _, ms := range []int{1, 2, 5, 10, 20} {
		ab := NewAudioBuffer(48000)
		ab.WritePCM(makeConstPCM(80*48, 0))
		ab.WritePCM(makeConstPCM(30*48, 0))
		frame := make([]byte, ms*96)
		for elapsed := 0; elapsed < 100; elapsed += ms {
			ab.ReadPCM(frame)
			ab.WritePCM(frame)
		}
		if want := 110 - 30*math.Pow(0.97, 10); math.Abs(ab.emaFillMs-want) > 1e-8 {
			t.Fatalf("%d ms URB: EMA %f want %f", ms, ab.emaFillMs, want)
		}
		ab.SetLatency(180, 100)
		ab.ReadPCM(frame)
		if got := ab.Stats().SkewPPM; got != -10*ms {
			t.Fatalf("%d ms URB: rate step %d ppm", ms, got)
		}
	}
}

func TestSustainedBacklogRecovery(t *testing.T) {
	for _, ms := range []int{1, 10, 20} {
		ab := NewAudioBuffer(48000)
		ab.WritePCM(makeConstPCM(240*48, 12000))
		in, out := makeConstPCM(ms*48, -12000), make([]byte, ms*96)
		for elapsed := 0; elapsed < 200; elapsed += ms {
			if ab.Stats().BufferedMs < 230 {
				t.Fatal("trimmed a transient backlog")
			}
			if !ab.ReadPCM(out) {
				t.Fatal("unexpected underrun")
			}
			ab.WritePCM(in)
		}
		if st := ab.Stats(); st.BufferedMs < 85 || st.BufferedMs > 95 || st.Overflows != 0 {
			t.Fatalf("%d ms URB: backlog not recovered: %+v", ms, st)
		}
		if first := int16(binary.LittleEndian.Uint16(out)); first < 11800 {
			t.Fatalf("trim caused discontinuity: %d", first)
		}
	}
}

func TestOverflowKeepsNewestAudio(t *testing.T) {
	ab := NewAudioBuffer(48000)
	ab.SetLatency(60, 50)
	ab.WritePCM(append(makeConstPCM(ab.cap, 1000), makeConstPCM(80*48, -2000)...))
	if st := ab.Stats(); st.BufferedMs != 80 || st.Overflows != 1 {
		t.Fatalf("unexpected overflow state: %+v", st)
	}
	out := make([]byte, 960)
	ab.ReadPCM(out)
	if got := int16(binary.LittleEndian.Uint16(out[958:])); got != -2000 {
		t.Fatalf("kept stale sample: %d", got)
	}
}

func TestIdleStopsBufferingUntilNextRead(t *testing.T) {
	a := NewAudioBuffer(48000)
	a.SetLatency(40, 30)
	frame := makeConstPCM(480, 12000)
	a.WritePCM(makeConstPCM(4800, 12000))
	if !a.ReadPCM(frame) {
		t.Fatal("未开始播放")
	}
	a.Idle()
	for range 1000 {
		a.WritePCM(frame)
	}
	st := a.Stats()
	if !st.Idle || st.Playing || st.BufferedMs != 0 || st.SkewPPM != 0 || st.Overflows != 0 || st.Underruns != 0 || st.RxBytes != 1010*960 {
		t.Fatalf("空闲时状态异常 %+v", st)
	}
	silence := make([]byte, len(frame))
	for range 3 {
		if a.ReadPCM(frame) || !bytes.Equal(frame, silence) {
			t.Fatal("重新取音时输出了旧音频")
		}
		a.WritePCM(makeConstPCM(480, -10000))
	}
	if !a.ReadPCM(frame) || int16(binary.LittleEndian.Uint16(frame[500:])) != -10000 {
		t.Fatal("未按原预填充水位恢复新音频")
	}
	if st := a.Stats(); st.Idle || !st.Playing || st.TargetMs != 40 || st.Underruns != 0 {
		t.Fatalf("恢复后状态异常 %+v", st)
	}
}
