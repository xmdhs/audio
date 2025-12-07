package main

import (
	"fmt"
	"log"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/xmdhs/audio/vusb"
)

const (
	FrameSize           = 960                      // 帧大小 (字节): 48kHz * 2 bytes * 10ms
	FramePeriod         = 10 * time.Millisecond    // 帧周期
	JitterBufferCap     = 15                       // 最大帧数 (150ms)
	JitterPrefillMin    = 5                        // 预填充帧数 (50ms)
)

// JitterBuffer 抖动缓冲器，用于吸收网络抖动
type JitterBuffer struct {
	mu          sync.Mutex
	buffer      [][]byte // 环形缓冲区，预分配
	head        int      // 读取位置
	tail        int      // 写入位置
	count       int      // 当前帧数
	capacity    int      // 最大容量
	prefilled   bool     // 是否完成预填充
	prefillMin  int      // 预填充最小帧数
	silentFrame []byte   // 静音帧 (全零)
}

// NewJitterBuffer 创建新的抖动缓冲器
func NewJitterBuffer(capacity, prefillMin int) *JitterBuffer {
	jb := &JitterBuffer{
		buffer:      make([][]byte, capacity),
		capacity:    capacity,
		prefillMin:  prefillMin,
		silentFrame: make([]byte, FrameSize),
	}
	// 预分配所有帧缓冲区，避免运行时分配
	for i := range jb.buffer {
		jb.buffer[i] = make([]byte, FrameSize)
	}
	return jb
}

// Write 写入一帧数据，满时丢弃最旧帧
func (jb *JitterBuffer) Write(data []byte) {
	jb.mu.Lock()
	defer jb.mu.Unlock()

	if jb.count >= jb.capacity {
		// 缓冲区满，丢弃最旧的帧
		jb.head = (jb.head + 1) % jb.capacity
		jb.count--
		log.Println("警告: 抖动缓冲区溢出，丢弃最旧帧")
	}

	copy(jb.buffer[jb.tail], data)
	jb.tail = (jb.tail + 1) % jb.capacity
	jb.count++

	// 检查预填充状态
	if !jb.prefilled && jb.count >= jb.prefillMin {
		jb.prefilled = true
		log.Println("抖动缓冲区预填充完成，开始播放")
	}
}

// Read 读取一帧数据，空时返回静音帧
func (jb *JitterBuffer) Read() []byte {
	jb.mu.Lock()
	defer jb.mu.Unlock()

	// 尚未预填充完成，返回静音
	if !jb.prefilled {
		return jb.silentFrame
	}

	// 缓冲区空，返回静音 (欠载)
	if jb.count == 0 {
		log.Println("警告: 抖动缓冲区欠载，发送静音")
		return jb.silentFrame
	}

	frame := jb.buffer[jb.head]
	jb.head = (jb.head + 1) % jb.capacity
	jb.count--

	return frame
}

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		return true // 允许跨域请求
	},
}

var use = atomic.Bool{}

func handleWebSocket(w http.ResponseWriter, r *http.Request) {
	if !use.CompareAndSwap(false, true) {
		http.Error(w, "In use", 400)
		return
	}
	defer use.Store(false)

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Print("upgrade failed: ", err)
		return
	}
	defer conn.Close()

	hub, device, err := initVoice()
	if err != nil {
		log.Print("device failed: ", err)
		return
	}
	// 添加一个小的延迟，确保设备完全初始化
	time.Sleep(100 * time.Millisecond)

	// 使用抖动缓冲器替代 channel
	jb := NewJitterBuffer(JitterBufferCap, JitterPrefillMin)
	done := make(chan struct{})

	log.Println("连接建立成功", r.RemoteAddr)

	defer func() {
		close(done)
		device.Unplug()
		device.Close()
		hub.Close()
		log.Println("关闭", r.RemoteAddr)
	}()

	// 时间驱动的音频消费协程
	go func() {
		ticker := time.NewTicker(FramePeriod)
		defer ticker.Stop()

		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				frame := jb.Read()
				_, err := device.SubmitAudioData(frame)
				if err != nil {
					log.Println("写入音频设备错误:", err)
				}
			}
		}
	}()

	// WebSocket 接收循环，累积完整帧后写入 JitterBuffer
	accumBuf := make([]byte, 0, FrameSize*2)
	for {
		_, p, err := conn.ReadMessage()
		if err != nil {
			log.Println("read failed:", err)
			break
		}

		accumBuf = append(accumBuf, p...)

		// 每累积够一帧就写入 JitterBuffer
		for len(accumBuf) >= FrameSize {
			jb.Write(accumBuf[:FrameSize])
			accumBuf = accumBuf[FrameSize:]
		}
	}
}

func initVoice() (*vusb.VirtualUSBHub, *vusb.VirtualUSBDevice, error) {
	// Check if driver is installed
	if !vusb.IsDriverInstalled() {
		log.Fatal("Virtual USB driver is not installed")
	}

	// Create hub
	hub, err := vusb.NewVirtualUSBHub()
	if err != nil {
		return nil, nil, err
	}
	// Create or open device
	var device *vusb.VirtualUSBDevice
	origDeviceID := 1

	if hub.DeviceExists(origDeviceID) {
		device, err = hub.OpenDevice(origDeviceID)
		if err != nil {
			hub.Close()
			return nil, nil, err
		}
	} else {
		device, err = hub.CreateDevice(vusb.DefaultMicrophoneDescriptor)
		if err != nil {
			hub.Close()
			return nil, nil, err
		}
	}

	// Configure device
	device.ConfigureEndpoints([]uint8{0x81})
	device.ConfigureEndpointTypes([]int32{0x02})

	// Plug in device
	err = device.PlugIn()
	if err != nil {
		device.Close()
		hub.Close()
		return nil, nil, err
	}
	return hub, device, nil
}

func main() {
	http.HandleFunc("/ws", handleWebSocket)
	http.Handle("/", http.FileServer(http.Dir(".")))

	fmt.Println("Server started on :8080")
	log.Fatal(http.ListenAndServe(":8080", nil))
}
