package net.openconnect.soporte

import android.os.Handler
import android.os.Looper
import java.util.concurrent.CopyOnWriteArraySet

/** Estado de la sesión, para la pantalla de la app (el servicio lo actualiza). */
object Session {
    enum class Phase { IDLE, CONNECTING, WAITING, ACTIVE, ENDED }

    @Volatile var phase = Phase.IDLE
        private set
    @Volatile var operator: String? = null
        private set
    @Volatile var viewOnly = true
        private set
    /** Por qué terminó (texto para el usuario). */
    @Volatile var message: String? = null
        private set

    private val main = Handler(Looper.getMainLooper())
    private val listeners = CopyOnWriteArraySet<() -> Unit>()

    fun listen(l: () -> Unit) { listeners.add(l) }
    fun unlisten(l: () -> Unit) { listeners.remove(l) }

    fun set(phase: Phase, operator: String? = this.operator, viewOnly: Boolean = this.viewOnly, message: String? = null) {
        this.phase = phase
        this.operator = operator
        this.viewOnly = viewOnly
        this.message = message
        main.post { listeners.forEach { it() } }
    }
}
