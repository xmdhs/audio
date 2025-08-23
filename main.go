package main

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
	"github.com/xmdhs/audio/vusb"
)

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		return true // 允许跨域请求
	},
}

func handleWebSocket(w http.ResponseWriter, r *http.Request) {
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
	time.Sleep(5 * time.Second)

	read, writer := io.Pipe()

	defer func() {
		device.Unplug()
		device.Close()
		hub.Close()
		read.Close()
		fmt.Println("关闭")
	}()

	go func() {
		buf := make([]byte, 960)

		for {
			n, err := io.ReadFull(read, buf)
			if err != nil {
				fmt.Println("读取错误:", err)
				break
			}
			if n != 960 {
				fmt.Println("长度错误")
				continue
			}
			success := device.SubmitAudioData(buf)
			if !success {
				fmt.Println("Failed to submit audio data")
				return
			}

		}

	}()

	for {
		_, p, err := conn.ReadMessage()
		if err != nil {
			log.Println("read failed:", err)
			break
		}

		// Submit some dummy audio data (960 bytes as required)
		writer.Write(p)

		fmt.Println("Virtual microphone unplugged")

		// 打印接收到的数据长度
		fmt.Printf("Received audio data length: %d bytes\n", len(p))

		// 在这里处理 PCM16 音频数据
		// 处理部分留空，仅打印长度

	}
}

func initVoice() (*vusb.Hub, *vusb.Device, error) {
	// Check if driver is installed
	if !vusb.IsDriverInstalled() {
		log.Fatal("Virtual USB driver is not installed")
	}

	// Create hub
	hub, err := vusb.NewHub()
	if err != nil {
		return nil, nil, err
	}
	// Create or open device
	var device *vusb.Device
	origDeviceID := 1

	if hub.DeviceExists(origDeviceID) {
		device, err = hub.OpenDevice(origDeviceID)
		if err != nil {
			return nil, nil, err
		}
	} else {
		device, err = hub.CreateDevice()
		if err != nil {
			return nil, nil, err
		}
	}

	// Configure device
	device.ConfigureEndpoints([]uint8{0x81})
	device.ConfigureEndpointTypes([]int32{0x02})

	// Plug in device
	device.PlugIn()

	return hub, device, nil
}

func main() {
	http.HandleFunc("/ws", handleWebSocket)
	http.Handle("/", http.FileServer(http.Dir(".")))

	fmt.Println("Server started on :8080")
	log.Fatal(http.ListenAndServe("127.0.0.1:8080", nil))
}
