package com.xmdhs.lanmic

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Intent
import android.net.wifi.WifiManager
import android.os.Handler
import android.os.Looper
import android.os.PowerManager
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import org.json.JSONObject

// State changes and observer calls are confined to the main looper.
data class MicState(
    val active: Boolean = false, val recording: Boolean = false, val muted: Boolean = false,
    val status: String = "未连接", val stats: String = "", val level: Int = 0, val warning: String = ""
)

class MicService : Service() {
    companion object {
        const val STOP = "com.xmdhs.lanmic.STOP"
        const val MUTE = "com.xmdhs.lanmic.MUTE"
        private const val CHANNEL = "mic"
        private const val NOTIFICATION = 1
        var observer: ((MicState) -> Unit)? = null
        var state = MicState()
            private set(value) {
                field = value
                observer?.invoke(value)
            }
    }

    private val main = Handler(Looper.getMainLooper())
    private val manager by lazy { requireNotNull(getSystemService(NotificationManager::class.java)) }
    private var current: Session? = null
    private var wake: PowerManager.WakeLock? = null
    private var wifi: WifiManager.WifiLock? = null

    override fun onBind(intent: Intent?) = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent == null) {
            finishSession("服务已停止")
            return START_NOT_STICKY
        }
        val active = current
        when (intent.action) {
            STOP -> finishSession("已停止")
            MUTE -> if (active != null && state.recording) {
                active.sender.muted = !state.muted
                state = state.copy(muted = active.sender.muted, level = 0)
                updateNotification()
            }
            else -> if (active == null) {
                try {
                    val receiver = Receiver(intent.getStringExtra("ip")!!, intent.getIntExtra("port", 28443))
                    val effects = Effects(intent.getBooleanExtra("agc", false), intent.getBooleanExtra("ns", false),
                        intent.getBooleanExtra("aec", false))
                    val source = CaptureSource.fromId(intent.getIntExtra("source", CaptureSource.MIC.id))
                    val session = Session(receiver, AudioSender(effects, source))
                    current = session
                    state = MicState(active = true, status = "正在连接 ${receiver.address}")
                    manager.createNotificationChannel(NotificationChannel(CHANNEL, "麦克风", NotificationManager.IMPORTANCE_LOW))
                    startForeground(NOTIFICATION, notification())
                    session.connect(intent.getStringExtra("mode")!!)
                } catch (_: Exception) {
                    finishSession("无法启动麦克风服务，请检查权限")
                }
            }
        }
        if (current == null) stopSelf(startId)
        return START_NOT_STICKY
    }

    private fun updateNotification() {
        if (android.os.Build.VERSION.SDK_INT < 33 || checkSelfPermission(android.Manifest.permission.POST_NOTIFICATIONS) ==
            android.content.pm.PackageManager.PERMISSION_GRANTED) {
            manager.notify(NOTIFICATION, notification())
        }
    }

    private fun notification(): Notification {
        val flags = PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
        fun action(value: String, title: String): Notification.Action {
            val command = Intent(this, MicService::class.java).setAction(value)
            val pending = PendingIntent.getService(this, 0, command, flags)
            return Notification.Action.Builder(null, title, pending).build()
        }
        return Notification.Builder(this, CHANNEL)
            .setSmallIcon(R.drawable.ic_mic).setContentTitle(if (state.muted) "麦克风已静音" else getString(R.string.app_name))
            .setContentText(state.status).setOngoing(true).setOnlyAlertOnce(true)
            .setContentIntent(PendingIntent.getActivity(this, 0, Intent(this, MainActivity::class.java)
                .addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP), flags))
            .apply { if (state.recording) addAction(action(MUTE, if (state.muted) "取消静音" else "静音")) }
            .addAction(action(STOP, "停止")).build()
    }

    @Suppress("DEPRECATION")
    private fun lockForRecording() {
        wake = requireNotNull(getSystemService(PowerManager::class.java)).newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "lanmic:mic")
        wake?.acquire()
        wifi = applicationContext.getSystemService(WifiManager::class.java)
            ?.createWifiLock(WifiManager.WIFI_MODE_FULL_HIGH_PERF, "lanmic:wifi")
        wifi?.acquire()
    }

    private fun finishSession(message: String) {
        release(message)
        stopSelf()
    }

    private fun release(message: String) {
        val session = current ?: return
        current = null
        session.close()
        wake?.let { if (it.isHeld) it.release() }
        wifi?.let { if (it.isHeld) it.release() }
        wake = null
        wifi = null
        stopForeground(STOP_FOREGROUND_REMOVE)
        state = MicState(status = message)
    }

    override fun onDestroy() {
        release("录音服务已关闭")
        super.onDestroy()
    }

    private inner class Session(val receiver: Receiver, val sender: AudioSender) {
        private var ws: WebSocket? = null
        private var client: OkHttpClient? = null
        @Volatile private var opened = false
        private val timeout = Runnable { if (current === this) finishSession("接收端响应超时") }

        // Late callbacks from a previous socket must not affect a new session.
        private fun post(action: () -> Unit) {
            main.post { if (current === this) action() }
        }

        fun connect(mode: String) {
            main.postDelayed(timeout, 12000)
            Thread({
                try {
                    val http = controlClient()
                    val request = Request.Builder().url("ws://${receiver.address}/control").build()
                    val start = JSONObject().put("type", "start").put("mode", mode).toString()
                    main.post {
                        if (current !== this) return@post
                        client = http
                        ws = http.newWebSocket(request, object : WebSocketListener() {
                            override fun onOpen(webSocket: WebSocket, response: Response) {
                                opened = true
                                webSocket.send(start)
                            }
                            override fun onMessage(webSocket: WebSocket, text: String) {
                                post { message(text) }
                            }
                            override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
                                webSocket.close(1000, null)
                                post { finishSession("接收端已关闭连接") }
                            }
                            override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
                                post {
                                    finishSession("连接失败或中断，请检查网络和接收端")
                                }
                            }
                        })
                    }
                } catch (_: Exception) {
                    post { finishSession("无法建立连接") }
                }
            }, "LanMic-Control").start()
        }

        private fun message(text: String) {
            try {
                val json = JSONObject(text)
                when (json.getString("type")) {
                    "error" -> finishSession("接收端：${json.getString("message")}")
                    "ready" -> {
                        check(!state.recording)
                        val port = json.getInt("port")
                        val id = json.getString("session")
                        require(port in 1..65535 && id.matches(Regex("[0-9a-fA-F]{16}")))
                        SavedReceivers(this@MicService).save(receiver)
                        lockForRecording()
                        state = MicState(active = true, recording = true, status = "正在发送至 ${receiver.address}")
                        updateNotification()
                        main.removeCallbacks(timeout)
                        main.postDelayed(timeout, 12000)
                        Thread({
                            try {
                                sender.stream(receiver.ip, port, id) { peak, warning ->
                                    post { state = state.copy(level = if (state.muted) 0 else peak, warning = warning) }
                                }
                            } catch (e: Exception) {
                                post { finishSession("录音或发送失败：${e.message ?: e.javaClass.simpleName}") }
                            }
                        }, "LanMic-Audio").start()
                    }
                    "stats" -> if (state.recording) {
                        val stats = "缓冲 %.1f ms　收到 %d　丢包 %d　欠载 %d".format(
                            json.getDouble("bufferMs"), json.getLong("received"), json.getLong("lost"), json.getLong("underruns"))
                        state = state.copy(stats = stats)
                        main.removeCallbacks(timeout)
                        main.postDelayed(timeout, 12000)
                    }
                }
            } catch (_: Exception) {
                finishSession("处理接收端消息失败，请检查权限和版本")
            }
        }

        fun close() {
            main.removeCallbacks(timeout)
            sender.stop()
            val socket = ws
            if (socket != null && opened) {
                socket.close(1000, null)
                main.postDelayed({ socket.cancel() }, 2000)
            } else {
                socket?.cancel()
            }
            client?.dispatcher?.executorService?.shutdown()
        }
    }
}
