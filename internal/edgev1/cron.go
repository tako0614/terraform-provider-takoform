package edgev1

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

var edgeCronTerm = regexp.MustCompile(`^(?:(\*)|(0|[1-9][0-9]*)(?:-(0|[1-9][0-9]*))?)(?:/([1-9][0-9]*))?$`)

var edgeCronRanges = [...]struct {
	min int
	max int
}{
	{0, 59},
	{0, 23},
	{1, 31},
	{1, 12},
	{0, 6},
}

// isEdgeCron validates the five-field Edge UTC cron grammar. If matchingMinute
// is non-nil, it also verifies that the expression selects that UTC minute.
func isEdgeCron(value string, matchingMinute *time.Time) bool {
	// Valid expressions are ASCII, so bytes and UTF-16 code units agree.
	if len(value) > 64 {
		return false
	}
	parts := strings.Split(value, " ")
	if len(parts) != len(edgeCronRanges) {
		return false
	}

	minute := [5]int{}
	if matchingMinute != nil {
		utc := matchingMinute.UTC()
		minute = [5]int{utc.Minute(), utc.Hour(), utc.Day(), int(utc.Month()), int(utc.Weekday())}
	}
	var matches [5]bool
	for i, field := range parts {
		selected := make([]bool, edgeCronRanges[i].max+1)
		for _, term := range strings.Split(field, ",") {
			m := edgeCronTerm.FindStringSubmatch(term)
			if m == nil || (m[4] != "" && m[1] == "" && m[3] == "") {
				return false
			}

			lo, hi := edgeCronRanges[i].min, edgeCronRanges[i].max
			if m[1] == "" {
				var err error
				lo, err = strconv.Atoi(m[2])
				if err != nil {
					return false
				}
				hi = lo
				if m[3] != "" {
					hi, err = strconv.Atoi(m[3])
					if err != nil {
						return false
					}
				}
			}

			step := 1
			if m[4] != "" {
				var err error
				step, err = strconv.Atoi(m[4])
				if err != nil {
					return false
				}
			}
			if lo < edgeCronRanges[i].min || hi > edgeCronRanges[i].max || lo > hi || step > edgeCronRanges[i].max-edgeCronRanges[i].min+1 {
				return false
			}
			for n := lo; n <= hi; n += step {
				if selected[n] {
					return false
				}
				selected[n] = true
			}
		}
		if matchingMinute != nil {
			matches[i] = selected[minute[i]]
		}
	}
	if matchingMinute == nil {
		return true
	}
	dayMatches := matches[2] && matches[4]
	if parts[2] != "*" && parts[4] != "*" {
		dayMatches = matches[2] || matches[4]
	}
	return matches[0] && matches[1] && dayMatches && matches[3]
}
