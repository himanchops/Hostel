package handlers

import (
	"testing"
	"time"
)

// Every fixture is read on the same day, mid-month: 11 August 2026. Mid-month
// matters for the same reason it does in dashboard_revenue_test.go — it puts
// the current month's window in a partial state, which is where the bed-night
// arithmetic is easiest to get wrong.
var insightsToday = date(2026, time.August, 11)

// ── monthWindows ─────────────────────────────────────────────────────────────

func TestMonthWindows_CurrentMonthStopsAtTomorrowNotMonthEnd(t *testing.T) {
	w := monthWindows(insightsToday, 3)
	if len(w) != 3 {
		t.Fatalf("got %d windows, want 3", len(w))
	}

	// Oldest first: June, July, August.
	if got, want := w[0][0], date(2026, time.June, 1); !got.Equal(want) {
		t.Errorf("first window starts %s, want %s", got, want)
	}
	// A whole month is a whole month.
	if got, want := w[1][1], date(2026, time.August, 1); !got.Equal(want) {
		t.Errorf("July window ends %s, want %s", got, want)
	}
	// The current month is clamped to tomorrow — 11 days of August, not 31.
	if got, want := w[2][1], date(2026, time.August, 12); !got.Equal(want) {
		t.Errorf("August window ends %s, want %s (tomorrow)", got, want)
	}
}

// ── Revenue series ───────────────────────────────────────────────────────────

// The last point of the series must equal the dashboard's ExpectedThisMonth for
// the same stay. Two screens quoting different numbers for the same month is a
// bug report waiting to happen, so it is pinned here rather than assumed.
func TestComputeRevenueSeries_LastMonthAgreesWithDashboard(t *testing.T) {
	const rent = 850000 // ₹8,500

	// Anchor on the 1st: August's cycle has rolled over.
	stay := insightStay{RoomID: 1, RentAmount: rent, RentCycle: "monthly",
		StartDate: date(2026, time.May, 1)}

	series := computeRevenueSeries([]insightStay{stay}, nil, nil, insightsToday, 6)
	last := series[len(series)-1]

	dash := computeRevenue([]stayRevenueRow{{
		RentAmount: rent, RentCycle: "monthly",
		StartDate: date(2026, time.May, 1), TotalPaid: 0,
	}}, 0, insightsToday)

	if last.ExpectedPaise != dash.ExpectedThisMonth {
		t.Errorf("series expected %d, dashboard expected %d — they must agree",
			last.ExpectedPaise, dash.ExpectedThisMonth)
	}
	if last.ExpectedPaise != rent {
		t.Errorf("ExpectedPaise = %d, want %d (one cycle)", last.ExpectedPaise, rent)
	}
}

// A stay that ended in the middle of the range stops contributing to expected
// revenue after it ends — the tenant is gone, and billing a departed tenant
// would quietly inflate every month that follows.
func TestComputeRevenueSeries_EndedStayStopsBilling(t *testing.T) {
	const rent = 700000 // ₹7,000

	stay := insightStay{
		RoomID: 1, RentAmount: rent, RentCycle: "monthly",
		StartDate: date(2026, time.March, 10),
		EndDate:   ptr(date(2026, time.May, 20)),
	}

	// Mar, Apr, May, Jun, Jul, Aug.
	series := computeRevenueSeries([]insightStay{stay}, nil, nil, insightsToday, 6)

	want := []int64{rent, rent, rent, 0, 0, 0}
	for i, w := range want {
		if series[i].ExpectedPaise != w {
			t.Errorf("%s expected = %d, want %d",
				series[i].Month, series[i].ExpectedPaise, w)
		}
	}
}

// Three months of arrears cleared in one August payment fill June, July and
// August: a month's Collected is its own rent paid, whenever it came
// (rentmonths.go). It used to be one tall August and two empty months, which
// read as two months still owed after the tenant was square.
func TestComputeRevenueSeries_ArrearsFillTheMonthsTheyWereFor(t *testing.T) {
	const rent = 600000 // ₹6,000

	stay := insightStay{StayID: 1, RoomID: 1, RentAmount: rent, RentCycle: "monthly",
		StartDate: date(2026, time.June, 1)}
	pieces, _, _ := allocateRent(ledgerStay{insightStay: stay, Credits: []rentCredit{
		{On: date(2026, time.August, 5), Amount: 3 * rent, Kind: "rent", PaymentID: 1},
	}}, insightsToday)
	ledger := rentLedger{Pieces: pieces}
	// By the day it arrived, all of it is August's: the All money view.
	money := map[string]moneyMonth{"2026-08": {RentPaid: 3 * rent}}

	series := computeRevenueSeries([]insightStay{stay}, ledger.paidFor(), money, insightsToday, 3)

	for _, p := range series {
		if p.CollectedPaise != rent {
			t.Errorf("%s collected = %d, want %d", p.Month, p.CollectedPaise, rent)
		}
		if p.ExpectedPaise != rent {
			t.Errorf("%s expected = %d, want %d", p.Month, p.ExpectedPaise, rent)
		}
	}
	if series[2].RentPaid != 3*rent || series[0].RentPaid != 0 {
		t.Errorf("rent paid by the day it arrived = %d in June, %d in August; want 0 and %d",
			series[0].RentPaid, series[2].RentPaid, 3*rent)
	}
}

// On the 11th, a rent day on the 20th has not come yet: due leaves it out and
// expected counts it. A month that is over has nothing still to come, so the
// two are the same there — and both agree with the dashboard.
func TestComputeRevenueSeries_ThisMonthExpectsRentDaysStillToCome(t *testing.T) {
	const rent = 750000 // ₹7,500

	stays := []insightStay{
		{RoomID: 1, RentAmount: rent, RentCycle: "monthly", StartDate: date(2026, time.May, 20)},
		{RoomID: 1, RentAmount: 500000, RentCycle: "monthly", StartDate: date(2026, time.May, 1)},
	}
	series := computeRevenueSeries(stays, nil, nil, insightsToday, 2)
	july, aug := series[0], series[1]

	if july.ExpectedPaise != rent+500000 || july.DuePaise != rent+500000 {
		t.Errorf("July expected, due = %d, %d; want %d for both", july.ExpectedPaise, july.DuePaise, rent+500000)
	}
	if aug.ExpectedPaise != rent+500000 {
		t.Errorf("August expected = %d, want %d (the 20th is still to come)", aug.ExpectedPaise, rent+500000)
	}
	if aug.DuePaise != 500000 {
		t.Errorf("August due = %d, want 500000 (only the 1st has come)", aug.DuePaise)
	}

	dash := computeRevenue([]stayRevenueRow{
		{RentAmount: rent, RentCycle: "monthly", StartDate: date(2026, time.May, 20)},
		{RentAmount: 500000, RentCycle: "monthly", StartDate: date(2026, time.May, 1)},
	}, 0, insightsToday)
	if dash.ExpectedThisMonth != aug.ExpectedPaise || dash.DueThisMonth != aug.DuePaise {
		t.Errorf("dashboard %d/%d, Insights %d/%d — they must agree",
			dash.ExpectedThisMonth, dash.DueThisMonth, aug.ExpectedPaise, aug.DuePaise)
	}
}

// ── Occupancy series ─────────────────────────────────────────────────────────

// A bed occupied for the whole month is 100%; a mid-month move-in is worth its
// actual fraction. This is the case a month-end snapshot gets wrong.
func TestComputeOccupancySeries_MidMonthMoveInIsPartial(t *testing.T) {
	stays := []insightStay{
		// Occupies all of July (31 nights).
		{RoomID: 1, RentAmount: 1, RentCycle: "monthly",
			StartDate: date(2026, time.January, 1)},
		// Moves in 21 July — 11 nights of July's 31.
		{RoomID: 1, RentAmount: 1, RentCycle: "monthly",
			StartDate: date(2026, time.July, 21)},
	}

	series := computeOccupancySeries(stays, 2, insightsToday, 2) // July, August
	july := series[0]

	if july.AvailableNights != 62 { // 2 beds × 31 nights
		t.Fatalf("July available = %d, want 62", july.AvailableNights)
	}
	if july.OccupiedNights != 42 { // 31 + 11
		t.Errorf("July occupied = %d, want 42", july.OccupiedNights)
	}
	if got := july.Percentage; got < 67.7 || got > 67.8 {
		t.Errorf("July percentage = %.2f, want ~67.74", got)
	}
}

// The current month is measured against the days elapsed so far, so a full
// house reads 100% on the 11th rather than 35%.
func TestComputeOccupancySeries_PartialMonthUsesElapsedDays(t *testing.T) {
	stays := []insightStay{
		{RoomID: 1, RentAmount: 1, RentCycle: "monthly",
			StartDate: date(2026, time.January, 1)},
	}

	series := computeOccupancySeries(stays, 1, insightsToday, 1)
	aug := series[0]

	if aug.AvailableNights != 11 {
		t.Errorf("August available = %d, want 11 (1st–11th)", aug.AvailableNights)
	}
	if aug.OccupiedNights != 11 {
		t.Errorf("August occupied = %d, want 11", aug.OccupiedNights)
	}
	if aug.Percentage != 100 {
		t.Errorf("August percentage = %.2f, want 100", aug.Percentage)
	}
}

// A bed-less stay bills rent but sleeps nobody, so it must not inflate
// occupancy — otherwise approving a tenant before assigning them a room would
// make the building look fuller than it is.
func TestComputeOccupancySeries_BedlessStayOccupiesNothing(t *testing.T) {
	stays := []insightStay{
		{RoomID: 0, RentAmount: 500000, RentCycle: "monthly",
			StartDate: date(2026, time.January, 1)},
	}

	series := computeOccupancySeries(stays, 4, insightsToday, 1)
	if series[0].OccupiedNights != 0 {
		t.Errorf("occupied = %d, want 0 (stay has no bed)", series[0].OccupiedNights)
	}

	// It still bills, though.
	rev := computeRevenueSeries(stays, nil, nil, insightsToday, 1)
	if rev[0].ExpectedPaise != 500000 {
		t.Errorf("expected = %d, want 500000 — a bed-less stay still bills",
			rev[0].ExpectedPaise)
	}
}

// ── Room insights ────────────────────────────────────────────────────────────

// The end_date is the tenant's last night, so a stay ending on the 10th
// occupies ten nights of that month, not nine.
func TestComputeRoomInsights_EndDateIsInclusive(t *testing.T) {
	rooms := []insightRoom{
		{RoomID: 1, RoomName: "Room 1", SiteID: 1, SiteName: "Site", TotalBeds: 2},
	}
	stays := []insightStay{
		{RoomID: 1, RentAmount: 1, RentCycle: "monthly",
			StartDate: date(2026, time.July, 1),
			EndDate:   ptr(date(2026, time.July, 10))},
	}

	from, to := date(2026, time.July, 1), date(2026, time.August, 1)
	got := computeRoomInsights(rooms, stays, map[int64]int64{1: 250000}, from, to)

	if len(got) != 1 {
		t.Fatalf("got %d rooms, want 1", len(got))
	}
	r := got[0]
	if r.AvailableNights != 62 { // 2 beds × 31 nights
		t.Fatalf("available = %d, want 62", r.AvailableNights)
	}
	if r.OccupiedNights != 10 {
		t.Errorf("occupied = %d, want 10 (1st–10th inclusive)", r.OccupiedNights)
	}
	if r.OccupiedNow != 0 {
		t.Errorf("occupied now = %d, want 0 (they left on the 10th)", r.OccupiedNow)
	}
	if r.CollectedPaise != 250000 {
		t.Errorf("collected = %d, want 250000", r.CollectedPaise)
	}
}

// A room with no beds is reported, not dropped. It earns nothing, and hiding it
// hides the reason.
func TestComputeRoomInsights_BedlessRoomIsReportedAtZero(t *testing.T) {
	rooms := []insightRoom{
		{RoomID: 9, RoomName: "Room 9", SiteID: 1, SiteName: "Site", TotalBeds: 0},
	}

	from, to := date(2026, time.July, 1), date(2026, time.August, 1)
	got := computeRoomInsights(rooms, nil, nil, from, to)

	if len(got) != 1 {
		t.Fatalf("got %d rooms, want 1 — an empty room must still be listed", len(got))
	}
	if got[0].AvailableNights != 0 || got[0].Percentage != 0 {
		t.Errorf("available = %d, percentage = %.2f, want 0 and 0 (no divide by zero)",
			got[0].AvailableNights, got[0].Percentage)
	}
}

// "7 of 9" counts open stays in the room's beds today, the dashboard's rule,
// so the rooms add up to its "full today". A tenant who moved in from another
// room counts where they sleep now; one who left counts nowhere.
func TestComputeRoomInsights_OccupiedNow(t *testing.T) {
	rooms := []insightRoom{
		{RoomID: 1, RoomName: "Room 1", SiteID: 1, SiteName: "Site", TotalBeds: 3},
		{RoomID: 2, RoomName: "Room 2", SiteID: 1, SiteName: "Site", TotalBeds: 2},
	}
	stays := []insightStay{
		{RoomID: 1, RentCycle: "monthly", StartDate: date(2026, time.June, 1)},
		{RoomID: 1, RentCycle: "daily", StartDate: date(2026, time.July, 20)},
		{RoomID: 1, RentCycle: "monthly", StartDate: date(2026, time.June, 1), EndDate: ptr(date(2026, time.July, 5))},
		// Moved from room 1 to room 2 on the 15th.
		{RoomID: 2, RentCycle: "monthly", StartDate: date(2026, time.June, 1),
			Moves: []roomMove{{On: date(2026, time.July, 15), FromRoom: 1}}},
		// A booking with no bed occupies nothing.
		{RoomID: 0, RentCycle: "monthly", StartDate: date(2026, time.July, 1)},
	}

	from, to := date(2026, time.July, 1), date(2026, time.August, 1)
	got := computeRoomInsights(rooms, stays, nil, from, to)

	if got[0].OccupiedNow != 2 || got[1].OccupiedNow != 1 {
		t.Errorf("occupied now = %d and %d, want 2 and 1", got[0].OccupiedNow, got[1].OccupiedNow)
	}
}

// One tenant paid two months ahead and another owes a month. Pooled, that
// read as 100% collected beside a month still owed. Stay by stay, the advance
// covers only its own tenant, so the share is short by exactly the debt.
func TestPaidShare_AnAdvanceCoversOnlyItsOwnTenant(t *testing.T) {
	const rent = 600000 // ₹6,000
	today := date(2026, time.October, 15)
	from := date(2026, time.September, 1) // a two-month window
	paid := func(stay int64, amount int64) []rentCredit {
		return []rentCredit{{On: date(2026, time.July, 1), Amount: amount, Kind: "rent", PaymentID: stay}}
	}
	stays := []ledgerStay{
		// Since 1 Jul: Jul–Oct billed, paid through December.
		{insightStay: insightStay{StayID: 1, RentAmount: rent, RentCycle: "monthly", StartDate: date(2026, time.July, 1)},
			Credits: paid(1, 6*rent)},
		// Since 1 Jul: Jul–Oct billed, paid Jul–Sep.
		{insightStay: insightStay{StayID: 2, RentAmount: rent, RentCycle: "monthly", StartDate: date(2026, time.July, 1)},
			Credits: paid(2, 3*rent)},
		// Left 10 Sep after paying August only: September is billed, unpaid,
		// and the deposit covered ₹4,000 of it at settlement.
		{insightStay: insightStay{StayID: 3, RentAmount: rent, RentCycle: "monthly", StartDate: date(2026, time.August, 1),
			EndDate: ptr(date(2026, time.September, 10))},
			Credits: []rentCredit{
				{On: date(2026, time.August, 1), Amount: rent, Kind: "rent", PaymentID: 3},
				{On: date(2026, time.September, 10), Amount: 400000, Kind: "deposit_to_rent"},
			}},
	}
	var l rentLedger
	for _, s := range stays {
		pieces, billed, _ := allocateRent(s, today)
		l.Pieces = append(l.Pieces, pieces...)
		l.Billed = append(l.Billed, billed...)
	}

	billed, got := l.paidShare(from, today)

	// Sep and Oct for the first two, Sep for the leaver.
	if billed != 5*rent {
		t.Errorf("billed = %d, want %d", billed, 5*rent)
	}
	// 1: both months. 2: September only; its July–August came first.
	// 3: ₹4,000 of September.
	if want := int64(2*rent + rent + 400000); got != want {
		t.Errorf("paid = %d, want %d", got, want)
	}
}
