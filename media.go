package main

import (
	"bytes"
	"encoding/binary"
	"time"
)

const (
	headerSize   = 24
	samples      = 480
	payloadSize  = samples * 2
	reorderSlots = 8
)

type packet struct {
	seq   uint32
	valid bool
	pcm   [payloadSize]byte
}

// 每个会话仅由 UDP 接收协程操作。排序等待消耗已有水位，不额外建立固定延迟队列。
type media struct {
	audio                             *AudioBuffer
	session                           [8]byte
	slots                             [reorderSlots]packet
	next, highest                     uint64
	previous                          [payloadSize]byte
	missing                           int
	gapSince, lastArrival, lastChange time.Time
	received, lost, late, underruns   uint64
	maxGap                            time.Duration
	minFill, maxFill                  float64
	base, target                      int
}

func newMedia(audio *AudioBuffer, mode string, id []byte) *media {
	m := &media{audio: audio, base: 40}
	copy(m.session[:], id)
	switch mode {
	case "low":
		m.base = 20
	case "stable":
		m.base = 80
	}
	m.setTarget(m.base)
	return m
}

func (m *media) setTarget(ms int) {
	m.target = ms
	m.audio.SetLatency(ms, max(20, ms-10))
}

func (m *media) receive(b []byte, now time.Time) bool {
	if len(b) != headerSize+payloadSize || string(b[:4]) != "LMC2" || !bytes.Equal(b[12:20], m.session[:]) || binary.BigEndian.Uint16(b[20:22]) != samples || binary.BigEndian.Uint16(b[22:]) != 0 {
		return false
	}
	seq := binary.BigEndian.Uint32(b[4:8])
	if binary.BigEndian.Uint32(b[8:12]) != seq*samples {
		return false
	}
	pos := uint64(seq)
	slot := &m.slots[seq%reorderSlots]
	if pos < m.next || (slot.valid && slot.seq == seq) {
		m.late++
		return false
	}
	if pos >= m.next+reorderSlots {
		// 长时间断流直接跳过过期数据，不把整段静音补写进环形缓冲。
		m.lost += pos - m.next
		for i := range m.slots {
			if m.slots[i].valid {
				m.lost--
			}
			m.slots[i].valid = false
		}
		m.next = pos
		m.missing = 3
		m.gapSince = time.Time{}
	}
	slot.seq = seq
	slot.valid = true
	copy(slot.pcm[:], b[headerSize:])
	m.highest = max(m.highest, pos+1)
	m.received++
	if !m.lastArrival.IsZero() {
		m.maxGap = max(m.maxGap, now.Sub(m.lastArrival))
	}
	m.lastArrival = now
	return true
}

func (m *media) pending() bool { return m.next < m.highest }

func (m *media) drain(now time.Time) {
	if !m.pending() {
		return
	}
	st := m.audio.Stats()
	// 空闲时不滞留乱序包，也不使用暂停期间的声音补偿恢复后的首个丢包。
	if st.Idle {
		m.gapSince = time.Time{}
		m.missing = 0
		clear(m.previous[:])
		for m.pending() {
			slot := &m.slots[m.next%reorderSlots]
			if slot.valid {
				m.audio.countDiscardedPCM(payloadSize)
				slot.valid = false
			}
			m.next++
		}
		return
	}
	if m.lastChange.IsZero() {
		m.lastChange = now
	}
	if st.Underruns > m.underruns {
		m.setTarget(min(120, m.target+20))
		m.lastChange = now
		m.underruns = st.Underruns
	} else if now.Sub(m.lastChange) >= 30*time.Second && m.target > m.base {
		m.setTarget(m.target - 10)
		m.lastChange = now
	}
	if m.received == 1 {
		m.minFill = st.BufferedMs
	}
	m.minFill = min(m.minFill, st.BufferedMs)
	m.maxFill = max(m.maxFill, st.BufferedMs)
	for m.pending() {
		slot := &m.slots[m.next%reorderSlots]
		if slot.valid {
			if m.missing > 0 {
				blend(slot.pcm[:], int16(binary.LittleEndian.Uint16(m.previous[payloadSize-2:])))
			}
			m.audio.WritePCM(slot.pcm[:])
			m.previous = slot.pcm
			slot.valid = false
			m.missing = 0
		} else {
			if m.gapSince.IsZero() {
				m.gapSince = now
			}
			if m.highest-m.next <= 3 && now.Sub(m.gapSince) < 15*time.Millisecond && (!st.Playing || st.BufferedMs > 12) {
				return
			}
			m.lost++
			m.missing++
			if m.missing <= 3 {
				last := int16(binary.LittleEndian.Uint16(m.previous[payloadSize-2:]))
				for i := 0; i < payloadSize; i += 2 {
					v := int16(binary.LittleEndian.Uint16(m.previous[i:]))
					binary.LittleEndian.PutUint16(m.previous[i:], uint16(int(v)*(3-m.missing)/(4-m.missing)))
				}
				blend(m.previous[:], last)
				m.audio.WritePCM(m.previous[:])
			}
		}
		m.next++
		m.gapSince = time.Time{}
	}
}

// 对补偿帧和恢复帧的前 2ms 做平滑，避免边界跳变。
func blend(b []byte, from int16) {
	const n = 96
	for i := 0; i < n; i++ {
		v := int16(binary.LittleEndian.Uint16(b[i*2:]))
		binary.LittleEndian.PutUint16(b[i*2:], uint16((int(from)*(n-i-1)+int(v)*(i+1))/n))
	}
}
