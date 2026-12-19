package com.xmdhs.lanmic

import android.content.Context
import android.net.nsd.NsdManager
import android.net.nsd.NsdServiceInfo
import android.net.wifi.WifiManager
import android.os.Build
import android.os.Handler
import android.os.Looper
import java.net.Inet4Address
import java.util.ArrayDeque

@Suppress("DEPRECATION") // resolveService is required before API 34.
class Discovery(context: Context, private val update: (Map<String, Receiver>, String) -> Unit) :
    NsdManager.DiscoveryListener {
    private val nsd = requireNotNull(context.getSystemService(NsdManager::class.java))
    private val multicast = context.applicationContext.getSystemService(WifiManager::class.java)
        ?.createMulticastLock("lanmic:discovery")
    private val main = Handler(Looper.getMainLooper())
    private val devices = linkedMapOf<String, Receiver>()
    private val pending = ArrayDeque<NsdServiceInfo>()
    private var resolving: NsdServiceInfo? = null
    private var closed = false

    fun start() {
        runCatching { multicast?.acquire() }
        try {
            nsd.discoverServices("_lanmic._tcp.", NsdManager.PROTOCOL_DNS_SD, this)
        } catch (_: RuntimeException) {
            failed()
        }
    }

    fun close() {
        if (closed) return
        closed = true
        runCatching { nsd.stopServiceDiscovery(this) }
        if (multicast?.isHeld == true) multicast.release()
    }

    private fun failed() {
        if (!closed) update(emptyMap(), "搜索失败，请手动输入地址")
        close()
    }

    override fun onDiscoveryStarted(type: String) = Unit
    override fun onDiscoveryStopped(type: String) = Unit
    override fun onStopDiscoveryFailed(type: String, error: Int) = Unit
    override fun onStartDiscoveryFailed(type: String, error: Int) {
        main.post { failed() }
    }
    override fun onServiceFound(info: NsdServiceInfo) {
        main.post {
            if (closed) return@post
            pending.add(info)
            resolveNext()
        }
    }
    override fun onServiceLost(info: NsdServiceInfo) {
        main.post {
            if (closed) return@post
            val name = info.serviceName
            pending.removeAll { it.serviceName == name }
            if (resolving?.serviceName == name) resolving = null
            devices.remove(name)
            report()
        }
    }

    private var busy = false
    private fun resolveNext() {
        if (busy || closed) return
        val request = pending.poll() ?: return
        resolving = request
        busy = true
        val listener = object : NsdManager.ResolveListener {
            override fun onResolveFailed(info: NsdServiceInfo, code: Int) = finish(null)
            override fun onServiceResolved(info: NsdServiceInfo) = finish(info)
            fun finish(info: NsdServiceInfo?) {
                main.post {
                    if (closed) return@post
                    if (resolving === request && info != null) {
                        val host = if (Build.VERSION.SDK_INT >= 34) {
                            info.hostAddresses.firstOrNull { it is Inet4Address }
                        } else info.host as? Inet4Address
                        host?.hostAddress?.let { Receiver.parse(it, info.port.toString()) }
                            ?.let { devices[request.serviceName] = it }
                    }
                    report()
                    busy = false
                    resolving = null
                    resolveNext()
                }
            }
        }
        try {
            nsd.resolveService(request, listener)
        } catch (_: RuntimeException) {
            listener.finish(null)
        }
    }

    private fun report() = update(devices.toMap(), if (devices.isEmpty()) "未发现接收端，可手动输入" else "点击地址填入连接信息")
}
