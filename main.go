package main

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/xmdhs/audio/vusb"
)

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

	read, writer := io.Pipe()

	log.Println("连接建立成功", r.RemoteAddr)

	defer func() {
		device.Unplug()
		device.Close()
		hub.Close()
		read.Close()
		log.Println("关闭", r.RemoteAddr)
	}()

	go func() {
		buf := make([]byte, 960)

		for {
			n, err := io.ReadFull(read, buf)
			if err != nil {
				log.Println("读取错误:", err)
				break
			}
			if n != 960 {
				log.Println("长度错误")
				continue
			}
			_, err = device.SubmitAudioData(buf)
			if err != nil {
				log.Println("写入音频设备错误:", err)
			}
		}

	}()

	for {
		_, p, err := conn.ReadMessage()
		if err != nil {
			log.Println("read failed:", err)
			break
		}

		// Submit audio data
		writer.Write(p)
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
