package main

import (
	"log"
	"net/http"
)

func main() {
	// 提供HTML文件服务
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "index.html")
	})

	// 提供HTTP信令端点服务
	http.HandleFunc("/offer", offerHandler)
	http.HandleFunc("/answer", answerHandler)
	http.HandleFunc("/candidate", candidateHandler)

	log.Println("服务器启动于 :8080")
	err := http.ListenAndServe("127.0.0.1:8080", nil)
	if err != nil {
		log.Fatal("ListenAndServe: ", err)
	}
}
