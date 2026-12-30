package panel

import "time"

// NextReset returns the first reset time after t for the period. day is the day of the month for "monthly" (1-28, 0 means the 1st);
// for "weekly" and "daily" the next midnight (UTC) that is a whole number of weeks, or days, after anchor.
// A period of "" or "none" returns 0.
func NextReset(t time.Time, period string, day int, anchor time.Time) int64 {
	t = t.UTC()
	switch period {
	case "daily":
		d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1)
		return d.Unix()
	case "weekly":
		a := time.Date(anchor.Year(), anchor.Month(), anchor.Day(), 0, 0, 0, 0, time.UTC)
		if a.IsZero() || a.Year() < 2000 {
			a = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
		}
		for !a.After(t) {
			a = a.AddDate(0, 0, 7)
		}
		return a.Unix()
	case "monthly":
		if day < 1 || day > 28 {
			day = 1
		}
		d := time.Date(t.Year(), t.Month(), day, 0, 0, 0, 0, time.UTC)
		if !d.After(t) {
			d = time.Date(t.Year(), t.Month()+1, day, 0, 0, 0, 0, time.UTC)
		}
		return d.Unix()
	}
	return 0
}

// ExpiryDate is the date (UTC, YYYY-MM-DD) an exit key must carry for a panel expiry in Unix seconds: the day after, so the key works
// to the end of the last day. 0 means "never".
func ExpiryDate(expire int64) string {
	if expire <= 0 {
		return "never"
	}
	return time.Unix(expire, 0).UTC().AddDate(0, 0, 1).Format("2006-01-02")
}

// sameExpiry compares the expiry an exit reports (RFC 3339 or "never") with the date the panel wants.
func sameExpiry(exitValue, want string) bool {
	if want == "never" {
		return exitValue == "never" || exitValue == ""
	}
	if len(exitValue) < 10 {
		return false
	}
	return exitValue[:10] == want
}
