package com.xmdhs.lanmic

import android.media.AudioManager
import android.media.MediaRecorder.AudioSource
import android.os.Build

// 这里选择的是系统采集策略，不是指定某个物理麦克风。
enum class CaptureSource(val id: Int, val title: String, val description: String) {
    MIC(AudioSource.MIC, "标准麦克风",
        "日常人声、桌面会议的起点。使用厂商的通用麦克风配置，不保证关闭系统处理。"),
    DEFAULT(AudioSource.DEFAULT, "系统默认",
        "由系统选择采集策略，可能与标准麦克风相同。外接耳机或其他模式异常时可试。"),
    CAMCORDER(AudioSource.CAMCORDER, "视频录音",
        "适合尝试远距离收音。可能偏向摄像头方向，试着将手机正面和背面分别朝向说话者。不会开启摄像头。"),
    VOICE_RECOGNITION(AudioSource.VOICE_RECOGNITION, "语音识别",
        "面向清晰语音，通常减少自动处理。出现吞字、音量忽大忽小时可试，建议先关闭下方音效。"),
    VOICE_COMMUNICATION(AudioSource.VOICE_COMMUNICATION, "语音通话",
        "适合近讲、通话和嘈杂环境。系统可能启用回声消除、降噪或增益，远处轻声可能被削弱。"),
    UNPROCESSED(AudioSource.UNPROCESSED, "原始音频",
        "适合乐器、环境音和后期处理。尽量保留原始动态，音量可能偏低。此模式不添加应用音效。"),
    VOICE_PERFORMANCE(AudioSource.VOICE_PERFORMANCE, "实时演唱",
        "面向演唱、实时监听，系统会尝试减小采集延迟。不会改变网络缓冲，也不会开启耳返。");

    fun unavailableReason(audio: AudioManager): String? = when {
        this == VOICE_PERFORMANCE && Build.VERSION.SDK_INT < 29 -> "需要 Android 10 或更高版本"
        this == UNPROCESSED && !audio.getProperty(AudioManager.PROPERTY_SUPPORT_AUDIO_SOURCE_UNPROCESSED).toBoolean() ->
            "系统未声明支持原始录音"
        else -> null
    }

    companion object {
        fun fromId(id: Int) = entries.firstOrNull { it.id == id } ?: MIC
    }
}
