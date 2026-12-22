package net.openconnect.soporte

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class ProtoTest {
    @Test
    fun hostname() {
        assertEquals("Pixel-7-Pro", Proto.hostname("Pixel 7 Pro"))
        assertEquals("SM-S918B", Proto.hostname("SM-S918B"))
        assertEquals("Galaxy-", Proto.hostname("Galaxy ™"))
        assertEquals("Android", Proto.hostname("  "))
        assertEquals(63, Proto.hostname("x".repeat(100)).length)
    }

    @Test
    fun servers() {
        assertTrue(Proto.validServer("https://ayuda.ejemplo.com", false))
        assertTrue(Proto.validServer("https://ayuda.ejemplo.com:8443", false))
        assertFalse(Proto.validServer("http://ayuda.ejemplo.com", false))
        assertTrue(Proto.validServer("http://127.0.0.1:18080", true))
        assertFalse(Proto.validServer("https://ayuda.ejemplo.com/x", false))
        assertFalse(Proto.validServer("https://u@ayuda.ejemplo.com", false))
        assertFalse(Proto.validServer("javascript:alert(1)", true))
        assertFalse(Proto.validServer("", true))
    }

    @Test
    fun websocketMustBeSameServer() {
        val s = "https://ayuda.ejemplo.com"
        assertTrue(Proto.wsMatches(s, "wss://ayuda.ejemplo.com/ws/agent", false))
        assertTrue(Proto.wsMatches(s, "wss://ayuda.ejemplo.com:443/ws/agent", false))
        assertFalse(Proto.wsMatches(s, "wss://otro.ejemplo.com/ws/agent", false))
        assertFalse(Proto.wsMatches(s, "ws://ayuda.ejemplo.com/ws/agent", false))
        assertFalse(Proto.wsMatches(s, "wss://ayuda.ejemplo.com/ws/device", false))
        assertFalse(Proto.wsMatches(s, "wss://ayuda.ejemplo.com:8443/ws/agent", false))
        assertTrue(Proto.wsMatches("http://127.0.0.1:18080", "ws://127.0.0.1:18080/ws/agent", true))
    }

    @Test
    fun messagesOut() {
        val c = JSONObject(Proto.consent(true))
        assertEquals("consent", c.getString("type"))
        assertTrue(c.getBoolean("granted"))
        assertTrue(c.getBoolean("view_only"))
        assertFalse(JSONObject(Proto.consent(false)).has("view_only"))
        val h = JSONObject(Proto.handshake("tk", "Pixel-7", "Android 14"))
        assertEquals("android", h.getString("platform"))
        assertEquals(1080, JSONObject(Proto.screen(1080, 2400)).getInt("width"))
    }

    @Test
    fun messagesIn() {
        assertEquals(Proto.Msg.State("active", true, "Vincent"),
            Proto.parse("""{"type":"state","state":"active","console":true,"operator":"Vincent"}"""))
        assertEquals(Proto.Msg.Ended("operator"), Proto.parse("""{"type":"ended","reason":"operator"}"""))
        assertEquals(Proto.Msg.Touch("down", 0.5f, 0.25f, 0),
            Proto.parse("""{"type":"input","kind":"mousedown","x":0.5,"y":0.25,"button":0}"""))
        assertEquals(Proto.Msg.Other, Proto.parse("""{"type":"input","kind":"mousemove","x":1.5,"y":0}"""))
        assertEquals(Proto.Msg.Nav("home"), Proto.parse("""{"type":"input","kind":"nav","code":"home"}"""))
        assertEquals(Proto.Msg.Other, Proto.parse("""{"type":"input","kind":"nav","code":"power"}"""))
        assertEquals(Proto.Msg.Key(true, "KeyA", "a"), Proto.parse("""{"type":"input","kind":"keydown","code":"KeyA","key":"a"}"""))
        val w = Proto.parse("""{"type":"input","kind":"wheel","dy":120}""") as Proto.Msg.Wheel
        assertNull(w.x)
        assertEquals(120f, w.dy)
        assertEquals(Proto.Msg.Other, Proto.parse("no es json"))
        assertEquals(Proto.Msg.Other, Proto.parse("""{"type":"fs_list","req":1,"path":"C:\\"}"""))
    }

    @Test
    fun touches() {
        val t = TouchTracker()
        assertNull(t.up(0.1f, 0.1f, 5))
        t.down(0.5f, 0.5f, 0)
        t.move(0.5f, 0.501f, 30)
        val tap = t.up(0.5f, 0.501f, 60)!!
        assertTrue(TouchTracker.isTap(tap, 1080, 2400, 24f))
        assertEquals(60, TouchTracker.duration(tap))
        assertFalse(t.active)

        t.down(0.5f, 0.8f, 0)
        for (i in 1..500) t.move(0.5f, 0.8f - i * 0.001f, i.toLong())
        val swipe = t.up(0.5f, 0.2f, 600)!!
        assertFalse(TouchTracker.isTap(swipe, 1080, 2400, 24f))
        assertTrue(swipe.size <= TouchTracker.MAX_POINTS + 1)
        assertEquals(0.2f, swipe.last().y)
    }
}
