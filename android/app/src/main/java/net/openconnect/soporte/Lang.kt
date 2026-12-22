package net.openconnect.soporte

import java.util.Locale

/** Idioma de la app: español si el teléfono está en español; si no, inglés. */
object L {
    val es: Boolean get() = Locale.getDefault().language == "es"

    fun t(es: String, en: String): String = if (this.es) es else en
}
