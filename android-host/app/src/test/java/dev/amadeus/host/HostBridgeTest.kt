package dev.amadeus.host

import dev.oneo.nsgo.NsgoView
import java.io.File
import org.junit.Assert.*
import org.junit.Test

class HostBridgeTest {
    private val envelope = BridgeEnvelope { File("../../contracts", it).readBytes() }
    private val legacy = mutableMapOf<String, NsgoView.HostHandler>()
    private val bridge = HostBridge(envelope) { name, handler -> legacy[name] = handler }

    private class Reply : NsgoView.HostReply {
        val replies = mutableListOf<Any?>()
        override fun resolve(result: Any?) { replies.add(result) }
        override fun reject(error: String?) { fail("unstructured error") }
        fun response() = replies.single() as Map<*, *>
        fun error() = response()["error"] as Map<*, *>
    }

    init {
        listOf("negotiate", "ready", "ack").forEachIndexed { i, op ->
            val seq = i + 1
            envelope.handshake(
                """{"v":2,"id":"r$seq","epoch":"e","seq":$seq,"ts":1,"kind":"request","capability":"bridge","op":"bridge.$op","traceId":"t","ttl":3000,"payload":{}}""".toByteArray(),
            )
        }
    }

    private fun frame(op: String = "test", payload: String = "{}", ts: Long = System.currentTimeMillis()) =
        """{"v":2,"id":"req","epoch":"e","seq":7,"ts":$ts,"kind":"request","capability":"host","op":"$op","traceId":"t","ttl":5000,"payload":$payload}"""

    private fun dispatch(data: Any?) = Reply().also { bridge.dispatch(data, it) }

    @Test fun sharedRegistrationAndCorrelation() {
        bridge.handle("test", "key") { data, reply -> reply.resolve((data as Map<*, *>)["key"]) }
        bridge.handle("empty") { data, reply -> reply.resolve((data as Map<*, *>).isEmpty()) }
        assertEquals(legacy.keys, bridge.handlers().map { it["name"] }.toSet())
        assertTrue(bridge.handlers().all { it["version"] == 1 && it["cancellable"] == false })
        val v1 = Reply()
        legacy.getValue("test").call(mapOf("key" to "legacy"), v1)
        assertEquals("legacy", v1.replies.single())
        assertEquals(true, dispatch(frame("empty")).response()["result"])
        val r = dispatch(frame(payload = """{"key":"ok"}""")).response()
        assertEquals("ok", r["result"])
        assertFalse("error" in r)
        assertNotEquals("req", r["id"])
        for ((key, value) in mapOf("v" to 2, "kind" to "response", "replyTo" to "req", "seq" to 7L,
            "epoch" to "e", "op" to "test", "traceId" to "t", "capability" to "host")) {
            assertEquals(value, r[key])
        }
    }

    @Test fun asynchronousCompletionOnlyOnce() {
        lateinit var pending: NsgoView.HostReply
        bridge.handle("test") { _, reply -> pending = reply }
        val first = dispatch(frame())
        assertTrue(first.replies.isEmpty())
        pending.reject("private")
        pending.resolve(1)
        assertEquals("HANDLER_FAILED", first.error()["code"])
        assertEquals(true, first.error()["dispatched"])
        assertFalse("result" in first.response())
        assertFalse(first.response().toString().contains("private"))
        val second = dispatch(frame())
        pending.resolve(2)
        pending.resolve(3)
        pending.reject("late")
        assertEquals(2, second.response()["result"])
        bridge.handle("throw") { _, _ -> error("private") }
        assertEquals("HANDLER_FAILED", dispatch(frame("throw")).error()["code"])
    }

    @Test fun rejectsBeforeDispatch() {
        var calls = 0
        bridge.handle("test", "key") { _, reply -> calls++; reply.resolve(true) }
        val valid = frame()
        for (bad in listOf(
            null, emptyMap<String, String>(), "[]", valid + "{}", valid + " x",
            valid.replace("\"v\":2", "\"v\":2,\"v\":2"),
            valid.replace("\"v\":2", "\"v\":2,\"unknown\":2"),
            valid.replace("\"seq\":7,", ""), valid.replace(",\"payload\":{}", ""),
            valid.replace("request", "response"), valid.replace("host", "bridge"),
            valid.replace("5000", "0"), valid.replace("5000", "300001"),
            valid.replace("\"seq\":7", "\"seq\":7.5"),
            valid.replace("\"seq\":7", "\"seq\":9007199254740992"),
            frame(payload = "[]"), frame(payload = """{"other":1}"""),
            frame(payload = """{"key":{"x":1,"x":2}}"""), frame(payload = """{"key":9007199254740992}"""),
            frame(payload = """{"key":"${"大".repeat(22000)}"}"""),
            frame(payload = """{"key":TRUE}"""), frame(payload = """{"key":"\'"}"""),
            frame(payload = """{"key":"${'\n'}"}"""),
            frame(payload = """{"key":"\ud800"}"""), frame(payload = """{"key":"${'\ud800'}"}"""),
        )) {
            val error = dispatch(bad).error()
            assertEquals("INVALID_FRAME", error["code"])
            assertEquals(false, error["dispatched"])
        }
        assertEquals("UNKNOWN_OP", dispatch(frame("absent")).error()["code"])
        assertEquals("EXPIRED", dispatch(frame(ts = 1)).error()["code"])
        assertEquals("STALE_EPOCH", dispatch(valid.replace("\"e\"", "\"old\"")).error()["code"])
        assertEquals(0, calls)
    }
}
