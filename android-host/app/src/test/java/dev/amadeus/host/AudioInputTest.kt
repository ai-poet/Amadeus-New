package dev.amadeus.host

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class AudioInputTest {
    @Test fun stopBeforeForwardingOnPreemptionOrRouteChange() {
        assertTrue(inputStillOwned(4, 4, false, false))
        assertFalse(inputStillOwned(4, 7, false, false))
        assertFalse(inputStillOwned(4, null, false, false))
        assertFalse(inputStillOwned(4, 4, true, false))
        assertFalse(inputStillOwned(4, 4, false, true))
    }
}
