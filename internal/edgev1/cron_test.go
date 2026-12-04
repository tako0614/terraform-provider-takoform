package edgev1

import (
	"strings"
	"testing"
	"time"
)

func TestIsEdgeCronSyntax(t *testing.T) {
	valid := []string{
		"* * * * *",
		"*/2 */3 */4 */5 */6",
		"0-59 0-23 1-31 1-12 0-6",
		"1-59/2 2-22/4 1-31/3 1-12/2 0-6/2",
		"1,3,5 0,12,23 1,15,31 1,6,12 0,3,6",
		"1-1 0-0 1-1 1-1 0-0",
		"*/60 */24 */31 */12 */7",
	}
	for _, value := range valid {
		t.Run(value, func(t *testing.T) {
			if !isEdgeCron(value, nil) {
				t.Errorf("isEdgeCron(%q, nil) = false, want true", value)
			}
		})
	}

	invalid := []string{
		"",
		"* * * *",
		"* * * * * *",
		" * * * * *",
		"* * * * * ",
		"*  * * * *",
		"*\t* * * *",
		"* * * * *\n",
		"01 * * * *",
		"+1 * * * *",
		"-1 * * * *",
		"1/2 * * * *",
		"*/0 * * * *",
		"*/01 * * * *",
		"1-2/0 * * * *",
		"1-2/01 * * * *",
		"1-2, * * * *",
		"1,,2 * * * *",
		"1-2,2 * * * *",
		"1,1 * * * *",
		"60 * * * *",
		"* 24 * * *",
		"* * 0 * *",
		"* * 32 * *",
		"* * * 0 *",
		"* * * 13 *",
		"* * * * 7",
		"5-4 * * * *",
		"*/61 * * * *",
		strings.Repeat("x", 65),
		strings.Repeat("💩", 33), // JS length is 66 UTF-16 code units.
	}
	for _, value := range invalid {
		t.Run(value, func(t *testing.T) {
			if isEdgeCron(value, nil) {
				t.Errorf("isEdgeCron(%q, nil) = true, want false", value)
			}
		})
	}
}

func TestIsEdgeCronMatchingMinute(t *testing.T) {
	// 2026-12-04 is Friday; the offset also makes the UTC date differ from the
	// date represented by the original location.
	local := time.Date(2026, time.December, 4, 0, 0, 0, 0, time.FixedZone("UTC+02", 2*60*60))
	cases := []struct {
		name string
		cron string
		want bool
	}{
		{name: "all fields", cron: "0 22 3 12 4", want: true},
		{name: "stepped minute and hour", cron: "*/2 */2 3 12 4", want: true},
		{name: "lists and inclusive range", cron: "0,2 21-23 3,4 12 3-5", want: true},
		{name: "step excludes minute", cron: "1-5/2 22 3 12 4"},
		{name: "minute mismatch", cron: "1 22 3 12 4"},
		{name: "hour mismatch", cron: "0 23 3 12 4"},
		{name: "month mismatch", cron: "0 22 3 11 4"},
		{name: "weekday-only match uses OR", cron: "0 22 4 12 4", want: true},
		{name: "day-only match uses OR", cron: "0 22 3 12 3", want: true},
		{name: "both restricted and neither matches", cron: "0 22 4 12 3"},
		{name: "exact wildcard day of month uses AND", cron: "0 22 * 12 3"},
		{name: "exact wildcard weekday uses AND", cron: "0 22 3 12 *", want: true},
		{name: "stepped wildcard is restricted for OR rule", cron: "0 22 */3 12 4", want: true},
		{name: "invalid expression never matches", cron: "0/2 22 3 12 4"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isEdgeCron(tc.cron, &local); got != tc.want {
				t.Errorf("isEdgeCron(%q, %v) = %t, want %t", tc.cron, local, got, tc.want)
			}
		})
	}
}
