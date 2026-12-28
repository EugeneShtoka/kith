package org.kith.shell

import android.content.res.ColorStateList
import android.graphics.Color
import android.graphics.drawable.ShapeDrawable
import android.graphics.drawable.shapes.OvalShape
import android.media.MediaPlayer
import android.os.Handler
import android.os.Looper
import android.util.TypedValue
import android.view.Gravity
import android.view.SurfaceHolder
import android.view.SurfaceView
import android.view.View
import android.view.ViewGroup
import android.widget.FrameLayout
import android.widget.ImageButton
import android.widget.LinearLayout
import android.widget.SeekBar
import android.widget.TextView
import java.util.concurrent.ConcurrentLinkedQueue

/**
 * A video's picture (cmd/kith-gio/player_android.go): a SurfaceView beside Gio's own view
 * in the activity's layout, over it at a rectangle of the window in pixels, which the
 * MediaPlayer playing the video draws into. Go calls it on threads of its own; what it
 * does runs on the main one.
 *
 * In its row and fullscreen, its controls lie over the picture as Android's own views
 * (Gio draws under the picture, so it can't): play/pause in the middle, the speed at the
 * top, where it is, the seek bar, how long it is and fullscreen (or leaving it) along the
 * bottom, over a dark veil. They show while it stands still and hide as it plays; a tap,
 * which Gio sees and hands on ([tap]) so that a drag still scrolls the timeline, shows or
 * hides them. Play/pause and seeking go to the MediaPlayer at once; the speed and
 * fullscreen wait for Go, which takes them ([take]) as it reads where the video is.
 */
class Video(private val gio: View, x: Int, y: Int, w: Int, h: Int) : SurfaceHolder.Callback {
    private val main = Handler(Looper.getMainLooper())
    private var box: FrameLayout? = null // the surface, and the controls over it
    private var surface: SurfaceView? = null
    private var shown: SurfaceHolder? = null
    private var player: MediaPlayer? = null
    private var controls: Controls? = null
    private val asks = ConcurrentLinkedQueue<String>()

    init {
        main.post {
            val parent = gio.parent as? ViewGroup ?: return@post
            val b = FrameLayout(gio.context)
            surface = SurfaceView(gio.context).apply {
                setZOrderMediaOverlay(true) // over Gio's SurfaceView, which draws the rest
                holder.addCallback(this@Video)
                b.addView(this, FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT))
            }
            parent.addView(b, at(x, y, w, h))
            box = b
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
        main.post { box?.layoutParams = at(x, y, w, h) }
    }

    /** Lays the controls over the picture: [mode] 1 in its row, 2 fullscreen; 0 takes them off. */
    fun overlay(mode: Int) {
        main.post {
            controls?.remove()
            controls = null
            val b = box
            if (mode != 0 && b != null) controls = Controls(b, mode == 2)
        }
    }

    /** A tap on the picture, which Gio saw: shows the controls, or hides them. */
    fun tap() {
        main.post { controls?.flip() }
    }

    /** What the controls asked of Go since it last took them: "speed", "full", comma-separated. */
    fun take(): String = generateSequence { asks.poll() }.joinToString(",")

    fun close() {
        main.post {
            controls?.remove()
            controls = null
            show(null)
            player = null
            box?.let { (it.parent as? ViewGroup)?.removeView(it) }
            box = null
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

    /** The controls, over [parent], larger [full]screen: built, shown and read on the main thread. */
    private inner class Controls(private val parent: ViewGroup, private val full: Boolean) {
        private val ctx = parent.context
        private val root = FrameLayout(ctx)
        private val toggle = icon(R.drawable.video_play, if (full) 64 else 48)
        private val at = label("0:00")
        private val length = label("0:00")
        private val speed = label("1×")
        // A thin white line, its rest faint, and a small white ball: the picture comes first.
        private val seek = SeekBar(ctx).apply {
            max = 1000
            maxHeight = dp(2)
            minHeight = dp(2)
            progressTintList = ColorStateList.valueOf(Color.WHITE)
            progressBackgroundTintList = ColorStateList.valueOf(Color.argb(0x4d, 0xff, 0xff, 0xff))
            thumb = ShapeDrawable(OvalShape()).apply {
                intrinsicWidth = dp(10)
                intrinsicHeight = dp(10)
                paint.color = Color.WHITE
            }
        }
        private val parts = mutableListOf<View>()
        private var shown = true
        private var playing = false
        private var dragging = false
        private val tick = object : Runnable {
            override fun run() {
                read()
                main.postDelayed(this, 250)
            }
        }

        init {
            toggle.setOnClickListener { playOrPause() }
            speed.setOnClickListener { asks.add("speed") }
            val fullscreen = icon(if (full) R.drawable.video_fullscreen_exit else R.drawable.video_fullscreen, if (full) 32 else 28)
                .apply { setOnClickListener { asks.add("full") } }
            seek.setOnSeekBarChangeListener(object : SeekBar.OnSeekBarChangeListener {
                override fun onProgressChanged(bar: SeekBar, progress: Int, fromUser: Boolean) {
                    if (fromUser) at.text = clock(progress.toLong() * duration() / 1000)
                }

                override fun onStartTrackingTouch(bar: SeekBar) {
                    dragging = true
                }

                override fun onStopTrackingTouch(bar: SeekBar) {
                    dragging = false
                    val mp = player ?: return
                    tryMp { mp.seekTo(bar.progress.toLong() * duration() / 1000, MediaPlayer.SEEK_CLOSEST) }
                }
            })
            val pad = dp(if (full) 16 else 4)
            val top = LinearLayout(ctx).apply {
                gravity = Gravity.END or Gravity.CENTER_VERTICAL
                setPadding(pad, pad, pad, 0)
                addView(speed)
            }
            val bottom = LinearLayout(ctx).apply {
                gravity = Gravity.CENTER_VERTICAL
                setPadding(pad, 0, pad, pad)
                addView(at)
                addView(seek, LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f))
                addView(length)
                addView(fullscreen)
            }
            root.addView(top, FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT, Gravity.TOP))
            root.addView(toggle, FrameLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT, Gravity.CENTER))
            root.addView(bottom, FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT, Gravity.BOTTOM))
            parts += listOf(top, toggle, bottom)
            parent.addView(root, FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT))
            read()
            show(!playing) // standing still, they show; playing, they wait for a tap
            main.postDelayed(tick, 250)
        }

        fun flip() = show(!shown)

        fun remove() {
            main.removeCallbacks(tick)
            parent.removeView(root)
        }

        // playOrPause pauses, keeping the controls, or plays (from the start again after
        // the end), hiding them.
        private fun playOrPause() {
            val mp = player ?: return
            tryMp {
                if (mp.isPlaying) {
                    mp.pause()
                } else {
                    mp.start()
                    show(false)
                }
            }
            read()
        }

        // read follows the player: where it is, how long, its speed, and whether it plays;
        // the controls come back when it stops (paused elsewhere, or at its end).
        private fun read() {
            val mp = player ?: return
            tryMp {
                val was = playing
                playing = mp.isPlaying
                val end = mp.duration.toLong()
                length.text = clock(end)
                if (!dragging) {
                    val now = mp.currentPosition.toLong()
                    at.text = clock(now)
                    seek.progress = if (end > 0) (now * 1000 / end).toInt() else 0
                }
                val now = mp.playbackParams.speed
                if (now > 0) speed.text = "%s×".format(now.toString().removeSuffix(".0")) // paused, it reads 0: keep what it played at
                toggle.setImageResource(if (playing) R.drawable.video_pause else R.drawable.video_play)
                if (was && !playing) show(true)
            }
        }

        private fun show(on: Boolean) {
            shown = on
            root.setBackgroundColor(if (on) Color.argb(0x66, 0, 0, 0) else Color.TRANSPARENT)
            for (v in parts) v.visibility = if (on) View.VISIBLE else View.GONE
        }

        private fun duration(): Long = player?.let { mp -> tryMp { mp.duration.toLong() } } ?: 0L

        private fun icon(res: Int, size: Int) = ImageButton(ctx).apply {
            setImageResource(res)
            background = null
            scaleType = android.widget.ImageView.ScaleType.FIT_CENTER
            layoutParams = ViewGroup.LayoutParams(dp(size), dp(size))
            minimumWidth = dp(size)
            minimumHeight = dp(size)
            setPadding(0, 0, 0, 0)
        }

        private fun label(text: String) = TextView(ctx).apply {
            this.text = text
            setTextColor(Color.WHITE)
            setTextSize(TypedValue.COMPLEX_UNIT_SP, if (full) 16f else 13f)
            val pad = dp(if (full) 8 else 4)
            setPadding(pad, pad, pad, pad)
        }

        private fun dp(v: Int) = TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_DIP, v.toFloat(), ctx.resources.displayMetrics).toInt()
    }
}

// tryMp runs f on a MediaPlayer that Go may have released meanwhile, which then refuses.
private inline fun <T> tryMp(f: () -> T): T? =
    try {
        f()
    } catch (_: IllegalStateException) {
        null
    }

// clock is ms as m:ss, or h:mm:ss from an hour.
private fun clock(ms: Long): String {
    val s = ms / 1000
    return if (s >= 3600) "%d:%02d:%02d".format(s / 3600, s / 60 % 60, s % 60) else "%d:%02d".format(s / 60, s % 60)
}
