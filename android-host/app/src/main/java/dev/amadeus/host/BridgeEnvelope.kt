package dev.amadeus.host

import com.google.gson.stream.JsonReader
import com.google.gson.stream.JsonToken
import java.io.StringReader
import java.nio.ByteBuffer
import java.util.UUID

/** The private engine channel only negotiates transport. It grants no OS permission. */
internal class BridgeEnvelope(read: (String) -> ByteArray) {
    private val schema = document(read("bridge.envelope.v2.schema.json"))
    private val keys = (schema["properties"] as Map<*, *>).keys
    private val required = schema["required"] as List<*>
    private val ops = (document(read("bridge.ops.v2.json"))["ops"] as List<*>)
        .map { it as Map<*, *> }.associateBy { it["op"] }
    private val identifier = Regex("[a-zA-Z0-9_./:-]{1,128}")
    private val steps = listOf("bridge.negotiate", "bridge.ready", "bridge.ack")
    private var epoch = ""
    private var step = 0
    private var start = 0L

    private fun validString(text: String): String {
        if (text.any { it.isSurrogate() }) require(Charsets.UTF_8.newEncoder().canEncode(text))
        return text
    }

    // Gson 2.10 also accepts mixed-case literals, raw controls in strings
    // and non-JSON escapes in its default reader mode.
    private fun checkSyntax(text: String) {
        var quoted = false
        var escaped = false
        for ((i, c) in text.withIndex()) {
            when {
                escaped -> {
                    require(c in "\"\\/bfnrtu")
                    escaped = false
                }
                c == '"' -> quoted = !quoted
                quoted && c == '\\' -> escaped = true
                quoted -> require(c >= ' ')
                c in 'A'..'Z' -> require(c == 'E' && i > 0 && text[i - 1] in '0'..'9')
            }
        }
    }

    private fun value(reader: JsonReader, depth: Int): Any? {
        require(depth <= 64)
        return when (reader.peek()) {
            JsonToken.BEGIN_OBJECT -> {
                reader.beginObject()
                val obj = mutableMapOf<String, Any?>()
                while (reader.hasNext()) {
                    val key = validString(reader.nextName())
                    require(key !in obj)
                    obj[key] = value(reader, depth + 1)
                }
                reader.endObject()
                obj
            }
            JsonToken.BEGIN_ARRAY -> {
                reader.beginArray()
                val array = mutableListOf<Any?>()
                while (reader.hasNext()) array.add(value(reader, depth + 1))
                reader.endArray()
                array
            }
            JsonToken.STRING -> validString(reader.nextString())
            JsonToken.BOOLEAN -> reader.nextBoolean()
            JsonToken.NULL -> { reader.nextNull(); null }
            JsonToken.NUMBER -> {
                val number = reader.nextString().toBigDecimal()
                require(number.abs() <= 9007199254740991L.toBigDecimal())
                number
            }
            else -> error("invalid token")
        }
    }

    private fun document(raw: ByteArray): Map<*, *> {
        require(raw.size <= 65536)
        val text = Charsets.UTF_8.newDecoder().decode(ByteBuffer.wrap(raw)).toString()
        require(!text.startsWith('\uFEFF'))
        return JsonReader(StringReader(text)).use { reader ->
            val obj = value(reader, 0) as Map<*, *>
            require(reader.peek() == JsonToken.END_DOCUMENT)
            obj
        }
    }

    private fun integer(n: Any?) = (n as java.math.BigDecimal).longValueExact()
    private fun id(v: Any?) = v is String && identifier.matches(v)

    private fun frame(raw: ByteArray): Map<*, *> {
        val f = document(raw)
        require(keys.containsAll(f.keys) && f.keys.containsAll(required))
        require(integer(f["v"]) == 2L && integer(f["seq"]) > 0 && integer(f["ts"]) > 0)
        require(integer(f["ttl"]) in 1L..300000L)
        for (k in listOf("id", "traceId", "epoch", "ticket", "uiProof", "replyTo", "requestId"))
            if (k in f) require(id(f[k]))
        return f
    }

    // Host methods live only on the private engine channel, never in the
    // WebView operation registry.
    fun hostRequest(raw: String): Map<*, *> {
        require(raw.length <= 65536)
        checkSyntax(raw)
        val f = frame(validString(raw).toByteArray())
        require(f.size == required.size + 1 && f["payload"] is Map<*, *>)
        require(f["capability"] == "host" && f["kind"] == "request" && id(f["op"]))
        return f
    }

    @Synchronized
    fun readyFor(requestEpoch: Any?) = step == steps.size && requestEpoch == epoch

    fun parse(raw: ByteArray): Map<*, *> {
        val f = frame(raw)
        val op = requireNotNull(ops[f["op"]])
        require(op["capability"] == f["capability"])
        if (f["kind"] != "request") require(listOf("ticket", "uiProof", "requestId").none { it in f })
        if (f["kind"] == "response") {
            require(op["requestResponse"] == true && "replyTo" in f && f["replyTo"] != f["id"])
            require("payload" !in f && ("error" in f) != ("result" in f))
            if ("error" in f) {
                val error = f["error"] as Map<*, *>
                require(error.size == 2 && id(error["code"]) && (error["message"] as String).isNotEmpty())
            }
        } else {
            require(op["kind"] == f["kind"] && listOf("replyTo", "result", "error").none { it in f })
            val args = f["payload"] as Map<*, *>
            val fields = op["fields"] as Map<*, *>
            require(fields.keys.containsAll(args.keys))
            for ((name, type) in fields) {
                val field = type as String
                if (field.endsWith("?") && name !in args) continue
                val arg = args[name]
                require(when (field.removeSuffix("?")) {
                    "int" -> integer(arg) >= 0
                    "bool" -> arg is Boolean
                    "string" -> arg is String
                    "object" -> arg is Map<*, *>
                    "strings" -> arg is List<*> && arg.all { it is String }
                    else -> false
                })
            }
            if (op["mode"] == "write") {
                require("requestId" in f && f["requestId"] != f["id"] && f["requestId"] != args["continuationId"])
                require("requestId" !in args || args["requestId"] == f["requestId"])
            } else require("requestId" !in f)
        }
        return f
    }

    @Synchronized
    fun handshake(raw: ByteArray, now: Long = System.nanoTime()): Map<String, Any> {
        val f = parse(raw)
        require(f["kind"] == "request" && f["op"] == steps.getOrNull(step))
        if (step == 0) {
            epoch = f["epoch"] as String
            start = now
        }
        require(epoch == f["epoch"] && integer(f["seq"]) == step + 1L && now - start < 3_000_000_000L)
        step++
        return mapOf(
            "v" to 2, "kind" to "response", "epoch" to epoch, "seq" to step,
            "ts" to System.currentTimeMillis(), "ttl" to integer(f["ttl"]),
            "op" to steps[step - 1], "capability" to "bridge", "traceId" to f["traceId"] as String,
            "id" to UUID.randomUUID().toString(), "replyTo" to f["id"] as String,
            "result" to mapOf("ok" to true, "version" to 2),
        )
    }
}
