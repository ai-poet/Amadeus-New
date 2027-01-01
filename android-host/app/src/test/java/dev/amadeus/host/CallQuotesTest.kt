package dev.amadeus.host

import org.junit.Assert.assertEquals
import org.junit.Test

class CallQuotesTest {
    @Test fun plainTextNormalizesLinesAndControls() {
        assertEquals("她说 <b>早</b>", plainCallText(" \n她说\u202E\t<b>早</b>  "))
        assertEquals("", plainCallText(" \r\n\t"))
    }

    @Test fun truncateAtUnicodeCodePointBoundary() {
        val line = "🌅".repeat(160)
        assertEquals(line, plainCallText(line + "尾"))
    }
}
