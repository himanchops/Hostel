package handlers

import (
	"testing"
	"time"
)

// The December example the owner signed off on (Dec 2026): rent day the 1st
// for everyone, everyone in since 1 October, read on 11 December.
var notebookToday = date(2026, time.December, 11)

func notebookStay(id int64, rent int64, pays ...rentCredit) ledgerStay {
	for i := range pays {
		pays[i].Kind, pays[i].PaymentID = "rent", id*100+int64(i)
	}
	return ledgerStay{
		insightStay: insightStay{StayID: id, RoomID: 1, RentAmount: rent, RentCycle: "monthly",
			StartDate: date(2026, time.October, 1)},
		Credits: pays,
	}
}

func paid(m time.Month, day int, amount int64) rentCredit {
	return rentCredit{On: date(2026, m, day), Amount: amount}
}

func notebook() rentLedger {
	stays := []ledgerStay{
		// Twelve others, ₹60,000 between them, on time; ₹10,000 of December not in yet.
		notebookStay(1, 6000000, paid(time.October, 1, 6000000), paid(time.November, 1, 6000000), paid(time.December, 1, 5000000)),
		// Ravi paid November's rent on 2 December.
		notebookStay(2, 800000, paid(time.October, 2, 800000), paid(time.December, 2, 800000)),
		// Amit paid half of November in November and half on 4 December.
		notebookStay(3, 600000, paid(time.October, 3, 600000), paid(time.November, 20, 300000),
			paid(time.December, 4, 300000), paid(time.December, 8, 600000)),
		// Sunil paid nothing until 5 December, then October and November together.
		notebookStay(4, 400000, paid(time.December, 5, 800000)),
		// Priya paid December and January on 30 November.
		notebookStay(5, 700000, paid(time.October, 1, 700000), paid(time.November, 1, 700000), paid(time.November, 30, 1400000)),
		// Karan hasn't paid November.
		notebookStay(6, 500000, paid(time.October, 4, 500000)),
		// Neha paid November and December together on 3 December.
		notebookStay(7, 500000, paid(time.October, 2, 500000), paid(time.December, 3, 1000000)),
	}
	var l rentLedger
	for _, s := range stays {
		pieces, billed, _ := allocateRent(s, notebookToday)
		l.Pieces = append(l.Pieces, pieces...)
		l.Billed = append(l.Billed, billed...)
	}
	return l
}

func TestRentLedger_EachMonthIsItsOwnRentPaid(t *testing.T) {
	got := notebook().paidFor()
	// By the day it arrived these were ₹91,000, ₹84,000 and ₹85,000.
	want := map[string]int64{"2026-10": 9500000, "2026-11": 9000000, "2026-12": 6800000, "2027-01": 700000}
	for m, w := range want {
		if got[m] != w {
			t.Errorf("%s paid = %d, want %d", m, got[m], w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("months = %v, want only %v", got, want)
	}
}

func TestRentLedger_TheTileShareAgreesWithTheRows(t *testing.T) {
	billed, paidUp := notebook().paidShare(date(2026, time.October, 1), notebookToday)
	if billed != 28500000 || paidUp != 25300000 {
		t.Errorf("billed, paid = %d, %d; want 28500000, 25300000 (₹32,000 still owed)", billed, paidUp)
	}
}

func TestRentLedger_LateAndAheadMoneyThisMonth(t *testing.T) {
	l := notebook()
	o := l.otherMonths("2026-12", date(2026, time.December, 1), notebookToday)
	// Ravi ₹8,000 + Amit ₹3,000 + Sunil ₹8,000 + Neha's ₹5,000 for November.
	if o.LatePaise != 2400000 || o.LateFrom != "2026-10" || o.LateTo != "2026-11" {
		t.Errorf("late = %d for %s–%s, want 2400000 for 2026-10–2026-11", o.LatePaise, o.LateFrom, o.LateTo)
	}
	// Priya's January came in November, so none of December's money was ahead.
	if o.AheadPaise != 0 || o.AheadFrom != "" {
		t.Errorf("ahead = %d from %q, want none", o.AheadPaise, o.AheadFrom)
	}
	// November's money: Priya's ₹14,000 went to December and January.
	n := l.otherMonths("2026-11", date(2026, time.November, 1), date(2026, time.November, 30))
	if n.AheadPaise != 1400000 || n.AheadFrom != "2026-12" || n.AheadTo != "2027-01" || n.LatePaise != 0 {
		t.Errorf("November = %+v, want ₹14,000 ahead for Dec–Jan and nothing late", n)
	}

	ahead, until := l.beyond("2026-12")
	if ahead != 700000 || until != "2027-01" {
		t.Errorf("beyond December = %d until %s, want 700000 until 2027-01", ahead, until)
	}
}

// All money lists December's payments whole, each saying what of it was for
// other months. Together they are the month's own late figure.
func TestRentLedger_EachPaymentSaysWhichOtherMonthsItPaid(t *testing.T) {
	l := notebook()
	got := l.otherMonthsByPayment("2026-12", date(2026, time.December, 1), notebookToday)
	want := map[int64]otherMonths{
		201: {LatePaise: 800000, LateFrom: "2026-11", LateTo: "2026-11"}, // Ravi, all of it
		302: {LatePaise: 300000, LateFrom: "2026-11", LateTo: "2026-11"}, // Amit's second half
		400: {LatePaise: 800000, LateFrom: "2026-10", LateTo: "2026-11"}, // Sunil, two months
		701: {LatePaise: 500000, LateFrom: "2026-11", LateTo: "2026-11"}, // Neha, half of ₹10,000
	}
	if len(got) != len(want) {
		t.Errorf("got %d payments %v, want %d", len(got), got, len(want))
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("payment %d = %+v, want %+v", id, got[id], w)
		}
	}
	// Priya's ₹14,000 on 30 November paid December and January.
	nov := l.otherMonthsByPayment("2026-11", date(2026, time.November, 1), date(2026, time.November, 30))
	if len(nov) != 1 || nov[502] != (otherMonths{AheadPaise: 1400000, AheadFrom: "2026-12", AheadTo: "2027-01"}) {
		t.Errorf("November = %+v, want only Priya's, ₹14,000 for Dec–Jan", nov)
	}
}

func TestRentLedger_APaymentSplitAcrossMonthsSaysWhatItWasPartOf(t *testing.T) {
	l := notebook()
	l.names = map[int64]stayNames{7: {TenantName: "Neha"}}
	var nov, dec MoneyEntry
	for _, e := range l.monthEntries("2026-11") {
		if e.StayID == 7 {
			nov = e
		}
	}
	for _, e := range l.monthEntries("2026-12") {
		if e.StayID == 7 {
			dec = e
		}
	}
	for _, e := range []MoneyEntry{nov, dec} {
		if e.AmountPaise != 500000 || e.OfPaise != 1000000 || e.Date != "2026-12-03" || e.TenantName != "Neha" {
			t.Errorf("Neha's line = %+v, want ₹5,000 of ₹10,000 on 3 Dec", e)
		}
	}
	// A whole payment says nothing about parts; Sunil's ₹8,000 paid October
	// and November, so its October line is ₹4,000 of it.
	for _, e := range l.monthEntries("2026-10") {
		want := int64(0)
		if e.StayID == 4 {
			want = 800000
		}
		if e.OfPaise != want {
			t.Errorf("October line %+v has of_paise %d, want %d", e, e.OfPaise, want)
		}
	}
}

// A waiver takes its month's rent off, so the month's paid reads against an
// expected that already left it out; what is paid next fills the rest.
func TestAllocateRent_AWaiverShrinksItsMonth(t *testing.T) {
	s := notebookStay(1, 900000, paid(time.October, 1, 900000), paid(time.December, 5, 900000))
	s.Waived = []rentWaiver{{Month: "2026-11", Amount: 400000}}

	pieces, billed, _ := allocateRent(s, notebookToday)

	got := rentLedger{Pieces: pieces}.paidFor()
	if got["2026-10"] != 900000 || got["2026-11"] != 500000 || got["2026-12"] != 400000 {
		t.Errorf("paid = %v, want Oct ₹9,000, Nov ₹5,000 (all of it after the waiver), Dec ₹4,000", got)
	}
	if billed[1].Rent != 500000 {
		t.Errorf("November billed %d, want 500000", billed[1].Rent)
	}
}

// More waived than the month's rent (a leaver's whole shortfall, waived
// against the month they left) comes off the months before it.
func TestAllocateRent_AWaiverBiggerThanItsMonthReachesBack(t *testing.T) {
	s := notebookStay(1, 500000)
	s.EndDate = ptr(date(2026, time.December, 5)) // billed Oct, Nov, Dec
	s.Waived = []rentWaiver{{Month: "2026-12", Amount: 800000}}

	_, billed, _ := allocateRent(s, notebookToday)

	if len(billed) != 3 || billed[0].Rent != 500000 || billed[1].Rent != 200000 || billed[2].Rent != 0 {
		t.Errorf("billed = %+v, want ₹5,000, ₹2,000, ₹0", billed)
	}
}

// Rent paid ahead and handed back at move-out was never any month's rent.
func TestAllocateRent_AnAdvanceHandedBackLeavesTheMonthsAlone(t *testing.T) {
	s := notebookStay(1, 900000, paid(time.October, 1, 2700000))
	s.EndDate = ptr(date(2026, time.November, 15)) // Oct and Nov billed
	s.AdvanceReturned = 900000

	pieces, _, overflow := allocateRent(s, notebookToday)

	got := rentLedger{Pieces: pieces}.paidFor()
	if got["2026-10"] != 900000 || got["2026-11"] != 900000 || len(got) != 2 || overflow != 0 {
		t.Errorf("paid = %v, overflow %d; want Oct and Nov ₹9,000 each, nothing over", got, overflow)
	}
}

// What a held deposit paid off at move-out fills the oldest month still owed.
func TestAllocateRent_ADepositPaysTheOldestMonthOwed(t *testing.T) {
	s := notebookStay(1, 600000, paid(time.October, 2, 600000))
	s.EndDate = ptr(date(2026, time.December, 10)) // Oct, Nov, Dec billed
	s.Credits = append(s.Credits, rentCredit{On: date(2026, time.December, 10), Amount: 800000, Kind: "deposit_to_rent"})

	pieces, _, _ := allocateRent(s, notebookToday)

	if len(pieces) != 3 {
		t.Fatalf("pieces = %+v, want three", pieces)
	}
	if p := pieces[1]; p.Month != "2026-11" || p.Amount != 600000 || p.Kind != "deposit_to_rent" || p.Of != 800000 {
		t.Errorf("second piece = %+v, want all of November from the deposit", p)
	}
	if p := pieces[2]; p.Month != "2026-12" || p.Amount != 200000 {
		t.Errorf("third piece = %+v, want ₹2,000 of December", p)
	}
}

// A payment dated tomorrow (allowed, for just after midnight in India) has
// not arrived yet, here as everywhere else.
func TestAllocateRent_TomorrowsPaymentHasNotArrived(t *testing.T) {
	s := notebookStay(1, 500000, paid(time.December, 12, 500000))
	pieces, _, _ := allocateRent(s, notebookToday)
	if len(pieces) != 0 {
		t.Errorf("pieces = %+v, want none", pieces)
	}
}

// A month's rent counts to the room they were in when it fell due.
func TestAllocateRent_RentGoesToTheRoomTheyWereInThatMonth(t *testing.T) {
	s := notebookStay(1, 500000, paid(time.December, 1, 1500000))
	s.RoomID = 2
	s.Moves = []roomMove{{On: date(2026, time.November, 10), FromRoom: 1}}

	pieces, _, _ := allocateRent(s, notebookToday)

	got := rentLedger{Pieces: pieces}.paidByRoom(date(2026, time.October, 1), date(2027, time.January, 1))
	if got[1] != 1000000 || got[2] != 500000 {
		t.Errorf("by room = %v, want room 1 ₹10,000 (Oct, Nov), room 2 ₹5,000 (Dec)", got)
	}
}

// A booking that ended without a bed was cancelled and billed nothing, so
// what was paid belongs to no month.
func TestAllocateRent_ACancelledBookingFillsNoMonth(t *testing.T) {
	s := notebookStay(1, 500000, paid(time.October, 1, 500000))
	s.RoomID, s.Booking = 0, true
	s.EndDate = ptr(date(2026, time.October, 20))

	pieces, billed, overflow := allocateRent(s, notebookToday)

	if len(pieces) != 0 || len(billed) != 0 || overflow != 500000 {
		t.Errorf("pieces %d, billed %d, overflow %d; want none, none, 500000", len(pieces), len(billed), overflow)
	}
}

// Paid ahead on a stay with no rent cannot loop for ever.
func TestAllocateRent_NoRentStillStops(t *testing.T) {
	s := notebookStay(1, 0, paid(time.October, 1, 500000))
	pieces, _, overflow := allocateRent(s, notebookToday)
	if len(pieces) != 0 || overflow != 500000 {
		t.Errorf("pieces %d, overflow %d; want none and 500000", len(pieces), overflow)
	}
}

// Someone still here who is let off two months: off both, starting at their
// oldest unpaid one, never off a month they paid.
func TestAllocateRent_AWaiverForTwoMonthsReachesForward(t *testing.T) {
	s := notebookStay(1, 500000, paid(time.October, 1, 500000))
	s.Waived = []rentWaiver{{Month: "2026-11", Amount: 800000}}

	pieces, billed, _ := allocateRent(s, notebookToday)

	if billed[0].Rent != 500000 || billed[1].Rent != 0 || billed[2].Rent != 200000 {
		t.Errorf("billed = %+v, want Oct ₹5,000, Nov ₹0, Dec ₹2,000", billed)
	}
	if got := (rentLedger{Pieces: pieces}).paidFor(); got["2026-10"] != 500000 || len(got) != 1 {
		t.Errorf("paid = %v, want October's ₹5,000 only", got)
	}
}

// A leaver who paid October and part of November, all the rest let go: every
// month's expected is what was paid, so no month reads as still owed.
func TestLetGo_ALeaversMonthsAllReadPaid(t *testing.T) {
	s := notebookStay(7, 500000, paid(time.October, 1, 500000), paid(time.November, 1, 200000))
	s.EndDate = ptr(date(2026, time.December, 5))
	s.Waived = []rentWaiver{{Month: "2026-12", Amount: 800000, On: date(2026, time.December, 5)}}

	pieces, billed, _ := allocateRent(s, notebookToday)
	l := rentLedger{Pieces: pieces, Billed: billed}

	letGo, got := l.letGoFor(), l.paidFor()
	if letGo["2026-11"] != 300000 || letGo["2026-12"] != 500000 || len(letGo) != 2 {
		t.Errorf("let go = %v, want Nov ₹3,000 and Dec ₹5,000", letGo)
	}
	for _, m := range []string{"2026-10", "2026-11", "2026-12"} {
		if owed := 500000 - letGo[m] - got[m]; owed != 0 {
			t.Errorf("%s still reads %d owed, want 0", m, owed)
		}
	}
	lines := l.monthEntries("2026-11")
	if len(lines) != 2 || lines[1].Kind != "waived" || lines[1].AmountPaise != 300000 || lines[1].Date != "2026-12-05" {
		t.Errorf("November's lines = %+v, want ₹2,000 paid and ₹3,000 let go on 5 Dec", lines)
	}
}

func TestShortfallBesidesRent(t *testing.T) {
	cases := []struct {
		name                  string
		deposit, dues, refund int64
		want                  int64
	}{
		{"all rent", 600000, 1000000, -400000, 0},
		{"rent and a broken chair", 600000, 1000000, -550000, 150000},
		{"rent covered, damage not", 600000, 400000, -100000, 100000},
		{"handed back", 600000, 400000, 200000, 0},
		{"owner lowered it", 0, 1000000, -400000, 0},
	}
	for _, c := range cases {
		if got := shortfallBesidesRent(c.deposit, c.dues, c.refund); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

func TestWaiversOnRent_DamageComesOffFirst(t *testing.T) {
	got := waiversOnRent([]rentWaiver{{Amount: 100000}, {Amount: 450000}}, 150000, 0)
	if len(got) != 1 || got[0].Amount != 400000 {
		t.Errorf("got %+v, want one of ₹4,000", got)
	}
}

func TestValidateLetGo(t *testing.T) {
	for _, c := range []struct {
		letGo, refund int64
		ok            bool
	}{
		{400000, -400000, true}, {100000, -400000, true}, {0, 200000, true},
		{400001, -400000, false}, {1, 200000, false}, {-1, -400000, false},
	} {
		if err := validateLetGo(c.letGo, c.refund); (err == nil) != c.ok {
			t.Errorf("validateLetGo(%d, %d) = %v, want ok %v", c.letGo, c.refund, err, c.ok)
		}
	}
}

// Let off ₹8,000, then paid ₹3,000 anyway: only ₹5,000 is still let go.
func TestWaiversOnRent_PaidAnyway(t *testing.T) {
	got := waiversOnRent([]rentWaiver{{Amount: 800000}}, 0, 300000)
	if len(got) != 1 || got[0].Amount != 500000 {
		t.Errorf("got %+v, want one of ₹5,000", got)
	}
}
