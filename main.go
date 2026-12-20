//go:build windows

package main

import (
	"fmt"
	"log"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/xmdhs/audio/vusb"
)

const audioEndpoint uint8 = 0x81

func main() {
	if err := runGUI(); err != nil {
		log.Fatal(err)
	}
}

func openMicrophone(audioBuf *AudioBuffer) (func(), error) {
	return openMicrophoneWithStats(audioBuf, nil)
}

func openMicrophoneWithStats(audioBuf *AudioBuffer, onStats func(audioStats)) (func(), error) {
	hub, device, err := initVoice()
	if err != nil {
		return nil, err
	}
	log.Printf("虚拟麦克风已连接 (deviceID=%d)", device.DeviceID())
	done := make(chan struct{})
	var wg sync.WaitGroup

	var urbFilled atomic.Uint64
	var urbMissed atomic.Uint64
	var urbErrors atomic.Uint64
	var packets, submittedBytes, signals, timeouts atomic.Uint64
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

	stop := func() {
		close(done)
		device.WakeEndpoint(audioEndpoint)
		wg.Wait()
		if err := device.Unplug(); err != nil {
			log.Println("拔出虚拟设备失败:", err)
		}
		device.Close()
		hub.Close()
		log.Println("虚拟麦克风已断开")
	}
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

		var pending uint32
		var pendingSize int
		// 正常 URB 约每 10 ms 一次。只依据实际请求判断空闲，不依赖事件是否合并或超时。
		const idleAfter = 150 * time.Millisecond
		lastRequest := time.Now()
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
				now := time.Now()
				if !lastRequest.IsZero() && now.Sub(lastRequest) >= idleAfter {
					audioBuf.Idle()
					pending = 0
					lastRequest = time.Time{}
				}
				if !ok {
					// Queue1 已空（ERROR_NO_MORE_ITEMS / ERROR_NOT_READY）
					break
				}

				lastRequest = now
				pktCount := query.PacketCount
				needBytes := int(pktCount) * vusb.BytesPerIsochPacket
				if query.TransferBufferLength > 0 && query.TransferBufferLength < uint32(needBytes) {
					needBytes = int(query.TransferBufferLength)
				}
				if cap(pcmBuf) < needBytes {
					pcmBuf = make([]byte, needBytes)
				}
				frame := pcmBuf[:needBytes]

				// 同一请求在提交失败后可能仍留在 Queue1，重试时不能再次消费样本。
				if pending != query.RequestID || pendingSize != needBytes {
					audioBuf.ReadPCM(frame)
					pending, pendingSize = query.RequestID, needBytes
				}
				delayUs := uint64(pktCount) * 1000
				if err := device.SubmitIsochAudio(audioEndpoint, query, frame, delayUs); err != nil {
					if vusbErr, ok := err.(*vusb.VUSBError); ok && vusbErr.ErrorCode == vusb.ERROR_NOT_FOUND {
						urbMissed.Add(1)
						pending = 0
						continue
					}
					// 参数校验等错误可能使请求留在 Queue1，不能立即重复消费 PCM。
					reportError("SubmitIsochAudio", err)
					break
				}

				pending = 0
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

				state := "预填充"
				if st.Idle {
					state = "等待 Windows 取音"
				} else if st.Playing {
					state = "播放中"
				}
				missed := urbMissed.Load()
				errs := urbErrors.Load()
				log.Printf(
					"[状态] %s 缓冲=%.1fms(目标%.0fms) 采样率=%dHz 速率微调=%+dppm 近2秒(收=%dB/%.0fHz,URB=%d,包=%d,发=%dB,唤醒=%d,超时=%d) 累计(miss=%d,err=%d) 欠载=%d 溢出=%d",
					state,
					st.BufferedMs,
					st.TargetMs,
					st.InputSampleRate,
					st.SkewPPM,
					rxDelta, rxHz,
					urbFilled.Swap(0), packets.Swap(0), submittedBytes.Swap(0),
					signals.Swap(0), timeouts.Swap(0),
					missed,
					errs,
					st.Underruns,
					st.Overflows,
				)
				if onStats != nil {
					onStats(audioStats{
						State:           state,
						BufferedMs:      st.BufferedMs,
						TargetMs:        st.TargetMs,
						InputSampleRate: st.InputSampleRate,
						RxHz:            rxHz,
						SkewPPM:         st.SkewPPM,
						Underruns:       st.Underruns,
						Overflows:       st.Overflows,
						URBMissed:       missed,
						URBErrors:       errs,
					})
				}
			}
		}
	}()
	return stop, nil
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
