package net.openconnect.soporte

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Intent
import android.content.pm.ServiceInfo
import android.graphics.Bitmap
import android.graphics.PixelFormat
import android.hardware.display.DisplayManager
import android.hardware.display.VirtualDisplay
import android.media.ImageReader
import android.media.projection.MediaProjection
import android.media.projection.MediaProjectionManager
import android.os.Build
import android.os.Handler
import android.os.HandlerThread
import android.os.IBinder
import android.util.DisplayMetrics
import android.util.Log
import android.view.Display
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okio.ByteString
import okio.ByteString.Companion.toByteString
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.util.concurrent.TimeUnit

/**
 * Comparte la pantalla con el técnico mientras dura la sesión: servicio en primer plano
 * (tipo mediaProjection) con una notificación fija y el botón «Terminar».
 */
class ShareService : Service() {
    companion object {
        const val ACTION_START = "net.openconnect.soporte.START"
        const val ACTION_STOP = "net.openconnect.soporte.STOP"
        const val EXTRA_CODE = "code"
        const val EXTRA_DATA = "data"
        const val EXTRA_SERVER = "server"
        const val EXTRA_TICKET = "ticket"
        const val EXTRA_VIEW_ONLY = "view_only"
        const val EXTRA_BRAND = "brand"
        private const val TAG = "OpenConnect"
        private const val CHANNEL = "sesion"
        private const val NOTIF_ID = 1
        private const val MAX_SIDE = 1280
        private const val FRAME_MS = 100L
        private const val JPEG_QUALITY = 60
        private const val MAX_QUEUE = 2L * 1024 * 1024

        @Volatile var running = false
            private set
    }

    private val http = OkHttpClient.Builder()
        .connectTimeout(20, TimeUnit.SECONDS)
        .readTimeout(0, TimeUnit.SECONDS)
        .pingInterval(25, TimeUnit.SECONDS)
        .build()
    private lateinit var worker: HandlerThread
    private lateinit var handler: Handler
    private var projection: MediaProjection? = null
    private var display: VirtualDisplay? = null
    private var reader: ImageReader? = null
    private var ws: WebSocket? = null
    private var viewOnly = true
    private var brand = ""
    private var width = 0
    private var height = 0
    private var portrait = true
    private var stopped = false
    private var bitmap: Bitmap? = null
    private val jpeg = ByteArrayOutputStream(256 * 1024)

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        worker = HandlerThread("captura").also { it.start() }
        handler = Handler(worker.looper)
        val nm = getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(NotificationChannel(CHANNEL, L.t("Pantalla compartida", "Screen sharing"), NotificationManager.IMPORTANCE_LOW))
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_STOP -> {
                handler.post { finish(L.t("Terminaste la sesión.", "You ended the session."), byUser = true) }
                return START_NOT_STICKY
            }
            ACTION_START -> start(intent)
        }
        return START_NOT_STICKY
    }

    private fun start(intent: Intent) {
        if (running) return
        running = true
        stopped = false
        viewOnly = intent.getBooleanExtra(EXTRA_VIEW_ONLY, true)
        brand = intent.getStringExtra(EXTRA_BRAND).orEmpty().ifEmpty { getString(R.string.app_name) }
        val server = intent.getStringExtra(EXTRA_SERVER).orEmpty()
        val ticket = intent.getStringExtra(EXTRA_TICKET).orEmpty()
        val code = intent.getIntExtra(EXTRA_CODE, 0)
        val data: Intent? = if (Build.VERSION.SDK_INT >= 33) {
            intent.getParcelableExtra(EXTRA_DATA, Intent::class.java)
        } else {
            @Suppress("DEPRECATION") intent.getParcelableExtra(EXTRA_DATA)
        }
        // Android exige estar en primer plano antes de pedir la proyección.
        startForeground(NOTIF_ID, notification(L.t("Conectando con el técnico…", "Connecting to the technician…")), ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION)
        Session.set(Session.Phase.CONNECTING, operator = null, viewOnly = viewOnly)
        val mpm = getSystemService(MediaProjectionManager::class.java)
        val p = data?.let { runCatching { mpm.getMediaProjection(code, it) }.getOrNull() }
        if (p == null) {
            finish(L.t("Android no dejó compartir la pantalla.", "Android didn't allow sharing the screen."))
            return
        }
        projection = p
        p.registerCallback(object : MediaProjection.Callback() {
            // El usuario dejó de compartir desde el sistema (por ejemplo, el chip de la barra).
            override fun onStop() {
                handler.post { finish(L.t("Dejaste de compartir la pantalla.", "You stopped sharing the screen."), byUser = true) }
            }
        }, handler)
        handler.post { connect(server, ticket) }
    }

    private fun notification(text: String): Notification {
        val stop = PendingIntent.getService(this, 0, Intent(this, ShareService::class.java).setAction(ACTION_STOP),
            PendingIntent.FLAG_IMMUTABLE)
        val open = PendingIntent.getActivity(this, 0, Intent(this, MainActivity::class.java)
            .addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP), PendingIntent.FLAG_IMMUTABLE)
        return Notification.Builder(this, CHANNEL)
            .setSmallIcon(android.R.drawable.ic_menu_view)
            .setContentTitle(brand.ifEmpty { getString(R.string.app_name) })
            .setContentText(text)
            .setOngoing(true)
            .setContentIntent(open)
            .addAction(Notification.Action.Builder(null, L.t("Terminar", "End"), stop).build())
            .build()
    }

    private fun notify(text: String) {
        if (!stopped) getSystemService(NotificationManager::class.java).notify(NOTIF_ID, notification(text))
    }

    // ---------- Conexión ----------

    private fun connect(server: String, ticket: String) {
        val debug = BuildConfigCompat.isDebuggable(this)
        if (!Proto.validServer(server, debug) || ticket.isEmpty()) {
            finish(L.t("El enlace no es válido. Vuelve a abrirlo desde la página de soporte.", "The link is not valid. Open it again from the support page."))
            return
        }
        val body = Proto.handshake(ticket, Proto.hostname(Build.MODEL), "Android ${Build.VERSION.RELEASE}")
            .toRequestBody("application/json".toMediaType())
        val hs = runCatching {
            http.newCall(Request.Builder().url("$server/api/agent/handshake").post(body).build()).execute().use { r ->
                if (r.code == 401) return finish(L.t("El enlace ya se usó o venció. Pide otro código al técnico.", "The link was already used or has expired. Ask the technician for another code."))
                if (!r.isSuccessful) return finish(L.t("El servidor no aceptó la conexión (${r.code}).", "The server didn't accept the connection (${r.code})."))
                JSONObject(r.body?.string().orEmpty())
            }
        }.getOrElse {
            Log.w(TAG, "handshake: $it")
            return finish(L.t("No se pudo conectar con el servidor. Revisa la conexión a Internet.", "Could not connect to the server. Check the Internet connection."))
        }
        val wsUrl = hs.optString("ws_url")
        val token = hs.optString("ws_token")
        if (!Proto.wsMatches(server, wsUrl, debug) || token.isEmpty()) {
            finish(L.t("El servidor respondió algo inesperado.", "The server sent an unexpected response."))
            return
        }
        val req = Request.Builder().url(wsUrl).header("Authorization", "Bearer $token").build()
        ws = http.newWebSocket(req, object : WebSocketListener() {
            override fun onOpen(webSocket: WebSocket, response: Response) {
                webSocket.send(Proto.consent(viewOnly))
                handler.post { startCapture() }
            }

            override fun onMessage(webSocket: WebSocket, text: String) {
                onServer(Proto.parse(text))
            }

            override fun onMessage(webSocket: WebSocket, bytes: ByteString) {}

            override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
                handler.post { finish(L.t("La sesión terminó.", "The session ended.")) }
            }

            override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
                Log.w(TAG, "ws: $t")
                handler.post { finish(L.t("Se cortó la conexión con el técnico.", "The connection with the technician was lost.")) }
            }
        })
    }

    private fun onServer(m: Proto.Msg) {
        when (m) {
            is Proto.Msg.State -> {
                if (m.console == true) {
                    Session.set(Session.Phase.ACTIVE, operator = m.operator ?: Session.operator)
                    notify(L.t("Compartiendo la pantalla con ", "Sharing the screen with ") + (m.operator ?: L.t("el técnico", "the technician")) +
                        if (viewOnly) L.t(" (solo ver)", " (view only)") else "")
                } else if (m.console == false) {
                    Session.set(Session.Phase.WAITING)
                    notify(L.t("Esperando al técnico…", "Waiting for the technician…"))
                } else if (Session.phase == Session.Phase.CONNECTING) {
                    Session.set(Session.Phase.WAITING)
                    notify(L.t("Esperando al técnico…", "Waiting for the technician…"))
                }
            }
            is Proto.Msg.Ended -> handler.post {
                finish(if (m.reason == "operator") L.t("El técnico terminó la sesión.", "The technician ended the session.") else L.t("La sesión terminó.", "The session ended."))
            }
            is Proto.Msg.Touch, is Proto.Msg.Wheel, is Proto.Msg.Nav, is Proto.Msg.Key ->
                if (!viewOnly) ControlService.instance?.handle(m)
            Proto.Msg.Other -> {}
        }
    }

    // ---------- Captura ----------

    @Suppress("DEPRECATION")
    private fun realSize(): Pair<Int, Int> {
        val m = DisplayMetrics()
        getSystemService(DisplayManager::class.java).getDisplay(Display.DEFAULT_DISPLAY).getRealMetrics(m)
        return m.widthPixels to m.heightPixels
    }

    /** Tamaño de captura: la pantalla entera, con el lado largo hasta MAX_SIDE (pares). */
    private fun captureSize(): Pair<Int, Int> {
        val (w, h) = realSize()
        val scale = minOf(1f, MAX_SIDE.toFloat() / maxOf(w, h))
        return (((w * scale).toInt() / 2) * 2).coerceAtLeast(2) to (((h * scale).toInt() / 2) * 2).coerceAtLeast(2)
    }

    private fun startCapture() {
        if (stopped) return
        val p = projection ?: return
        val (w, h) = captureSize()
        width = w
        height = h
        portrait = h >= w
        val r = ImageReader.newInstance(w, h, PixelFormat.RGBA_8888, 2)
        reader = r
        display = p.createVirtualDisplay("soporte", w, h, resources.displayMetrics.densityDpi,
            DisplayManager.VIRTUAL_DISPLAY_FLAG_AUTO_MIRROR, r.surface, null, handler)
        ws?.send(Proto.screen(w, h))
        handler.postDelayed(::tick, FRAME_MS)
    }

    /** Cada FRAME_MS: si la pantalla giró, se ajusta; si hay un cuadro nuevo, se manda. */
    private fun tick() {
        if (stopped) return
        val (rw, rh) = realSize()
        if ((rh >= rw) != portrait) resize()
        grab()
        handler.postDelayed(::tick, FRAME_MS)
    }

    private fun resize() {
        val d = display ?: return
        val (w, h) = captureSize()
        width = w
        height = h
        portrait = h >= w
        val old = reader
        val r = ImageReader.newInstance(w, h, PixelFormat.RGBA_8888, 2)
        reader = r
        d.resize(w, h, resources.displayMetrics.densityDpi)
        d.surface = r.surface
        old?.close()
        bitmap = null
        ws?.send(Proto.screen(w, h))
    }

    private fun grab() {
        val r = reader ?: return
        val img = runCatching { r.acquireLatestImage() }.getOrNull() ?: return // sin cambios
        try {
            val socket = ws ?: return
            // Si la red no da abasto, se saltea el cuadro (llega el próximo).
            if (socket.queueSize() > MAX_QUEUE) return
            val plane = img.planes[0]
            val rowPixels = plane.rowStride / plane.pixelStride
            var b = bitmap
            if (b == null || b.width != rowPixels || b.height != img.height) {
                b = Bitmap.createBitmap(rowPixels, img.height, Bitmap.Config.ARGB_8888)
                bitmap = b
            }
            b.copyPixelsFromBuffer(plane.buffer)
            val frame = if (rowPixels == img.width) b else Bitmap.createBitmap(b, 0, 0, img.width, img.height)
            jpeg.reset()
            jpeg.write(Proto.CHAN_VIDEO.toInt())
            frame.compress(Bitmap.CompressFormat.JPEG, JPEG_QUALITY, jpeg)
            if (frame !== b) frame.recycle()
            socket.send(jpeg.toByteArray().toByteString())
        } finally {
            img.close()
        }
    }

    // ---------- Fin ----------

    private fun finish(message: String, byUser: Boolean = false) {
        if (stopped) return
        stopped = true
        running = false
        handler.removeCallbacksAndMessages(null)
        ws?.let {
            if (byUser) it.send(Proto.END_BY_USER)
            it.close(1000, null)
        }
        ws = null
        runCatching { display?.release() }
        display = null
        runCatching { projection?.stop() }
        projection = null
        runCatching { reader?.close() }
        reader = null
        ControlService.instance?.cancel()
        Session.set(Session.Phase.ENDED, message = message)
        stopForeground(STOP_FOREGROUND_REMOVE)
        stopSelf()
    }

    override fun onDestroy() {
        if (!stopped) finish(L.t("La sesión terminó.", "The session ended."))
        worker.quitSafely()
        super.onDestroy()
    }
}

/** ¿La app es de depuración? (solo así se aceptan servidores sin TLS, para pruebas). */
object BuildConfigCompat {
    fun isDebuggable(ctx: android.content.Context): Boolean =
        (ctx.applicationInfo.flags and android.content.pm.ApplicationInfo.FLAG_DEBUGGABLE) != 0
}
