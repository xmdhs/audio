//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/xmdhs/audio/vusb"
)

const (
	audioEndpoint uint8 = 0x81
)

type clientMessage struct {
	Type          string `json:"type"`
	SampleRate    int    `json:"sampleRate"`
	Frames        uint64 `json:"frames"`
	Dropped       uint64 `json:"dropped"`
	EmptyInputs   uint64 `json:"emptyInputs"`
	BufferedBytes uint64 `json:"bufferedBytes"`
}

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		return true // 允许跨域请求
	},
}

var use = atomic.Bool{}

func handleWebSocket(w http.ResponseWriter, r *http.Request) {
	if !use.CompareAndSwap(false, true) {
		http.Error(w, "In use", http.StatusBadRequest)
		return
	}
	defer use.Store(false)

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Print("upgrade failed: ", err)
		return
	}
	defer conn.Close()

	if tcpConn, ok := conn.UnderlyingConn().(*net.TCPConn); ok {
		_ = tcpConn.SetNoDelay(true)
	}

	hub, device, err := initVoice()
	if err != nil {
		log.Print("device failed: ", err)
		return
	}

	audioBuf := NewAudioBuffer(OutputSampleRate)
	done := make(chan struct{})
	var wg sync.WaitGroup

	var urbFilled atomic.Uint64
	var urbMissed atomic.Uint64
	var urbErrors atomic.Uint64
	var packets, submittedBytes, signals, timeouts atomic.Uint64
	var clientFrames, clientDropped, clientEmpty atomic.Uint64
	var clientHasStats atomic.Bool
	// 在诊断协程记录错误，避免实时线程阻塞在控制台输出上。
	driverErrors := make(chan error, 1)
	reportError := func(op string, err error) {
		urbErrors.Add(1)
		select {
		case driverErrors <- fmt.Errorf("%s: %w", op, err):
		default:
		}
		// 即使通知事件一直有信号，持续出错时也要避免高优先级线程空转。
		time.Sleep(2 * time.Millisecond)
	}

	log.Printf("连接建立成功 %s (deviceID=%d)", r.RemoteAddr, device.DeviceID())

	defer func() {
		close(done)
		device.WakeEndpoint(audioEndpoint)
		wg.Wait()
		if err := device.Unplug(); err != nil {
			log.Println("拔出虚拟设备失败:", err)
		}
		device.Close()
		hub.Close()
		log.Println("关闭", r.RemoteAddr)
	}()

	// 驱动事件驱动的音频提交协程：
	// 监听 PcvudhcInEndpointRequestAvailableNotification 事件，有 URB 到达立即将 Queue1 全部填充到 Queue2，
	// 交由驱动内置的 QPC 高精度定时器按 CompletionDelayUs 节拍完成，避免与外部 Ticker 抢时钟。
	wg.Add(1)
	go func() {
		defer wg.Done()

		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		restoreTimer := vusb.EnableHighResTimer()
		defer restoreTimer()

		restorePrio := vusb.BoostAudioThreadPriority()
		defer restorePrio()

		pcmBuf := make([]byte, 10*vusb.BytesPerIsochPacket)

		for {
			select {
			case <-done:
				return
			default:
			}

			// 排空驱动 Queue1 中所有待填充的 Isoch IN URB
			for {
				select {
				case <-done:
					return
				default:
				}

				query, ok, err := device.QueryMedia(audioEndpoint)
				if err != nil {
					reportError("QueryMedia", err)
					break
				}
				if !ok {
					// Queue1 已空（ERROR_NO_MORE_ITEMS / ERROR_NOT_READY）
					break
				}

				pktCount := query.PacketCount
				needBytes := int(pktCount) * vusb.BytesPerIsochPacket
				if query.TransferBufferLength > 0 && query.TransferBufferLength < uint32(needBytes) {
					needBytes = int(query.TransferBufferLength)
				}
				if cap(pcmBuf) < needBytes {
					pcmBuf = make([]byte, needBytes)
				}
				frame := pcmBuf[:needBytes]

				// 仅在 QueryMedia 确实拿到 URB 后才从缓冲读取音频，避免丢帧
				audioBuf.ReadPCM(frame)

				delayUs := uint64(pktCount) * 1000
				if err := device.SubmitIsochAudio(audioEndpoint, query, frame, delayUs); err != nil {
					if vusbErr, ok := err.(*vusb.VUSBError); ok && vusbErr.ErrorCode == vusb.ERROR_NOT_FOUND {
						urbMissed.Add(1)
						continue
					}
					// 参数校验等错误可能使请求留在 Queue1，不能立即重复消费 PCM。
					reportError("SubmitIsochAudio", err)
					break
				}

				urbFilled.Add(1)
				packets.Add(uint64(pktCount))
				submittedBytes.Add(uint64(len(frame)))
			}

			// 超时兜底（30ms 避开 Windows 15.625ms 默认内核节拍）；自动重置事件可能合并多个 URB 的通知。
			signaled, err := device.WaitEndpointRequest(audioEndpoint, 30)
			if err != nil {
				reportError("WaitEndpointRequest", err)
			} else if signaled {
				signals.Add(1)
			} else {
				timeouts.Add(1)
			}
		}
	}()

	// 低开销周期诊断日志（每 2 秒输出一次，避免热路径控制台阻塞）
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()

		var lastRxBytes uint64
		lastTick := time.Now()

		for {
			select {
			case <-done:
				return
			case now := <-ticker.C:
				elapsed := now.Sub(lastTick).Seconds()
				lastTick = now

				st := audioBuf.Stats()
				rxDelta := st.RxBytes - lastRxBytes
				lastRxBytes = st.RxBytes
				var rxHz float64
				if elapsed > 0 {
					rxHz = float64(rxDelta) / (2.0 * elapsed)
				}

				select {
				case err := <-driverErrors:
					log.Printf("[驱动错误] %v", err)
				default:
				}

				clientInfo := ""
				if clientHasStats.Load() {
					clientInfo = fmt.Sprintf(
						" 端(帧=%d,丢=%d,空=%d)",
						clientFrames.Swap(0),
						clientDropped.Swap(0),
						clientEmpty.Swap(0),
					)
				}

				log.Printf(
					"[状态] 播放=%v 缓冲=%.1fms(目标%.0fms) 采样率=%dHz 速率微调=%+dppm 近2秒(收=%dB/%.0fHz,URB=%d,包=%d,发=%dB,唤醒=%d,超时=%d)%s 累计(miss=%d,err=%d) 欠载=%d 溢出=%d",
					st.Playing,
					st.BufferedMs,
					st.TargetMs,
					st.InputSampleRate,
					st.SkewPPM,
					rxDelta, rxHz,
					urbFilled.Swap(0), packets.Swap(0), submittedBytes.Swap(0),
					signals.Swap(0), timeouts.Swap(0),
					clientInfo,
					urbMissed.Load(),
					urbErrors.Load(),
					st.Underruns,
					st.Overflows,
				)
			}
		}
	}()

	// WebSocket 接收循环（支持 JSON 握手配置、客户端统计与二进制 PCM 音频帧）
	var hasCarry bool
	var carryByte byte
	var alignedBuf []byte
	var gotConfig bool
	var warnedNoConfig bool

	for {
		msgType, p, err := conn.ReadMessage()
		if err != nil {
			log.Println("read failed:", err)
			break
		}

		if msgType == websocket.TextMessage {
			var msg clientMessage
			if err := json.Unmarshal(p, &msg); err == nil {
				switch msg.Type {
				case "config":
					if msg.SampleRate > 0 {
						gotConfig = true
						audioBuf.SetInputSampleRate(msg.SampleRate)
						log.Printf("收到客户端配置: sampleRate=%dHz", msg.SampleRate)
					}
				case "stats":
					clientHasStats.Store(true)
					clientFrames.Add(msg.Frames)
					clientDropped.Add(msg.Dropped)
					clientEmpty.Add(msg.EmptyInputs)
				}
			}
			continue
		}

		if msgType != websocket.BinaryMessage || len(p) == 0 {
			continue
		}

		if !gotConfig && !warnedNoConfig {
			warnedNoConfig = true
			log.Printf("[警告] 未收到客户端采样率配置，默认按 %dHz 处理（请确认前端未加载旧缓存）", OutputSampleRate)
		}

		data := p
		if hasCarry {
			need := len(p) + 1
			if cap(alignedBuf) < need {
				alignedBuf = make([]byte, need)
			}
			alignedBuf = alignedBuf[:need]
			alignedBuf[0] = carryByte
			copy(alignedBuf[1:], p)
			data = alignedBuf
			hasCarry = false
		}

		if len(data)%2 != 0 {
			carryByte = data[len(data)-1]
			hasCarry = true
			data = data[:len(data)-1]
		}

		if len(data) > 0 {
			audioBuf.WritePCM(data)
		}
	}
}

func initVoice() (*vusb.VirtualUSBHub, *vusb.VirtualUSBDevice, error) {
	if !vusb.IsDriverInstalled() {
		return nil, nil, fmt.Errorf("virtual USB driver (ParsecVUD) is not installed")
	}

	hub, err := vusb.NewVirtualUSBHub()
	if err != nil {
		return nil, nil, err
	}

	// 由驱动分配槽位，不能假定槽位 1 属于本程序。
	device, err := hub.CreateDevice(vusb.DefaultMicrophoneDescriptor)
	if err != nil {
		hub.Close()
		return nil, nil, err
	}

	if err := device.ConfigureEndpoints([]uint8{audioEndpoint}); err != nil {
		device.Close()
		hub.Close()
		return nil, nil, err
	}

	if err := device.ConfigureEndpointTypes([]uint8{vusb.EndpointTypeIsochronous}); err != nil {
		device.Close()
		hub.Close()
		return nil, nil, err
	}

	if err := device.PlugIn(); err != nil {
		device.Close()
		hub.Close()
		return nil, nil, err
	}

	return hub, device, nil
}

func noCacheHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
		next.ServeHTTP(w, r)
	})
}

func main() {
	http.HandleFunc("/ws", handleWebSocket)
	http.Handle("/", noCacheHandler(http.FileServer(http.Dir("."))))

	fmt.Println("Server started on :8080")
	log.Fatal(http.ListenAndServe(":8080", nil))
}
