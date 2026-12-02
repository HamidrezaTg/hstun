package org.ptunnel.shared.data

/**
 * Switches for parts of the app that are in the code but not offered in this version. [POOL] hides every pool screen (the quick
 * settings rows, the Servers pool card, the settings rows, Home's pool card) and makes a connect ignore the saved pool mode
 * (see [PoolProfiles.coreJson]). Tests that cover the pool set it on and put it back.
 */
object Features {
    var POOL: Boolean = false
}

/** Pool mode as it is used: the saved choice, and only when [Features.POOL] is on. */
val AppSettings.poolOn: Boolean get() = Features.POOL && poolMode
