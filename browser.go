package main

import (
	"encoding/json"
	"fmt"
	"github.com/gorilla/websocket"
	"log"
	"time"
)

type clientMessage struct {
	Type          string `json:"type"`
	SampleRate    int    `json:"sampleRate"`
	Frames        uint64 `json:"frames"`
	Dropped       uint64 `json:"dropped"`
	EmptyInputs   uint64 `json:"emptyInputs"`
	BufferedBytes uint64 `json:"bufferedBytes"`
}

func browserAudio(conn *websocket.Conn, audioBuf *AudioBuffer, onStats func(linkStats)) {
	var lastStats time.Time
	// WebSocket 接收循环（支持 JSON 握手配置、客户端统计与二进制 PCM 音频帧）
	var hasCarry bool
	var carryByte byte
	var alignedBuf []byte

	for {
		msgType, p, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if msgType == websocket.TextMessage {
			var msg clientMessage
			if json.Unmarshal(p, &msg) != nil {
				return
			}
			switch msg.Type {
			case "config":
				if msg.SampleRate < 8000 || msg.SampleRate > 192000 {
					return
				}
				audioBuf.SetInputSampleRate(msg.SampleRate)
				hasCarry = false
			case "stats":
				if time.Since(lastStats) > time.Second {
					lastStats = time.Now()
					summary := fmt.Sprintf("帧=%d 丢=%d 空=%d 积压=%dB", msg.Frames, msg.Dropped, msg.EmptyInputs, msg.BufferedBytes)
					log.Printf("[浏览器] %s", summary)
					if onStats != nil {
						onStats(linkStats{
							Kind:    "browser",
							Summary: "浏览器 " + summary,
							HasWarn: msg.Dropped > 0,
						})
					}
				}
			}
			continue
		}
		if msgType != websocket.BinaryMessage || len(p) == 0 {
			continue
		}
		conn.SetReadDeadline(time.Now().Add(15 * time.Second))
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
