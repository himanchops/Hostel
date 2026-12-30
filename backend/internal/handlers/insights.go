package handlers

import (
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v4"
	appMiddleware "github.com/winnow/hostel/internal/middleware"
)

type InsightsHandler struct {
	db *sqlx.DB
}

func NewInsightsHandler(db *sqlx.DB) *InsightsHandler {
	return &InsightsHandler{db: db}
}

// ── Response shapes ──────────────────────────────────────────────────────────

// RevenuePoint is one month of the money table: the rent question (expected
// against collected) and the money question (what came in, what went back).
// See money.go for why those are different figures.
type RevenuePoint struct {
	Month string `json:"month"` // "2026-09", sortable
	Label string `json:"label"` // "Sep 26"
	// ExpectedPaise is the month's whole rent, rent days still to come
	// included (expectedCycles); DuePaise is the part due by today. They
	// differ only for the month under way.
	ExpectedPaise  int64 `json:"expected_paise"`
	DuePaise       int64 `json:"due_paise"`
	CollectedPaise int64 `json:"collected_paise"` // rent paid toward this month's rent, whenever it came (rentmonths.go)
	NetInPaise     int64 `json:"net_in_paise"`    // all money in, less refunds: moneyMonth.netIn
	// WaivedPaise is rent the owner waived off this month (waivers.go), already
	// taken out of ExpectedPaise.
	WaivedPaise int64 `json:"waived_paise"`
	// What was earned (moneyMonth.earned) and the part of it kept at move-out:
	// All money's figure, and the one After expenses starts from. Then what was
	// spent (expenses.go). Zero expenses means nothing was entered, which the
	// page says instead of a profit.
	EarnedPaise  int64 `json:"earned_paise"`
	KeptPaise    int64 `json:"kept_paise"`
	SpentPaise   int64 `json:"spent_paise"`
	ExpenseCount int   `json:"expense_count"`
	// OtherMonths is the rent that arrived this month for other months, so
	// All money's rent can say why it isn't the Rent view's.
	OtherMonths otherMonths `json:"other_months"`
	moneyMonth
}

// OccupancyPoint is one month on the occupancy chart, measured in bed-nights
// rather than a month-end headcount — see computeOccupancySeries.
type OccupancyPoint struct {
	Month           string  `json:"month"`
	Label           string  `json:"label"`
	OccupiedNights  int     `json:"occupied_nights"`
	AvailableNights int     `json:"available_nights"`
	Percentage      float64 `json:"percentage"`
}

// RoomInsight is one room's performance over the requested window.
type RoomInsight struct {
	RoomID          int64   `json:"room_id"`
	RoomName        string  `json:"room_name"`
	SiteID          int64   `json:"site_id"`
	SiteName        string  `json:"site_name"`
	TotalBeds       int     `json:"total_beds"`
	OccupiedNights  int     `json:"occupied_nights"`
	AvailableNights int     `json:"available_nights"`
	Percentage      float64 `json:"percentage"`
	// OccupiedNow is beds taken today, counted the dashboard's way (an open
	// stay in a bed of this room), so the rooms add up to its "full today".
	// The owner reads a room as "7 of 9", not as 168 empty bed-nights.
	OccupiedNow int `json:"occupied_now"`
	// CollectedPaise is rent paid toward the window's months, counted to the
	// room they were in when each month's rent fell due (rentLedger.paidByRoom).
	CollectedPaise int64 `json:"collected_paise"`
}

// ── Internal row shapes ──────────────────────────────────────────────────────

// insightStay is one stay's billing and occupancy inputs. RoomID is 0 for a
// bed-less stay: it still bills rent, so it counts toward revenue, but it
// occupies no bed and so contributes nothing to occupancy.
type insightStay struct {
	StayID     int64      `db:"stay_id"`
	RoomID     int64      `db:"room_id"`
	RentAmount int64      `db:"rent_amount"`
	RentCycle  string     `db:"rent_cycle"`
	StartDate  time.Time  `db:"start_date"`
	EndDate    *time.Time `db:"end_date"`
	Booking    bool       `db:"booking"` // never had a bed: see endedCycles
	// ExpectedEnd is the day they say they are going (migration 006). It only
	// trims what a month still under way is expected to bill.
	ExpectedEnd *time.Time `db:"expected_end_date"`
	// Schedule is the rent over time when it has ever changed (migration
	// 011). Nil means flat at RentAmount.
	Schedule rentSchedule `db:"-"`
	// Moves is every move to another bed (migration 014), oldest first. RoomID
	// is the room they are in now; roomSpans says which room each night was.
	Moves []roomMove `db:"-"`
}

type insightRoom struct {
	RoomID    int64  `db:"room_id"`
	RoomName  string `db:"room_name"`
	SiteID    int64  `db:"site_id"`
	SiteName  string `db:"site_name"`
	TotalBeds int    `db:"total_beds"`
}

// ── Date helpers ─────────────────────────────────────────────────────────────

func monthStart(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// monthWindows returns the n calendar months ending with the one containing
// `today`, oldest first, as half-open [start, end) pairs.
//
// The final window is clamped to tomorrow rather than running to month-end: the
// current month is still in progress, and charting a partial month against a
// full month's denominator would draw a cliff every 1st of the month that has
// nothing to do with the business.
func monthWindows(today time.Time, n int) [][2]time.Time {
	if n < 1 {
		n = 1
	}
	today = dateOnly(today)
	tomorrow := today.AddDate(0, 0, 1)
	first := monthStart(today).AddDate(0, -(n - 1), 0)

	windows := make([][2]time.Time, 0, n)
	for i := 0; i < n; i++ {
		start := first.AddDate(0, i, 0)
		end := start.AddDate(0, 1, 0)
		if end.After(tomorrow) {
			end = tomorrow
		}
		windows = append(windows, [2]time.Time{start, end})
	}
	return windows
}

// overlapDays counts whole days shared by two half-open date ranges.
func overlapDays(aStart, aEnd, bStart, bEnd time.Time) int {
	start := aStart
	if bStart.After(start) {
		start = bStart
	}
	end := aEnd
	if bEnd.Before(end) {
		end = bEnd
	}
	if !end.After(start) {
		return 0
	}
	return int(end.Sub(start).Hours() / 24)
}

// stayWindow returns the half-open [start, end) span a stay occupies. end_date
// is the tenant's last day, so the exclusive end is the day after it; an
// ongoing stay runs to `openEnd`.
func stayWindow(s insightStay, openEnd time.Time) (time.Time, time.Time) {
	start := dateOnly(s.StartDate)
	end := openEnd
	if s.EndDate != nil {
		end = dateOnly(*s.EndDate).AddDate(0, 0, 1)
	}
	return start, end
}

// billedCycles is how many rent cycles a stay had been charged by `asOf`,
// clamped to the stay's own end so a moved-out tenant stops accruing.
func billedCycles(s insightStay, asOf time.Time) int {
	if asOf.Before(dateOnly(s.StartDate)) {
		return 0
	}
	if s.EndDate != nil && !asOf.Before(dateOnly(*s.EndDate)) {
		return endedCycles(s.StartDate, *s.EndDate, s.RentCycle, s.Booking)
	}
	return cyclesElapsed(dateOnly(s.StartDate), asOf, s.RentCycle)
}

// expectedCycles is billedCycles at the last day of a month. For a month
// still under way that counts the rent days yet to come as well as those gone
// by: what the month will bill if everyone stays. Someone who has said when
// they are going is not counted for a rent day on or after it, but never for
// less than they have been billed already: a leaving date that has passed with
// them still here bills as usual, because only a human ends a stay.
func expectedCycles(s insightStay, lastDay, today time.Time) int {
	n := billedCycles(s, lastDay)
	if s.EndDate != nil || s.ExpectedEnd == nil || !lastDay.After(today) {
		return n
	}
	if going := cyclesThroughEnd(s.StartDate, *s.ExpectedEnd, s.RentCycle); going < n {
		n = max(going, billedCycles(s, today))
	}
	return n
}

// ── Pure computations ────────────────────────────────────────────────────────

// computeRevenueSeries builds the collected-vs-expected series.
//
// Expected is derived the same way the dashboard's single figure is — by
// differencing billing cycles across the month boundary rather than by
// pro-rating — so the last point on this chart equals the dashboard's
// "expected this month" card. Two screens disagreeing about the same month is
// worse than either number being debatable on its own.
//
// For the month under way, Expected is the whole month and Due is what has
// fallen due by today. Expected was once only the second, so on the 3rd it
// read ₹10,000 for a building whose month brings in ten times that (owner,
// Nov 2026): most rent days were still to come.
//
// Collected is rent paid toward the month's own rent, whenever it arrived
// (rentmonths.go): November's rent paid on 2 December fills November, and an
// advance waits for the month it is for. Money by the day it arrived is the
// All money view, from `money`.
func computeRevenueSeries(stays []insightStay, paid map[string]int64, money map[string]moneyMonth, today time.Time, months int) []RevenuePoint {
	windows := monthWindows(today, months)
	points := make([]RevenuePoint, 0, len(windows))

	for _, w := range windows {
		start, end := w[0], w[1]
		key := start.Format("2006-01")

		// Cycles billed by the last day of this window (Due) or of its month
		// (Expected), minus those billed by the day before it opened.
		asOf := end.AddDate(0, 0, -1)
		before := start.AddDate(0, 0, -1)
		lastDay := start.AddDate(0, 1, -1)

		var expected, due int64
		for _, s := range stays {
			from := billedCycles(s, before)
			sched := s.Schedule
			if len(sched) == 0 {
				sched = flatSchedule(s.StartDate, s.RentAmount)
			}
			if upTo := billedCycles(s, asOf); upTo > from {
				due += sched.billed(s.StartDate, s.RentCycle, from, upTo)
			}
			if upTo := expectedCycles(s, lastDay, today); upTo > from {
				expected += sched.billed(s.StartDate, s.RentCycle, from, upTo)
			}
		}

		m := money[key]
		points = append(points, RevenuePoint{
			Month:          key,
			Label:          start.Format("Jan 06"),
			ExpectedPaise:  expected,
			DuePaise:       due,
			CollectedPaise: paid[key],
			NetInPaise:     m.netIn(),
			EarnedPaise:    m.earned(),
			KeptPaise:      m.kept(),
			moneyMonth:     m,
		})
	}
	return points
}

// computeOccupancySeries measures each month in bed-nights, not in a headcount
// taken on some particular day.
//
// A month-end snapshot would score a bed that turned over on the 2nd exactly
// the same as one that sat empty until the 30th, which is the opposite of what
// an owner wants to know. Bed-nights make a mid-month move-in worth its actual
// fraction of the month.
//
// The denominator is the bed count as it stands TODAY, applied to every month
// in the range — not the beds' created_at. This app is explicitly built for
// backfilled data, so a bed row entered this morning may describe a bed that
// has existed for years; created_at records when someone typed it in, which is
// not a fact about the building. The cost of this choice is that adding a room
// today rewrites history, making past months look emptier than they were.
func computeOccupancySeries(stays []insightStay, totalBeds int, today time.Time, months int) []OccupancyPoint {
	windows := monthWindows(today, months)
	tomorrow := dateOnly(today).AddDate(0, 0, 1)
	points := make([]OccupancyPoint, 0, len(windows))

	for _, w := range windows {
		start, end := w[0], w[1]

		occupied := 0
		for _, s := range stays {
			if s.RoomID == 0 {
				continue // bed-less: bills rent, occupies nothing
			}
			sStart, sEnd := stayWindow(s, tomorrow)
			occupied += overlapDays(sStart, sEnd, start, end)
		}

		available := totalBeds * overlapDays(start, end, start, end)
		pct := 0.0
		if available > 0 {
			pct = float64(occupied) / float64(available) * 100
		}

		points = append(points, OccupancyPoint{
			Month:           start.Format("2006-01"),
			Label:           start.Format("Jan 06"),
			OccupiedNights:  occupied,
			AvailableNights: available,
			Percentage:      pct,
		})
	}
	return points
}

// computeRoomInsights scores each room over one window: how much of its
// capacity was slept in, and how much of its months' rent was paid, beside how
// many of its beds are taken today.
//
// Rooms with no beds are kept rather than dropped. A room someone set up and
// never put beds in is worth seeing on this list — it is earning nothing, and
// silently omitting it hides the reason.
func computeRoomInsights(
	rooms []insightRoom,
	stays []insightStay,
	collected map[int64]int64,
	from, to time.Time,
) []RoomInsight {
	days := overlapDays(from, to, from, to)

	// A night counts to the room they slept in that night, so a tenant who
	// moved splits between the two rooms.
	occupiedByRoom := map[int64]int{}
	nowByRoom := map[int64]int{}
	for _, s := range stays {
		if s.RoomID == 0 {
			continue
		}
		if s.EndDate == nil {
			nowByRoom[s.RoomID]++
		}
		sStart, sEnd := stayWindow(s, to)
		for _, span := range roomSpans(sStart, sEnd, s.RoomID, s.Moves) {
			if span.RoomID == 0 {
				continue
			}
			if n := overlapDays(span.From, span.To, from, to); n > 0 {
				occupiedByRoom[span.RoomID] += n
			}
		}
	}

	out := make([]RoomInsight, 0, len(rooms))
	for _, r := range rooms {
		available := r.TotalBeds * days
		occupied := occupiedByRoom[r.RoomID]
		pct := 0.0
		if available > 0 {
			pct = float64(occupied) / float64(available) * 100
		}
		out = append(out, RoomInsight{
			RoomID:          r.RoomID,
			RoomName:        r.RoomName,
			SiteID:          r.SiteID,
			SiteName:        r.SiteName,
			TotalBeds:       r.TotalBeds,
			OccupiedNights:  occupied,
			AvailableNights: available,
			Percentage:      pct,
			OccupiedNow:     nowByRoom[r.RoomID],
			CollectedPaise:  collected[r.RoomID],
		})
	}
	return out
}

// ── Handler ──────────────────────────────────────────────────────────────────

// InsightsResponse is all three views in one payload.
//
// One endpoint rather than three because they share a window: fetching them
// separately invites a frontend that renders a 12-month revenue chart above a
// 6-month room table and calls it a dashboard.
type InsightsResponse struct {
	Months    int              `json:"months"`
	FromDate  string           `json:"from_date"`
	ToDate    string           `json:"to_date"`
	Revenue   []RevenuePoint   `json:"revenue"`
	Occupancy []OccupancyPoint `json:"occupancy"`
	Rooms     []RoomInsight    `json:"rooms"`
	// RentBilledPaise is the rent billed in the window by today, and
	// RentPaidPaise how much of it has been paid, counted stay by stay
	// (rentLedger.paidShare). The page shows the second as a % of the first.
	RentBilledPaise int64 `json:"rent_billed_paise"`
	RentPaidPaise   int64 `json:"rent_paid_paise"`
	// AheadPaise is rent already paid for months after this one, through
	// AheadUntil ("2027-01"). It belongs to no row yet, so the month under
	// way says it in a line of its own.
	AheadPaise int64  `json:"ahead_paise"`
	AheadUntil string `json:"ahead_until,omitempty"`
	// DepositsHeldPaise is deposit money held right now, not over the window:
	// it is owed back at move-out, so it is the one figure on the page that
	// is not the owner's to spend.
	DepositsHeldPaise int64 `json:"deposits_held_paise"`
	// Spending is the range's expenses by what they were for, biggest first.
	Spending []SpendLine `json:"spending"`
}

const (
	defaultInsightMonths = 12
	maxInsightMonths     = 24
)

func (h *InsightsHandler) GetInsights(c echo.Context) error {
	ownerID := appMiddleware.GetOwnerID(c)
	today := dateOnly(time.Now())

	months := defaultInsightMonths
	if raw := c.QueryParam("months"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxInsightMonths {
			return c.JSON(http.StatusBadRequest,
				errorResponse("months must be a whole number between 1 and 24"))
		}
		months = n
	}

	windows := monthWindows(today, months)
	from, to := windows[0][0], windows[len(windows)-1][1]

	// Every stay the owner has ever had, ticked off oldest month first
	// (rentmonths.go). This is history, not a current-state view.
	ledger, err := loadRentLedger(h.db, ownerID, today)
	if err != nil {
		return serverError(c, err, "failed to load rent by month for insights")
	}
	stays := ledger.Stays

	money, err := loadMoneyByMonth(h.db, ownerID, from, to)
	if err != nil {
		return serverError(c, err, "failed to load monthly money")
	}
	depositsHeld, err := loadDepositsHeld(h.db, ownerID)
	if err != nil {
		return serverError(c, err, "failed to load deposits held")
	}

	var totalBeds int
	err = h.db.Get(&totalBeds, `
		SELECT COUNT(*)
		FROM beds b
		JOIN rooms r        ON r.id = b.room_id
		JOIN hostel_sites hs ON hs.id = r.site_id
		WHERE hs.owner_id = $1
	`, ownerID)
	if err != nil {
		return serverError(c, err, "failed to count beds")
	}

	var rooms []insightRoom
	err = h.db.Select(&rooms, `
		SELECT r.id AS room_id, r.name AS room_name,
		       hs.id AS site_id, hs.name AS site_name,
		       COUNT(b.id) AS total_beds
		FROM rooms r
		JOIN hostel_sites hs ON hs.id = r.site_id
		LEFT JOIN beds b     ON b.room_id = r.id
		WHERE hs.owner_id = $1
		GROUP BY r.id, r.name, hs.id, hs.name
		ORDER BY hs.name, r.name
	`, ownerID)
	if err != nil {
		return serverError(c, err, "failed to load rooms for insights")
	}

	// The % on the tile: rent billed in the window by today, and how much of
	// it is paid, stay by stay.
	rentBilled, rentBilledPaid := ledger.paidShare(from, today)
	ahead, aheadUntil := ledger.beyond(today.Format("2006-01"))

	// A month's expected rent is less what was let go off that month, the
	// same figure as the dashboard's "expected this month".
	revenue := computeRevenueSeries(stays, ledger.paidFor(), money, today, months)
	letGo := ledger.letGoFor()
	for i := range revenue {
		w := windows[i]
		revenue[i].OtherMonths = ledger.otherMonths(revenue[i].Month, w[0], w[1].AddDate(0, 0, -1))
		revenue[i].ExpectedPaise -= letGo[revenue[i].Month]
		revenue[i].DuePaise -= letGo[revenue[i].Month]
		revenue[i].WaivedPaise = letGo[revenue[i].Month]
	}

	// To the end of the month under way, not tomorrow: an expense can't be
	// dated ahead, and just after midnight in India the owner's today is
	// already the server's tomorrow.
	expenses, err := loadExpenses(h.db, ownerID, from, monthStart(today).AddDate(0, 1, 0))
	if err != nil {
		return serverError(c, err, "failed to load expenses")
	}
	spent := spendByMonth(expenses)
	for i := range revenue {
		m := spent[revenue[i].Month]
		revenue[i].SpentPaise, revenue[i].ExpenseCount = m.Spent, m.Count
	}

	return c.JSON(http.StatusOK, InsightsResponse{
		Months:    months,
		FromDate:  from.Format("2006-01-02"),
		ToDate:    to.AddDate(0, 0, -1).Format("2006-01-02"),
		Revenue:   revenue,
		Occupancy: computeOccupancySeries(stays, totalBeds, today, months),
		Rooms:     computeRoomInsights(rooms, stays, ledger.paidByRoom(from, to), from, to),

		RentBilledPaise:   rentBilled,
		RentPaidPaise:     rentBilledPaid,
		AheadPaise:        ahead,
		AheadUntil:        aheadUntil,
		DepositsHeldPaise: depositsHeld,
		Spending:          spendByName(expenses),
	})
}

// ── One month, line by line ──────────────────────────────────────────────────

// MoneyEntry is one line of a month: a payment, or one effect of a
// settlement. AmountPaise is always positive and Kind says which way it went,
// so the client never has to reason about a sign:
//
//	rent, deposit       money in
//	returned            deposit handed back at move-out
//	deposit_kept        deposit kept at move-out, for whatever reason; no money moved
//	extra_returned      more than they had paid, handed back at move-out
//	deposit_to_rent     rent paid off from a held deposit; no money moved
//	advance_returned    rent paid ahead, handed back; comes off rent collected
//	waived              rent the owner let go off this month; no money moved
type MoneyEntry struct {
	Date        string `json:"date"`
	Kind        string `json:"kind"`
	AmountPaise int64  `json:"amount_paise"`
	// OfPaise is the whole payment when this line is only part of it: a
	// ₹10,000 payment that cleared November and paid December is a ₹5,000
	// line in each month's rent.
	OfPaise int64 `json:"of_paise,omitempty"`
	// OtherMonths is what of a rent payment was for months other than the one
	// it arrived in. Absent when all of it was for that month.
	OtherMonths *otherMonths `json:"other_months,omitempty"`
	PaymentType *string      `json:"payment_type,omitempty"` // cash | online: payments, and refunds since migration 013
	StayID      int64        `json:"stay_id"`
	TenantID    int64        `json:"tenant_id"`
	TenantName  string       `json:"tenant_name"`
	RoomName    *string      `json:"room_name,omitempty"`
	BedName     *string      `json:"bed_name,omitempty"`
}

type MonthDetail struct {
	Month    string `json:"month"`
	Label    string `json:"label"`
	FromDate string `json:"from_date"`
	ToDate   string `json:"to_date"`
	// Entries is the month's money by the day it arrived: the All money view.
	Entries []MoneyEntry `json:"entries"`
	// RentEntries is what paid this month's rent, whenever it arrived
	// (rentmonths.go), and what was waived off it: the Rent view. Its lines
	// add up to the month's Collected.
	RentEntries []MoneyEntry `json:"rent_entries"`
	// Expenses is what was spent, newest first: the After expenses view.
	Expenses []Expense `json:"expenses"`
}

type moneyEntryRow struct {
	PaymentID   int64     `db:"payment_id"`
	Date        time.Time `db:"date"`
	Kind        string    `db:"kind"`
	AmountPaise int64     `db:"amount"`
	PaymentType *string   `db:"payment_type"`
	StayID      int64     `db:"stay_id"`
	TenantID    int64     `db:"tenant_id"`
	TenantName  string    `db:"tenant_name"`
	RoomName    *string   `db:"room_name"`
	BedName     *string   `db:"bed_name"`
	// Settlement rows only.
	DepositPaise    int64   `db:"deposit_paise"`
	DuesPaise       int64   `db:"dues_paise"`
	AdvanceReturned int64   `db:"advance_returned_paise"`
	RefundPaise     int64   `db:"refund_paise"`
	RefundMethod    *string `db:"refund_method"`
}

// settlementEntries splits one settlement into the lines it contributes,
// using the same rules as the monthly totals (money.go), so a month's lines
// always add up to its row. A settlement that moved nothing, such as a
// tenant who paid nothing and owed nothing, contributes no lines.
func settlementEntries(r moneyEntryRow) []MoneyEntry {
	base := MoneyEntry{
		Date: r.Date.Format("2006-01-02"), StayID: r.StayID,
		TenantID: r.TenantID, TenantName: r.TenantName, RoomName: r.RoomName, BedName: r.BedName,
	}
	f := settlementFlow{DepositPaise: r.DepositPaise, DuesPaise: r.DuesPaise,
		AdvanceReturned: r.AdvanceReturned, RefundPaise: r.RefundPaise}
	var out []MoneyEntry
	add := func(kind string, amount int64, method *string) {
		if amount > 0 {
			e := base
			e.Kind, e.AmountPaise, e.PaymentType = kind, amount, method
			out = append(out, e)
		}
	}
	// Money handed back says how, when the settlement recorded it; the rent a
	// deposit paid off never left anyone's hands.
	add("deposit_to_rent", settlementRent(f.DepositPaise, f.DuesPaise), nil)
	add("advance_returned", f.AdvanceReturned, r.RefundMethod)
	add("returned", f.depositReturned(), r.RefundMethod)
	add("deposit_kept", f.kept(), nil)
	add("extra_returned", -f.kept(), r.RefundMethod)
	return out
}

// GetMonth lists one month's money line by line: what the owner reads when a
// row in the table does not match the bank.
//
// GET /api/insights/months/:month   (month = "2026-10")
func (h *InsightsHandler) GetMonth(c echo.Context) error {
	ownerID := appMiddleware.GetOwnerID(c)
	today := dateOnly(time.Now())

	start, err := time.Parse("2006-01", c.Param("month"))
	if err != nil {
		return c.JSON(http.StatusBadRequest, errorResponse("month must look like 2026-10"))
	}
	if start.After(today) {
		return c.JSON(http.StatusBadRequest, errorResponse("that month has not started yet"))
	}
	// The same window the monthly row used, so the lines add up to it: the
	// current month stops at today.
	end := start.AddDate(0, 1, 0)
	if tomorrow := today.AddDate(0, 0, 1); end.After(tomorrow) {
		end = tomorrow
	}
	from, to := start.Format("2006-01-02"), end.Format("2006-01-02")

	var payments []moneyEntryRow
	err = h.db.Select(&payments, `
		SELECT p.id AS payment_id, p.payment_date AS date, p.kind::text AS kind, p.amount,
		       p.payment_type::text AS payment_type,
		       s.id AS stay_id, t.id AS tenant_id, t.name AS tenant_name,
		       r.name AS room_name, b.name AS bed_name
		FROM payments p
		JOIN stays s     ON s.id = p.stay_id
		JOIN tenants t   ON t.id = s.tenant_id
		LEFT JOIN beds b ON b.id = s.bed_id
		LEFT JOIN rooms r ON r.id = b.room_id
		WHERE t.owner_id = $1
		  AND p.is_approved = true
		  AND p.payment_date >= $2
		  AND p.payment_date <  $3
	`, ownerID, from, to)
	if err != nil {
		return serverError(c, err, "failed to load the month's payments")
	}

	var settled []moneyEntryRow
	err = h.db.Select(&settled, `
		SELECT s.end_date AS date, 'settlement' AS kind, 0 AS amount,
		       s.id AS stay_id, t.id AS tenant_id, t.name AS tenant_name,
		       r.name AS room_name, b.name AS bed_name,
		       st.deposit_paise, st.dues_paise, st.advance_returned_paise, st.refund_paise,
		       st.refund_method::text AS refund_method
		FROM settlements st
		JOIN stays s     ON s.id = st.stay_id
		JOIN tenants t   ON t.id = s.tenant_id
		LEFT JOIN beds b ON b.id = s.bed_id
		LEFT JOIN rooms r ON r.id = b.room_id
		WHERE t.owner_id = $1
		  AND s.end_date >= $2
		  AND s.end_date <  $3
	`, ownerID, from, to)
	if err != nil {
		return serverError(c, err, "failed to load the month's settlements")
	}

	ledger, err := loadRentLedger(h.db, ownerID, today)
	if err != nil {
		return serverError(c, err, "failed to load the month's rent")
	}
	rentEntries := ledger.monthEntries(start.Format("2006-01"))

	entries := make([]MoneyEntry, 0, len(payments)+len(settled))
	forOthers := ledger.otherMonthsByPayment(start.Format("2006-01"), start, end.AddDate(0, 0, -1))
	for _, p := range payments {
		e := MoneyEntry{
			Date: p.Date.Format("2006-01-02"), Kind: p.Kind, AmountPaise: p.AmountPaise,
			PaymentType: p.PaymentType, StayID: p.StayID, TenantID: p.TenantID,
			TenantName: p.TenantName, RoomName: p.RoomName, BedName: p.BedName,
		}
		if o, ok := forOthers[p.PaymentID]; ok {
			e.OtherMonths = &o
		}
		entries = append(entries, e)
	}
	for _, s := range settled {
		entries = append(entries, settlementEntries(s)...)
	}
	// Newest first, the order a bank statement is read back against.
	newestFirst(entries)
	newestFirst(rentEntries)

	expenses, err := loadExpenses(h.db, ownerID, start, start.AddDate(0, 1, 0))
	if err != nil {
		return serverError(c, err, "failed to load the month's expenses")
	}

	return c.JSON(http.StatusOK, MonthDetail{
		Month:       start.Format("2006-01"),
		Label:       start.Format("Jan 2006"),
		FromDate:    from,
		ToDate:      end.AddDate(0, 0, -1).Format("2006-01-02"),
		Entries:     entries,
		RentEntries: rentEntries,
		Expenses:    expenses,
	})
}

func newestFirst(entries []MoneyEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Date != entries[j].Date {
			return entries[i].Date > entries[j].Date
		}
		return entries[i].TenantName < entries[j].TenantName
	})
}
