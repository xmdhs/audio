package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"

	"github.com/gorilla/websocket"
	"github.com/pion/webrtc/v4"
)

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		return true // 允许来自任何源的连接
	},
}

// 全局变量用于保存对等连接
// 在生产环境中，您会使用更复杂的方法来管理对等连接，
// 比如使用映射或数据库。
var peerConnection *webrtc.PeerConnection

func wsHandler(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Print("升级失败: ", err)
		return
	}
	defer conn.Close()

	// Create a new RTCPeerConnection
	// 不使用STUN服务器，适用于局域网环境
	config := webrtc.Configuration{
		ICEServers: []webrtc.ICEServer{},
	}

	peerConnection, err = webrtc.NewPeerConnection(config)
	if err != nil {
		log.Print("创建对等连接失败: ", err)
		return
	}
	defer peerConnection.Close()

	// 设置ICE连接状态的处理程序
	// 当对等方连接/断开连接时，这将通知您
	peerConnection.OnICEConnectionStateChange(func(connectionState webrtc.ICEConnectionState) {
		fmt.Printf("ICE连接状态已更改: %s\n", connectionState.String())
	})

	// 允许我们接收1个音频轨道
	peerConnection.OnTrack(func(track *webrtc.TrackRemote, receiver *webrtc.RTPReceiver) {
		fmt.Printf("轨道已开始，类型为 %d: %s \n", track.PayloadType(), track.Codec().MimeType)

		// 开始播放音频
		// 为简单起见，我们只记录接收到的音频数据
		// 在实际应用中，您会将这些数据发送到音频输出设备
		for {
			// 读取RTP数据包
			_, _, readErr := track.ReadRTP()
			if readErr != nil {
				log.Println("读取RTP数据包时出错:", readErr)
				return
			}

			// 在这里您可以处理RTP数据包
			// 例如，解码并发送到音频播放器
			// 这是一个简化的示例，所以我们只记录数据包大小
			//fmt.Printf("接收到大小为 %d 的RTP数据包\n", len(rtp.Payload))
		}
	})

	// 处理传入的消息
	for {
		// 从浏览器读取消息
		_, message, err := conn.ReadMessage()
		if err != nil {
			log.Println("读取错误:", err)
			return
		}

		// 解析消息
		var msg map[string]any
		if err := json.Unmarshal(message, &msg); err != nil {
			log.Println("解析消息时出错:", err)
			continue
		}

		// 处理不同类型的消息
		switch msg["type"] {
		case "offer":
			// 处理SDP offer
			handleOffer(conn, peerConnection, msg)
		case "candidate":
			// 处理ICE候选
			handleCandidate(peerConnection, msg)
		default:
			log.Println("未知消息类型:", msg["type"])
		}
	}
}

func handleOffer(conn *websocket.Conn, pc *webrtc.PeerConnection, msg map[string]any) {
	// 将offer转换为JSON
	offerStr, ok := msg["sdp"].(string)
	if !ok {
		log.Println("无效的offer")
		return
	}

	// 创建SDP对象
	offer := webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  offerStr,
	}

	// 设置远程描述
	if err := pc.SetRemoteDescription(offer); err != nil {
		log.Println("设置远程描述时出错:", err)
		return
	}

	// 创建应答
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		log.Println("创建应答时出错:", err)
		return
	}

	// 设置本地描述
	if err := pc.SetLocalDescription(answer); err != nil {
		log.Println("设置本地描述时出错:", err)
		return
	}

	// 将应答发送回浏览器
	answerMsg := map[string]any{
		"type": "answer",
		"sdp":  answer.SDP,
	}

	answerBytes, err := json.Marshal(answerMsg)
	if err != nil {
		log.Println("序列化应答时出错:", err)
		return
	}

	if err := conn.WriteMessage(websocket.TextMessage, answerBytes); err != nil {
		log.Println("发送应答时出错:", err)
		return
	}
}

func handleCandidate(pc *webrtc.PeerConnection, msg map[string]interface{}) {
	// 将候选转换为ICECandidateInit
	candidateStr, ok := msg["candidate"].(string)
	if !ok {
		log.Println("无效的候选")
		return
	}

	sdpMLineIndex, ok := msg["sdpMLineIndex"].(float64)
	if !ok {
		log.Println("无效的sdpMLineIndex")
		return
	}

	sdpMid, ok := msg["sdpMid"].(string)
	if !ok {
		log.Println("无效的sdpMid")
		return
	}

	s := uint16(sdpMLineIndex)

	candidate := webrtc.ICECandidateInit{
		Candidate:     candidateStr,
		SDPMLineIndex: &s,
		SDPMid:        &sdpMid,
	}

	// 添加ICE候选
	if err := pc.AddICECandidate(candidate); err != nil {
		log.Println("添加ICE候选时出错:", err)
		return
	}
}
