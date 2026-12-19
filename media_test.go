package main

import (
	"encoding/binary"
	"testing"
	"time"
)

func makePacket(id []byte, n uint32) []byte {
	b := make([]byte, 24, 984)
	copy(b, "LMC2")
	binary.BigEndian.PutUint32(b[4:], n)
	binary.BigEndian.PutUint32(b[8:], n*480)
	copy(b[12:], id)
	binary.BigEndian.PutUint16(b[20:], 480)
	pcm := make([]byte, 960)
	for i := 0; i < len(pcm); i += 2 {
		binary.LittleEndian.PutUint16(pcm[i:], uint16(n+1000))
	}
	return append(b, pcm...)
}

func TestMediaReorderAndLoss(t *testing.T) {
	id := []byte("test-id2")
	a := NewAudioBuffer(48000)
	m := newMedia(a, "balanced", id)
	now := time.Now()
	send := func(n uint32) {
		t.Helper()
		if !m.receive(makePacket(id, n), now) {
			t.Fatalf("丢弃了 %d", n)
		}
		m.drain(now)
	}
	send(0)
	send(2)
	if m.receive(makePacket(id, 2), now) {
		t.Fatal("接受重复包")
	}
	send(1)
	if a.Stats().BufferedMs != 30 || a.ring[480] != 1001 || a.ring[960] != 1002 {
		t.Fatal("重排错误")
	}
	send(4)
	now = now.Add(16 * time.Millisecond)
	m.drain(now)
	if m.pending() || m.lost != 1 || a.Stats().BufferedMs != 50 || a.ring[3*480+300] != 668 {
		t.Fatal("丢包补偿错误")
	}
	if m.receive(makePacket(id, 3), now) || m.late != 2 {
		t.Fatal("接受迟到包")
	}
	send(20000)
	if m.lost != 19996 || a.Stats().BufferedMs != 60 {
		t.Fatal("断流恢复错误")
	}
	a.ReadPCM(make([]byte, 9600))
	send(20001)
	if m.target != 60 {
		t.Fatal("欠载后未提高目标水位")
	}
	now = now.Add(31 * time.Second)
	send(20002)
	if m.target != 50 {
		t.Fatal("未降低目标水位")
	}
}

func TestRejectInvalidMedia(t *testing.T) {
	id := []byte("test-id2")
	m := newMedia(NewAudioBuffer(48000), "low", id)
	for _, i := range []int{0, 4, 8, 12, 20, 22} {
		b := makePacket(id, 0)
		b[i] ^= 1
		if m.receive(b, time.Now()) {
			t.Fatalf("接受错误包头：%d", i)
		}
	}
	if m.receive(makePacket(id, 0)[:983], time.Now()) || m.receive(append(makePacket(id, 0), 0), time.Now()) || m.receive(nil, time.Now()) || m.received != 0 || m.pending() {
		t.Fatal("错误包影响水位")
	}
}
