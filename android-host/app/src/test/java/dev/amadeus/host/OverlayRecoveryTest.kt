package dev.amadeus.host

import dev.amadeus.host.OverlayRecovery.Failure
import org.junit.Assert.*
import org.junit.Test

class OverlayRecoveryTest {
    @Test fun helpRequiresCurrentFailedTaskAndPersistsPerReason() {
        var now = 123L
        val store = mutableMapOf<String, Long>()
        fun create() = OverlayRecovery({ now }, store::get) { key, time -> store[key] = time }
        val first = create()
        val routes = mutableListOf<String>()
        fun open(key: String) = routes.add(key)
        first.update(1)
        assertFalse(first.helpClicked(1, Failure.WINDOW, ::open))
        first.update(2, failure = Failure.WINDOW)
        assertFalse(first.helpClicked(1, Failure.WINDOW, ::open))
        assertFalse(first.helpClicked(2, Failure.REMOVED, ::open))
        assertTrue(routes.isEmpty())
        assertTrue(first.helpClicked(2, Failure.WINDOW, ::open))
        assertFalse(first.helpClicked(2, Failure.WINDOW, ::open))
        val next = create()
        next.update(1, failure = Failure.REMOVED)
        assertTrue(next.helpClicked(1, Failure.REMOVED, ::open))
        next.update(2, failure = Failure.WINDOW)
        now--
        assertFalse(next.canHelp(Failure.WINDOW))
        now += OverlayRecovery.WEEK_MS
        assertFalse(next.canHelp(Failure.WINDOW))
        now++
        assertTrue(next.helpClicked(2, Failure.WINDOW, ::open))
        assertEquals(listOf("oem.backgroundActivity", "oem.autostart", "oem.backgroundActivity"), routes)
        next.update(3)
        assertFalse(next.helpClicked(2, Failure.WINDOW, ::open))
    }

    @Test fun handStopAndReplacementInvalidateRecovery() {
        val state = OverlayRecovery({ 0L }, { null }) { _, _ -> fail() }
        state.present(2, passive = true, elapsed = 1000)
        assertTrue(state.passive)
        assertEquals(30_000L, state.remaining(1000))
        assertEquals(1L, state.remaining(30999))
        assertFalse(state.opening(2))
        assertFalse(state.present(2, true, 30000))
        assertEquals(0L, state.remaining(31000))
        assertEquals(0L, state.remaining(60000))
        assertTrue(state.update(3, failure = OverlayRecovery.reason("notification")))
        assertFalse(state.passive)
        assertFalse(state.present(2, passive = true, elapsed = 1000))
        assertEquals(Failure.NOTIFICATION, state.failure)
        assertTrue(state.update(4))
        assertNull(state.failure)
        assertFalse(state.present(4, passive = true, elapsed = 0))
        assertFalse(state.update(3, failure = Failure.PERMISSION))
        assertFalse(state.passive)
        assertFalse(state.canHelp(Failure.NOTIFICATION))
        assertTrue(state.opening(5))
        assertFalse(state.opening(5))
        assertTrue(state.present(5, passive = true, elapsed = 0))
        assertFalse(state.update(4))
        assertTrue(state.passive)
    }
}
