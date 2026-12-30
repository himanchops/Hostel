package handlers

import (
	"database/sql"
	"net/http"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v4"
	appMiddleware "github.com/winnow/hostel/internal/middleware"
)

type DashboardHandler struct {
	db *sqlx.DB
}

func NewDashboardHandler(db *sqlx.DB) *DashboardHandler {
	return &DashboardHandler{db: db}
}

// ── Response shapes ──────────────────────────────────────────────────────────

type SiteOccupancy struct {
	SiteID       int64  `json:"site_id"       db:"site_id"`
	SiteName     string `json:"site_name"     db:"site_name"`
	TotalBeds    int    `json:"total_beds"    db:"total_beds"`
	OccupiedBeds int    `json:"occupied_beds" db:"occupied_beds"`
	// ArrivingBeds are taken by someone whose stay has not begun: neither
	// occupied nor free.
	ArrivingBeds int     `json:"arriving_beds" db:"arriving_beds"`
	Percentage   float64 `json:"percentage"`
}

type OccupancySummary struct {
	Sites        []SiteOccupancy `json:"sites"`
	TotalBeds    int             `json:"total_beds"`
	OccupiedBeds int             `json:"occupied_beds"`
	ArrivingBeds int             `json:"arriving_beds"`
	Percentage   float64         `json:"percentage"`
}

type RevenueSummary struct {
	// ExpectedThisMonth is the month's whole rent, rent days still to come
	// included; DueThisMonth the part due by today. Insights' row for this
	// month is the same pair.
	ExpectedThisMonth int64 `json:"expected_this_month"`
	DueThisMonth      int64 `json:"due_this_month"`
	// CollectedThisMonth is rent paid toward this month's rent, whenever it
	// came (rentmonths.go): Insights' row for this month.
	CollectedThisMonth int64 `json:"collected_this_month"`
	// OtherMonths is rent that came in this month for other months: late rent
	// for earlier ones and rent paid ahead. The tile says it in a line each,
	// so the money that came in is all accounted for (owner, Dec 2026).
	OtherMonths   otherMonths `json:"other_months"`
	OverdueAmount int64       `json:"overdue_amount"`
	// StaysOpen is everyone billed now (open stays, bookings included), and
	// StaysOwing those of them who owe anything: "18 of 21 paid up".
	StaysOpen  int `json:"stays_open"`
	StaysOwing int `json:"stays_owing"`
	// MovedOutOwed is the part of OverdueAmount owed by tenants who have left
	// and settled short. Included in the total so the tile agrees with the
	// Collections page it links to; reported apart so the tile can say so.
	MovedOutOwed int64 `json:"moved_out_owed"`
	// The money question beside the rent one (money.go): deposits that came
	// in this month, refunds handed back, and everything net. The tile shows
	// these as one quiet line under the rent figure.
	DepositsInThisMonth int64 `json:"deposits_in_this_month"`
	ReturnedThisMonth   int64 `json:"returned_this_month"`
	NetInThisMonth      int64 `json:"net_in_this_month"`
}

type AlertsSummary struct {
	PendingTenants  int `json:"pending_tenants"`
	PendingPayments int `json:"pending_payments"`
	// DeparturesDue is stays whose expected departure has passed with nobody
	// confirming it either way. Nothing ends a stay automatically — people
	// overstay and leave early — so this is the queue of questions only the
	// owner can answer.
	DeparturesDue int `json:"departures_due"`
	// BillsDue is monthly bills due within a week, or late, and not entered
	// yet (bills.go).
	BillsDue int `json:"bills_due"`
}

type VacatingTenant struct {
	// StayID, not TenantID, is the stable key for this row: it IS a stay, and
	// stays.go only blocks a second active stay on the same BED, so one tenant
	// can legitimately appear twice. TenantID is the right link target and the
	// wrong React key.
	StayID          int64   `json:"stay_id"      db:"stay_id"`
	TenantID        int64   `json:"tenant_id"    db:"tenant_id"`
	TenantName      string  `json:"tenant_name"  db:"tenant_name"`
	TenantPhone     string  `json:"tenant_phone" db:"tenant_phone"`
	BedName         string  `json:"bed_name"     db:"bed_name"`
	RoomName        string  `json:"room_name"    db:"room_name"`
	SiteName        string  `json:"site_name"    db:"site_name"`
	NoticeDate      *string `json:"notice_date"       db:"notice_date"`
	ExpectedEndDate *string `json:"expected_end_date" db:"expected_end_date"`
	EndDate         *string `json:"end_date"          db:"end_date"`
	// DaysOverdue is positive once the expected departure has passed. Sent
	// rather than derived client-side so "3 days ago" is measured against the
	// server's today — the same one the grid's status used.
	DaysOverdue int `json:"days_overdue" db:"days_overdue"`
}

type RecentPayment struct {
	// ID is the PAYMENT's id, not the tenant's. Sitting next to TenantID it is
	// an easy thing to link to by mistake, which lands the owner on whichever
	// tenant happens to share that number.
	ID          int64  `json:"id"           db:"id"`
	TenantID    int64  `json:"tenant_id"    db:"tenant_id"`
	Amount      int64  `json:"amount"       db:"amount"`
	PaymentType string `json:"payment_type" db:"payment_type"`
	// Kind is listed, not filtered: a deposit is money that arrived and the
	// owner should see it land, but labelled, because it sits beside a
	// "collected" tile that deliberately leaves it out.
	Kind        string `json:"kind"         db:"kind"`
	PaymentDate string `json:"payment_date" db:"payment_date"`
	TenantName  string `json:"tenant_name"  db:"tenant_name"`
	BedName     string `json:"bed_name"     db:"bed_name"`
	RoomName    string `json:"room_name"    db:"room_name"`
	SiteName    string `json:"site_name"    db:"site_name"`
}

type DashboardResponse struct {
	Occupancy      OccupancySummary `json:"occupancy"`
	Revenue        RevenueSummary   `json:"revenue"`
	Alerts         AlertsSummary    `json:"alerts"`
	VacatingSoon   []VacatingTenant `json:"vacating_soon"`
	RecentPayments []RecentPayment  `json:"recent_payments"`
	// Both lists are capped server-side. Without these the UI cannot tell the
	// difference between "that is all of them" and "that is the first ten of
	// forty", and would cheerfully offer to "show all 10" of a much longer list.
	VacatingTruncated       bool `json:"vacating_truncated"`
	RecentPaymentsTruncated bool `json:"recent_payments_truncated"`
}

// dashboardListLimit is how many rows the two lists show. Both queries ask the
// database for one more than this so the handler can report whether it hit the
// cap — see the mapping loops.
const dashboardListLimit = 10

// ── Revenue rollup ───────────────────────────────────────────────────────────

// stayRevenueRow is one active stay's billing inputs, as scanned from the DB.
type stayRevenueRow struct {
	StayID     int64     `db:"stay_id"`
	RentAmount int64     `db:"rent_amount"`
	RentCycle  string    `db:"rent_cycle"`
	StartDate  time.Time `db:"start_date"`
	// EndDate is set for a stay that ended this month: it was billed this
	// month, so it counts toward expected, but it no longer owes here.
	EndDate     *time.Time `db:"end_date"`
	ExpectedEnd *time.Time `db:"expected_end_date"` // see expectedCycles
	Booking     bool       `db:"booking"`
	TotalPaid   int64      `db:"total_paid"`
	// Waiver is rent the owner waived (waivers.go): it covers what they owe,
	// oldest month first, but is never collected.
	Waived int64 `db:"waived"`
	// Schedule is the rent over time when it has ever changed (migration
	// 011). Nil means flat at RentAmount.
	Schedule rentSchedule `db:"-"`
}

// computeRevenue rolls active stays up into the dashboard's revenue summary.
//
// collectedThisMonth is passed through from the payments table (it is scoped to
// the calendar month there) — the other two figures are derived from billing
// cycles, which are anchored to each stay's start date, not to the calendar:
//
//   - DueThisMonth counts only cycles that rolled over during the current
//     calendar month, so a tenant whose anchor day falls later in the month has
//     not been billed yet and contributes nothing. ExpectedThisMonth counts
//     those later rent days too (expectedCycles). A stay that ended this month
//     still counts what it was billed before it ended: it is the same figure as
//     Insights' row for this month (billedCycles). Counting open stays only
//     once read "₹75,000 of ₹69,500 expected" after two people settled.
//   - OverdueAmount is what is owed across all time, by open stays only; a
//     leaver who still owes is on Payments. A tenant paying ahead contributes
//     zero rather than a negative, so one tenant's credit can never mask
//     another's arrears.
func computeRevenue(stays []stayRevenueRow, collectedThisMonth int64, today time.Time) RevenueSummary {
	firstOfMonth := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, today.Location())
	endOfLastMonth := firstOfMonth.Add(-24 * time.Hour)
	lastDay := firstOfMonth.AddDate(0, 1, -1)

	summary := RevenueSummary{CollectedThisMonth: collectedThisMonth}
	for _, row := range stays {
		sched := row.Schedule
		if len(sched) == 0 {
			sched = flatSchedule(row.StartDate, row.RentAmount)
		}
		// Due this month: cycles billed by today, less those billed by the end
		// of last month. Expected: the same to the month's last day.
		stay := insightStay{RentCycle: row.RentCycle, StartDate: row.StartDate, EndDate: row.EndDate,
			ExpectedEnd: row.ExpectedEnd, Booking: row.Booking}
		upTo, before := billedCycles(stay, today), billedCycles(stay, endOfLastMonth)
		if upTo > before {
			summary.DueThisMonth += sched.billed(row.StartDate, row.RentCycle, before, upTo)
		}
		if all := expectedCycles(stay, lastDay, today); all > before {
			summary.ExpectedThisMonth += sched.billed(row.StartDate, row.RentCycle, before, all)
		}

		// Overdue: amount owed across all time
		if row.EndDate != nil {
			continue
		}
		summary.StaysOpen++
		totalExpected := sched.billed(row.StartDate, row.RentCycle, 0, upTo)
		if covered := row.TotalPaid + waiverCredit(totalExpected, row.TotalPaid, row.Waived); totalExpected > covered {
			summary.OverdueAmount += totalExpected - covered
			summary.StaysOwing++
		}
	}
	return summary
}

// collectedWindow is the span "Collected this month" counts: from the 1st up
// to and including today, as a half-open [from, until).
//
// Bounding by the month alone counted payments dated later in it. The UX audit
// measured ₹69,900 here against Insights' ₹53,600 on 9 Sep — the gap exactly
// two payments dated the 13th and the 17th. Insights clamps its current month
// to tomorrow (monthWindows); this is the same rule, so the two figures agree.
func collectedWindow(today time.Time) (from, until time.Time) {
	from = time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, today.Location())
	until = from.AddDate(0, 1, 0)
	tomorrow := time.Date(today.Year(), today.Month(), today.Day()+1, 0, 0, 0, 0, today.Location())
	if tomorrow.Before(until) {
		until = tomorrow
	}
	return from, until
}

// ── Handler ──────────────────────────────────────────────────────────────────

func (h *DashboardHandler) GetDashboard(c echo.Context) error {
	ownerID := appMiddleware.GetOwnerID(c)
	// The date alone, as Insights takes it. Truncate kept the server's zone, so
	// on a laptop in India the month's last day fell outside the month.
	today := dateOnly(time.Now())

	// 1. Occupancy per site
	type siteOccRow struct {
		SiteID       int64  `db:"site_id"`
		SiteName     string `db:"site_name"`
		TotalBeds    int    `db:"total_beds"`
		OccupiedBeds int    `db:"occupied_beds"`
		ArrivingBeds int    `db:"arriving_beds"`
	}
	var siteRows []siteOccRow
	err := h.db.Select(&siteRows, `
		SELECT
			hs.id         AS site_id,
			hs.name       AS site_name,
			COUNT(b.id)   AS total_beds,
			COUNT(s.id) FILTER (WHERE s.start_date <= $2) AS occupied_beds,
			COUNT(s.id) FILTER (WHERE s.start_date > $2)  AS arriving_beds
		FROM hostel_sites hs
		JOIN rooms r       ON r.site_id = hs.id
		JOIN beds b        ON b.room_id = r.id
		LEFT JOIN stays s  ON s.bed_id = b.id AND s.end_date IS NULL
		WHERE hs.owner_id = $1
		GROUP BY hs.id, hs.name
		ORDER BY hs.name
	`, ownerID, today)
	if err != nil {
		return serverError(c, err, "failed to fetch occupancy")
	}

	occupancy := OccupancySummary{Sites: []SiteOccupancy{}}
	for _, r := range siteRows {
		pct := 0.0
		if r.TotalBeds > 0 {
			pct = float64(r.OccupiedBeds) / float64(r.TotalBeds) * 100
		}
		occupancy.Sites = append(occupancy.Sites, SiteOccupancy{
			SiteID:       r.SiteID,
			SiteName:     r.SiteName,
			TotalBeds:    r.TotalBeds,
			OccupiedBeds: r.OccupiedBeds,
			ArrivingBeds: r.ArrivingBeds,
			Percentage:   pct,
		})
		occupancy.TotalBeds += r.TotalBeds
		occupancy.OccupiedBeds += r.OccupiedBeds
		occupancy.ArrivingBeds += r.ArrivingBeds
	}
	if occupancy.TotalBeds > 0 {
		occupancy.Percentage = float64(occupancy.OccupiedBeds) / float64(occupancy.TotalBeds) * 100
	}

	// 2. Collected this month: rent paid toward this month's rent, whenever
	// it came. A deposit is held, not earned, and never counts. Rent a deposit
	// paid off at move-out does. Same ledger as Insights, so this tile is
	// always the last row of its table. The money question (what came in,
	// deposits included) still goes by the day it arrived.
	firstOfMonth, collectedUntil := collectedWindow(today)
	ledger, err := loadRentLedger(h.db, ownerID, today)
	if err != nil {
		return serverError(c, err, "failed to fetch rent paid this month")
	}
	month := firstOfMonth.Format("2006-01")
	collectedThisMonth := ledger.paidFor()[month]
	money, err := loadMoneyByMonth(h.db, ownerID, firstOfMonth, collectedUntil)
	if err != nil {
		return serverError(c, err, "failed to fetch revenue")
	}
	thisMonth := money[month]

	// 3. Stays for expected/overdue: every open stay, and those that ended
	// this month, which were billed this month too (computeRevenue).
	//
	// Every open stay, with or without a bed. This used to require a bed, so a
	// tenant approved before being given one — who is billed from day one —
	// owed money in Collections and nothing here: ₹40,400 on the tile against
	// ₹47,900 on the screen its own link says to "chase it from" (UX audit M4).
	// A bed is about occupancy; money owed does not depend on one.
	var stayRows []stayRevenueRow
	err = h.db.Select(&stayRows, `
		SELECT
			s.id AS stay_id,
			s.rent_amount,
			s.rent_cycle,
			s.start_date,
			s.end_date,
			s.expected_end_date,
			s.bed_id IS NULL AS booking,
			COALESCE(SUM(p.amount) FILTER (WHERE p.is_approved = true AND p.kind = 'rent'), 0) AS total_paid,
			`+waivedBeforeSQL+` AS waived
		FROM stays s
		JOIN tenants t ON t.id = s.tenant_id
		LEFT JOIN payments p ON p.stay_id = s.id
		WHERE t.owner_id = $1
		  AND (s.end_date IS NULL OR s.end_date >= $2)
		GROUP BY s.id, s.rent_amount, s.rent_cycle, s.start_date, s.end_date, s.expected_end_date, s.bed_id
	`, ownerID, firstOfMonth.Format("2006-01-02"))
	if err != nil {
		return serverError(c, err, "failed to fetch stay data")
	}
	stayIDs := make([]int64, len(stayRows))
	for i := range stayRows {
		stayIDs[i] = stayRows[i].StayID
	}
	schedules, err := rentSchedules(h.db, stayIDs)
	if err != nil {
		return serverError(c, err, "failed to fetch rent schedules")
	}
	for i := range stayRows {
		stayRows[i].Schedule = schedules[stayRows[i].StayID]
	}

	revenue := computeRevenue(stayRows, collectedThisMonth, today)
	// Rent let go off this month is not expected any more: the same figure
	// as Insights' row for this month.
	letGo := ledger.letGoFor()[month]
	revenue.ExpectedThisMonth -= letGo
	revenue.DueThisMonth -= letGo
	revenue.DepositsInThisMonth = thisMonth.DepositsIn
	revenue.ReturnedThisMonth = thisMonth.Returned
	revenue.NetInThisMonth = thisMonth.netIn()
	revenue.OtherMonths = ledger.otherMonths(month, firstOfMonth, dateOnly(today))

	movedOut, err := loadMovedOut(h.db, ownerID)
	if err != nil {
		return serverError(c, err, "failed to fetch moved-out balances")
	}
	revenue.MovedOutOwed = movedOutTotal(movedOut)
	revenue.OverdueAmount += revenue.MovedOutOwed

	// 4. Pending counts
	var pendingTenants, pendingPayments, departuresDue int
	err = h.db.QueryRowx(`
		SELECT
			(SELECT COUNT(*) FROM tenants WHERE owner_id = $1 AND is_approved = false) AS pending_tenants,
			(SELECT COUNT(*) FROM payments p
			 JOIN stays s  ON s.id = p.stay_id
			 JOIN tenants t ON t.id = s.tenant_id
			 WHERE t.owner_id = $1 AND p.is_approved = false AND p.rejected_at IS NULL) AS pending_payments,
			-- Still open, and the day they said they were leaving has gone by.
			-- Nobody has said whether they went.
			(SELECT COUNT(*) FROM stays s
			 JOIN tenants t ON t.id = s.tenant_id
			 WHERE t.owner_id = $1
			   AND s.end_date IS NULL
			   AND s.expected_end_date IS NOT NULL
			   AND s.expected_end_date < CURRENT_DATE) AS departures_due
	`, ownerID).Scan(&pendingTenants, &pendingPayments, &departuresDue)
	if err != nil {
		return serverError(c, err, "failed to fetch alerts")
	}

	bills, err := loadMonthlyBills(h.db, ownerID)
	if err != nil {
		return serverError(c, err, "failed to fetch monthly bills")
	}
	billsDue, err := loadDueBills(h.db, ownerID, bills, time.Now().In(indiaTime))
	if err != nil {
		return serverError(c, err, "failed to work out which bills are due")
	}

	// 5. Vacating soon
	type vacatingRow struct {
		StayID          int64          `db:"stay_id"`
		TenantID        int64          `db:"tenant_id"`
		TenantName      string         `db:"tenant_name"`
		TenantPhone     string         `db:"tenant_phone"`
		BedName         string         `db:"bed_name"`
		RoomName        string         `db:"room_name"`
		SiteName        string         `db:"site_name"`
		NoticeDate      sql.NullString `db:"notice_date"`
		ExpectedEndDate sql.NullString `db:"expected_end_date"`
		EndDate         sql.NullString `db:"end_date"`
		DaysOverdue     int            `db:"days_overdue"`
	}
	var vacRows []vacatingRow
	err = h.db.Select(&vacRows, `
		SELECT
			s.id          AS stay_id,
			t.id          AS tenant_id,
			t.name        AS tenant_name,
			t.phone       AS tenant_phone,
			b.name        AS bed_name,
			r.name        AS room_name,
			hs.name       AS site_name,
			TO_CHAR(s.notice_date,       'YYYY-MM-DD') AS notice_date,
			TO_CHAR(s.expected_end_date, 'YYYY-MM-DD') AS expected_end_date,
			TO_CHAR(s.end_date,          'YYYY-MM-DD') AS end_date,
			GREATEST(0, CURRENT_DATE - s.expected_end_date) AS days_overdue
		FROM stays s
		JOIN tenants t       ON t.id = s.tenant_id
		LEFT JOIN beds b          ON b.id = s.bed_id
		LEFT JOIN rooms r         ON r.id = b.room_id
		LEFT JOIN hostel_sites hs ON hs.id = r.site_id
		WHERE t.owner_id = $1
		  AND s.end_date IS NULL
		  AND s.bed_id IS NOT NULL
		  AND (s.notice_date IS NOT NULL OR s.expected_end_date IS NOT NULL)
		-- Soonest departure first, so an already-passed one sorts to the very
		-- top: it is the row that needs an answer, not just a glance. Rows with
		-- no expected date fall back to when notice was given.
		ORDER BY s.expected_end_date ASC NULLS LAST, s.notice_date ASC, s.id ASC
		LIMIT 11
	`, ownerID)
	if err != nil {
		return serverError(c, err, "failed to fetch vacating tenants")
	}

	// Both lists ask for one more row than they show, so "is there more" costs
	// an extra row scanned rather than a second COUNT(*) query.
	vacatingTruncated := len(vacRows) > dashboardListLimit
	if vacatingTruncated {
		vacRows = vacRows[:dashboardListLimit]
	}

	vacating := make([]VacatingTenant, 0, len(vacRows))
	for _, r := range vacRows {
		v := VacatingTenant{
			StayID:      r.StayID,
			TenantID:    r.TenantID,
			DaysOverdue: r.DaysOverdue,
			TenantName:  r.TenantName,
			TenantPhone: r.TenantPhone,
			BedName:     r.BedName,
			RoomName:    r.RoomName,
			SiteName:    r.SiteName,
		}
		if r.NoticeDate.Valid {
			v.NoticeDate = &r.NoticeDate.String
		}
		if r.ExpectedEndDate.Valid {
			v.ExpectedEndDate = &r.ExpectedEndDate.String
		}
		if r.EndDate.Valid {
			v.EndDate = &r.EndDate.String
		}
		vacating = append(vacating, v)
	}

	// 6. Recent payments
	type recentRow struct {
		ID          int64  `db:"id"`
		TenantID    int64  `db:"tenant_id"`
		Amount      int64  `db:"amount"`
		PaymentType string `db:"payment_type"`
		Kind        string `db:"kind"`
		PaymentDate string `db:"payment_date"`
		TenantName  string `db:"tenant_name"`
		BedName     string `db:"bed_name"`
		RoomName    string `db:"room_name"`
		SiteName    string `db:"site_name"`
	}
	var recentRows []recentRow
	err = h.db.Select(&recentRows, `
		SELECT
			p.id,
			t.id                       AS tenant_id,
			p.amount,
			p.payment_type::text AS payment_type,
			p.kind::text         AS kind,
			TO_CHAR(p.payment_date, 'YYYY-MM-DD') AS payment_date,
			t.name                     AS tenant_name,
			COALESCE(b.name, 'Unassigned') AS bed_name,
			COALESCE(r.name, '')           AS room_name,
			COALESCE(hs.name, '')          AS site_name
		FROM payments p
		JOIN stays s        ON s.id = p.stay_id
		JOIN tenants t      ON t.id = s.tenant_id
		LEFT JOIN beds b         ON b.id = s.bed_id
		LEFT JOIN rooms r        ON r.id = b.room_id
		LEFT JOIN hostel_sites hs ON hs.id = r.site_id
		WHERE t.owner_id = $1
		  AND p.is_approved = true
		ORDER BY p.payment_date DESC, p.created_at DESC
		LIMIT 11
	`, ownerID)
	if err != nil {
		return serverError(c, err, "failed to fetch recent payments")
	}

	recentTruncated := len(recentRows) > dashboardListLimit
	if recentTruncated {
		recentRows = recentRows[:dashboardListLimit]
	}

	recent := make([]RecentPayment, 0, len(recentRows))
	for _, r := range recentRows {
		recent = append(recent, RecentPayment{
			ID:          r.ID,
			TenantID:    r.TenantID,
			Amount:      r.Amount,
			PaymentType: r.PaymentType,
			Kind:        r.Kind,
			PaymentDate: r.PaymentDate,
			TenantName:  r.TenantName,
			BedName:     r.BedName,
			RoomName:    r.RoomName,
			SiteName:    r.SiteName,
		})
	}

	return c.JSON(http.StatusOK, DashboardResponse{
		Occupancy: occupancy,
		Revenue:   revenue,
		Alerts: AlertsSummary{
			PendingTenants:  pendingTenants,
			PendingPayments: pendingPayments,
			DeparturesDue:   departuresDue,
			BillsDue:        len(billsDue),
		},
		VacatingSoon:            vacating,
		RecentPayments:          recent,
		VacatingTruncated:       vacatingTruncated,
		RecentPaymentsTruncated: recentTruncated,
	})
}
