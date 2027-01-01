package dev.amadeus.host

import com.google.gson.JsonParser
import java.io.File
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class BridgeEnvelopeTest {
    private val dir = File("../../contracts")
    private val bridge = BridgeEnvelope { File(dir, it).readBytes() }

    @Test fun sharedEnvelopes() {
        val cases = File(dir, "fixtures/bridge.v2.cases.json").readText()
        for (item in JsonParser.parseString(cases).asJsonArray) {
            val test = item.asJsonObject
            val parsed = runCatching { bridge.parse(test["raw"].asString.toByteArray()) }
            assertEquals(test["name"].asString, test["valid"].asBoolean, parsed.isSuccess)
        }
        assertTrue(runCatching { bridge.parse(ByteArray(65537)) }.isFailure)
    }

    @Test fun controlSequence() {
        fun frame(seq: Int, op: String) =
            """{"v":2,"id":"r$seq","epoch":"p","seq":$seq,"ts":1,"kind":"request","capability":"bridge","op":"bridge.$op","traceId":"t","ttl":3000,"payload":{}}""".toByteArray()
        assertTrue(runCatching { bridge.handshake(frame(2,"ready")) }.isFailure)
        listOf("negotiate","ready","ack").forEachIndexed { index, op ->
            val n = index + 1
            val result = bridge.handshake(frame(n,op))
            val reply = bridge.parse(com.google.gson.Gson().toJson(result).toByteArray())
            assertEquals("r$n", reply["replyTo"])
            assertEquals("response", reply["kind"])
        }
        assertTrue(runCatching { bridge.handshake(frame(3,"ack")) }.isFailure)
    }
}
