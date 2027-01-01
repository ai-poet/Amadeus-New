package dev.amadeus.host

import org.junit.Assert.*
import org.junit.Test

class AppointmentsTest {
    @Test fun onlyLiveOwnedNotificationCanBeOpenedOnce() {
        fun click(state: String = "posted", user: String = "a", key: String = "action", now: Long = 101L) =
            appointmentClickAllowed(state, "a", user, "action", key, 100L, now)
        assertTrue(click())
        assertTrue(click("shown"))
        assertFalse(click(user = "b"))
        assertFalse(click(key = "other"))
        assertFalse(click("cancelled"))
        assertFalse(click("accepted"))
        assertFalse(click(now = 99))
        assertFalse(click(now = 60_100))
    }

    @Test fun duplicateOrStaleWakeCannotRing() {
        var persisted = "scheduled"
        var effects = 0
        for (broadcast in listOf(99L, 100L, 100L)) {
            val next = appointmentDue(persisted, 100, broadcast, 100, false)
            if (next != "ignore") persisted = next
            if (next == "posted") effects++
        }
        assertEquals(1, effects)
        assertEquals("ignore", appointmentDue("cancelled", 100, 100, 100, false))
        assertEquals("expired", appointmentDue("scheduled", 100, 100, 300_100, false))
        val skipped = appointmentDue("scheduled", 100, 100, 100, true)
        assertEquals("expired", skipped)
        assertEquals("ignore", appointmentDue(skipped, 100, 100, 101, false))
    }

    @Test fun consumptionRequiresFreshAcceptedAction() {
        assertTrue(canConsumeAppointment("accepted", false, 123, 124))
        assertFalse(canConsumeAppointment("accepted", true, 123, 124))
        assertFalse(canConsumeAppointment("accepted", false, 123, 60_123))
        assertFalse(canConsumeAppointment("accepted", false, 123, 122))
        for (state in listOf("posted", "shown", "cancelled", "declined", "missed", "expired"))
            assertFalse(canConsumeAppointment(state, false, 123, 124))
    }
}
