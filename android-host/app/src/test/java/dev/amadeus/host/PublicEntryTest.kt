package dev.amadeus.host

import android.content.Intent
import org.junit.Assert.*
import org.junit.Test

class PublicEntryTest {
    @Test fun fixedPublicTargetsOnly() {
        val dialer = PublicEntry.decode(mapOf("entryId" to "dialer"))!!
        assertEquals(Intent.ACTION_DIAL, dialer.action)
        assertEquals("tel:", dialer.target)
        assertEquals("geo:0,0?q=", PublicEntry.decode(mapOf("entryId" to "maps"))?.target)
        assertNull(PublicEntry.decode(mapOf("entryId" to "maps", "q" to "here")))
        for (id in listOf("maps\n", "dialer:112", "send", "tel:", "payment", "settings", "delete")) {
            assertNull(PublicEntry.decode(mapOf("entryId" to id)))
        }
    }
}
