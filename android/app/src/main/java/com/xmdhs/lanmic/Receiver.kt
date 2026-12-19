package com.xmdhs.lanmic

import android.content.Context
import okhttp3.OkHttpClient
import java.net.Proxy
import java.util.concurrent.TimeUnit

data class Receiver(val ip: String, val port: Int) {
    val address get() = "$ip:$port"

    companion object {
        fun parse(ip: String, port: String): Receiver? {
            val parts = ip.split('.')
            if (parts.size != 4 || parts.any {
                    it.toIntOrNull()?.let { n -> n in 0..255 && n.toString() == it } != true
                }) return null
            val number = port.toIntOrNull()?.takeIf { it in 1..65535 } ?: return null
            return Receiver(ip, number)
        }
    }
}

class SavedReceivers(context: Context) {
    private val prefs = context.getSharedPreferences("receivers", Context.MODE_PRIVATE)
    fun receivers() = prefs.all.keys.mapNotNull {
        Receiver.parse(it.substringBefore(':'), it.substringAfter(':'))
    }
    fun save(receiver: Receiver) = prefs.edit().putBoolean(receiver.address, true).apply()
    fun forget(receiver: Receiver) = prefs.edit().remove(receiver.address).apply()
}

fun controlClient() = OkHttpClient.Builder()
    .proxy(Proxy.NO_PROXY)
    .followRedirects(false)
    .retryOnConnectionFailure(false)
    .connectTimeout(5, TimeUnit.SECONDS)
    .pingInterval(10, TimeUnit.SECONDS)
    .build()
