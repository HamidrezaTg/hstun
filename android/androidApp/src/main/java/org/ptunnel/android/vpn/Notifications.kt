package org.ptunnel.android.vpn

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import androidx.core.app.NotificationCompat
import org.ptunnel.android.R
import org.ptunnel.shared.core.Phase
import org.ptunnel.shared.core.Status
import org.ptunnel.android.ui.MainActivity
import org.ptunnel.shared.data.Store

object Notifications {
    const val CHANNEL = "tunnel"
    const val ID = 1

    fun channel(ctx: Context) {
        if (Build.VERSION.SDK_INT >= 26) {
            val nm = ctx.getSystemService(NotificationManager::class.java)
            nm.createNotificationChannel(NotificationChannel(CHANNEL, ctx.getString(R.string.channel_tunnel), NotificationManager.IMPORTANCE_LOW))
        }
    }

    fun build(ctx: Context, s: Status, profileName: String, stopAction: String, service: Class<*>): Notification {
        val open = PendingIntent.getActivity(ctx, 0, Intent(ctx, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE)
        val stop = PendingIntent.getService(ctx, 1, Intent(ctx, service).setAction(stopAction), PendingIntent.FLAG_IMMUTABLE)
        val text = when (s.phase) {
            // pool mode: "2 servers active"
            Phase.CONNECTED -> s.pool?.let { ctx.getString(R.string.notif_pool_active, it.hot) } ?: ctx.getString(R.string.notif_connected, s.carrier, s.sessions)
            Phase.FAILED -> s.error ?: ctx.getString(R.string.state_failed)
            else -> if (s.switchingTo != null) ctx.getString(R.string.notif_switching, s.switchingTo) else ctx.getString(R.string.state_connecting)
        }
        val b = NotificationCompat.Builder(ctx, CHANNEL)
            .setSmallIcon(R.drawable.ic_tile)
            .setContentTitle(profileName)
            .setContentText(text)
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setContentIntent(open)
            .addAction(0, ctx.getString(R.string.disconnect), stop)
        // "Switch": the next profile with the same mode (SwitchReceiver); only when there is another one to switch to
        val current = Store.profiles.value.firstOrNull { it.id == s.profileId }
        if (Store.profiles.value.count { current == null || it.mode == current.mode } > 1) {
            val sw = PendingIntent.getBroadcast(
                ctx, 2, Intent(ctx, SwitchReceiver::class.java).setAction(SwitchReceiver.ACTION), PendingIntent.FLAG_IMMUTABLE,
            )
            b.addAction(0, ctx.getString(R.string.notif_switch), sw)
        }
        return b.build()
    }

    /** startForeground with the type the manifest declares (types exist from Android 10, these two from 14). */
    fun foreground(service: Service, n: Notification, type: Int) {
        if (Build.VERSION.SDK_INT >= 34) service.startForeground(ID, n, type) else service.startForeground(ID, n)
    }

    val TYPE_VPN = if (Build.VERSION.SDK_INT >= 34) ServiceInfo.FOREGROUND_SERVICE_TYPE_SYSTEM_EXEMPTED else 0
    val TYPE_PROXY = if (Build.VERSION.SDK_INT >= 34) ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE else 0
}
