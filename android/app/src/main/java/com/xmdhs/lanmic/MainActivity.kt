package com.xmdhs.lanmic

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.media.AudioManager
import android.media.audiofx.AcousticEchoCanceler
import android.media.audiofx.AutomaticGainControl
import android.media.audiofx.NoiseSuppressor
import android.os.Build
import android.os.Bundle
import android.view.View
import android.view.ViewGroup
import android.widget.ArrayAdapter
import android.widget.CheckBox
import androidx.activity.result.contract.ActivityResultContracts
import androidx.appcompat.app.AppCompatActivity
import androidx.core.view.ViewCompat
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.isVisible
import com.google.android.material.button.MaterialButton
import com.google.android.material.dialog.MaterialAlertDialogBuilder
import com.xmdhs.lanmic.databinding.ActivityMainBinding
import com.xmdhs.lanmic.databinding.ItemSourceBinding

class MainActivity : AppCompatActivity() {
    private lateinit var ui: ActivityMainBinding
    private val savedReceivers by lazy { SavedReceivers(this) }
    private val prefs by lazy { getSharedPreferences("settings", MODE_PRIVATE) }
    private val reasons by lazy {
        val audio = requireNotNull(getSystemService(AudioManager::class.java))
        CaptureSource.entries.associateWith { it.unavailableReason(audio) }
    }
    private var source = CaptureSource.MIC
    private var discovery: Discovery? = null
    private var found = emptyMap<String, Receiver>()
    private var visible = false
    private val permission = registerForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) {
        if (hasMic()) connect() else ui.status.text = "请在系统设置中允许使用麦克风"
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        WindowCompat.setDecorFitsSystemWindows(window, false)
        ui = ActivityMainBinding.inflate(layoutInflater)
        setContentView(ui.root)
        ViewCompat.setOnApplyWindowInsetsListener(ui.root) { view, insets ->
            val safe = insets.getInsets(WindowInsetsCompat.Type.systemBars() or
                WindowInsetsCompat.Type.displayCutout() or WindowInsetsCompat.Type.ime())
            view.setPadding(safe.left, safe.top, safe.right, safe.bottom)
            insets
        }
        if (savedInstanceState == null) {
            ui.ip.setText(prefs.getString("ip", ""))
            ui.port.setText(prefs.getInt("port", 28443).toString())
            ui.modes.check(when (prefs.getString("mode", "balanced")) {
                "low" -> R.id.low
                "stable" -> R.id.stable
                else -> R.id.balanced
            })
        }
        source = CaptureSource.fromId(prefs.getInt("source", CaptureSource.MIC.id))
            .takeIf { reasons[it] == null } ?: CaptureSource.MIC
        ui.sourceCard.setOnClickListener { chooseSource() }
        fun effect(box: CheckBox, key: String, available: Boolean) {
            box.isEnabled = available
            box.isChecked = available && prefs.getBoolean(key, box.isChecked)
            if (!available) box.append("（系统未提供可控接口）")
        }
        effect(ui.agc, "agc", AutomaticGainControl.isAvailable())
        effect(ui.ns, "ns", NoiseSuppressor.isAvailable())
        effect(ui.aec, "aec", AcousticEchoCanceler.isAvailable())
        ui.connect.setOnClickListener {
            val missing = mutableListOf<String>()
            if (!hasMic()) missing.add(Manifest.permission.RECORD_AUDIO)
            if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
                missing.add(Manifest.permission.POST_NOTIFICATIONS)
            }
            if (missing.isEmpty()) connect() else permission.launch(missing.toTypedArray())
        }
        ui.mute.setOnClickListener { command(MicService.MUTE) }
        ui.stop.setOnClickListener { command(MicService.STOP) }
    }

    private fun chooseSource() {
        if (MicService.state.active) return
        val choices = object : ArrayAdapter<CaptureSource>(this, R.layout.item_source, CaptureSource.entries) {
            override fun areAllItemsEnabled() = false
            override fun isEnabled(position: Int) = reasons[getItem(position)] == null
            override fun getView(position: Int, convertView: View?, parent: ViewGroup): View {
                val row = convertView?.let { ItemSourceBinding.bind(it) }
                    ?: ItemSourceBinding.inflate(layoutInflater, parent, false)
                val item = requireNotNull(getItem(position))
                row.indicator.isChecked = item == source
                row.indicator.isEnabled = isEnabled(position)
                row.title.text = if (item == source) "${item.title} · 当前" else item.title
                row.title.isEnabled = isEnabled(position)
                row.apiName.text = item.name
                row.description.text = item.description
                row.reason.text = reasons[item]
                row.reason.isVisible = !isEnabled(position)
                return row.root
            }
        }
        MaterialAlertDialogBuilder(this)
            .setTitle("选择录音源")
            .setAdapter(choices) { _, position ->
                source = CaptureSource.entries[position]
                prefs.edit().putInt("source", source.id).apply()
                renderSource(false)
            }
            .setNegativeButton("取消", null)
            .show()
    }

    private fun renderSource(active: Boolean) {
        ui.sourceName.text = source.title
        ui.sourceDetail.text = if (active) "${source.name} · 48 kHz · 单声道" else source.description
        ui.changeSource.text = if (active) "停止后可切换" else "对比与切换  ›"
        ui.sourceCard.isClickable = !active
        ui.sourceCard.isFocusable = !active
        ui.effects.isVisible = source != CaptureSource.UNPROCESSED
    }

    private fun hasMic() = checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED

    private fun command(action: String) {
        startService(Intent(this, MicService::class.java).setAction(action))
    }

    override fun onStart() {
        super.onStart()
        visible = true
        MicService.observer = ::render
        renderSource(MicService.state.active)
        render(MicService.state)
    }

    override fun onStop() {
        visible = false
        MicService.observer = null
        stopDiscovery()
        super.onStop()
    }

    private fun render(state: MicState) {
        if (ui.setup.isVisible == state.active) renderSource(state.active)
        ui.setup.isVisible = !state.active
        ui.controls.isVisible = state.active
        ui.mute.isEnabled = state.recording
        ui.mute.text = if (state.muted) "取消静音" else "静音"
        ui.status.text = if (state.muted) "已静音 · ${state.status}" else state.status
        ui.meter.progress = state.level
        ui.stats.text = listOf(state.stats, state.warning).filter { it.isNotBlank() }.joinToString("\n")
        if (state.active) {
            stopDiscovery()
        } else if (discovery == null) {
            found = emptyMap()
            showDevices()
            ui.discovery.text = "正在搜索局域网…"
            discovery = Discovery(this) { devices, status ->
                found = devices
                ui.discovery.text = status
                showDevices()
            }.also { it.start() }
        }
    }

    private fun stopDiscovery() {
        discovery?.close()
        discovery = null
    }

    private fun showDevices() {
        ui.devices.removeAllViews()
        val saved = savedReceivers.receivers()
        (saved + found.values).distinct().forEach { receiver ->
            val name = found.entries.firstOrNull { it.value == receiver }?.key.orEmpty()
            val remembered = receiver in saved
            val button = MaterialButton(this, null, com.google.android.material.R.attr.materialButtonOutlinedStyle)
            button.text = listOf(if (remembered) "已保存" else "", name, receiver.address)
                .filter { it.isNotBlank() }.joinToString(" · ")
            button.setOnClickListener {
                ui.ip.setText(receiver.ip)
                ui.port.setText(receiver.port.toString())
            }
            if (remembered) button.setOnLongClickListener {
                MaterialAlertDialogBuilder(this).setTitle("移除地址？").setMessage(receiver.address)
                    .setNegativeButton("取消", null).setPositiveButton("移除地址") { _, _ ->
                        savedReceivers.forget(receiver)
                        showDevices()
                    }.show()
                true
            }
            ui.devices.addView(button)
        }
    }

    private fun input() = Receiver.parse(ui.ip.text.toString().trim(), ui.port.text.toString().ifBlank { "28443" })

    private fun connect() {
        if (MicService.state.active || !visible) return
        val receiver = input() ?: run {
            ui.status.text = "请输入有效的 IPv4 和端口（1–65535）"
            return
        }
        val mode = when (ui.modes.checkedRadioButtonId) {
            R.id.low -> "low"
            R.id.stable -> "stable"
            else -> "balanced"
        }
        val intent = Intent(this, MicService::class.java)
            .putExtra("ip", receiver.ip).putExtra("port", receiver.port)
            .putExtra("mode", mode).putExtra("source", source.id)
            .putExtra("agc", ui.agc.isChecked).putExtra("ns", ui.ns.isChecked).putExtra("aec", ui.aec.isChecked)
        prefs.edit().putString("ip", receiver.ip).putInt("port", receiver.port).putString("mode", mode)
            .putBoolean("agc", ui.agc.isChecked).putBoolean("ns", ui.ns.isChecked).putBoolean("aec", ui.aec.isChecked).apply()
        try {
            startForegroundService(intent)
        } catch (_: RuntimeException) {
            ui.status.text = "启动失败，请检查录音权限并保持应用在前台"
        }
    }
}
