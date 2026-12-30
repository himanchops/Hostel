package handlers

import (
	"strings"
	"testing"
	"time"
)

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		"  electricity ":   "Electricity",
		"WATER":            "Water",
		" Pest   control ": "Pest control",
		"   ":              "",
	} {
		if got := cleanName(in); got != want {
			t.Errorf("cleanName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestExpenseCheck(t *testing.T) {
	yes := true
	// 1 January 2027, 00:30 in India: still 31 December for the server.
	now := time.Date(2026, time.December, 31, 19, 0, 0, 0, time.UTC)
	good := expenseRequest{Amount: 250000, PaidOn: "2026-12-20"}
	with := func(f func(*expenseRequest)) expenseRequest { r := good; f(&r); return r }

	cases := []struct {
		label, name string
		req         expenseRequest
		wants       string // part of the refusal, "" when it is fine
	}{
		{"fine", "Painting", good, ""},
		{"no name", "", good, "Say what it was for"},
		{"just Other", "other", good, "Say what it was for"},
		{"too long a name", strings.Repeat("a", 41), good, "40 characters"},
		{"no amount", "Staff", with(func(r *expenseRequest) { r.Amount = 0 }), "amount"},
		{"today in India", "Staff", with(func(r *expenseRequest) { r.PaidOn = "2027-01-01" }), ""},
		{"tomorrow in India", "Staff", with(func(r *expenseRequest) { r.PaidOn = "2027-01-02" }), "hasn't come yet"},
		{"no day", "Staff", with(func(r *expenseRequest) { r.PaidOn = "" }), "Pick the day"},
		{"monthly", "Staff", with(func(r *expenseRequest) { r.Monthly, r.DueDay = &yes, 31 }), ""},
		{"monthly on the 32nd", "Staff", with(func(r *expenseRequest) { r.Monthly, r.DueDay = &yes, 32 }), "1 to 31"},
	}
	for _, c := range cases {
		_, got := c.req.check(c.name, now)
		if (c.wants == "") != (got == "") || !strings.Contains(got, c.wants) {
			t.Errorf("%s: refusal %q, want one about %q", c.label, got, c.wants)
		}
	}
}

func TestSpend_ByMonthAndByName(t *testing.T) {
	expenses := []Expense{
		{Name: "Painting", Amount: 3800000, PaidOn: "2026-12-18"},
		{Name: "Painting", Amount: 2400000, PaidOn: "2026-12-11"},
		{Name: "Electricity", Amount: 3100000, PaidOn: "2026-12-20"},
		{Name: "Pest control", Amount: 250000, PaidOn: "2026-12-01"},
		{Name: "Electricity", Amount: 2875000, PaidOn: "2026-11-30"},
	}
	months := spendByMonth(expenses)
	if got, want := months["2026-12"], (monthSpend{Spent: 9550000, Count: 4}); got != want {
		t.Errorf("December = %+v, want %+v", got, want)
	}
	if got, want := months["2026-11"], (monthSpend{Spent: 2875000, Count: 1}); got != want {
		t.Errorf("November = %+v, want %+v", got, want)
	}

	lines := spendByName(expenses)
	want := []SpendLine{
		{Name: "Painting", AmountPaise: 6200000, Count: 2},
		{Name: "Electricity", AmountPaise: 5975000, Count: 2},
		{Name: "Pest control", AmountPaise: 250000, Count: 1},
	}
	if len(lines) != len(want) {
		t.Fatalf("got %d lines, want %d: %+v", len(lines), len(want), lines)
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Errorf("line %d = %+v, want %+v", i, lines[i], want[i])
		}
	}
}
