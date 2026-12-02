package org.ptunnel.android.data

import android.content.Context
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.net.wifi.WifiManager
import android.telephony.TelephonyManager
import java.security.MessageDigest

/**
 * Names the network the phone is on, for the Cloudflare edge lists that are kept per network (clean addresses differ between ISPs):
 * "wifi:<8 hex of a hash of the SSID>" (when Android shows the SSID; else of the router's address), "cell:<carrier name>", "eth", or
 * "default". The underlying network is looked at, not our own VPN. Neither the SSID nor the router's address is kept in the clear.
 */
class NetworkName(private val ctx: Context) : () -> String {
    override fun invoke(): String {
        val cm = ctx.getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager
        val best = cm.allNetworks.mapNotNull { n -> cm.getNetworkCapabilities(n)?.let { n to it } }
            .filter { (_, c) -> c.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET) && !c.hasTransport(NetworkCapabilities.TRANSPORT_VPN) }
            .sortedByDescending { (_, c) -> c.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED) }
            .firstOrNull() ?: return "default"
        val (net, caps) = best
        return when {
            caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) -> {
                val ssid = runCatching {
                    @Suppress("DEPRECATION")
                    (ctx.applicationContext.getSystemService(Context.WIFI_SERVICE) as WifiManager).connectionInfo?.ssid
                }.getOrNull()?.trim('"')?.takeIf { it.isNotBlank() && it != "<unknown ssid>" }
                val gateway = cm.getLinkProperties(net)?.routes?.firstOrNull { it.isDefaultRoute }?.gateway?.hostAddress
                "wifi:" + hash(ssid ?: gateway ?: "unknown")
            }
            caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) -> {
                val name = runCatching { (ctx.getSystemService(Context.TELEPHONY_SERVICE) as TelephonyManager).networkOperatorName }.getOrNull()
                "cell:" + (name?.trim()?.lowercase()?.takeIf { it.isNotEmpty() } ?: "unknown")
            }
            caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET) -> "eth"
            else -> "default"
        }
    }

    private fun hash(s: String): String = MessageDigest.getInstance("SHA-256").digest(("ptunnel-net\u0000$s").toByteArray()).take(4).joinToString("") { "%02x".format(it) }
}
