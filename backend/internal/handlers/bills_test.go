package handlers

import (
	"testing"
	"time"
)

func month(y int, m time.Month) time.Time { return date(y, m, 1) }

// Electricity, due on the 20th, first asked for in December 2026.
var electricity = monthlyBill{ID: 1, Name: "Electricity", DueDay: 20, FirstMonth: month(2026, time.December)}

func TestOpenMonth(t *testing.T) {
	first := monthlyBill{DueDay: 1, FirstMonth: month(2026, time.December)}
	cases := []struct {
		name    string
		bill    monthlyBill
		paid    []time.Time
		skipped map[string]bool
		want    time.Time
	}{
		{"nothing entered", electricity, nil, nil, month(2026, time.December)},
		{"paid on time", electricity, []time.Time{date(2026, time.December, 22)}, nil, month(2027, time.January)},
		{"December paid on 2 January clears December only", electricity,
			[]time.Time{date(2027, time.January, 2)}, nil, month(2026, time.December).AddDate(0, 1, 0)},
		{"late December, then January on time", electricity,
			[]time.Time{date(2027, time.January, 2), date(2027, time.January, 19)}, nil, month(2027, time.February)},
		{"two wages in one month are one month's bill", electricity,
			[]time.Time{date(2026, time.December, 20), date(2026, time.December, 21)}, nil, month(2027, time.January)},
		{"entered newest first", electricity,
			[]time.Time{date(2027, time.January, 19), date(2026, time.December, 18)}, nil, month(2027, time.February)},
		{"an old bill typed in later pays nothing", electricity,
			[]time.Time{date(2026, time.October, 20)}, nil, month(2026, time.December)},
		{"due on the 1st and paid in the last week of the month before", first,
			[]time.Time{date(2026, time.December, 1), date(2026, time.December, 29)}, nil, month(2027, time.February)},
		{"a month skipped", electricity, []time.Time{date(2026, time.December, 20)},
			map[string]bool{"2027-01": true}, month(2027, time.February)},
		{"the first month skipped", electricity, nil,
			map[string]bool{"2026-12": true}, month(2027, time.January)},
	}
	for _, c := range cases {
		if got := c.bill.openMonth(c.paid, c.skipped); !got.Equal(c.want) {
			t.Errorf("%s: open month = %s, want %s", c.name, got.Format("2006-01"), c.want.Format("2006-01"))
		}
	}
}

func TestFirstBillMonth(t *testing.T) {
	cases := []struct {
		name string
		paid time.Time
		due  int
		want time.Time
	}{
		{"paid on the due day", date(2026, time.December, 20), 20, month(2026, time.December)},
		{"two days late", date(2026, time.December, 22), 20, month(2026, time.December)},
		{"thirteen days late, over the month end", date(2027, time.January, 2), 20, month(2026, time.December)},
		{"early, for the 1st", date(2026, time.December, 28), 1, month(2027, time.January)},
		{"too early to be the 1st's: the month before, late", date(2026, time.December, 18), 1, month(2026, time.December)},
		{"the 31st in February", date(2027, time.February, 28), 31, month(2027, time.February)},
	}
	for _, c := range cases {
		if got := firstBillMonth(c.paid, c.due); !got.Equal(c.want) {
			t.Errorf("%s: %s, want %s", c.name, got.Format("2006-01"), c.want.Format("2006-01"))
		}
		// The expense that starts a bill always pays its first month.
		b := monthlyBill{DueDay: c.due, FirstMonth: firstBillMonth(c.paid, c.due)}
		if open := b.openMonth([]time.Time{c.paid}, nil); !open.After(b.FirstMonth) {
			t.Errorf("%s: the bill it started still asks for %s", c.name, open.Format("2006-01"))
		}
	}
}

func TestDueBills_AskedAWeekBeforeUntilEntered(t *testing.T) {
	wages := monthlyBill{ID: 2, Name: "Staff", DueDay: 31, FirstMonth: month(2027, time.January)}
	paid := map[string][]time.Time{
		"Electricity": {date(2026, time.December, 20)},
		"Staff":       {date(2027, time.January, 31)},
	}
	last := map[string]int64{"Electricity": 3100000, "Staff": 2400000}
	names := func(today time.Time) string {
		s := ""
		for _, d := range dueBills([]monthlyBill{wages, electricity}, paid, nil, last, today) {
			s += d.Name + " " + d.DueDate + ";"
		}
		return s
	}
	for _, c := range []struct {
		today time.Time
		want  string
	}{
		{date(2027, time.January, 12), ""},
		{date(2027, time.January, 13), "Electricity 2027-01-20;"},
		{date(2027, time.January, 30), "Electricity 2027-01-20;"}, // late, and still asked
		// February has no 31st: wages fall on the 28th. Electricity still
		// asks for January, its oldest month, once.
		{date(2027, time.February, 21), "Electricity 2027-01-20;Staff 2027-02-28;"},
	} {
		if got := names(c.today); got != c.want {
			t.Errorf("on %s: %q, want %q", c.today.Format("2 Jan"), got, c.want)
		}
	}
	due := dueBills([]monthlyBill{electricity}, paid, nil, last, date(2027, time.January, 20))
	if len(due) != 1 || due[0].LastPaise != 3100000 || due[0].Month != "2027-01" {
		t.Errorf("due = %+v, want January with ₹31,000 last time", due)
	}
}
