package e2e

import "hstun/internal/config"

// patternOff is the behaviour before the randomised pattern: no request cap
// (1000 is never reached), the old 15-20 s age, no idle gap, no connection cap.
func patternOff(c *config.ClientSection) {
	zero := 0
	c.ChunkConnRequests = "1000"
	c.ChunkConnAge = "15s-20s"
	c.ChunkReuseGap = -1
	c.ChunkNewConnsPerSec = &zero
}
