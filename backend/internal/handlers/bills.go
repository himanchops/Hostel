package handlers

import (
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v4"
	appMiddleware "github.com/winnow/hostel/internal/middleware"
)

// Bills that come every month (migration 019). They only remind; the owner
// enters every amount, because electricity is never the same twice.
//
// Which months are paid is worked out here, from the expenses of the same
// name, and stored nowhere. Each one pays the oldest month still open, so
// January's bill paid on 2 February clears January and February is still to
// come, and deleting that expense brings January's reminder back.

// billSoonDays is how long before the due day a bill is asked about: the
// screens' own "due soon" for rent (DUE_SOON_DAYS, lib/due.ts).
const billSoonDays = 7

type monthlyBill struct {
	ID         int64     `db:"id" json:"id"`
	Name       string    `db:"name" json:"name"`
	DueDay     int       `db:"due_day" json:"due_day"`
	FirstMonth time.Time `db:"first_month" json:"-"`
}

// dueIn is the day the bill falls due in a month: the last day of one too
// short to have the due day.
func (b monthlyBill) dueIn(month time.Time) time.Time {
	y, m, _ := month.Date()
	return time.Date(y, m, min(b.DueDay, daysInMonth(y, m)), 0, 0, 0, 0, time.UTC)
}

// opens is the first day an expense can be that month's bill: the 1st, or
// when the reminder starts if that is sooner. A bill due on the 1st is often
// paid in the last days of the month before.
func (b monthlyBill) opens(month time.Time) time.Time {
	if soon := b.dueIn(month).AddDate(0, 0, -billSoonDays); soon.Before(month) {
		return soon
	}
	return month
}

// openMonth is the oldest month with no expense against it and not skipped.
//
// An expense that comes before the open month opens pays nothing: two wages
// paid in one month are one month's bill, not next month's as well.
func (b monthlyBill) openMonth(paid []time.Time, skipped map[string]bool) time.Time {
	paid = append([]time.Time(nil), paid...)
	sort.Slice(paid, func(i, j int) bool { return paid[i].Before(paid[j]) })

	month := monthStart(b.FirstMonth)
	next := func() {
		for skipped[month.Format("2006-01")] {
			month = month.AddDate(0, 1, 0)
		}
	}
	next()
	for _, day := range paid {
		if !dateOnly(day).Before(b.opens(month)) {
			month = month.AddDate(0, 1, 0)
			next()
		}
	}
	return month
}

// firstBillMonth is the month the expense that starts a monthly bill was for:
// the one whose due day is nearest the day it was paid. Paid on 2 January and
// due on the 20th is December's bill, late.
func firstBillMonth(paidOn time.Time, dueDay int) time.Time {
	b := monthlyBill{DueDay: dueDay}
	paidOn = dateOnly(paidOn)
	this := monthStart(paidOn)
	best, gap := this, 1<<30
	for _, month := range []time.Time{this.AddDate(0, -1, 0), this, this.AddDate(0, 1, 0)} {
		if paidOn.Before(b.opens(month)) {
			continue
		}
		days := int(paidOn.Sub(b.dueIn(month)).Hours() / 24)
		if days < 0 {
			days = -days
		}
		if days < gap {
			best, gap = month, days
		}
	}
	return best
}

// DueBill is one bill to enter: the oldest month still open, once it is a
// week from due.
type DueBill struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Month   string `json:"month"`    // "2027-01", what "Not this month" skips
	DueDate string `json:"due_date"` // "2027-01-20"
	// LastPaise is what it came to last time, 0 when there is no last time.
	LastPaise int64 `json:"last_paise"`
}

func dueBills(bills []monthlyBill, paid map[string][]time.Time, skipped map[int64]map[string]bool, last map[string]int64, today time.Time) []DueBill {
	out := []DueBill{}
	for _, b := range bills {
		month := b.openMonth(paid[b.Name], skipped[b.ID])
		due := b.dueIn(month)
		if dateOnly(today).Before(due.AddDate(0, 0, -billSoonDays)) {
			continue
		}
		out = append(out, DueBill{ID: b.ID, Name: b.Name, Month: month.Format("2006-01"),
			DueDate: due.Format("2006-01-02"), LastPaise: last[b.Name]})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].DueDate < out[j].DueDate })
	return out
}

func loadMonthlyBills(db *sqlx.DB, ownerID int64) ([]monthlyBill, error) {
	bills := []monthlyBill{}
	err := db.Select(&bills,
		`SELECT id, name, due_day, first_month FROM monthly_bills WHERE owner_id = $1 ORDER BY name`, ownerID)
	return bills, err
}

// loadDueBills is every bill waiting to be entered, for the dashboard's count
// and Insights' reminders alike.
func loadDueBills(db *sqlx.DB, ownerID int64, bills []monthlyBill, today time.Time) ([]DueBill, error) {
	if len(bills) == 0 {
		return []DueBill{}, nil
	}
	var payments []struct {
		Name   string    `db:"name"`
		Amount int64     `db:"amount"`
		PaidOn time.Time `db:"paid_on"`
	}
	err := db.Select(&payments, `
		SELECT e.name, e.amount, e.paid_on
		FROM expenses e
		JOIN monthly_bills b ON b.owner_id = e.owner_id AND b.name = e.name
		WHERE e.owner_id = $1
		ORDER BY e.paid_on, e.id`, ownerID)
	if err != nil {
		return nil, err
	}
	paid, last := map[string][]time.Time{}, map[string]int64{}
	for _, p := range payments {
		paid[p.Name] = append(paid[p.Name], p.PaidOn)
		last[p.Name] = p.Amount
	}

	var skips []struct {
		BillID int64     `db:"bill_id"`
		Month  time.Time `db:"month"`
	}
	err = db.Select(&skips, `
		SELECT k.bill_id, k.month
		FROM monthly_bill_skips k JOIN monthly_bills b ON b.id = k.bill_id
		WHERE b.owner_id = $1`, ownerID)
	if err != nil {
		return nil, err
	}
	skipped := map[int64]map[string]bool{}
	for _, k := range skips {
		if skipped[k.BillID] == nil {
			skipped[k.BillID] = map[string]bool{}
		}
		skipped[k.BillID][k.Month.Format("2006-01")] = true
	}
	return dueBills(bills, paid, skipped, last, today), nil
}

// SkipBill says there is no bill for one month.
// POST /api/bills/:id/skip   {"month": "2027-01"}
func (h *ExpenseHandler) SkipBill(c echo.Context) error {
	ownerID := appMiddleware.GetOwnerID(c)
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		return c.JSON(http.StatusBadRequest, errorResponse("invalid bill id"))
	}
	var req struct {
		Month string `json:"month"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, errorResponse("invalid request body"))
	}
	month, err := time.Parse("2006-01", req.Month)
	if err != nil {
		return c.JSON(http.StatusBadRequest, errorResponse("month must look like 2026-10"))
	}
	var billID int64
	err = h.db.Get(&billID, `SELECT id FROM monthly_bills WHERE id = $1 AND owner_id = $2`, id, ownerID)
	if errors.Is(err, sql.ErrNoRows) {
		return c.JSON(http.StatusNotFound, errorResponse("bill not found"))
	}
	if err != nil {
		return serverError(c, err, "failed to find the bill")
	}
	if _, err := h.db.Exec(
		`INSERT INTO monthly_bill_skips (bill_id, month) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
		billID, month); err != nil {
		return serverError(c, err, "failed to skip the bill")
	}
	return c.NoContent(http.StatusNoContent)
}

// StopBill ends the reminders. Everything already entered stays.
// DELETE /api/bills/:id
func (h *ExpenseHandler) StopBill(c echo.Context) error {
	ownerID := appMiddleware.GetOwnerID(c)
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		return c.JSON(http.StatusBadRequest, errorResponse("invalid bill id"))
	}
	result, err := h.db.Exec(`DELETE FROM monthly_bills WHERE id = $1 AND owner_id = $2`, id, ownerID)
	if err != nil {
		return serverError(c, err, "failed to stop the reminders")
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return c.JSON(http.StatusNotFound, errorResponse("bill not found"))
	}
	return c.NoContent(http.StatusNoContent)
}
