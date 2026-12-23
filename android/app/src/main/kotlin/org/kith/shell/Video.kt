package org.kith.shell

import android.media.MediaPlayer
import android.os.Handler
import android.os.Looper
import android.view.Gravity
import android.view.SurfaceHolder
import android.view.SurfaceView
import android.view.View
import android.view.ViewGroup
import android.widget.FrameLayout

/**
 * A video's picture (cmd/kith-gio/player_android.go): a SurfaceView beside Gio's own view
 * in the activity's layout, over it at a rectangle of the window in pixels, which the
 * MediaPlayer playing the video draws into. Go calls it on threads of its own; what it
 * does runs on the main one.
 */
class Video(private val gio: View, x: Int, y: Int, w: Int, h: Int) : SurfaceHolder.Callback {
    private val main = Handler(Looper.getMainLooper())
    private var surface: SurfaceView? = null
    private var shown: SurfaceHolder? = null
    private var player: MediaPlayer? = null

    init {
        main.post {
            val parent = gio.parent as? ViewGroup ?: return@post
            surface = SurfaceView(gio.context).apply {
                setZOrderMediaOverlay(true) // over Gio's SurfaceView, which draws the rest
                holder.addCallback(this@Video)
                parent.addView(this, at(x, y, w, h))
            }
        }
    }

    /** Draws [mp]'s picture here, from when the surface is there. */
    fun play(mp: MediaPlayer) {
        main.post {
            player = mp
            shown?.let { show(it) }
        }
    }

    fun move(x: Int, y: Int, w: Int, h: Int) {
        main.post { surface?.layoutParams = at(x, y, w, h) }
    }

    fun close() {
        main.post {
            show(null)
            player = null
            surface?.let { (it.parent as? ViewGroup)?.removeView(it) }
            surface = null
        }
    }

    override fun surfaceCreated(holder: SurfaceHolder) {
        shown = holder
        show(holder)
    }

    override fun surfaceChanged(holder: SurfaceHolder, format: Int, width: Int, height: Int) {}

    // The surface goes when the app goes to the background, and comes back with it.
    override fun surfaceDestroyed(holder: SurfaceHolder) {
        shown = null
        show(null)
    }

    // show hands the player the surface, or takes it back; Go may have released the
    // player already, which then refuses.
    private fun show(holder: SurfaceHolder?) {
        try {
            player?.setDisplay(holder)
        } catch (_: IllegalStateException) {
        }
    }

    private fun at(x: Int, y: Int, w: Int, h: Int) =
        FrameLayout.LayoutParams(w, h).apply {
            gravity = Gravity.TOP or Gravity.START
            leftMargin = x
            topMargin = y
        }
}
