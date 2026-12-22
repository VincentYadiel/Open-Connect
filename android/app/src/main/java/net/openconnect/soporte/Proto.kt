package net.openconnect.soporte

import org.json.JSONObject
import java.net.URI

/**
 * Protocolo con el servidor (el mismo del agente de Windows, ver docs/protocolo.md):
 * handshake por HTTP, después un WebSocket con mensajes JSON y cuadros JPEG (canal 0x01).
 * Sin dependencias de Android: se prueba en la JVM.
 */
object Proto {
    const val CHAN_VIDEO: Byte = 0x01

    /** Nombre del equipo para el servidor (letras, dígitos, - _ . y hasta 63). */
    fun hostname(model: String): String {
        val s = model.trim().replace(Regex("\\s+"), "-")
            .filter { (it in 'a'..'z') || (it in 'A'..'Z') || (it in '0'..'9') || it == '-' || it == '_' || it == '.' }
        return s.take(63).ifEmpty { "Android" }
    }

    /** Servidor válido: https://host[:puerto], sin ruta ni nada más (http solo en pruebas). */
    fun validServer(server: String, allowCleartext: Boolean): Boolean {
        val u = runCatching { URI(server) }.getOrNull() ?: return false
        val scheme = u.scheme ?: return false
        val okScheme = scheme == "https" || (allowCleartext && scheme == "http")
        return okScheme && !u.host.isNullOrEmpty() && (u.rawPath.isNullOrEmpty() || u.rawPath == "/") &&
            u.rawQuery == null && u.rawUserInfo == null && u.rawFragment == null
    }

    /** El WebSocket que da el servidor tiene que ser del mismo servidor, con TLS. */
    fun wsMatches(server: String, wsUrl: String, allowCleartext: Boolean): Boolean {
        val s = runCatching { URI(server) }.getOrNull() ?: return false
        val w = runCatching { URI(wsUrl) }.getOrNull() ?: return false
        val okScheme = w.scheme == "wss" || (allowCleartext && w.scheme == "ws")
        val port = { u: URI, def: Int -> if (u.port == -1) def else u.port }
        val sDef = if (s.scheme == "https") 443 else 80
        val wDef = if (w.scheme == "wss") 443 else 80
        return okScheme && w.host != null && w.host.equals(s.host, ignoreCase = true) &&
            port(w, wDef) == port(s, sDef) && w.rawPath == "/ws/agent" && w.rawQuery == null
    }

    fun host(server: String): String = runCatching { URI(server).host }.getOrNull() ?: server

    fun handshake(ticket: String, hostname: String, username: String): String =
        JSONObject().put("ticket", ticket).put("hostname", hostname).put("username", username)
            .put("platform", "android").toString()

    fun redeem(code: String): String =
        JSONObject().put("code", code).put("platform", "android").toString()

    fun consent(viewOnly: Boolean): String {
        val o = JSONObject().put("type", "consent").put("granted", true)
        if (viewOnly) o.put("view_only", true)
        return o.toString()
    }

    fun screen(width: Int, height: Int): String =
        JSONObject().put("type", "screen").put("width", width).put("height", height).toString()

    const val END_BY_USER = """{"type":"end","reason":"user"}"""

    sealed class Msg {
        /** Estado de la sesión; console/operator: si hay técnico mirando y quién es. */
        data class State(val state: String, val console: Boolean?, val operator: String?) : Msg()
        data class Ended(val reason: String) : Msg()
        /** Toque: down/move/up, con coordenadas 0..1 sobre la pantalla. */
        data class Touch(val kind: String, val x: Float, val y: Float, val button: Int) : Msg()
        data class Wheel(val x: Float?, val y: Float?, val dx: Float, val dy: Float) : Msg()
        data class Nav(val action: String) : Msg()
        data class Key(val down: Boolean, val code: String, val key: String) : Msg()
        object Other : Msg()
    }

    private fun unit(o: JSONObject, k: String): Float? {
        if (!o.has(k)) return null
        val v = o.optDouble(k, Double.NaN)
        return if (v.isFinite() && v >= 0.0 && v <= 1.0) v.toFloat() else null
    }

    fun parse(text: String): Msg {
        val o = runCatching { JSONObject(text) }.getOrNull() ?: return Msg.Other
        return when (o.optString("type")) {
            "state" -> Msg.State(
                o.optString("state"),
                if (o.has("console")) o.optBoolean("console") else null,
                o.optString("operator").ifEmpty { null },
            )
            "ended" -> Msg.Ended(o.optString("reason"))
            "input" -> input(o)
            else -> Msg.Other
        }
    }

    private fun input(o: JSONObject): Msg {
        when (val kind = o.optString("kind")) {
            "mousedown", "mousemove", "mouseup" -> {
                val x = unit(o, "x") ?: return Msg.Other
                val y = unit(o, "y") ?: return Msg.Other
                return Msg.Touch(kind.removePrefix("mouse"), x, y, o.optInt("button", 0))
            }
            "wheel" -> {
                val dy = o.optDouble("dy", 0.0).coerceIn(-10000.0, 10000.0)
                val dx = o.optDouble("dx", 0.0).coerceIn(-10000.0, 10000.0)
                return Msg.Wheel(unit(o, "x"), unit(o, "y"), dx.toFloat(), dy.toFloat())
            }
            "nav" -> {
                val a = o.optString("code")
                return if (a == "back" || a == "home" || a == "recents") Msg.Nav(a) else Msg.Other
            }
            "keydown", "keyup" -> {
                val code = o.optString("code")
                val key = o.optString("key")
                if (code.isEmpty() || key.isEmpty() || key.length > 32) return Msg.Other
                return Msg.Key(kind == "keydown", code, key)
            }
        }
        return Msg.Other
    }
}

/**
 * Junta los eventos de mouse de la consola (bajar, mover, soltar) en un trazo para un
 * gesto de Android. Un trazo que casi no se movió es un toque (o un toque largo).
 */
class TouchTracker {
    data class Point(val x: Float, val y: Float, val t: Long)

    private var points: MutableList<Point>? = null

    val active: Boolean get() = points != null

    fun down(x: Float, y: Float, t: Long) {
        points = mutableListOf(Point(x, y, t))
    }

    fun move(x: Float, y: Float, t: Long) {
        val p = points ?: return
        if (p.size < MAX_POINTS) p.add(Point(x, y, t)) else p[p.size - 1] = Point(x, y, t)
    }

    /** Suelta: devuelve el trazo (en píxeles si se pasan width/height) o null si no había. */
    fun up(x: Float, y: Float, t: Long): List<Point>? {
        val p = points ?: return null
        points = null
        p.add(Point(x, y, t))
        return p
    }

    fun cancel() {
        points = null
    }

    companion object {
        const val MAX_POINTS = 200

        /** ¿El trazo es un toque? (se movió menos de `slop` píxeles). */
        fun isTap(p: List<Point>, w: Int, h: Int, slop: Float): Boolean {
            val x0 = p.first().x * w
            val y0 = p.first().y * h
            return p.all { kotlin.math.hypot(it.x * w - x0, it.y * h - y0) < slop }
        }

        /** Duración del gesto en ms (entre 1 ms y 10 s). */
        fun duration(p: List<Point>): Long = (p.last().t - p.first().t).coerceIn(1, 10_000)
    }
}
