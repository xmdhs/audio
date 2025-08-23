package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"sync"

	"github.com/pion/webrtc/v4"
)

// 用于存储全局的 PeerConnection 和相关状态
// 在生产环境中，您会使用更复杂的方法来管理对等连接，
// 比如使用映射或数据库。
var (
	peerConnection *webrtc.PeerConnection
	mu             sync.Mutex // 保护 peerConnection 的并发访问
	answerReady    chan struct{}
	answerSDP      string
)

// offerHandler 处理来自客户端的 SDP Offer
func offerHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// 读取请求体
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "Failed to read request body", http.StatusBadRequest)
		return
	}
	defer r.Body.Close()

	// 解析消息
	var msg map[string]any
	if err := json.Unmarshal(body, &msg); err != nil {
		http.Error(w, "Failed to parse JSON", http.StatusBadRequest)
		return
	}

	// 确保类型是 offer
	offerType, ok := msg["type"].(string)
	if !ok || offerType != "offer" {
		http.Error(w, "Invalid message type", http.StatusBadRequest)
		return
	}

	offerStr, ok := msg["sdp"].(string)
	if !ok {
		http.Error(w, "Invalid SDP", http.StatusBadRequest)
		return
	}

	// 创建一个新的 RTCPeerConnection
	// 不使用STUN服务器，适用于局域网环境
	config := webrtc.Configuration{
		ICEServers: []webrtc.ICEServer{},
	}

	mu.Lock()
	if peerConnection != nil {
		peerConnection.Close()
	}
	peerConnection, err = webrtc.NewPeerConnection(config)
	if err != nil {
		mu.Unlock()
		log.Print("创建对等连接失败: ", err)
		http.Error(w, "Failed to create peer connection", http.StatusInternalServerError)
		return
	}
	mu.Unlock()

	// 初始化 answerReady channel
	answerReady = make(chan struct{}, 1)

	// 设置 ICE 连接状态的处理程序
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

	// 设置 OnICECandidate 处理程序，用于发送 ICE candidates
	peerConnection.OnICECandidate(func(candidate *webrtc.ICECandidate) {
		if candidate != nil {
			// 在这个简单的 HTTP 实现中，我们不主动发送 ICE candidates
			// 客户端需要轮询 /answer 端点来获取 answer 和 candidates
			// 这里我们只是打印出来
			fmt.Printf("New ICE candidate: %s\n", candidate.ToJSON().Candidate)
		}
	})

	// 将 offer 转换为 SessionDescription
	offer := webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  offerStr,
	}

	// 设置远程描述
	if err := peerConnection.SetRemoteDescription(offer); err != nil {
		log.Print("设置远程描述时出错: ", err)
		http.Error(w, "Failed to set remote description", http.StatusInternalServerError)
		return
	}

	// 创建应答
	answer, err := peerConnection.CreateAnswer(nil)
	if err != nil {
		log.Print("创建应答时出错: ", err)
		http.Error(w, "Failed to create answer", http.StatusInternalServerError)
		return
	}

	// 设置本地描述
	if err := peerConnection.SetLocalDescription(answer); err != nil {
		log.Print("设置本地描述时出错: ", err)
		http.Error(w, "Failed to set local description", http.StatusInternalServerError)
		return
	}

	// 存储 answer SDP 以便客户端轮询获取
	answerSDP = answer.SDP

	// 通知 answer 已经准备好
	close(answerReady)

	// 发送响应
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("Offer processed"))
}

// answerHandler 处理客户端对 Answer 和 ICE Candidates 的轮询请求
func answerHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// 等待 answer 准备好，或者超时
	select {
	case <-answerReady:
		// Answer 已经准备好，发送给客户端
		response := map[string]any{
			"type": "answer",
			"sdp":  answerSDP,
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(response)
	case <-r.Context().Done(): // 客户端关闭连接
		// 超时或客户端取消请求
		http.Error(w, "Request cancelled or timed out", http.StatusRequestTimeout)
	}
}

// candidateHandler 处理来自客户端的 ICE Candidate
func candidateHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// 读取请求体
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "Failed to read request body", http.StatusBadRequest)
		return
	}
	defer r.Body.Close()

	// 解析消息
	var msg map[string]any
	if err := json.Unmarshal(body, &msg); err != nil {
		http.Error(w, "Failed to parse JSON", http.StatusBadRequest)
		return
	}

	// 确保类型是 candidate
	candidateType, ok := msg["type"].(string)
	if !ok || candidateType != "candidate" {
		http.Error(w, "Invalid message type", http.StatusBadRequest)
		return
	}

	// 解析 candidate 数据
	candidateStr, ok := msg["candidate"].(string)
	if !ok {
		http.Error(w, "Invalid candidate", http.StatusBadRequest)
		return
	}

	sdpMLineIndex, ok := msg["sdpMLineIndex"].(float64)
	if !ok {
		http.Error(w, "Invalid sdpMLineIndex", http.StatusBadRequest)
		return
	}

	sdpMid, ok := msg["sdpMid"].(string)
	if !ok {
		http.Error(w, "Invalid sdpMid", http.StatusBadRequest)
		return
	}

	s := uint16(sdpMLineIndex)

	candidate := webrtc.ICECandidateInit{
		Candidate:     candidateStr,
		SDPMLineIndex: &s,
		SDPMid:        &sdpMid,
	}

	// 获取当前的 peerConnection
	mu.Lock()
	pc := peerConnection
	mu.Unlock()

	if pc == nil {
		http.Error(w, "PeerConnection not initialized", http.StatusServiceUnavailable)
		return
	}

	// 添加 ICE candidate
	if err := pc.AddICECandidate(candidate); err != nil {
		log.Print("添加ICE候选时出错: ", err)
		http.Error(w, "Failed to add ICE candidate", http.StatusInternalServerError)
		return
	}

	// 发送响应
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("Candidate processed"))
}
