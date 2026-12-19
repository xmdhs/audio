package com.xmdhs.lanmic

import android.annotation.SuppressLint
import android.media.AudioFormat
import android.media.AudioRecord
import android.media.audiofx.AcousticEchoCanceler
import android.media.audiofx.AudioEffect
import android.media.audiofx.AutomaticGainControl
import android.media.audiofx.NoiseSuppressor
import android.os.Process
import java.net.DatagramPacket
import java.net.DatagramSocket
import java.net.InetAddress
import java.nio.ByteBuffer
import java.nio.ByteOrder
import kotlin.math.abs

private const val RATE = 48000
private const val SAMPLES = 480
private const val FRAME_BYTES = SAMPLES * 2
private const val HEADER_BYTES = 24

data class Effects(val agc: Boolean, val ns: Boolean, val aec: Boolean)

internal class Packetizer(session: String) {
    private val packet = ByteBuffer.allocate(HEADER_BYTES + FRAME_BYTES)
    private var seq = 0L

    init {
        require(session.matches(Regex("[0-9a-fA-F]{16}")))
        val id = session.chunked(2).map { it.toInt(16).toByte() }.toByteArray()
        packet.putInt(0, 0x4c4d4332) // LMC2，网络字节序
        packet.position(12)
        packet.put(id).putShort(SAMPLES.toShort()).putShort(0)
    }

    fun pack(pcm: ByteArray): ByteArray {
        check(seq <= 0xffffffffL) { "会话已达上限，请重新连接" }
        val n = seq++.toInt()
        packet.putInt(4, n).putInt(8, n * SAMPLES)
        pcm.copyInto(packet.array(), HEADER_BYTES)
        return packet.array()
    }
}

class AudioSender(private val effects: Effects, private val source: CaptureSource) {
    @Volatile var muted = false
    @Volatile private var stopped = false
    @Volatile private var socket: DatagramSocket? = null
    private val recorderLock = Any()
    private var recording: AudioRecord? = null

    fun stop() {
        stopped = true
        // A device driver may stall a blocking read. Stop off the UI thread and
        // serialize native stop/release, leaving ownership with the capture loop.
        Thread({
            socket?.close()
            synchronized(recorderLock) { runCatching { recording?.stop() } }
        }, "LanMic-Stop").start()
    }

    @SuppressLint("MissingPermission") // Checked by MainActivity before starting the microphone service.
    fun stream(ip: String, port: Int, session: String, report: (Int, String) -> Unit) {
        Process.setThreadPriority(Process.THREAD_PRIORITY_AUDIO)
        val encoder = Packetizer(session)
        val channel = AudioFormat.CHANNEL_IN_MONO
        val format = AudioFormat.ENCODING_PCM_16BIT
        val minimum = AudioRecord.getMinBufferSize(RATE, channel, format)
        check(minimum > 0) { "设备不支持 48 kHz 单声道录音" }
        val recorder = AudioRecord(source.id, RATE, channel, format,
            maxOf(minimum * 2, FRAME_BYTES * 4))
        val active = mutableListOf<AudioEffect>()
        val warnings = mutableListOf<String>()
        fun configure(name: String, enabled: Boolean, create: (Int) -> AudioEffect?) {
            val ok = runCatching {
                val effect = create(recorder.audioSessionId) ?: return@runCatching !enabled
                active.add(effect)
                effect.setEnabled(enabled) == AudioEffect.SUCCESS && effect.enabled == enabled
            }.getOrDefault(!enabled)
            if (!ok) warnings.add(name)
        }
        try {
            check(recorder.state == AudioRecord.STATE_INITIALIZED) { "${source.title}无法以 48 kHz 录音，请切换录音源" }
            if (source != CaptureSource.UNPROCESSED) {
                configure("自动增益", effects.agc, AutomaticGainControl::create)
                configure("降噪", effects.ns, NoiseSuppressor::create)
                configure("回声消除", effects.aec, AcousticEchoCanceler::create)
            }
            val warning = if (warnings.isEmpty()) "" else "未能设置：${warnings.joinToString("、")}"
            DatagramSocket().use { udp ->
                socket = udp
                if (stopped) return
                udp.connect(InetAddress.getByName(ip), port)
                val samples = ShortArray(SAMPLES)
                val pcm = ByteBuffer.allocate(FRAME_BYTES).order(ByteOrder.LITTLE_ENDIAN)
                val shorts = pcm.asShortBuffer()
                val packet = DatagramPacket(ByteArray(0), 0)
                synchronized(recorderLock) {
                    if (stopped) return
                    recorder.startRecording()
                    recording = recorder
                    check(recorder.recordingState == AudioRecord.RECORDSTATE_RECORDING) { "无法启动录音" }
                }
                var count = 0
                var peak = 0
                while (!stopped) {
                    var offset = 0
                    while (offset < SAMPLES && !stopped) {
                        val read = recorder.read(samples, offset, SAMPLES - offset, AudioRecord.READ_BLOCKING)
                        check(read > 0) { "录音中断 ($read)" }
                        offset += read
                    }
                    if (stopped) break
                    if (muted) samples.fill(0)
                    for (sample in samples) peak = maxOf(peak, abs(sample.toInt()))
                    shorts.position(0)
                    shorts.put(samples)
                    packet.data = encoder.pack(pcm.array())
                    udp.send(packet)
                    if (++count == 10) {
                        report(peak * 100 / 32768, warning)
                        peak = 0
                        count = 0
                    }
                }
            }
        } finally {
            socket = null
            synchronized(recorderLock) {
                recording = null
                runCatching { recorder.stop() }
                active.forEach { runCatching { it.release() } }
                recorder.release()
            }
        }
    }
}
