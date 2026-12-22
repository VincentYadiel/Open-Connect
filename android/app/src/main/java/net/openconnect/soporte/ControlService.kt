package net.openconnect.soporte

import android.accessibilityservice.AccessibilityService
import android.accessibilityservice.GestureDescription
import android.content.ComponentName
import android.content.Context
import android.graphics.Path
import android.hardware.display.DisplayManager
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.provider.Settings
import android.util.DisplayMetrics
import android.view.Display
import android.view.accessibility.AccessibilityEvent
import android.view.accessibility.AccessibilityNodeInfo

/**
 * Control del técnico: convierte el mouse de la consola en toques y deslizamientos
 * (gestos de accesibilidad), los botones Atrás/Inicio/Recientes en acciones globales y
 * el teclado en texto del campo que tenga el foco. Solo actúa durante una sesión en la
 * que el cliente eligió «Permitir control» (ShareService no le pasa nada si no).
 */
class ControlService : AccessibilityService() {
    companion object {
        @Volatile var instance: ControlService? = null
            private set

        /** ¿El usuario activó el servicio en Ajustes › Accesibilidad? */
        fun isEnabled(ctx: Context): Boolean {
            val me = ComponentName(ctx, ControlService::class.java).flattenToString()
            val list = Settings.Secure.getString(ctx.contentResolver, Settings.Secure.ENABLED_ACCESSIBILITY_SERVICES) ?: return false
            return list.split(':').any { it.equals(me, ignoreCase = true) }
        }

        private const val SLOP_PX = 24f
        private const val TAP_MS = 60L
        private const val LONG_PRESS_MS = 600L
    }

    private val main = Handler(Looper.getMainLooper())
    private val tracker = TouchTracker()

    override fun onServiceConnected() {
        instance = this
    }

    override fun onUnbind(intent: android.content.Intent?): Boolean {
        instance = null
        return super.onUnbind(intent)
    }

    override fun onDestroy() {
        instance = null
        super.onDestroy()
    }

    override fun onAccessibilityEvent(event: AccessibilityEvent?) {}

    override fun onInterrupt() {}

    fun cancel() {
        main.post { tracker.cancel() }
    }

    /** Llega desde el hilo de la conexión: se atiende en el principal. */
    fun handle(m: Proto.Msg) {
        main.post { apply(m) }
    }

    @Suppress("DEPRECATION")
    private fun screen(): Pair<Int, Int> {
        val dm = DisplayMetrics()
        getSystemService(DisplayManager::class.java).getDisplay(Display.DEFAULT_DISPLAY).getRealMetrics(dm)
        return dm.widthPixels to dm.heightPixels
    }

    private fun apply(m: Proto.Msg) {
        val now = SystemClock.uptimeMillis()
        when (m) {
            is Proto.Msg.Touch -> when {
                // Clic derecho: Atrás (como en otros programas de soporte).
                m.button == 2 -> if (m.kind == "down") performGlobalAction(GLOBAL_ACTION_BACK)
                m.button != 0 -> {}
                m.kind == "down" -> tracker.down(m.x, m.y, now)
                m.kind == "move" -> tracker.move(m.x, m.y, now)
                m.kind == "up" -> tracker.up(m.x, m.y, now)?.let { stroke(it) }
            }
            is Proto.Msg.Wheel -> swipe(m)
            is Proto.Msg.Nav -> performGlobalAction(
                when (m.action) {
                    "back" -> GLOBAL_ACTION_BACK
                    "home" -> GLOBAL_ACTION_HOME
                    else -> GLOBAL_ACTION_RECENTS
                },
            )
            is Proto.Msg.Key -> if (m.down) key(m)
            else -> {}
        }
    }

    private fun stroke(p: List<TouchTracker.Point>) {
        val (w, h) = screen()
        val path = Path()
        val duration: Long
        if (TouchTracker.isTap(p, w, h, SLOP_PX)) {
            path.moveTo(p.first().x * w, p.first().y * h)
            val held = TouchTracker.duration(p)
            duration = if (held >= LONG_PRESS_MS) held.coerceAtMost(3000) else TAP_MS
        } else {
            path.moveTo(p.first().x * w, p.first().y * h)
            for (pt in p.drop(1)) path.lineTo(pt.x * w, pt.y * h)
            duration = TouchTracker.duration(p).coerceIn(80, 5000)
        }
        dispatch(path, duration)
    }

    /** Rueda del mouse: deslizar (rueda hacia abajo = el contenido sube). */
    private fun swipe(m: Proto.Msg.Wheel) {
        val (w, h) = screen()
        val x = (m.x ?: 0.5f) * w
        val y = (m.y ?: 0.5f) * h
        val dist = (kotlin.math.abs(m.dy) / 120f * 0.25f * h).coerceIn(60f, 0.6f * h)
        val dir = if (m.dy > 0) -1 else 1
        val y2 = (y + dir * dist).coerceIn(1f, h - 1f)
        if (m.dy == 0f) return
        val path = Path().apply {
            moveTo(x, y)
            lineTo(x, y2)
        }
        dispatch(path, 180)
    }

    private fun dispatch(path: Path, duration: Long) {
        val g = GestureDescription.Builder().addStroke(GestureDescription.StrokeDescription(path, 0, duration)).build()
        dispatchGesture(g, null, null)
    }

    /** Teclado: escribe en el campo con foco (letras, Borrar, Enter). */
    private fun key(m: Proto.Msg.Key) {
        val node = rootInActiveWindow?.findFocus(AccessibilityNodeInfo.FOCUS_INPUT) ?: return
        if (!node.isEditable) return
        val cur = if (node.isShowingHintText) "" else node.text?.toString().orEmpty()
        val next = when {
            m.code == "Backspace" -> cur.dropLast(1)
            m.code == "Enter" || m.code == "NumpadEnter" -> {
                node.performAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_IME_ENTER.id)
                return
            }
            m.key.codePointCount(0, m.key.length) == 1 -> cur + m.key
            else -> return
        }
        val args = Bundle().apply {
            putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, next)
        }
        node.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT, args)
        val sel = Bundle().apply {
            putInt(AccessibilityNodeInfo.ACTION_ARGUMENT_SELECTION_START_INT, next.length)
            putInt(AccessibilityNodeInfo.ACTION_ARGUMENT_SELECTION_END_INT, next.length)
        }
        node.performAction(AccessibilityNodeInfo.ACTION_SET_SELECTION, sel)
    }
}
