package main

import (
	"context"
	"encoding/hex"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestAndroidSession(t *testing.T) {
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	started := make(chan *AudioBuffer, 1)
	stopped := make(chan struct{}, 1)
	s := &receiver{ctx: context.Background(), udp: udp, open: func(a *AudioBuffer) (func(), error) { started <- a; return func() { stopped <- struct{}{} }, nil }}
	server := httptest.NewServer(s.routes(true))
	defer server.Close()
	connect := func() *websocket.Conn {
		t.Helper()
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/control", nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		if err = c.WriteJSON(map[string]string{"type": "start", "mode": "low"}); err != nil {
			t.Fatal(err)
		}
		return c
	}
	var failure struct{ Type string }
	c := connect()
	var ready struct {
		Type, Session string
		Port          int
	}
	if err = c.ReadJSON(&ready); err != nil || ready.Type != "ready" {
		t.Fatal("握手失败", err)
	}
	if err := connect().ReadJSON(&failure); err != nil || failure.Type != "error" {
		t.Fatal("设备未独占", err)
	}
	a := <-started
	id, err := hex.DecodeString(ready.Session)
	if err != nil {
		t.Fatal(err)
	}
	out, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: ready.Port})
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	for n := range uint32(3) {
		if _, err = out.Write(makePacket(id, n)); err != nil {
			t.Fatal(err)
		}
	}
	var stats struct {
		Type     string
		Received int
	}
	if err = c.ReadJSON(&stats); err != nil || stats.Type != "stats" || stats.Received != 3 || a.Stats().BufferedMs != 30 {
		t.Fatalf("媒体统计不匹配 %+v %v", stats, err)
	}
	c.Close()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("未释放设备")
	}
}

func TestLocalRoutes(t *testing.T) {
	s := &receiver{}
	local := s.routes(false)
	for path, status := range map[string]int{"/": 200, "/control": 404, "/main.go": 404, "/.git/config": 404, "/android/signing/shared.p12": 404} {
		rr := httptest.NewRecorder()
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Origin", "https://other.invalid")
		r.Header.Set("Connection", "Upgrade")
		r.Header.Set("Upgrade", "websocket")
		r.Header.Set("Sec-WebSocket-Version", "13")
		local.ServeHTTP(rr, r)
		if rr.Code != status {
			t.Errorf("%s: %d", path, rr.Code)
		}
	}
}

func TestCrossOriginBrowserAudio(t *testing.T) {
	end := make(chan BufferStats, 1)
	s := &receiver{ctx: context.Background(), open: func(a *AudioBuffer) (func(), error) { return func() { end <- a.Stats() }, nil }}
	srv := httptest.NewServer(s.routes(false))
	defer srv.Close()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/ws", http.Header{"Origin": []string{"https://other.invalid"}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err = c.WriteMessage(websocket.TextMessage, []byte(`{"type":"config","sampleRate":44100}`)); err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{501, 381} {
		if err = c.WriteMessage(websocket.BinaryMessage, make([]byte, size)); err != nil {
			t.Fatal(err)
		}
	}
	c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(1000, ""), time.Now().Add(time.Second))
	select {
	case st := <-end:
		if st.InputSampleRate != 44100 || st.BufferedMs != 10 {
			t.Fatalf("浏览器接收不匹配 %+v", st)
		}
	case <-time.After(time.Second):
		t.Fatal("未释放浏览器会话")
	}
}
