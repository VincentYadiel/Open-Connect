# Prueba de navegador de la consola: login, sesión, visor, explorador, descarga,
# descarga de carpeta (.zip), subida y reemplazo, entrada y fin; usuarios (alta con
# contraseña temporal, primer ingreso, roles, desactivar) y passkeys (autenticador
# virtual de Chromium: agregar, entrar, primer ingreso con passkey).
import base64, hashlib, hmac, json, os, struct, subprocess, sys, time, urllib.request
from playwright.sync_api import sync_playwright, expect

BASE = "http://localhost:18080"
PUBLIC = "http://127.0.0.1:18080"
W = "/work"
errors = []

def totp(secret, step_off=0):
    s = secret + "=" * (-len(secret) % 8)
    k = base64.b32decode(s.upper())
    c = struct.pack(">Q", int(time.time()) // 30 + step_off)
    h = hmac.new(k, c, hashlib.sha1).digest(); o = h[-1] & 15
    return "%06d" % ((struct.unpack(">I", h[o:o+4])[0] & 0x7fffffff) % 1000000)

def sha(p):
    return hashlib.sha256(open(p, "rb").read()).hexdigest()

# Archivos del "equipo".
home = f"{W}/home"; docs = f"{home}/Documents"
os.makedirs(f"{docs}/Proyecto/sub", exist_ok=True)
os.makedirs(f"{home}/Desktop", exist_ok=True)
os.makedirs(f"{home}/Downloads", exist_ok=True)
big = os.urandom(6_500_000)
open(f"{docs}/grande.bin", "wb").write(big)
open(f"{docs}/Proyecto/léeme.txt", "w").write("hola")
open(f"{docs}/Proyecto/sub/b.txt", "w").write("chau")
upload_src = f"{W}/para subir.bin"
open(upload_src, "wb").write(os.urandom(3_300_000))

with sync_playwright() as p:
    b = p.chromium.launch()
    ctx = b.new_context(viewport={"width": 1500, "height": 900}, accept_downloads=True, locale="es-ES",
                        permissions=["clipboard-read", "clipboard-write"])
    # El selector de "Guardar como" no se puede automatizar: se reemplaza por el
    # almacenamiento privado del origen (OPFS), que tiene la misma API de escritura.
    ctx.add_init_script("""
      window.showSaveFilePicker = async ({suggestedName}) => {
        const root = await navigator.storage.getDirectory();
        return root.getFileHandle(suggestedName, {create: true});
      };""")
    page = ctx.new_page()
    # 400: errores de validación provocados a propósito (se revisan en la interfaz).
    page.on("console", lambda m: errors.append("consola: " + m.text) if m.type == "error" and not any(c in m.text for c in ("400", "401")) else None)
    page.on("pageerror", lambda e: errors.append("excepción: " + str(e)))
    page.on("dialog", lambda d: d.accept())

    page.goto(BASE + "/")
    # Asistente de primer arranque: crea el administrador "prueba".
    expect(page.locator("#view-setup")).to_be_visible()
    page.fill("#setup-form input[name=code]", "mal-cod-igo")
    page.fill("#setup-form input[name=username]", "prueba")
    page.fill("#setup-form input[name=name]", "Técnico de prueba")
    page.fill("#setup-form input[name=password]", "una contraseña larga de prueba")
    page.fill("#setup-form input[name=password2]", "una contraseña larga de prueba")
    page.click("#setup-step1 button[type=submit]")
    expect(page.locator("#setup-error")).to_contain_text("incorrecto")
    page.fill("#setup-form input[name=code]", os.environ["SETUP_CODE"].lower())
    page.click("#setup-step1 button[type=submit]")
    expect(page.locator("#setup-step2")).to_be_visible()
    expect(page.locator("#setup-qr")).to_be_visible()
    assert page.evaluate("document.getElementById('setup-qr').naturalWidth") == 240, "QR del asistente"
    secret = page.locator("#setup-secret").inner_text().replace(" ", "")
    page.screenshot(path=f"{W}/0-asistente.png")
    page.fill("#setup-form input[name=totp]", totp(secret))
    page.click("#setup-step2 button[type=submit]")
    expect(page.locator("#view-login")).to_be_visible()
    expect(page.locator("#login-note")).to_contain_text("Administrador creado")
    time.sleep(31 - (time.time() % 30))  # código TOTP nuevo para el login
    page.fill("#login-form input[name=username]", "prueba")
    page.fill("#login-form input[name=password]", "una contraseña larga de prueba")
    page.fill("#login-form input[name=totp]", totp(secret))
    page.click("#login-form button[type=submit]")
    expect(page.locator("#who")).to_have_text("Técnico de prueba")

    # Logo de Open Connect: en el menú, en el ingreso, en la ayuda y en la pestaña.
    assert page.evaluate("document.querySelector('.side-brand .brand-icon').naturalWidth") > 0
    ctx0 = b.new_context(viewport={"width": 1100, "height": 760}, locale="es-ES")
    p0 = ctx0.new_page()
    for url, sel, shot in ((BASE + "/", ".login-logo", "27-ingreso"), (PUBLIC + "/", ".pub-logo", "28-ayuda-logo"), (PUBLIC + "/instalar", ".pub-logo", "29-instalar-logo")):
        p0.goto(url)
        expect(p0.locator(sel + ":visible").first).to_be_visible()
        assert p0.evaluate("[...document.querySelectorAll('.login-logo, .pub-logo, .brand-icon')].every((i) => i.complete && i.naturalWidth > 0)"), url
        assert "/static/icon.svg" in p0.locator("link[rel=icon]").get_attribute("href")
        p0.screenshot(path=f"{W}/{shot}.png")
    ctx0.close()

    # Empresa nueva (vacía) y sesión con código para ella desde su grupo en Equipos:
    # la PC que se instale con el código queda en esa empresa.
    expect(page.locator("#new-client")).to_have_count(0)
    page.click("#new-company")
    page.fill("#company-form input[name=name]", "Acme")
    page.click("#company-form button[type=submit]")
    expect(page.locator("#list-error")).to_contain_text("Empresa «Acme» creada")
    page.evaluate("location.hash = '#/equipos'")
    group = page.locator("#devices-body tr.group-row[data-company='Acme']")
    expect(group).to_contain_text("sin equipos")
    group.locator("button", has_text="Nueva sesión").click()
    expect(page.locator("#session-company option:checked")).to_have_text("Acme")
    expect(page.locator("#session-client")).to_have_value("")
    # Desde el mismo diálogo también se crea una empresa (y queda elegida).
    page.click("#session-new-company")
    page.fill("#company-form input[name=name]", "Beta")
    page.click("#company-form button[type=submit]")
    expect(page.locator("#session-company option:checked")).to_have_text("Beta")
    page.select_option("#session-company", label="Acme")
    page.screenshot(path=f"{W}/1b-nueva-sesion.png")
    page.fill("#session-form input[name=note]", "prueba de archivos")
    page.click("#session-form button[type=submit]")
    expect(page.locator("#code-card")).to_be_visible()
    expect(page.locator("#code-client")).to_have_text("Acme")
    code = page.locator("#code").inner_text().replace(" ", "")
    page.screenshot(path=f"{W}/1-consola.png")

    # El "cliente" canjea el código y abre el agente.
    req = urllib.request.Request(PUBLIC + "/api/public/redeem", data=f"code={code}".encode(),
                                 headers={"Content-Type": "application/x-www-form-urlencoded"})
    exe = f"{W}/OpenConnect.exe"
    open(exe, "wb").write(urllib.request.urlopen(req).read())
    log = open(f"{W}/agente.log", "w")
    # El programa del código se instala y termina; la sesión la atiende el servicio.
    # El portapapeles del "equipo" es un archivo; lo de antes de la sesión no se envía.
    clip_file = f"{W}/portapapeles.txt"
    open(clip_file, "w", encoding="utf-8").write("de antes de la sesión")
    # Dos pantallas simuladas: 640×360 (principal) y 480×360 a su derecha.
    env = {**os.environ, "HOME": home, "HQ_DATA_DIR": f"{W}/datos", "SOPORTE_CLIPBOARD_FILE": clip_file,
           "SOPORTE_FAKE_SCREENS": "2"}
    subprocess.run([f"{W}/agent", exe], env=env, stderr=log, check=True, timeout=30)
    agent = subprocess.Popen([f"{W}/agent", "--service"], env=env, stderr=log)

    expect(page.locator("#code-card")).to_be_hidden(timeout=15000)
    page.locator("#sessions-body button", has_text="Ver").first.click()
    expect(page.locator("#viewer-state")).to_have_text("activa", timeout=15000)
    page.wait_for_timeout(1500)
    assert "0 fps" not in page.locator("#viewer-stats").inner_text(), "no llega video"

    # Entrada: clic y tecla.
    page.click("#screen", position={"x": 100, "y": 80})
    page.keyboard.press("KeyA")

    # Solo ver: sin «Controlar mouse y teclado», ni el mouse ni el teclado llegan al equipo.
    clicks = lambda: open(f"{W}/agente.log", encoding="utf-8").read().count("MouseButton")
    expect(page.locator("#viewer-control")).to_be_checked()
    page.uncheck("#viewer-control")
    expect(page.locator("#viewer-keys")).to_be_disabled()
    expect(page.locator("#viewer-clip-note")).to_contain_text("Solo ver")
    page.wait_for_timeout(300)
    before = clicks()
    page.click("#screen", position={"x": 120, "y": 90})
    page.keyboard.press("KeyB")
    page.wait_for_timeout(1000)
    alog = open(f"{W}/agente.log", encoding="utf-8").read()
    assert clicks() == before and "tecla KeyB" not in alog, "con «solo ver» llegó entrada al equipo"
    page.screenshot(path=f"{W}/2c-visor-solo-ver.png")
    assert page.locator("#viewer-end").bounding_box()["x"] + 40 < page.viewport_size["width"], "la barra del visor no entra"
    page.check("#viewer-control")
    expect(page.locator("#viewer-keys")).to_be_enabled()
    page.click("#screen", position={"x": 120, "y": 90})
    page.keyboard.press("KeyB")
    for _ in range(30):
        if "tecla KeyB abajo" in open(f"{W}/agente.log", encoding="utf-8").read():
            break
        time.sleep(0.1)
    else:
        raise AssertionError("con el control de vuelta, la tecla no llegó")

    # Portapapeles: lo que pega el técnico llega al equipo antes que la V.
    expect(page.locator("#viewer-clip")).to_have_attribute("aria-pressed", "true")
    pasted = "hola desde la consola\nlínea 2"
    page.evaluate("(t) => navigator.clipboard.writeText(t)", pasted)
    page.click("#screen", position={"x": 100, "y": 80})
    page.keyboard.press("Control+v")
    for _ in range(50):
        if open(clip_file, encoding="utf-8").read() == pasted:
            break
        time.sleep(0.1)
    else:
        raise AssertionError("lo pegado no llegó al equipo: " + repr(open(clip_file, encoding="utf-8").read()))
    for _ in range(30):
        alog = open(f"{W}/agente.log", encoding="utf-8").read()
        if "tecla KeyV abajo" in alog:
            break
        time.sleep(0.1)
    assert alog.index("recibido del técnico") < alog.index("tecla KeyV abajo"), "la V llegó antes que el texto"
    assert pasted not in alog, "el agente registró el contenido del portapapeles"
    # Lo que copia el usuario del equipo llega al portapapeles del técnico.
    open(clip_file, "w", encoding="utf-8").write("copiado en el equipo")
    expect(page.locator("#viewer-clip-note")).to_contain_text("Copiado del equipo", timeout=5000)
    assert page.evaluate("navigator.clipboard.readText()") == "copiado en el equipo"
    # Apagado, el equipo no manda nada.
    page.click("#viewer-clip")
    expect(page.locator("#viewer-clip")).to_have_attribute("aria-pressed", "false")
    page.wait_for_timeout(300)
    open(clip_file, "w", encoding="utf-8").write("no tiene que llegar")
    page.wait_for_timeout(800)
    assert page.evaluate("navigator.clipboard.readText()") == "copiado en el equipo", "llegó con el portapapeles apagado"
    page.click("#viewer-clip")
    expect(page.locator("#viewer-clip")).to_have_attribute("aria-pressed", "true")

    # Varias pantallas: empieza en la principal; se elige otra o todas.
    picker = page.locator("#viewer-screens")
    expect(picker).to_be_visible()
    expect(picker.locator("button")).to_have_count(3)  # 1, 2 y Todas
    expect(picker.locator("button[data-screen='0']")).to_have_attribute("aria-pressed", "true")
    expect(page.locator("#screen")).to_have_attribute("width", "640")
    picker.locator("button[data-screen='1']").click()
    expect(picker.locator("button[data-screen='1']")).to_have_attribute("aria-pressed", "true")
    expect(page.locator("#screen")).to_have_attribute("width", "480")
    page.click("#screen")  # centro de la pantalla 2 → píxel ~(880, 180) del escritorio
    px = None
    for _ in range(30):
        alog = open(f"{W}/agente.log", encoding="utf-8").read()
        hits = [l for l in alog.splitlines() if "MouseButton" in l and "píxel (" in l]
        if hits:
            px = tuple(int(v) for v in hits[-1].split("píxel (")[1].rstrip(")").split(", "))
            break
        time.sleep(0.1)
    assert px and 860 <= px[0] <= 900 and 170 <= px[1] <= 190, f"clic en la pantalla 2 fuera de lugar: {px}"
    picker.locator("button[data-screen='-1']").click()
    expect(page.locator("#screen")).to_have_attribute("width", "1120")
    page.wait_for_timeout(800)
    page.screenshot(path=f"{W}/2b-visor-pantallas.png")
    picker.locator("button[data-screen='0']").click()
    expect(page.locator("#screen")).to_have_attribute("width", "640")

    # Explorador.
    page.click("#viewer-files")
    expect(page.locator("#files-body tr", has_text="Documentos")).to_be_visible()
    # Íconos: el sprite carga con la CSP de la consola y cada entrada tiene el suyo.
    assert page.evaluate("""async () => {
        const r = await fetch("/static/icons.svg");
        return r.ok && (await r.text()).includes('id="i-folder"');
    }"""), "no carga el sprite de íconos"
    def file_icon(name):
        return page.locator("#files-body tr", has_text=name).locator(".f-icon svg use").get_attribute("href")
    assert file_icon("Documentos").endswith("#i-file-text"), file_icon("Documentos")
    assert file_icon("Escritorio").endswith("#i-device-desktop"), file_icon("Escritorio")
    page.locator("#files-body tr", has_text="Documentos").dblclick()
    expect(page.locator("#files-path")).to_have_value(docs)
    expect(page.locator("#files-body tr")).to_have_count(2)
    assert file_icon("Proyecto").endswith("#i-folder"), file_icon("Proyecto")
    expect(page.locator("#files-body tr", has_text="Proyecto").locator(".f-icon svg")).to_have_class("ic ft-folder")
    assert file_icon("grande.bin").endswith("#i-file"), file_icon("grande.bin")
    page.locator("#files-body tr", has_text="Proyecto").dblclick()
    expect(page.locator("#files-body tr", has_text="léeme.txt")).to_be_visible()
    assert file_icon("léeme.txt").endswith("#i-file-text"), file_icon("léeme.txt")
    page.click("#files-up")
    expect(page.locator("#files-path")).to_have_value(docs)

    # Descarga de un archivo (6,5 MB: más que la ventana).
    page.locator("#files-body tr", has_text="grande.bin").click()
    page.click("#files-download")
    expect(page.locator("#transfers .t-row.done", has_text="grande.bin")).to_be_visible(timeout=30000)
    got = page.evaluate("""async () => {
      const f = await (await (await navigator.storage.getDirectory()).getFileHandle('grande.bin')).getFile();
      const h = await crypto.subtle.digest('SHA-256', await f.arrayBuffer());
      return [f.size, [...new Uint8Array(h)].map(b => b.toString(16).padStart(2,'0')).join('')];
    }""")
    assert got == [len(big), hashlib.sha256(big).hexdigest()], f"descarga distinta: {got}"

    # Descarga de una carpeta como .zip.
    page.locator("#files-body tr", has_text="Proyecto").click()
    page.click("#files-download")
    expect(page.locator("#transfers .t-row.done", has_text="Proyecto.zip")).to_be_visible(timeout=30000)
    head = page.evaluate("""async () => {
      const f = await (await (await navigator.storage.getDirectory()).getFileHandle('Proyecto.zip')).getFile();
      return [...new Uint8Array(await f.slice(0, 2).arrayBuffer())];
    }""")
    assert head == [0x50, 0x4B], f"no es un zip: {head}"

    # Subida (3,3 MB) y luego reemplazo del mismo archivo (diálogo aceptado).
    page.set_input_files("#files-input", upload_src)
    try:
        expect(page.locator("#transfers .t-row.done", has_text="para subir.bin")).to_have_count(1, timeout=30000)
    except AssertionError:
        print("TRANSFERENCIAS:\n" + page.locator("#transfers").inner_text())
        print("LOG AGENTE:\n" + open(f"{W}/agente.log").read()[-3000:])
        raise
    assert sha(f"{docs}/para subir.bin") == sha(upload_src), "la subida no coincide"
    expect(page.locator("#files-body tr", has_text="para subir.bin")).to_be_visible()
    page.set_input_files("#files-input", upload_src)
    expect(page.locator("#transfers .t-row.done", has_text="para subir.bin")).to_have_count(2, timeout=30000)
    page.screenshot(path=f"{W}/2-visor-archivos.png")

    # Fin desde la consola.
    page.click("#viewer-end")
    expect(page.locator("#viewer-state")).to_have_text("terminada", timeout=10000)
    # Capturas de las páginas de la consola (para revisar el diseño).
    page.click("#viewer-back")
    for name, h in [("3-panel", "#/"), ("4-equipos", "#/equipos"), ("5-sesiones", "#/sesiones"), ("6-empresas", "#/empresas")]:
        page.evaluate(f"location.hash = '{h}'")
        page.wait_for_timeout(1200)
        page.screenshot(path=f"{W}/{name}.png")
    # Ventana angosta (laptop con zoom): la columna de botones queda fija a la derecha y
    # lo menos necesario se esconde.
    vp = page.viewport_size
    page.set_viewport_size({"width": 1100, "height": 700})
    page.evaluate("location.hash = '#/equipos'")
    btn = page.locator("#devices-body button", has_text="Conectar").first
    expect(btn).to_be_visible()
    bb = btn.bounding_box()
    assert bb["x"] + bb["width"] <= 1100, f"Conectar queda fuera de la ventana: {bb}"
    page.evaluate("location.hash = '#/sesiones'")
    page.wait_for_timeout(800)
    expect(page.locator("#sessions-wrap th", has_text="Técnico")).to_be_hidden()
    th = page.locator("#sessions-wrap th.actions").bounding_box()
    assert th["x"] + th["width"] <= 1100, f"la columna de botones de Sesiones queda fuera: {th}"
    page.screenshot(path=f"{W}/5b-sesiones-angosta.png")
    page.set_viewport_size(vp)
    page.evaluate("location.hash = '#/equipos'")
    page.wait_for_timeout(800)
    # La PC quedó en Acme (con su nombre de Windows) y la sesión, en su historial.
    acme = page.locator("#devices-body tr.group-row[data-company='Acme']")
    expect(acme).to_contain_text("1 equipo")
    expect(page.locator("#devices-body tr.group-row[data-company='Beta']")).to_contain_text("sin equipos")
    page.locator("#devices-body tr.clickable").first.click()
    expect(page.locator("#pc-card")).to_be_visible()
    expect(page.locator("#list-subtitle")).to_have_text("Acme")
    expect(page.locator("#sessions-body")).to_contain_text("prueba de archivos")
    page.click("#edit-client")
    page.fill("#client-form input[name=name]", "Ana Pérez")
    page.click("#client-form button[type=submit]")
    expect(page.locator("#list-title")).to_have_text("Ana Pérez")
    page.wait_for_timeout(800)
    page.screenshot(path=f"{W}/7-pc.png")

    # Procesos: la pestaña pide la lista al servicio del equipo (en la prueba sale de
    # /proc del contenedor); se busca y el administrador termina uno.
    victim = subprocess.Popen(["sleep", "300"])
    page.click("#pc-tab-procesos")
    expect(page.locator("#pc-sessions")).to_be_hidden()
    expect(page.locator("#proc-status")).to_contain_text("procesos ·", timeout=10000)
    page.fill("#proc-search", "sleep")
    row = page.locator(f"#proc-body tr[data-pid='{victim.pid}']")
    expect(row).to_be_visible(timeout=10000)
    expect(page.locator("#proc-count")).to_contain_text(" de ")
    page.screenshot(path=f"{W}/7b-procesos.png")
    row.locator("button", has_text="Terminar").click()
    expect(page.locator("#proc-msg")).to_contain_text("Se terminó «sleep»")
    victim.wait(timeout=10)
    expect(row).to_have_count(0, timeout=10000)
    page.fill("#proc-search", "")

    # Inventario: llegó solo al conectarse el servicio; servicios: iniciar uno.
    expect(page.locator("#inv-card")).to_contain_text("Windows 11 Pro (simulado)", timeout=15000)
    expect(page.locator("#inv-card")).to_contain_text("Windows Defender (activo, al día)")
    expect(page.locator("#inv-card")).to_contain_text("127.0.0.1")
    page.click("#pc-tab-servicios")
    srow = page.locator("#svc-body tr[data-service='wuauserv']")
    expect(srow).to_contain_text("Detenido", timeout=10000)
    srow.locator("button", has_text="Iniciar").click()
    expect(page.locator("#svc-msg")).to_contain_text("En ejecución", timeout=10000)
    expect(srow).to_contain_text("En ejecución")
    expect(page.locator("#svc-body tr[data-service='Fax']")).not_to_contain_text("Iniciar")
    page.screenshot(path=f"{W}/7d-servicios.png")

    # Terminal: el servicio abre un shell (sh en la prueba); comandos, carpeta,
    # detener lo que corre y cerrar.
    page.click("#pc-tab-terminal")
    expect(page.locator("#pc-procs")).to_be_hidden()
    page.click("#term-open")
    expect(page.locator("#term-prompt")).to_contain_text("PS /", timeout=10000)
    expect(page.locator("#term-input")).to_be_focused()
    page.keyboard.type("echo hola-$((40+2))")
    page.keyboard.press("Enter")
    expect(page.locator("#term-out")).to_contain_text("hola-42", timeout=10000)
    page.keyboard.type("cd /tmp")
    page.keyboard.press("Enter")
    expect(page.locator("#term-prompt")).to_have_text("PS /tmp> ", timeout=10000)
    page.keyboard.press("ArrowUp")
    expect(page.locator("#term-input")).to_have_value("cd /tmp")
    page.fill("#term-input", "sleep 30")
    page.keyboard.press("Enter")
    page.wait_for_timeout(300)
    page.click("#term-stop")
    expect(page.locator("#term-out")).to_contain_text("terminal nueva", timeout=10000)
    expect(page.locator("#term-input")).to_be_enabled(timeout=10000)
    page.screenshot(path=f"{W}/7c-terminal.png")
    page.click("#term-close")
    expect(page.locator("#term-status")).to_have_text("Terminal cerrada.")
    expect(page.locator("#term-open")).to_be_visible()
    page.click("#pc-tab-sesiones")
    expect(page.locator("#sessions-body")).to_contain_text("prueba de archivos")

    # Mover de empresa: a Beta desde la ficha; Acme no se puede borrar con PCs, Beta sí
    # una vez vacía; y de vuelta a Acme con «Asignar equipos» (PCs sin empresa).
    page.click("#move-client")
    expect(page.locator("#move-what")).to_contain_text("ahora en Acme")
    page.select_option("#move-company", label="Beta")
    page.click("#move-form button[type=submit]")
    expect(page.locator("#list-error")).to_contain_text("PC movida a «Beta»")
    expect(page.locator("#list-subtitle")).to_have_text("Beta")
    page.evaluate("location.hash = '#/empresas'")
    beta = page.locator("#companies-body tr", has_text="Beta")
    expect(beta.locator("td").nth(1)).to_have_text("1")
    beta.locator("button.more").click()
    page.locator("#row-menu button", has_text="Borrar empresa").click()
    expect(page.locator("#list-error")).to_contain_text("todavía tiene 1 PC")
    page.evaluate("location.hash = '#/equipos'")
    page.locator("#devices-body tr.clickable", has_text="Ana Pérez").locator("button.more").click()
    page.locator("#row-menu button", has_text="Mover a otra empresa").click()
    page.select_option("#move-company", label="— Sin empresa —")
    page.click("#move-form button[type=submit]")
    expect(page.locator("#devices-body tr.group-row[data-company='']")).to_contain_text("1 equipo")
    acme.locator("button", has_text="Asignar equipos").click()
    expect(page.locator("#assign-list")).to_contain_text("Ana Pérez")
    page.locator("#assign-list input[type=checkbox]").first.check()
    page.click("#assign-submit")
    expect(page.locator("#list-error")).to_contain_text("1 equipo asignado a «Acme»")
    expect(acme).to_contain_text("1 equipo")
    expect(page.locator("#devices-body tr.group-row[data-company='']")).to_have_count(0)
    page.screenshot(path=f"{W}/4b-equipos-grupos.png")
    page.evaluate("location.hash = '#/empresas'")
    beta = page.locator("#companies-body tr", has_text="Beta")
    beta.locator("button.more").click()
    page.locator("#row-menu button", has_text="Borrar empresa").click()
    expect(page.locator("#list-error")).to_contain_text("Empresa «Beta» borrada")
    expect(page.locator("#companies-body")).not_to_contain_text("Beta")

    # Usuarios: el administrador da de alta a un técnico con contraseña temporal.
    expect(page.locator("#nav-usuarios")).to_be_visible()
    page.evaluate("location.hash = '#/usuarios'")
    page.click("#new-user")
    page.fill("#user-form input[name=username]", "ana")
    page.fill("#user-form input[name=display_name]", "Ana Técnica")
    page.select_option("#user-form select[name=role]", "technician")
    page.click("#user-form button[type=submit]")
    expect(page.locator("#dlg-temp")).to_be_visible()
    temp = page.locator("#temp-password").inner_text()
    assert len(temp) == 19, f"contraseña temporal rara: {temp!r}"
    page.screenshot(path=f"{W}/8-usuario-creado.png")
    page.click("#dlg-temp button[type=submit]")
    expect(page.locator("#users-body tr[data-user=ana]")).to_contain_text("Pendiente")
    page.screenshot(path=f"{W}/9-usuarios.png")

    # La técnica entra por primera vez (otro navegador): elige contraseña y TOTP.
    ctx2 = b.new_context(viewport={"width": 1300, "height": 850}, locale="es-ES")
    p2 = ctx2.new_page()
    p2.on("console", lambda m: errors.append("consola 2: " + m.text) if m.type == "error" and not any(c in m.text for c in ("400", "401", "403")) else None)  # 400: contraseña repetida, a propósito
    p2.on("pageerror", lambda e: errors.append("excepción 2: " + str(e)))
    p2.goto(BASE + "/")
    p2.fill("#login-form input[name=username]", "ana")
    p2.fill("#login-form input[name=password]", temp)
    p2.click("#login-form button[type=submit]")
    expect(p2.locator("#view-account-setup")).to_be_visible()
    expect(p2.locator("#as-user")).to_have_text("Ana Técnica")
    expect(p2.locator("#as-secret")).not_to_be_empty()
    expect(p2.locator("#as-qr")).to_be_visible()
    secret2 = p2.locator("#as-secret").inner_text().replace(" ", "")
    # En una ventana baja la tarjeta no entra: la pantalla se desplaza con la rueda
    # (el body de la consola no se desplaza) y se llega al botón de abajo.
    p2.set_viewport_size({"width": 1300, "height": 560})
    p2.mouse.move(650, 280)
    p2.mouse.wheel(0, 2000)
    p2.wait_for_timeout(400)
    box = p2.locator("#account-setup-form button[type=submit]").bounding_box()
    assert box and box["y"] + box["height"] <= 560, f"no se llega al botón de «Configura tu cuenta»: {box}"
    assert p2.locator("#view-account-setup .login-brand").bounding_box()["y"] < 0, "no se desplazó"
    p2.set_viewport_size({"width": 1300, "height": 850})
    p2.fill("#account-setup-form input[name=password]", temp)
    p2.fill("#account-setup-form input[name=password2]", temp)
    p2.fill("#account-setup-form input[name=totp]", totp(secret2))
    p2.click("#account-setup-form button[type=submit]")
    expect(p2.locator("#as-error")).to_contain_text("distinta")
    p2.fill("#account-setup-form input[name=password]", "la contraseña de ana")
    p2.fill("#account-setup-form input[name=password2]", "la contraseña de ana")
    p2.screenshot(path=f"{W}/10-primer-ingreso.png")
    p2.click("#account-setup-form button[type=submit]")
    expect(p2.locator("#who")).to_have_text("Ana Técnica")
    expect(p2.locator("#nav-usuarios")).to_be_hidden()
    p2.evaluate("location.hash = '#/usuarios'")
    expect(p2.locator("#page")).to_contain_text("Solo un administrador")
    p2.evaluate("location.hash = '#/cuenta'")
    expect(p2.locator("#password-form")).to_be_visible()
    p2.screenshot(path=f"{W}/11-mi-cuenta.png")

    # El administrador la desactiva: su sesión cae.
    page.reload()
    page.evaluate("location.hash = '#/usuarios'")
    expect(page.locator("#users-body tr[data-user=ana]")).to_contain_text("Activo")
    page.locator("#users-body tr[data-user=ana] .more").click()
    page.locator("#row-menu button", has_text="Desactivar").click()
    expect(page.locator("#users-body tr[data-user=ana]")).to_contain_text("Desactivado")
    p2.evaluate("location.hash = '#/equipos'")
    expect(p2.locator("#view-login")).to_be_visible(timeout=10000)
    ctx2.close()

    # Passkeys con el autenticador virtual de Chromium (Windows Hello simulado).
    VA = {"protocol": "ctap2", "transport": "internal", "hasResidentKey": True,
          "hasUserVerification": True, "isUserVerified": True, "automaticPresenceSimulation": True}
    def virtual_authenticator(c, pg):
        cdp = c.new_cdp_session(pg)
        cdp.send("WebAuthn.enable")
        cdp.send("WebAuthn.addVirtualAuthenticator", {"options": VA})
        return cdp

    # El administrador agrega una passkey desde Mi cuenta y entra con ella.
    virtual_authenticator(ctx, page)
    page.evaluate("location.hash = '#/cuenta'")
    expect(page.locator("#passkey-list")).to_contain_text("Todavía no tienes passkeys")
    expect(page.locator("#totp-remove")).to_be_hidden()
    page.fill("#passkey-form input[name=name]", "Llave de prueba")
    page.fill("#passkey-form input[name=password]", "una contraseña larga de prueba")
    page.click("#passkey-form button[type=submit]")
    expect(page.locator("#passkey-msg")).to_have_text("Passkey agregada.")
    expect(page.locator("#passkey-list")).to_contain_text("Llave de prueba")
    expect(page.locator("#totp-remove")).to_be_visible()
    page.screenshot(path=f"{W}/12-passkeys.png")
    page.click("#user-btn")
    page.click("#logout")
    expect(page.locator("#view-login")).to_be_visible()
    page.fill("#login-form input[name=username]", "prueba")
    page.fill("#login-form input[name=password]", "una contraseña larga de prueba")
    page.click("#login-passkey")
    expect(page.locator("#who")).to_have_text("Técnico de prueba")

    # Un técnico nuevo configura su cuenta con passkey en lugar de la app.
    page.evaluate("location.hash = '#/usuarios'")
    page.click("#new-user")
    page.fill("#user-form input[name=username]", "beto")
    page.click("#user-form button[type=submit]")
    expect(page.locator("#dlg-temp")).to_be_visible()
    temp3 = page.locator("#temp-password").inner_text()
    page.click("#dlg-temp button[type=submit]")
    ctx3 = b.new_context(viewport={"width": 1300, "height": 850}, locale="es-ES")
    p3 = ctx3.new_page()
    p3.on("console", lambda m: errors.append("consola 3: " + m.text) if m.type == "error" and not any(c in m.text for c in ("401", "403")) else None)
    p3.on("pageerror", lambda e: errors.append("excepción 3: " + str(e)))
    virtual_authenticator(ctx3, p3)
    p3.goto(BASE + "/")
    p3.fill("#login-form input[name=username]", "beto")
    p3.fill("#login-form input[name=password]", temp3)
    p3.click("#login-form button[type=submit]")
    expect(p3.locator("#view-account-setup")).to_be_visible()
    p3.click("#as-passkey")
    expect(p3.locator("#as-passkey-ok")).to_be_visible()
    expect(p3.locator("#as-totp")).to_be_hidden()
    p3.fill("#account-setup-form input[name=password]", "la contraseña de beto")
    p3.fill("#account-setup-form input[name=password2]", "la contraseña de beto")
    p3.screenshot(path=f"{W}/13-primer-ingreso-passkey.png")
    p3.click("#account-setup-form button[type=submit]")
    expect(p3.locator("#who")).to_have_text("beto")
    p3.evaluate("location.hash = '#/cuenta'")
    expect(p3.locator("#totp-state")).to_contain_text("No tienes app")
    expect(p3.locator("#passkey-list button")).to_be_disabled()  # única: no se quita
    p3.click("#user-btn")
    p3.click("#logout")
    p3.fill("#login-form input[name=username]", "beto")
    p3.fill("#login-form input[name=password]", "la contraseña de beto")
    p3.click("#login-passkey")
    expect(p3.locator("#who")).to_have_text("beto")
    ctx3.close()

    # Marca propia: nombre, color, textos y logo.
    def write_png(path, w, h, rgb):
        import zlib
        raw = b"".join(b"\x00" + bytes(rgb) * w for _ in range(h))
        chunk = lambda t, d: struct.pack(">I", len(d)) + t + d + struct.pack(">I", zlib.crc32(t + d) & 0xffffffff)
        open(path, "wb").write(b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0))
                               + chunk(b"IDAT", zlib.compress(raw)) + chunk(b"IEND", b""))
    logo_png = f"{W}/logo.png"
    write_png(logo_png, 240, 120, (26, 127, 55))
    expect(page.locator("#nav-marca")).to_be_visible()
    page.evaluate("location.hash = '#/marca'")
    page.fill("#brand-form input[name=name]", "Soporte Acme")
    page.fill("#brand-form input[name=color]", "#ffff00")
    page.click("#brand-form button[type=submit]")
    expect(page.locator("#brand-msg")).to_contain_text("muy claro")
    page.fill("#brand-form input[name=color]", "#1a7f37")
    page.fill("#brand-form input[name=help_title]", "Soporte de Acme")
    page.click("#brand-form button[type=submit]")
    expect(page.locator("#list-error")).to_contain_text("Marca guardada", timeout=10000)
    expect(page.locator(".side-brand .brand-name")).to_have_text("Soporte Acme")
    expect(page.locator(".side-brand .brand-mark")).to_have_text("SA")
    expect(page.locator("#logo-limits")).to_contain_text("hasta 5 MB")
    expect(page.locator("#logo-limits")).to_contain_text("512 píxeles")
    page.set_input_files("#logo-file", logo_png)
    expect(page.locator("#list-error")).to_contain_text("Logo guardado", timeout=10000)
    expect(page.locator(".side-brand img.brand-logo")).to_be_visible()
    expect(page.locator("img.brand-preview.logo")).to_be_visible()
    page.screenshot(path=f"{W}/14-marca.png")
    page.goto(PUBLIC + "/")
    expect(page.locator("h1")).to_have_text("Soporte de Acme")
    expect(page.locator(".pub-foot")).to_contain_text("con tecnología de Open Connect")
    expect(page.locator(".steps")).to_contain_text("SoporteAcme.exe")
    color = page.evaluate("getComputedStyle(document.querySelector('.step-n')).backgroundColor")
    assert color == "rgb(26, 127, 55)", f"color de la marca: {color}"
    page.screenshot(path=f"{W}/15-ayuda-marca.png")

    # Reloj del equipo atrasado (como una VM restaurada): la ayuda avisa.
    import datetime
    ctx4 = b.new_context(locale="es-ES")  # el reloj falso vale para todo el contexto
    p4 = ctx4.new_page()
    p4.clock.install(time=datetime.datetime(2026, 7, 13, 12, 0, tzinfo=datetime.timezone.utc))
    p4.goto(PUBLIC + "/")
    expect(p4.locator("#clock-warn")).to_be_visible()
    expect(p4.locator("#clock-warn")).to_contain_text("La fecha de este equipo no es correcta")
    p4.screenshot(path=f"{W}/16-reloj-mal.png")
    ctx4.close()
    page.goto(PUBLIC + "/")
    expect(page.locator("#clock-warn")).to_be_hidden()

    # Eliminar la PC (con el agente instalado y en línea) desde su ficha.
    page.goto(BASE + "/#/equipos")
    expect(page.locator("#devices-body tr.clickable", has_text="Ana Pérez")).to_be_visible(timeout=10000)
    page.locator("#devices-body tr.clickable", has_text="Ana Pérez").click()
    expect(page.locator("#delete-client")).to_be_visible()
    page.click("#delete-client")
    expect(page.locator("#list-error")).to_contain_text("eliminada", timeout=10000)
    expect(page.locator("#list-title")).to_have_text("Equipos")
    expect(page.locator("#devices-body")).not_to_contain_text("Ana Pérez")
    page.evaluate("location.hash = '#/sesiones'")
    expect(page.locator("#sessions-body")).to_contain_text("Ana Pérez (eliminada)")
    page.screenshot(path=f"{W}/17-pc-eliminada.png")

    # Aviso de mudanza de dominio (equipo simulado que sigue en el nombre viejo).
    page.evaluate("location.hash = '#/equipos'")
    expect(page.locator("#devices-wrap")).to_be_visible()
    note = page.evaluate("""() => {
      stopPolling();
      st.devices = [{id: "00000000-0000-0000-0000-000000000001", client_id: 99, client_name: "Caja", hostname: "CAJA",
        moving: true, last_host: "ayuda.viejo.test", agent_version: "0.10.1", online: false}];
      pageEquipos.update();
      const n = document.getElementById("move-note");
      return n.classList.contains("hidden") ? "" : n.textContent;
    }""")
    assert "ayuda.viejo.test" in note and "anterior a la 0.11.0" in note, f"aviso de mudanza: {note!r}"
    page.evaluate("startPolling(); refresh()")

    # Avisos: webhook general (falla a propósito: dominio .invalid) y webhook propio.
    expect(page.locator("#nav-avisos")).to_be_visible()
    page.evaluate("location.hash = '#/avisos'")
    expect(page.locator("#webhooks-body")).to_contain_text("Todavía no hay webhooks")
    page.fill("#webhook-form input[name=name]", "Seguridad")
    page.select_option("#webhook-form select[name=kind]", "teams")
    page.fill("#webhook-form input[name=url]", "https://avisos.invalid/hook?token=SECRETO")
    page.click("#webhook-form button[type=submit]")
    row = page.locator("#webhooks-body tr[data-webhook=Seguridad]")
    expect(row).to_contain_text("Microsoft Teams")
    expect(row).to_contain_text("https://avisos.invalid/…")
    assert "SECRETO" not in page.content(), "la consola muestra la URL del webhook"
    row.locator("button", has_text="Probar").click()
    expect(page.locator("#list-error")).to_contain_text("no respondió bien", timeout=20000)
    expect(row).to_contain_text("Falló")
    # Idioma de los avisos: el sondeo no redibuja la lista sin cambios (cerraría el
    # selector abierto); al cambiarlo queda guardado.
    lang = row.locator("select[name=notice_lang]")
    expect(lang).to_have_value("es")
    row.evaluate("(r) => { r.dataset.same = '1'; }")
    for _ in range(2):
        with page.expect_response(lambda r: r.url.endswith("/api/webhooks")):
            pass
    expect(row).to_have_attribute("data-same", "1")
    lang.select_option("en")
    expect(page.locator("#list-error")).to_contain_text("recibe los avisos en inglés")
    page.reload()
    expect(row.locator("select[name=notice_lang]")).to_have_value("en")
    page.screenshot(path=f"{W}/18-avisos.png")
    page.evaluate("location.hash = '#/cuenta'")
    expect(page.locator("#mywebhook-current")).to_contain_text("No tienes un webhook propio")
    page.select_option("#mywebhook-form select[name=kind]", "discord")
    page.fill("#mywebhook-form input[name=url]", "https://discord.invalid/api/webhooks/1/SECRETO")
    page.click("#mywebhook-form button[type=submit]")
    expect(page.locator("#mywebhook-current")).to_contain_text("Discord")
    expect(page.locator("#mywebhook-current")).to_contain_text("https://discord.invalid/…")
    mine = page.locator("#mywebhook-current select[name=current_lang]")
    expect(mine).to_have_value("es")
    mine.select_option("en")
    expect(page.locator("#mywebhook-msg")).to_have_text("Guardado.")
    expect(page.locator("#mywebhook-form select[name=notice_lang]")).to_have_value("en")
    expect(mine).to_have_value("en")
    page.screenshot(path=f"{W}/19-mis-avisos.png")

    # Respaldos: en la carpeta del servidor, cifrados; «Respaldar ahora» y la lista.
    page.evaluate("location.hash = '#/respaldos'")
    expect(page.locator("#bk-kind")).to_have_value("local")
    page.check("#bk-form input[name=enabled]")
    page.fill("#bk-form input[name=backup_password]", "la contraseña de los respaldos")
    # Con un destino que tiene su propia contraseña, las dos se mandan por separado.
    page.select_option("#bk-kind", "smb")
    page.fill("#bk-fields input[name=password]", "la del recurso")
    sent = page.evaluate("pageRespaldos.formData()")
    assert sent["password"] == "la contraseña de los respaldos" and sent["dest"]["password"] == "la del recurso", sent
    page.select_option("#bk-kind", "local")
    page.click("#bk-form button[type=submit]")
    expect(page.locator("#bk-msg")).to_have_text("Guardado.")
    page.click("#bk-test")
    expect(page.locator("#bk-msg")).to_contain_text("Conexión correcta")
    page.click("#bk-run")
    expect(page.locator("#bk-last")).to_contain_text("bien", timeout=20000)
    expect(page.locator("#bk-body tr[data-name]")).to_have_count(1)
    files = [f for f in os.listdir(f"{W}/respaldos") if f.endswith(".ocbak")]
    assert len(files) == 1 and open(f"{W}/respaldos/{files[0]}", "rb").read(7) == b"OCBAK1\n", files
    page.screenshot(path=f"{W}/22-respaldos.png")

    # Seguridad: redes de la consola (no deja guardar una lista que te deje afuera).
    page.evaluate("location.hash = '#/seguridad'")
    expect(page.locator("#security-form")).to_be_visible()
    my_ip = page.locator("#your-ip").inner_text()
    page.fill("#security-form textarea[name=console_networks]", "10.99.0.0/16")
    page.click("#security-form button[type=submit]")
    expect(page.locator("#security-msg")).to_contain_text("te dejaría afuera")
    page.fill("#security-form textarea[name=console_networks]", my_ip + "\n10.99.0.0/16")
    page.click("#security-form button[type=submit]")
    expect(page.locator("#security-msg")).to_have_text("Guardado.")
    expect(page.locator("#security-form textarea[name=console_networks]")).to_have_value(
        (my_ip + "/32" if ":" not in my_ip else my_ip + "/128") + "\n10.99.0.0/16")
    page.screenshot(path=f"{W}/21-seguridad.png")
    page.fill("#security-form textarea[name=console_networks]", "")

    # Instaladores de una empresa: crear, copiar el enlace, bajarlo desde la página del
    # enlace (sin sesión) y desde la consola, y anularlo.
    page.evaluate("location.hash = '#/equipos'")
    page.locator("#devices-body tr.group-row[data-company='Acme'] button", has_text="Instalador").click()
    expect(page.locator("#installers-title")).to_have_text("Instaladores de «Acme»")
    expect(page.locator("#installers-list")).to_contain_text("Todavía no hay instaladores")
    page.select_option("#installer-form select[name=days]", "7")
    page.fill("#installer-form input[name=max_uses]", "25")
    page.click("#installer-form button[type=submit]")
    item = page.locator("#installers-list li[data-installer]")
    expect(item).to_have_count(1)
    expect(item).to_contain_text("PCs instaladas: 0 de 25")
    expect(item).to_contain_text("Vence el")
    item.locator("button", has_text="Copiar comando").click()
    assert "/api/public/installer" in page.evaluate("navigator.clipboard.readText()")
    item.locator("button", has_text="Copiar enlace").click()
    expect(item.locator("button", has_text="Copiado").first).to_be_visible()
    link = page.evaluate("navigator.clipboard.readText()")
    assert link.startswith(PUBLIC + "/instalar#"), link.split("#")[0]
    page.screenshot(path=f"{W}/25-instaladores.png")
    with page.expect_download() as dl:
        item.locator("a", has_text="Descargar").click()
    assert open(dl.value.path(), "rb").read().endswith(b"SOPTKT01")
    ctx5 = b.new_context(viewport={"width": 1100, "height": 900}, accept_downloads=True, locale="es-ES")
    p5 = ctx5.new_page()
    p5.on("pageerror", lambda e: errors.append("excepción 5: " + str(e)))
    p5.goto(PUBLIC + "/instalar")
    expect(p5.locator("#inst-missing")).to_be_visible()
    expect(p5.locator("#inst-button")).to_be_disabled()
    p5.goto(link)
    expect(p5.locator("#inst-button")).to_be_enabled()
    p5.click("a.lang-switch")  # el cambio de idioma conserva el enlace
    expect(p5.locator("#inst-button")).to_have_text("Download the installer")
    expect(p5.locator("#inst-button")).to_be_enabled()
    p5.click("a.lang-switch")
    expect(p5.locator("#inst-button")).to_have_text("Descargar el instalador")
    p5.screenshot(path=f"{W}/26-instalar.png", full_page=True)
    with p5.expect_download() as dl:
        p5.click("#inst-button")
    exe5 = open(dl.value.path(), "rb").read()
    assert exe5.endswith(b"SOPTKT01") and link.split("#")[1].encode() in exe5
    item.locator("button", has_text="Anular").click()
    expect(item).to_have_count(0)
    p5.click("#inst-button")
    expect(p5.locator(".pub-error[role=alert]").first).to_contain_text("Este instalador venció, se anuló")
    ctx5.close()
    page.click("#dlg-installers [data-close]")

    # Inglés, elegido en Mi cuenta: el menú, el título de la página y los errores del
    # servidor (uno con datos adentro) salen traducidos. Después, de vuelta al español.
    page.evaluate("location.hash = '#/cuenta'")
    page.select_option("#lang-select", "en")
    expect(page.locator("html")).to_have_attribute("lang", "en")
    expect(page.locator(".side-item[data-nav=equipos] .side-label")).to_have_text("Computers")
    page.evaluate("location.hash = '#/seguridad'")
    expect(page.locator("#list-title")).to_have_text("Security")
    page.fill("#security-form textarea[name=console_networks]", "10.99.0.0/16")
    page.click("#security-form button[type=submit]")
    expect(page.locator("#security-msg")).to_contain_text("it would lock you out of the console")
    page.fill("#security-form textarea[name=console_networks]", "cualquiera")
    page.click("#security-form button[type=submit]")
    expect(page.locator("#security-msg")).to_contain_text("invalid network")
    expect(page.locator("#security-msg")).to_contain_text("use for example")
    page.evaluate("location.hash = '#/equipos'")
    expect(page.locator("#list-title")).to_have_text("Computers")
    page.screenshot(path=f"{W}/23-ingles.png")
    page.evaluate("location.hash = '#/cuenta'")
    page.select_option("#lang-select", "es")
    expect(page.locator("html")).to_have_attribute("lang", "es")
    expect(page.locator(".side-item[data-nav=equipos] .side-label")).to_have_text("Equipos")
    # La ayuda en inglés con el enlace «English» (queda guardado) y de vuelta.
    page.goto(PUBLIC + "/")
    page.click("a.lang-switch")
    expect(page.locator("button[type=submit]")).to_have_text("Download the program")
    page.goto(PUBLIC + "/")
    expect(page.locator("html")).to_have_attribute("lang", "en")
    page.screenshot(path=f"{W}/24-ayuda-ingles.png")
    page.click("a.lang-switch")
    expect(page.locator("button[type=submit]")).to_have_text("Descargar el programa")
    page.goto(BASE + "/#/seguridad")
    expect(page.locator("#security-form")).to_be_visible()
    page.fill("#security-form textarea[name=console_networks]", "")

    # Cierre por inactividad (1 minuto para la prueba): aviso, «Seguir conectado» y cierre.
    page.fill("#security-form input[name=idle_minutes]", "1")
    page.click("#security-form button[type=submit]")
    expect(page.locator("#security-msg")).to_have_text("Guardado.")
    page.reload()
    expect(page.locator("#who")).to_be_visible()
    expect(page.locator("#dlg-idle")).to_be_visible(timeout=45000)
    page.screenshot(path=f"{W}/20-inactividad.png")
    page.click("#idle-stay")
    expect(page.locator("#dlg-idle")).to_be_hidden()
    expect(page.locator("#view-login")).to_be_visible(timeout=90000)
    expect(page.locator("#login-note")).to_contain_text("inactividad")
    time.sleep(1)
    agent.terminate()
    agent.wait(timeout=10)
    b.close()

log_text = open(f"{W}/agente.log").read()
assert "entrada: MouseButton" in log_text and "tecla KeyA" in log_text, "el agente no recibió la entrada"
if errors:
    print("ERRORES DEL NAVEGADOR:\n" + "\n".join(errors))
    sys.exit(1)
print("PRUEBA DE NAVEGADOR OK")
