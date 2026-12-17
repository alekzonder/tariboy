package tasksmodule

import (
	"math"
	"time"
)

// cooldownWait returns zero when delivery is due. If the remaining wait
// exceeds a Duration, wake in a day to check the original cooldown again.
func cooldownWait(start, now time.Time, seconds int) time.Duration {
	const recheck = 24 * time.Hour
	const second = int64(time.Second)

	// Canonical timestamps can span more than a Duration in nanoseconds.
	elapsed := now.Unix() - start.Unix()
	nanos := int64(now.Nanosecond() - start.Nanosecond())
	if nanos < 0 {
		elapsed--
		nanos += second
	}
	if elapsed >= int64(seconds) {
		return 0
	}
	if elapsed < 0 && int64(seconds) > math.MaxInt64+elapsed {
		return recheck // Clock rollback would overflow the subtraction.
	}

	// Split off the last (possibly partial) second before converting to
	// nanoseconds so that even a wait of exactly MaxInt64 ns fits.
	whole := int64(seconds) - elapsed - 1
	last := second - nanos
	if whole > (math.MaxInt64-last)/second {
		return recheck
	}
	return time.Duration(whole*second + last)
}
