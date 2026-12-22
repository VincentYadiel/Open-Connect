package net.openconnect.soporte

import android.Manifest
import android.app.Activity
import android.content.Intent
import android.content.pm.PackageManager
import android.graphics.Color
import android.graphics.Typeface
import android.media.projection.MediaProjectionConfig
import android.media.projection.MediaProjectionManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.provider.Settings
import android.text.InputType
import android.view.Gravity
import android.view.View
import android.widget.Button
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import org.json.JSONObject

/**
 * Pantalla de la app. La abre la página de soporte con un enlace (servidor, ticket de un
 * solo uso y nombre de la marca) o el usuario desde el ícono (con un código, si ya se
 * conectó antes a ese servidor). El cliente elige «Solo ver» o «Permitir control».
 */
class MainActivity : Activity() {
    private data class Link(val server: String, val ticket: String, val brand: String)

    private var link: Link? = null
    private var waitingControl = false
    private var note: String? = null
    private lateinit var root: LinearLayout
    private val onSession: () -> Unit = { render() }

    companion object {
        private const val REQ_CAPTURE = 1
        private const val REQ_NOTIFY = 2
        private const val PREFS = "app"
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        root = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(dp(24), dp(40), dp(24), dp(24))
        }
        setContentView(ScrollView(this).apply { addView(root) })
        if (Build.VERSION.SDK_INT >= 33 &&
            checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) {
            requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS), REQ_NOTIFY)
        }
        readLink(intent)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        readLink(intent)
        render()
    }

    override fun onResume() {
        super.onResume()
        Session.listen(onSession)
        // Vuelve de Ajustes › Accesibilidad: si ya activó el control, sigue.
        if (waitingControl && ControlService.isEnabled(this)) {
            waitingControl = false
            askCapture(viewOnly = false)
        }
        render()
    }

    override fun onPause() {
        Session.unlisten(onSession)
        super.onPause()
    }

    private fun readLink(i: Intent?) {
        val server = i?.getStringExtra("server").orEmpty().trimEnd('/')
        val ticket = i?.getStringExtra("ticket").orEmpty()
        if (server.isEmpty() || ticket.isEmpty()) return
        if (!Proto.validServer(server, BuildConfigCompat.isDebuggable(this))) {
            note = L.t("El enlace no es válido. Vuelve a abrirlo desde la página de soporte.", "The link is not valid. Open it again from the support page.")
            return
        }
        val brand = i?.getStringExtra("brand").orEmpty().take(40).ifEmpty { getString(R.string.app_name) }
        link = Link(server, ticket, brand)
        note = null
        waitingControl = false
        getSharedPreferences(PREFS, MODE_PRIVATE).edit().putString("server", server).putString("brand", brand).apply()
    }

    // ---------- Vista ----------

    private fun dp(v: Int) = (v * resources.displayMetrics.density).toInt()

    private fun title(t: String) = TextView(this).apply {
        text = t
        textSize = 24f
        setTypeface(typeface, Typeface.BOLD)
        setTextColor(Color.rgb(23, 32, 51))
        setPadding(0, 0, 0, dp(12))
    }

    private fun body(t: String, small: Boolean = false) = TextView(this).apply {
        text = t
        textSize = if (small) 14f else 17f
        setTextColor(if (small) Color.rgb(90, 104, 120) else Color.rgb(40, 52, 70))
        setPadding(0, 0, 0, dp(16))
    }

    private fun button(t: String, primary: Boolean = false, onClick: () -> Unit) = Button(this).apply {
        text = t
        isAllCaps = false
        textSize = 17f
        if (primary) {
            setBackgroundColor(Color.rgb(31, 111, 235))
            setTextColor(Color.WHITE)
        }
        layoutParams = LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, dp(56)).apply {
            bottomMargin = dp(12)
        }
        setOnClickListener { onClick() }
    }

    private fun render() {
        root.removeAllViews()
        val brand = link?.brand ?: getSharedPreferences(PREFS, MODE_PRIVATE).getString("brand", null)
            ?: getString(R.string.app_name)
        when {
            ShareService.running -> renderSession(brand)
            waitingControl -> renderAccessibility()
            link != null -> renderChoice(link!!)
            else -> renderHome(brand)
        }
    }

    private fun renderSession(brand: String) {
        root.addView(title(brand))
        val text = when (Session.phase) {
            Session.Phase.CONNECTING -> L.t("Conectando con el técnico…", "Connecting to the technician…")
            Session.Phase.WAITING -> L.t("Listo. Esperando a que el técnico se conecte…", "Ready. Waiting for the technician to connect…")
            Session.Phase.ACTIVE -> {
                val who = Session.operator ?: L.t("el técnico", "the technician")
                L.t("Estás compartiendo la pantalla con $who.", "You are sharing your screen with $who.") +
                    if (Session.viewOnly) L.t("\n\nSolo puede ver: no puede tocar nada.", "\n\nThey can only see: they can't touch anything.")
                    else L.t("\n\nPuede ver y tocar la pantalla.", "\n\nThey can see and touch the screen.")
            }
            else -> L.t("Conectando…", "Connecting…")
        }
        root.addView(body(text))
        root.addView(body(L.t("Puedes seguir usando el teléfono. Para terminar, toca «Terminar» aquí o en la notificación.",
            "You can keep using the phone. To finish, tap “End” here or in the notification."), small = true))
        root.addView(button(L.t("Terminar", "End"), primary = true) {
            startService(Intent(this, ShareService::class.java).setAction(ShareService.ACTION_STOP))
        })
    }

    private fun renderChoice(l: Link) {
        root.addView(title(l.brand))
        root.addView(body(L.t("El soporte técnico de ${Proto.host(l.server)} quiere ver la pantalla de este teléfono.",
            "Technical support at ${Proto.host(l.server)} wants to see this phone's screen.")))
        note?.let { root.addView(body(it, small = true)) }
        root.addView(body(L.t("Elige qué puede hacer el técnico:", "Choose what the technician can do:"), small = true))
        root.addView(button(L.t("Solo ver la pantalla", "Only see the screen"), primary = true) { askCapture(viewOnly = true) })
        root.addView(button(L.t("Ver y tocar la pantalla", "See and touch the screen")) {
            if (ControlService.isEnabled(this)) askCapture(viewOnly = false) else {
                waitingControl = true
                render()
            }
        })
        root.addView(button(L.t("Cancelar", "Cancel")) {
            link = null
            render()
        })
        root.addView(body(L.t("Android te va a pedir permiso para compartir la pantalla. Puedes terminar cuando quieras.",
            "Android will ask for permission to share the screen. You can end it whenever you want."), small = true))
    }

    private fun renderAccessibility() {
        val app = getString(R.string.app_name)
        root.addView(title(L.t("Permitir el control", "Allow control")))
        root.addView(body(L.t("Para que el técnico pueda tocar la pantalla, Android pide activarlo una vez en Accesibilidad:",
            "For the technician to touch the screen, Android asks you to turn it on once in Accessibility:")))
        root.addView(body(L.t("1. Toca «Abrir Accesibilidad».\n" +
            "2. Busca «$app» (en «Apps instaladas» o «Servicios descargados») y actívalo.\n" +
            "3. Vuelve a esta app.",
            "1. Tap “Open Accessibility”.\n" +
            "2. Find “$app” (under “Installed apps” or “Downloaded apps”) and turn it on.\n" +
            "3. Come back to this app.")))
        root.addView(body(L.t("Si Android dice que es una «configuración restringida»: toca «Ajustes de la app», " +
            "el menú ⋮ de arriba y «Permitir configuración restringida». Después repite los pasos.",
            "If Android says it's a “restricted setting”: tap “App settings”, " +
            "the ⋮ menu at the top and “Allow restricted settings”. Then repeat the steps."), small = true))
        root.addView(button(L.t("Abrir Accesibilidad", "Open Accessibility"), primary = true) {
            startActivity(Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS))
        })
        root.addView(button(L.t("Ajustes de la app", "App settings")) {
            startActivity(Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:$packageName")))
        })
        root.addView(button(L.t("Seguir solo con ver", "Continue with view only")) {
            waitingControl = false
            askCapture(viewOnly = true)
        })
    }

    private fun renderHome(brand: String) {
        root.addView(title(brand))
        note?.let { root.addView(body(it, small = true)) }
        val last = getSharedPreferences(PREFS, MODE_PRIVATE).getString("server", null)
        Session.message?.takeIf { Session.phase == Session.Phase.ENDED }?.let { root.addView(body(it)) }
        if (last == null) {
            root.addView(body(L.t("Para recibir ayuda, abre en este teléfono la página de soporte que te indicó el técnico " +
                "y escribe el código que te dio.",
                "To get help, open on this phone the support page the technician gave you " +
                "and type the code they gave you.")))
            return
        }
        root.addView(body(L.t("Escribe el código que te dio el técnico:", "Type the code the technician gave you:")))
        val code = EditText(this).apply {
            inputType = InputType.TYPE_CLASS_NUMBER
            hint = "000 000"
            textSize = 28f
            gravity = Gravity.CENTER
        }
        root.addView(code)
        root.addView(View(this).apply { minimumHeight = dp(12) })
        root.addView(button(L.t("Continuar", "Continue"), primary = true) { redeem(last, code.text.toString()) })
        root.addView(body(L.t("Servidor: ", "Server: ") + Proto.host(last), small = true))
    }

    // ---------- Acciones ----------

    /** Código escrito en la app (servidor ya conocido): se canjea por un ticket. */
    private fun redeem(server: String, code: String) {
        val digits = code.filter { it.isDigit() }
        if (digits.length != 6) {
            note = L.t("El código tiene 6 números.", "The code has 6 digits.")
            render()
            return
        }
        note = L.t("Comprobando el código…", "Checking the code…")
        render()
        Thread {
            val res = runCatching {
                OkHttpClient().newCall(Request.Builder().url("$server/api/public/redeem")
                    .post(Proto.redeem(digits).toRequestBody("application/json".toMediaType())).build()).execute().use { r ->
                    if (r.isSuccessful) JSONObject(r.body?.string().orEmpty()) else null
                }
            }.getOrNull()
            runOnUiThread {
                val ticket = res?.optString("ticket").orEmpty()
                if (ticket.isEmpty()) {
                    note = L.t("El código no es válido o ya venció. Pídele al técnico uno nuevo.", "The code is not valid or has expired. Ask the technician for a new one.")
                } else {
                    val brand = getSharedPreferences(PREFS, MODE_PRIVATE).getString("brand", null) ?: getString(R.string.app_name)
                    link = Link(server, ticket, brand)
                    note = null
                }
                render()
            }
        }.start()
    }

    private var pendingViewOnly = true

    private fun askCapture(viewOnly: Boolean) {
        pendingViewOnly = viewOnly
        val mpm = getSystemService(MediaProjectionManager::class.java)
        // Toda la pantalla (no una sola app): el técnico necesita ver lo mismo que el cliente.
        val i = if (Build.VERSION.SDK_INT >= 34) {
            mpm.createScreenCaptureIntent(MediaProjectionConfig.createConfigForDefaultDisplay())
        } else {
            mpm.createScreenCaptureIntent()
        }
        @Suppress("DEPRECATION")
        startActivityForResult(i, REQ_CAPTURE)
    }

    @Deprecated("Activity sin AndroidX")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        @Suppress("DEPRECATION")
        super.onActivityResult(requestCode, resultCode, data)
        if (requestCode != REQ_CAPTURE) return
        val l = link ?: return
        if (resultCode != RESULT_OK || data == null) {
            note = L.t("No diste permiso para compartir la pantalla. Puedes volver a intentarlo.", "You didn't allow sharing the screen. You can try again.")
            render()
            return
        }
        val svc = Intent(this, ShareService::class.java)
            .setAction(ShareService.ACTION_START)
            .putExtra(ShareService.EXTRA_CODE, resultCode)
            .putExtra(ShareService.EXTRA_DATA, data)
            .putExtra(ShareService.EXTRA_SERVER, l.server)
            .putExtra(ShareService.EXTRA_TICKET, l.ticket)
            .putExtra(ShareService.EXTRA_BRAND, l.brand)
            .putExtra(ShareService.EXTRA_VIEW_ONLY, pendingViewOnly)
        link = null // el ticket sirve una sola vez
        startForegroundService(svc)
        render()
    }
}
