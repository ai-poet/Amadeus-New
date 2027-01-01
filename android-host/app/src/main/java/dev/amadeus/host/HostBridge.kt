package dev.amadeus.host

import dev.oneo.nsgo.NsgoView
import java.util.UUID
import java.util.concurrent.atomic.AtomicBoolean

/** Both transports invoke the same handler on the NSGo dispatch thread. */
internal class HostBridge(
    private val envelope: BridgeEnvelope,
    private val registerV1: (String, NsgoView.HostHandler) -> Unit,
) {
    companion object {
        val instance = UUID.randomUUID().toString()
    }

    private data class Route(val fields: Set<String>, val handler: NsgoView.HostHandler)
    private val routes = mutableMapOf<String, Route>()

    fun handle(name: String, vararg fields: String, handler: NsgoView.HostHandler) {
        require(name !in routes)
        routes[name] = Route(fields.toSet(), handler)
        registerV1(name, handler)
    }

    // Cancellation and release use dedicated operations with their own IDs.
    fun handlers() = routes.keys.map {
        mapOf("name" to it, "version" to 1, "cancellable" to false)
    }

    fun dispatch(data: Any?, reply: NsgoView.HostReply) {
        val request = runCatching { envelope.hostRequest(data as String) }.getOrNull()
        val op = request?.get("op") as? String ?: "invalid"
        val ttl = (request?.get("ttl") as? Number)?.toLong() ?: 1L
        val sent = AtomicBoolean()
        fun answer(result: Any?, code: String? = null, dispatched: Boolean = false) {
            if (!sent.compareAndSet(false, true)) return
            val response = mutableMapOf<String, Any?>(
                "v" to 2, "kind" to "response", "capability" to "host", "op" to op,
                "id" to UUID.randomUUID().toString(), "replyTo" to (request?.get("id") ?: "invalid"),
                "epoch" to (request?.get("epoch") ?: "invalid"),
                "seq" to ((request?.get("seq") as? Number)?.toLong() ?: 1L),
                "traceId" to (request?.get("traceId") ?: "invalid"),
                "ts" to System.currentTimeMillis(), "ttl" to ttl,
            )
            if (code == null) response["result"] = result
            else response["error"] = mapOf("code" to code, "message" to code, "dispatched" to dispatched)
            reply.resolve(response)
        }

        if (request == null) return answer(null, "INVALID_FRAME")
        if (!envelope.readyFor(request["epoch"])) return answer(null, "STALE_EPOCH")
        val route = routes[op] ?: return answer(null, "UNKNOWN_OP")
        val payload = request["payload"] as Map<*, *>
        if (payload.keys.any { it !in route.fields }) return answer(null, "INVALID_FRAME")
        val age = System.currentTimeMillis() - (request["ts"] as Number).toLong()
        if (age < 0 || age >= ttl) return answer(null, "EXPIRED")

        val callback = object : NsgoView.HostReply {
            override fun resolve(result: Any?) = answer(result)
            override fun reject(error: String?) = answer(null, "HANDLER_FAILED", true)
        }
        try {
            route.handler.call(payload, callback)
        } catch (_: Exception) {
            callback.reject(null)
        }
    }
}
