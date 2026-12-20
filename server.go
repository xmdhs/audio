package main

import (
	"context"
	"encoding/binary"

	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/grandcat/zeroconf"
)

//go:embed index.html
var page []byte

type serverHooks struct {
	OnReady  func(lanAddrs []string, browserURL string)
	OnClient func(client string)
	OnLog    func(line string)
}

type openSink func(*AudioBuffer) (func(), error)
type receiver struct {
	session sync.Mutex
	ctx     context.Context
	udp     *net.UDPConn
	open    openSink
	hooks   *serverHooks
}

func (s *receiver) logf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	log.Print(msg)
	if s.hooks != nil && s.hooks.OnLog != nil {
		s.hooks.OnLog(msg)
	}
}

func (s *receiver) setClient(client string) {
	if s.hooks != nil && s.hooks.OnClient != nil {
		s.hooks.OnClient(client)
	}
}

func serve(ctx context.Context, cfg serverConfig, open openSink, hooks *serverHooks) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{Port: cfg.Port})
	if err != nil {
		return fmt.Errorf("监听 UDP :%d 失败: %w", cfg.Port, err)
	}
	defer udp.Close()
	tcp, err := net.Listen("tcp4", fmt.Sprintf(":%d", cfg.Port))
	if err != nil {
		return fmt.Errorf("监听 TCP :%d 失败: %w", cfg.Port, err)
	}
	defer tcp.Close()
	browserAddr := fmt.Sprintf("127.0.0.1:%d", cfg.BrowserPort)
	localLn, err := net.Listen("tcp4", browserAddr)
	if err != nil {
		return fmt.Errorf("监听本地浏览器 %s 失败: %w", browserAddr, err)
	}
	defer localLn.Close()

	s := &receiver{ctx: ctx, udp: udp, open: open, hooks: hooks}
	browserURL := fmt.Sprintf("http://%s/", browserAddr)
	s.logf("本机 %s  明文直连，仅限可信局域网", browserURL)
	var lanAddrs []string
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if ip, ok := a.(*net.IPNet); ok && ip.IP.To4() != nil && !ip.IP.IsLoopback() {
				addr := fmt.Sprintf("%s:%d", ip.IP, cfg.Port)
				lanAddrs = append(lanAddrs, addr)
				s.logf("局域网地址 %s（TCP + UDP）", addr)
			}
		}
	}
	mdns, err := zeroconf.Register(cfg.DeviceName, "_lanmic._tcp", "local.", cfg.Port, []string{"version=2", "codec=pcm16", "rate=48000"}, nil)
	if err != nil {
		s.logf("局域网发现不可用，请手动输入地址：%v", err)
	} else {
		defer mdns.Shutdown()
	}
	if hooks != nil && hooks.OnReady != nil {
		hooks.OnReady(lanAddrs, browserURL)
	}

	local := &http.Server{Handler: s.routes(false), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
	defer local.Close()
	go func() {
		if err := local.Serve(localLn); err != nil && err != http.ErrServerClosed {
			s.logf("本地浏览器入口不可用: %v", err)
		}
	}()
	lan := &http.Server{Handler: s.routes(true), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
	defer lan.Close()
	result := make(chan error, 1)
	go func() { result <- lan.Serve(tcp) }()
	select {
	case <-ctx.Done():
		local.Close()
		lan.Close()
		udp.Close()
		// HTTP Server.Close 不关闭已升级的连接，等活动会话完成拔出。
		s.session.Lock()
		s.session.Unlock()
		return nil
	case err := <-result:
		return err
	}
}

func (s *receiver) routes(lan bool) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		w.Write(page)
	})
	mux.HandleFunc("GET /ws", s.connect)
	if lan {
		mux.HandleFunc("GET /control", s.connect)
	}
	return mux
}

func (s *receiver) connect(w http.ResponseWriter, r *http.Request) {
	app := r.URL.Path == "/control"
	up := websocket.Upgrader{HandshakeTimeout: 5 * time.Second}
	if !app {
		// 沿用浏览器 /ws 原有的跨域连接行为。
		up.CheckOrigin = func(*http.Request) bool { return true }
	}
	c, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer c.Close()
	fail := func(message string) {
		c.SetWriteDeadline(time.Now().Add(time.Second))
		c.WriteJSON(map[string]string{"type": "error", "message": message})
		c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, message), time.Now().Add(time.Second))
	}
	c.SetReadLimit(1024)
	c.SetReadDeadline(time.Now().Add(8 * time.Second))
	var hello struct {
		Type, Mode string
		SampleRate int
	}
	kind, b, err := c.ReadMessage()
	if err != nil || kind != websocket.TextMessage || json.Unmarshal(b, &hello) != nil {
		return
	}
	if app {
		if hello.Type != "start" {
			return
		}
		hello.SampleRate = OutputSampleRate
	} else if hello.Type != "config" || hello.SampleRate < 8000 || hello.SampleRate > 192000 {
		return
	}
	if !s.session.TryLock() {
		fail("麦克风正被其他连接使用")
		return
	}
	defer s.session.Unlock()
	if s.ctx.Err() != nil {
		return
	}
	defer context.AfterFunc(s.ctx, func() { c.Close() })()
	audio := NewAudioBuffer(hello.SampleRate)
	stop, err := s.open(audio)
	if err != nil {
		s.logf("初始化失败：%v", err)
		fail("虚拟麦克风初始化失败，请检查 ParsecVUD")
		return
	}
	defer stop()
	clientLabel := "浏览器 " + r.RemoteAddr
	if app {
		clientLabel = "Android " + r.RemoteAddr
	}
	s.setClient(clientLabel)
	defer s.setClient("")
	s.logf("客户端已连接 %s", r.RemoteAddr)
	defer s.logf("客户端已断开 %s", r.RemoteAddr)
	c.SetReadDeadline(time.Now().Add(15 * time.Second))
	if app {
		c.SetPongHandler(func(string) error { return c.SetReadDeadline(time.Now().Add(15 * time.Second)) })
		s.android(c, audio, hello.Mode)
		return
	}
	c.SetReadLimit(16384)
	done := make(chan struct{})
	defer close(done)
	go func() {
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				if err := c.WriteControl(websocket.PingMessage, nil, time.Now().Add(time.Second)); err != nil {
					c.Close()
					return
				}
			}
		}
	}()
	browserAudio(c, audio)
}

func (s *receiver) android(c *websocket.Conn, audio *AudioBuffer, mode string) {
	// 公开会话编号仅用于排除重连前残留的 UDP 包。
	id := binary.BigEndian.AppendUint64(nil, uint64(time.Now().UnixNano()))
	stream := newMedia(audio, mode, id)
	c.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if err := c.WriteJSON(map[string]any{"type": "ready", "session": fmt.Sprintf("%x", id), "port": s.udp.LocalAddr().(*net.UDPAddr).Port}); err != nil {
		return
	}
	// 控制连接读写独立于 UDP 接收，慢客户端不会阻塞音频。
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	}()
	stats := make(chan map[string]any, 1)
	written := make(chan struct{})
	go func() {
		defer close(written)
		defer c.Close()
		ping := time.NewTicker(5 * time.Second)
		defer ping.Stop()
		for {
			select {
			case <-done:
				return
			case <-ping.C:
				if c.WriteControl(websocket.PingMessage, nil, time.Now().Add(time.Second)) != nil {
					return
				}
			case msg := <-stats:
				c.SetWriteDeadline(time.Now().Add(time.Second))
				if c.WriteJSON(msg) != nil {
					return
				}
			}
		}
	}()
	defer func() { c.Close(); <-done; <-written }()
	peer, _ := netip.AddrFromSlice(c.RemoteAddr().(*net.TCPAddr).IP)
	peer = peer.Unmap()
	var buf [65536]byte
	start := time.Now()
	lastStats, lastAudio := start, start
	for {
		select {
		case <-done:
			return
		default:
		}
		wait := 100 * time.Millisecond
		if stream.pending() {
			wait = 5 * time.Millisecond
		}
		s.udp.SetReadDeadline(time.Now().Add(wait))
		n, from, err := s.udp.ReadFromUDPAddrPort(buf[:])
		now := time.Now()
		if err == nil {
			if from.Addr().Unmap() == peer && stream.receive(buf[:n], now) {
				lastAudio = now
			}
		} else if ne, ok := err.(net.Error); !ok || !ne.Timeout() {
			log.Printf("UDP 接收错误: %v", err)
			return
		}
		stream.drain(now)
		if now.Sub(lastAudio) > 10*time.Second {
			log.Println("UDP 音频超时")
			return
		}
		if now.Sub(lastStats) >= 2*time.Second {
			st := audio.Stats()
			select {
			case stats <- map[string]any{"type": "stats", "bufferMs": st.BufferedMs, "lost": stream.lost, "received": stream.received, "underruns": st.Underruns}:
			default:
			}
			log.Printf("[UDP] 收=%d 丢=%d 迟到/重复=%d 最大间隔=%v 水位=%.1f~%.1fms", stream.received, stream.lost, stream.late, stream.maxGap.Round(time.Millisecond), stream.minFill, stream.maxFill)
			stream.maxGap = 0
			stream.minFill, stream.maxFill = st.BufferedMs, st.BufferedMs
			lastStats = now
		}
	}
}
