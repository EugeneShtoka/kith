package org.kith.shell

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.content.Context

/** What the app's notifications are now, for the Go client (cmd/kith-gio/notify_android.go). */
object Shade {
    private const val FOREGROUND_ID = 1 // GioForegroundService's
    private const val CHANNEL = "background"

    /** The tags of the app's notifications up now, a line each. */
    @JvmStatic
    fun up(ctx: Context): String = manager(ctx).activeNotifications.mapNotNull { it.tag }.joinToString("\n")

    /**
     * Moves the foreground service's notice to a channel named [name] that launchers do not
     * count in the app icon's badge, apart from the messages; false while it is not up yet.
     */
    @JvmStatic
    fun unbadge(ctx: Context, name: String): Boolean {
        val nm = manager(ctx)
        val up = nm.activeNotifications.find { it.tag == null && it.id == FOREGROUND_ID } ?: return false
        nm.createNotificationChannel(
            NotificationChannel(CHANNEL, name, NotificationManager.IMPORTANCE_LOW).apply { setShowBadge(false) },
        )
        // A group of its own, or Android bundles it with the messages.
        val moved = Notification.Builder.recoverBuilder(ctx, up.notification).setChannelId(CHANNEL).setGroup(CHANNEL)
        nm.notify(FOREGROUND_ID, moved.build())
        return true
    }

    private fun manager(ctx: Context) = ctx.getSystemService(NotificationManager::class.java)
}
